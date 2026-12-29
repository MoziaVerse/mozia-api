package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/mcp-server/internal/cache"
	"github.com/QuantumNous/new-api/mcp-server/internal/catalog"
	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/QuantumNous/new-api/mcp-server/internal/server"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeMoziaAPI struct {
	mu                     sync.Mutex
	priceBookGetCount      int
	priceBookItemsUpserted []map[string]any
	officialPricingMap     map[string]map[string]any
	channelCosts           []map[string]any
	channelCreateBody      map[string]any
	channelUpdateBody      map[string]any
	channelDeletedID       string
	migrateBody            map[string]any
	optionUpdates          map[string]string
	modelPricingPatchBody  map[string]any
	lastAuditQuery         string
	channels               map[string]map[string]any
	options                map[string]string
	walletPaid             int64
	walletGift             int64
	lastWalletAdjust       map[string]any
	quotaPolicies          []map[string]any
	taskOverrides          []map[string]any
	userGroups             map[string]string
	tokenGroups            map[string]string
	lastTokenGroupBody     map[string]any
	vendorFilings          []map[string]any
	lastVendorFilingBody   map[string]any
}

func newFakeMoziaAPI() *fakeMoziaAPI {
	return &fakeMoziaAPI{
		optionUpdates: map[string]string{},
		officialPricingMap: map[string]map[string]any{
			"gpt-5": {
				"currency":     "USD",
				"billing_expr": "p * 1.25 + c * 10",
				"source_url":   "https://openai.com/pricing",
				"verified_at":  "2026-12-01",
			},
		},
		channelCosts: []map[string]any{
			{
				"id":         10,
				"channel_id": 1,
				"model_name": "gpt-5",
				"currency":   "USD",
				"mode":       "per_token",
				"config":     map[string]any{"items": map[string]any{"input": 1.0}},
			},
		},
		channels: map[string]map[string]any{
			"1": {
				"id": 1, "name": "live-openai", "type": 1, "status": 1,
				"group": "default", "models": "gpt-5,gpt-6", "base_url": "https://api.example.com",
				"setting":         `{"proxy":"http://user:supersecret@proxy.internal:8080"}`,
				"header_override": `{"Authorization":"Bearer raw-secret","X-Custom":"ok"}`,
			},
			"2": {
				"id": 2, "name": "disabled-test", "type": 1, "status": 2,
				"group": "default", "models": "gpt-5",
			},
		},
		options: map[string]string{
			"GroupRatio":                      `{"default":1}`,
			"group_ratio_setting.group_ratio": `{"default":1}`,
			"TopupGroupRatio":                 `{"default":1}`,
			"UserUsableGroups":                `{"default":"Default group"}`,
		},
		walletPaid: 5000000, // $10
		walletGift: 1000000, // $2
		quotaPolicies: []map[string]any{
			{
				"id": 1, "model_pattern": "gpt-5", "match_type": "exact",
				"allowed_sources": "paid", "consume_order": "paid_first", "enabled": true, "priority": 10,
			},
		},
		taskOverrides: []map[string]any{},
		userGroups:    map[string]string{"42": "default"},
		tokenGroups:   map[string]string{"42:7": "default"},
		vendorFilings: []map[string]any{},
	}
}

func (f *fakeMoziaAPI) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		defer f.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/readyz":
			_, _ = w.Write([]byte(`{"status":"ready"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"version":"v1.0.0-mozia","start_time":1767000000,"system_name":"mozia-api"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/self":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":1,"username":"moziaadmin","role":100}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/system-info/instances":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"node_name":"primary","healthy":true}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/system-info/sync":
			_, _ = w.Write([]byte(`{"success":true,"data":{"in_sync":true}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/performance/stats":
			_, _ = w.Write([]byte(`{"success":true,"data":{"goroutines":42}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/models/missing":
			_, _ = w.Write([]byte(`{"success":true,"data":["gpt-6"]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/log/":
			_, _ = w.Write([]byte(`{"success":true,"data":{"page":1,"page_size":50,"total":1,"items":[{"id":1,"type":5,"quota":500000,"channel":1,"content":"upstream err"}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/audit":
			f.lastAuditQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"success":true,"data":{"page":1,"page_size":20,"total":1,"items":[{"id":10,"created_at":1767000100,"username":"moziaadmin","category":"operation","action":"channel.update","token_ref":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","method":"PUT","route":"/api/channel/","status":200,"success":true,"content":"ok"}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/wallet/consumption-report":
			_, _ = w.Write([]byte(`{"success":true,"data":{"start_timestamp":1767000000,"end_timestamp":1767086400,"basis":"settled","rows":[{"user_id":42,"username":"alice","model_name":"gpt-5","source":"paid","quota":1000000},{"user_id":42,"username":"alice","model_name":"gpt-5","source":"gift","quota":250000}],"pending":{"paid":50000,"gift":0},"wallet_net":{"paid":1000000,"gift":250000}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/price-books/":
			f.priceBookGetCount++
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":1,"code":"platform_default","name":"Default","is_default":true,"default_official_discount":1.0,"enabled":true,"items":[{"price_book_id":1,"group_name":"","model_name":"claude-opus-5","mode":"official_discount","official_discount":0.45}]},{"id":4,"code":"ka1","name":"KA1","is_default":false,"default_official_discount":0.9,"enabled":true,"items":[]}]}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/mozia/price-books/") && strings.HasSuffix(r.URL.Path, "/items"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			body["_path"] = r.URL.Path
			f.priceBookItemsUpserted = append(f.priceBookItemsUpserted, body)
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/model-pricing/":
			raw, _ := json.Marshal(f.officialPricingMap)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []map[string]string{
					{"key": "billing_setting.official_pricing", "value": string(raw)},
					{"key": "billing_setting.official_usd_rate", "value": "7.3"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/model-pricing/preview-expr":
			_, _ = w.Write([]byte(`{"success":true,"data":{"valid":true}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/mozia/model-pricing/official-pricing":
			var req struct {
				ModelName string         `json:"model_name"`
				Pricing   map[string]any `json:"pricing"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.officialPricingMap[req.ModelName] = req.Pricing
			_, _ = w.Write([]byte(`{"success":true,"data":{"model_name":"` + req.ModelName + `"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/model-pricing/channel-costs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"items":    f.channelCosts,
					"channels": []map[string]any{{"id": 1, "name": "live-openai"}},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/mozia/model-pricing/channel-costs":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			req["id"] = 11
			f.channelCosts = append(f.channelCosts, req)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": req})
		case r.Method == http.MethodGet && r.URL.Path == "/api/option/model_pricing":
			_, _ = w.Write([]byte(`{"success":true,"data":{"empty_version":"empty_v0","entries":[{"model_name":"glm-5.4","version":"ver_abc123","configured":{"ModelRatio":1.0}}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/option/model_pricing/preview":
			_, _ = w.Write([]byte(`{"success":true,"data":{"effective":{"ModelRatio":1.2}}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/option/model_pricing":
			_ = json.NewDecoder(r.Body).Decode(&f.modelPricingPatchBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"updated_models":["glm-5.4"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/channel/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"total": 1, "items": []any{f.channels["1"]}}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/channel/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/channel/")
			if ch, ok := f.channels[id]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": ch})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/channel/":
			_ = json.NewDecoder(r.Body).Decode(&f.channelCreateBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":99}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/channel/":
			_ = json.NewDecoder(r.Body).Decode(&f.channelUpdateBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/channel/"):
			f.channelDeletedID = strings.TrimPrefix(r.URL.Path, "/api/channel/")
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/channels/migrate-task-plugins":
			_, _ = w.Write([]byte(`{"success":true,"data":{"dry_run":true,"candidate_count":1,"items":[{"channel_id":7,"name":"legacy-h3","status":2,"from_type":207,"to_type":61,"task_plugin_key":"moziah3","base_url":"","migrated":false}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/channels/migrate-task-plugins":
			_ = json.NewDecoder(r.Body).Decode(&f.migrateBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"dry_run":false,"candidate_count":1,"migrated_count":1,"items":[{"channel_id":7,"name":"legacy-h3","status":2,"from_type":207,"to_type":61,"task_plugin_key":"moziah3","migrated":true}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/option/":
			rows := make([]map[string]string, 0, len(f.options))
			for k, v := range f.options {
				rows = append(rows, map[string]string{"key": k, "value": v})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": rows})
		case r.Method == http.MethodPut && r.URL.Path == "/api/option/":
			var body struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.optionUpdates[body.Key] = body.Value
			f.options[body.Key] = body.Value
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/wallet/users/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"user_id": 42,
					"total":   f.walletPaid + f.walletGift,
					"sources": map[string]any{"paid": f.walletPaid, "gift": f.walletGift},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/wallet/users/42/consumption":
			_, _ = w.Write([]byte(`{"success":true,"data":{"user_id":42,"total":500000,"sources":{"paid":500000,"gift":0,"legacy":0},"ledger_start_time":1767000000}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/wallet/users/42/adjust":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.lastWalletAdjust = req
			delta := int64(req["delta"].(float64))
			if req["source"] == "paid" {
				f.walletPaid += delta
			} else {
				f.walletGift += delta
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"user_id": 42,
					"total":   f.walletPaid + f.walletGift,
					"sources": map[string]any{"paid": f.walletPaid, "gift": f.walletGift},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/quota-policy/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": f.quotaPolicies})
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/quota-policy/":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			req["id"] = len(f.quotaPolicies) + 1
			f.quotaPolicies = append(f.quotaPolicies, req)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": req})
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/task-limit/workers":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"worker":"w1","queue":2}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/task-limit/overrides":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": f.taskOverrides})
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/task-limit/overrides":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			req["id"] = 1
			req["active"] = true
			f.taskOverrides = append(f.taskOverrides, req)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": req})
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 42, "username": "alice", "group": f.userGroups["42"], "role": 1, "status": 1},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/user/42/group":
			var req struct {
				Group string `json:"group"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.userGroups["42"] = req.Group
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/42/tokens/7/group":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 7, "user_id": 42, "name": "bot-key", "group": f.tokenGroups["42:7"], "status": 1},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/user/42/tokens/7/group":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.lastTokenGroupBody = req
			f.tokenGroups["42:7"] = req["group"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 7, "group": req["group"]}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/vendor-filing/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"total": len(f.vendorFilings), "items": f.vendorFilings}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/mozia/vendor-filing/":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			req["id"] = 5
			f.lastVendorFilingBody = req
			f.vendorFilings = append(f.vendorFilings, req)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": req})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"message":"not found"}`))
		}
	})
}

func mcpCall(t *testing.T, url, pat, tool string, args map[string]any) (string, bool) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if pat != "" {
		req.Header.Set("Authorization", "Bearer "+pat)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body: %s", string(body))

	jsonBytes := body
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for line := range strings.SplitSeq(string(body), "\n") {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				trimmed := strings.TrimSpace(data)
				if strings.HasPrefix(trimmed, "{") {
					jsonBytes = []byte(trimmed)
				}
			}
		}
	}
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(jsonBytes, &rpc), "raw: %s", string(jsonBytes))
	require.Nil(t, rpc.Error)
	require.NotEmpty(t, rpc.Result.Content)
	return rpc.Result.Content[0].Text, rpc.Result.IsError
}

func TestMCPHTTPIntegrationWorkflowsAndSafety(t *testing.T) {
	fake := newFakeMoziaAPI()
	upstream := httptest.NewServer(fake.handler())
	defer upstream.Close()

	cfg, err := config.Load(func(k string) (string, bool) {
		m := map[string]string{
			"NEWAPI_BASE_URL":    upstream.URL,
			"MCP_TRANSPORT":      "http",
			"MCP_ALLOW":          "write",
			"MCP_CONFIRM_SECRET": "abcdefghijklmnopqrstuvwxyz012345",
			"MCP_UPSTREAM_RPS":   "100",
			"MCP_UPSTREAM_BURST": "100",
			"MCP_CACHE_TTL":      "30s",
		}
		v, ok := m[k]
		return v, ok
	})
	require.NoError(t, err)

	metrics := obs.NewMetrics()
	deps := tools.Deps{
		Client:         newapi.NewHTTPClient(cfg.BaseURL, cfg.UpstreamRPS, cfg.UpstreamBurst, cfg.UpstreamTimeout, metrics),
		Guard:          guard.New(cfg.ConfirmSecret, cfg.ConfirmTTL),
		Cache:          cache.New(cfg.CacheTTL),
		Config:         cfg,
		ServerRevision: "test-sha",
		Metrics:        metrics,
	}
	mcpSrv := server.NewMCPServer(catalog.Filtered(cfg), deps, obs.NewLogger("error", io.Discard))
	mcpHTTP := httptest.NewServer(server.NewHTTPMux(mcpSrv, deps, obs.NewLogger("error", io.Discard)))
	defer mcpHTTP.Close()

	pat := "nap_test_bot_token_1234567890"

	confirmTokenOf := func(t *testing.T, text string) (guard.Result, string) {
		t.Helper()
		var res guard.Result
		require.NoError(t, json.Unmarshal([]byte(text), &res), text)
		return res, res.ConfirmToken
	}

	t.Run("unauthenticated /mcp rejected with 401 and health/metrics return 200", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, mcpHTTP.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

		for _, ep := range []string{"/healthz", "/readyz", "/metrics"} {
			r, err := http.Get(mcpHTTP.URL + ep)
			require.NoError(t, err)
			_ = r.Body.Close()
			assert.Equal(t, http.StatusOK, r.StatusCode, ep)
		}
	})

	t.Run("ops status, system health, and diagnose model", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "ops_server_status", map[string]any{})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"ready":true`)

		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "ops_system_health", map[string]any{})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"in_sync":true`)

		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "ops_diagnose_model", map[string]any{"model": "gpt-5"})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"quota_policies"`)
		assert.Contains(t, text, `"channel_costs"`)
	})

	t.Run("audit_search pins end_timestamp and excludes self; consumption report converts USD", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "audit_search", map[string]any{"exclude_self": true})
		require.False(t, isErr, text)
		assert.Contains(t, text, "anchor_end_timestamp")
		assert.Contains(t, fake.lastAuditQuery, "exclude_token_ref="+obs.TokenFingerprint(pat))

		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_consumption_report", map[string]any{
			"start_timestamp": 1767000000, "end_timestamp": 1767086400, "basis": "settled",
		})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"total_paid_usd":2`)
		assert.Contains(t, text, `"total_gift_usd":0.5`)
	})

	t.Run("channel security redaction, write-only key, disabled-only delete, and task-plugin migration", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_get", map[string]any{"id": 1})
		require.False(t, isErr, text)
		assert.NotContains(t, text, "supersecret")
		assert.NotContains(t, text, "raw-secret")
		assert.Contains(t, text, "REDACTED")

		args := map[string]any{"name": "new-oai", "type": 1, "key": "sk-secret-value-123", "models": []string{"gpt-5"}, "base_url": "https://api.example.com/v1"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_create", args)
		require.False(t, isErr, text)
		assert.NotContains(t, text, "sk-secret-value-123")
		prev, tok := confirmTokenOf(t, text)
		require.Equal(t, "preview", prev.Status)
		args["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_create", args)
		require.False(t, isErr, text)
		assert.Equal(t, "https://api.example.com", fake.channelCreateBody["channel"].(map[string]any)["base_url"])

		// Live channel delete refused
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_delete", map[string]any{"ids": []int{1}})
		require.True(t, isErr)
		assert.Contains(t, text, "ENABLED")

		// Disabled channel delete requires human approval flag
		delArgs := map[string]any{"ids": []int{2}}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_delete", delArgs)
		require.False(t, isErr, text)
		prev, tok = confirmTokenOf(t, text)
		assert.True(t, prev.RequiresHumanApproval)
		delArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_delete", delArgs)
		require.False(t, isErr, text)
		assert.Equal(t, "2", fake.channelDeletedID)

		// Legacy task-plugin migration
		migArgs := map[string]any{"channel_ids": []int{7}}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_migrate_task_plugins", migArgs)
		require.False(t, isErr, text)
		prev, tok = confirmTokenOf(t, text)
		assert.Equal(t, "preview", prev.Status)
		migArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_migrate_task_plugins", migArgs)
		require.False(t, isErr, text)
		assert.Equal(t, false, fake.migrateBody["dry_run"])
	})

	t.Run("pricebook batch warns cross-group and invalidates cache; official & channel costs; model pricing auto-version", func(t *testing.T) {
		beforePB := fake.priceBookGetCount
		_, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		assert.Equal(t, beforePB+1, fake.priceBookGetCount)

		pbArgs := map[string]any{
			"items": []map[string]any{
				{"price_book_id": 1, "group_scope": "default", "model_name": "claude-opus-5", "official_discount": 0.04},
			},
		}
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_items_batch_upsert", pbArgs)
		require.False(t, isErr, text)
		prev, tok := confirmTokenOf(t, text)
		assert.True(t, prev.RequiresHumanApproval)
		assert.NotEmpty(t, prev.Warnings)
		pbArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_items_batch_upsert", pbArgs)
		require.False(t, isErr, text)
		assert.Len(t, fake.priceBookItemsUpserted, 1)

		// Verify cache was invalidated by the write.
		afterWrite := fake.priceBookGetCount
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		assert.Equal(t, afterWrite+1, fake.priceBookGetCount)

		offArgs := map[string]any{"action": "upsert", "model_name": "gpt-6", "currency": "USD", "billing_expr": "p * 2 + c * 8"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_official_pricing_upsert", offArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		offArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_official_pricing_upsert", offArgs)
		require.False(t, isErr, text)
		assert.Contains(t, fake.officialPricingMap, "gpt-6")

		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_channel_cost_list", map[string]any{"channel_id": 1})
		require.False(t, isErr, text)
		assert.Contains(t, text, "live-openai")

		ccArgs := map[string]any{
			"action": "upsert", "channel_id": 1, "model_name": "gpt-6", "currency": "USD", "mode": "per_request",
			"config": map[string]any{"base_price": 0.05},
		}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_channel_cost_manage", ccArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		ccArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_channel_cost_manage", ccArgs)
		require.False(t, isErr, text)
		assert.Len(t, fake.channelCosts, 2)

		mpArgs := map[string]any{"changes": []map[string]any{{"model_name": "glm-5.4", "pricing": map[string]any{"ModelRatio": 1.2}}}}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "model_pricing_batch_update", mpArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		mpArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "model_pricing_batch_update", mpArgs)
		require.False(t, isErr, text)
		changes := fake.modelPricingPatchBody["changes"].([]any)
		assert.Equal(t, "ver_abc123", changes[0].(map[string]any)["expected_version"])
	})

	t.Run("group_config_upsert 4-option merge, option_patch empty-key guard, and vendor filing", func(t *testing.T) {
		grpArgs := map[string]any{"group": "vip", "ratio": 0.8, "description": "VIP"}
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "group_config_upsert", grpArgs)
		require.False(t, isErr, text)
		_, tok := confirmTokenOf(t, text)
		grpArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "group_config_upsert", grpArgs)
		require.False(t, isErr, text)
		assert.Len(t, fake.optionUpdates, 4)

		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "option_patch", map[string]any{"key": "", "scalar_value": "x"})
		require.True(t, isErr)
		assert.Contains(t, text, "empty")

		vfArgs := map[string]any{"action": "upsert", "vendor_id": 3, "location": "Beijing", "filing_entity": "Mozia Inc", "filing_number": "BJ-001"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_vendor_filing_manage", vfArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		vfArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_vendor_filing_manage", vfArgs)
		require.False(t, isErr, text)
		assert.Equal(t, "BJ-001", fake.lastVendorFilingBody["filing_number"])
	})

	t.Run("dual-ledger wallet adjust guards, optimistic lock, quota policy, task limit pause guard, and user/token group update", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_wallet_get", map[string]any{"user_identifier": "42"})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"total_usd":12`)

		// Large adjustment triggers human approval and optimistic lock rejects stale confirm
		wArgs := map[string]any{"user_id": 42, "source": "paid", "delta_usd": 150.0, "reason": "topup"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_wallet_adjust", wArgs)
		require.False(t, isErr, text)
		prev, tok := confirmTokenOf(t, text)
		assert.True(t, prev.RequiresHumanApproval)

		fake.mu.Lock()
		fake.walletPaid += 500000
		fake.mu.Unlock()
		wArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_wallet_adjust", wArgs)
		require.True(t, isErr)
		assert.Contains(t, text, "optimistic lock")

		// Fresh small adjustment succeeds
		smallArgs := map[string]any{"user_id": 42, "source": "gift", "delta_usd": 5.0, "reason": "bonus"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_wallet_adjust", smallArgs)
		require.False(t, isErr, text)
		prev, tok = confirmTokenOf(t, text)
		assert.False(t, prev.RequiresHumanApproval)
		smallArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_wallet_adjust", smallArgs)
		require.False(t, isErr, text)
		assert.Equal(t, float64(2500000), fake.lastWalletAdjust["delta"])

		// Quota policy create
		qpArgs := map[string]any{"action": "create", "model_pattern": "claude-*", "match_type": "prefix", "allowed_sources": "paid", "consume_order": "paid_first"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_quota_policy_manage", qpArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		qpArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_quota_policy_manage", qpArgs)
		require.False(t, isErr, text)
		assert.Len(t, fake.quotaPolicies, 2)

		// Task limit overview + permanent pause guardrail
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_task_limit_overview", map[string]any{})
		require.False(t, isErr, text)
		assert.Contains(t, text, `"workers"`)

		tlArgs := map[string]any{"action": "upsert", "user_id": 42, "running": 0, "queued": 0, "reason": "abuse"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_task_limit_override_set", tlArgs)
		require.False(t, isErr, text)
		prev, tok = confirmTokenOf(t, text)
		assert.True(t, prev.RequiresHumanApproval)
		tlArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_task_limit_override_set", tlArgs)
		require.False(t, isErr, text)
		assert.Len(t, fake.taskOverrides, 1)

		// Minimal-scope user and token group updates
		ugArgs := map[string]any{"target": "user", "user_id": 42, "group": "vip"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "user_group_update", ugArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		ugArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "user_group_update", ugArgs)
		require.False(t, isErr, text)
		assert.Equal(t, "vip", fake.userGroups["42"])

		tgArgs := map[string]any{"target": "token", "user_id": 42, "token_id": 7, "group": "vip"}
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "user_group_update", tgArgs)
		require.False(t, isErr, text)
		_, tok = confirmTokenOf(t, text)
		tgArgs["confirm_token"] = tok
		text, isErr = mcpCall(t, mcpHTTP.URL, pat, "user_group_update", tgArgs)
		require.False(t, isErr, text)
		assert.Equal(t, "default", fake.lastTokenGroupBody["expected_group"])
		assert.Equal(t, "vip", fake.tokenGroups["42:7"])
	})
}
