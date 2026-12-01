package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestComputeFeishuSign(t *testing.T) {
	// Verify deterministic HMAC-SHA256 output for Feishu v2 signing contract.
	sign := ComputeFeishuSign("demo-secret", 1700000000)
	if sign == "" {
		t.Fatal("expected non-empty signature")
	}
	if sign != ComputeFeishuSign("demo-secret", 1700000000) {
		t.Fatal("signature must be deterministic")
	}
	if sign == ComputeFeishuSign("other-secret", 1700000000) {
		t.Fatal("different secrets must produce different signatures")
	}
}

func TestWebhookForwardsSignedCardAndRoutesCritical(t *testing.T) {
	var defaultReceived, criticalReceived FeishuCardRequest

	defaultMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&defaultReceived); err != nil {
			t.Errorf("decode default body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"StatusCode":0,"StatusMessage":"success"}`))
	}))
	defer defaultMock.Close()

	criticalMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&criticalReceived); err != nil {
			t.Errorf("decode critical body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	defer criticalMock.Close()

	relay := NewRelayServer(Config{
		DefaultWebhookURL:  defaultMock.URL,
		DefaultSecret:      "sec-default",
		CriticalWebhookURL: criticalMock.URL,
		CriticalSecret:     "sec-critical",
		EnvLabel:           "test-21",
		AtAllOnCritical:    true,
	})
	fixedTime := time.Unix(1700000123, 0)
	relay.nowFn = func() time.Time { return fixedTime }

	// 1) Warning alert -> default webhook with orange header
	warnPayload := AlertmanagerPayload{
		Status: "firing",
		CommonLabels: map[string]string{
			"alertname": "MoziaHighTTFT",
			"severity":  "warning",
		},
		Alerts: []Alert{
			{
				Status: "firing",
				Labels: map[string]string{
					"alertname": "MoziaHighTTFT",
					"severity":  "warning",
					"model":     "gpt-4o",
					"customer":  "VIP-6218",
					"user_id":   "6218",
				},
				Annotations: map[string]string{
					"summary":     "大客户 TTFT P95 过高",
					"description": "当前 P95 为 6.2s",
				},
				StartsAt: fixedTime,
			},
		},
	}
	rawWarn, _ := json.Marshal(warnPayload)
	rec := httptest.NewRecorder()
	relay.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(rawWarn)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if defaultReceived.Sign != ComputeFeishuSign("sec-default", fixedTime.Unix()) {
		t.Fatalf("unexpected default signature: %s", defaultReceived.Sign)
	}
	if defaultReceived.Card.Header.Template != "orange" {
		t.Fatalf("expected orange header for warning, got %s", defaultReceived.Card.Header.Template)
	}

	// 2) Critical alert -> critical webhook with red header and @all mention
	critPayload := AlertmanagerPayload{
		Status: "firing",
		CommonLabels: map[string]string{
			"alertname": "MoziaInstanceDown",
			"severity":  "critical",
		},
		Alerts: []Alert{
			{
				Status: "firing",
				Labels: map[string]string{
					"alertname": "MoziaInstanceDown",
					"severity":  "critical",
					"node_name": "mozia-api-primary",
				},
				Annotations: map[string]string{
					"summary": "实例宕机",
				},
				StartsAt: fixedTime,
			},
		},
	}
	rawCrit, _ := json.Marshal(critPayload)
	recCrit := httptest.NewRecorder()
	relay.Handler().ServeHTTP(recCrit, httptest.NewRequest(http.MethodPost, "/webhook/critical", bytes.NewReader(rawCrit)))
	if recCrit.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recCrit.Code, recCrit.Body.String())
	}
	if criticalReceived.Sign != ComputeFeishuSign("sec-critical", fixedTime.Unix()) {
		t.Fatalf("unexpected critical signature: %s", criticalReceived.Sign)
	}
	if criticalReceived.Card.Header.Template != "red" {
		t.Fatalf("expected red header for critical, got %s", criticalReceived.Card.Header.Template)
	}
	var mdBuf bytes.Buffer
	enc := json.NewEncoder(&mdBuf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(criticalReceived.Card.Elements)
	if !strings.Contains(mdBuf.String(), "<at id=all></at>") {
		t.Fatalf("expected @all mention in critical card, got %s", mdBuf.String())
	}
}

func TestWebhookReturns502WhenFeishuRejects(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":19021,"msg":"sign match fail"}`))
	}))
	defer mock.Close()

	relay := NewRelayServer(Config{
		DefaultWebhookURL: mock.URL,
		DefaultSecret:     "wrong",
	})
	rec := httptest.NewRecorder()
	relay.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"status":"firing","alerts":[]}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on Feishu rejection, got %d", rec.Code)
	}
}

func TestBuildCardFiltersUnroutableAlertmanagerContainerURL(t *testing.T) {
	relay := NewRelayServer(Config{
		GrafanaURL:    "https://grafana.mzsjai.com",
		UptimeKumaURL: "https://kuma.mzsjai.com",
		EnvLabel:      "prod",
	})

	card := relay.BuildCard(AlertmanagerPayload{
		Status:      "firing",
		ExternalURL: "http://c4aa4e26fefe:9093",
		CommonLabels: map[string]string{
			"alertname": "MoziaHighGateway5xxRate",
			"severity":  "critical",
		},
	})
	raw, _ := json.Marshal(card)
	body := string(raw)
	if strings.Contains(body, "c4aa4e26fefe") || strings.Contains(body, "Alertmanager") {
		t.Fatalf("expected internal container URL to be omitted, got: %s", body)
	}
	if !strings.Contains(body, "https://grafana.mzsjai.com") || !strings.Contains(body, "https://kuma.mzsjai.com") {
		t.Fatalf("expected Grafana and Uptime Kuma links, got: %s", body)
	}

	relayWithAM := NewRelayServer(Config{
		AlertmanagerURL: "https://alerts.mzsjai.com/",
		EnvLabel:        "prod",
	})
	cardWithAM := relayWithAM.BuildCard(AlertmanagerPayload{
		Status:      "firing",
		ExternalURL: "http://c4aa4e26fefe:9093",
	})
	rawAM, _ := json.Marshal(cardWithAM)
	if !strings.Contains(string(rawAM), "[打开 Alertmanager](https://alerts.mzsjai.com)") {
		t.Fatalf("expected explicit Alertmanager URL, got: %s", string(rawAM))
	}
}

func TestBuildCardResolvedFormattingAndChannelDisplay(t *testing.T) {
	relay := NewRelayServer(Config{EnvLabel: "prod"})
	start := time.Date(2026, 12, 1, 15, 35, 0, 0, shanghaiLoc)
	end := start.Add(10*time.Minute + 45*time.Second)

	card := relay.BuildCard(AlertmanagerPayload{
		Status: "resolved",
		GroupLabels: map[string]string{
			"model":    "moonshotai/kimi-k3",
			"severity": "warning",
		},
		CommonLabels: map[string]string{
			"model":    "moonshotai/kimi-k3",
			"severity": "warning",
		},
		Alerts: []Alert{
			{
				Status: "resolved",
				Labels: map[string]string{
					"alertname": "MoziaVIPHighTTFT",
					"severity":  "warning",
					"customer":  "VIP-6218",
					"user_id":   "6218",
					"model":     "moonshotai/kimi-k3",
				},
				Annotations: map[string]string{
					"summary":     "重点大客户首字延迟过高 (VIP-6218 / moonshotai/kimi-k3: 25.00s)",
					"description": "大客户 VIP-6218 调用 moonshotai/kimi-k3 的 TTFT P95 超过 15 秒。",
				},
				StartsAt: start,
				EndsAt:   end,
			},
			{
				Status: "resolved",
				Labels: map[string]string{
					"alertname":    "MoziaChannelHighTTFT",
					"severity":     "warning",
					"channel_id":   "178",
					"channel_name": "流能 k3",
					"model":        "moonshotai/kimi-k3",
				},
				Annotations: map[string]string{
					"summary":     "上游渠道首字延迟过高 (#178 流能 k3 / moonshotai/kimi-k3: 25.00s)",
					"description": "渠道 #178 (流能 k3) 调用模型 moonshotai/kimi-k3 过去 5 分钟 TTFT P95 超过 15 秒。",
				},
				StartsAt: start,
				EndsAt:   end,
			},
		},
	})

	if card.Header.Template != "green" {
		t.Fatalf("expected green header for resolved card, got %s", card.Header.Template)
	}
	if card.Header.Title.Content != "[已恢复][prod] moonshotai/kimi-k3 (2条)" {
		t.Fatalf("unexpected resolved title: %s", card.Header.Title.Content)
	}

	md, ok := card.Elements[0].(FeishuMarkdownElement)
	if !ok {
		t.Fatalf("expected first element to be FeishuMarkdownElement, got %T", card.Elements[0])
	}
	for _, want := range []string{
		"**1. ✅ 已恢复 — 原告警：重点大客户首字延迟过高 (VIP-6218 / moonshotai/kimi-k3: 25.00s)** (`warning`)",
		"- **当前状态**: 指标已回落至正常阈值以下（原告警括号内数值为恢复前末次超标采样值，非当前值）",
		"- **原详情**: 大客户 VIP-6218 调用 moonshotai/kimi-k3 的 TTFT P95 超过 15 秒。",
		"- **恢复时间**: 2026-12-01 15:45:45",
		"- **持续时长**: 10分45秒",
		"- **渠道**: `#178 流能 k3`",
	} {
		if !strings.Contains(md.Content, want) {
			t.Fatalf("expected markdown to contain %q, got:\n%s", want, md.Content)
		}
	}
}

func TestFormatDurationCN(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0秒"},
		{45 * time.Second, "45秒"},
		{10 * time.Minute, "10分"},
		{10*time.Minute + 45*time.Second, "10分45秒"},
		{time.Hour, "1小时"},
		{time.Hour + 5*time.Minute, "1小时5分"},
		{time.Hour + 20*time.Second, "1小时0分20秒"},
		{26*time.Hour + 3*time.Minute + 4*time.Second, "1天2小时3分4秒"},
	}
	for _, tc := range cases {
		if got := formatDurationCN(tc.d); got != tc.want {
			t.Errorf("formatDurationCN(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestFormatChannelLabel(t *testing.T) {
	cases := []struct {
		id, name, want string
	}{
		{"178", "流能 k3", "#178 流能 k3"},
		{"178", "", "#178"},
		{"", "流能 k3", "流能 k3"},
		{"", "", ""},
	}
	for _, tc := range cases {
		if got := formatChannelLabel(tc.id, tc.name); got != tc.want {
			t.Errorf("formatChannelLabel(%q, %q) = %q, want %q", tc.id, tc.name, got, tc.want)
		}
	}
}
