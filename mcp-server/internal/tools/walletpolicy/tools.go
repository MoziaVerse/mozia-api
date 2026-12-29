package walletpolicy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		walletGetTool(),
		walletAdjustTool(),
		quotaPolicyListTool(),
		quotaPolicyManageTool(),
	}
}

type rawWalletView struct {
	UserID  int              `json:"user_id"`
	Total   int64            `json:"total"`
	Arrears int64            `json:"arrears,omitempty"`
	Sources map[string]int64 `json:"sources"`
}

type rawWalletConsumption struct {
	UserID          int              `json:"user_id"`
	Total           int64            `json:"total"`
	Unpaid          int64            `json:"unpaid,omitempty"`
	Sources         map[string]int64 `json:"sources"`
	LedgerStartTime int64            `json:"ledger_start_time"`
}

type walletGetIn struct {
	UserIdentifier string `json:"user_identifier" jsonschema:"Numeric user ID or exact username."`
	StartTimestamp int64  `json:"start_timestamp,omitempty" jsonschema:"Optional Unix seconds lower bound for consumption breakdown."`
	EndTimestamp   int64  `json:"end_timestamp,omitempty" jsonschema:"Optional Unix seconds upper bound for consumption breakdown."`
}

type walletGetOut struct {
	UserID          int                `json:"user_id"`
	TotalQuota      int64              `json:"total_quota"`
	TotalUSD        float64            `json:"total_usd"`
	ArrearsQuota    int64              `json:"arrears_quota,omitempty"`
	ArrearsUSD      float64            `json:"arrears_usd,omitempty"`
	SourcesQuota    map[string]int64   `json:"sources_quota"`
	SourcesUSD      map[string]float64 `json:"sources_usd"`
	Consumption     *consumptionOut    `json:"consumption,omitempty"`
	ConsumptionNote string             `json:"consumption_note,omitempty"`
}

type consumptionOut struct {
	TotalQuota         int64              `json:"total_quota"`
	TotalUSD           float64            `json:"total_usd"`
	UnpaidQuota        int64              `json:"unpaid_quota,omitempty"`
	UnpaidUSD          float64            `json:"unpaid_usd,omitempty"`
	SourcesQuota       map[string]int64   `json:"sources_quota"`
	SourcesUSD         map[string]float64 `json:"sources_usd"`
	LedgerStartTime    int64              `json:"ledger_start_time"`
	LedgerStartTimeStr string             `json:"ledger_start_time_str,omitempty"`
}

func sourcesToUSD(src map[string]int64, quotaPerUnit float64) map[string]float64 {
	out := make(map[string]float64, len(src))
	for k, v := range src {
		out[k] = shape.QuotaToUSD(v, quotaPerUnit)
	}
	return out
}

func walletGetTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_wallet_get",
		Toolset:     "wallet_policy",
		Level:       config.LevelRead,
		Title:       "Inspect user dual-ledger wallet & consumption",
		Description: "Fetch a user's Mozia dual-ledger wallet balances (paid/gift/legacy/arrears) and cumulative consumption breakdown in both raw quota and USD.",
		Routes:      []newapi.Route{newapi.RouteMoziaWalletGet, newapi.RouteMoziaWalletConsumption},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in walletGetIn) (walletGetOut, error) {
		ident := strings.TrimSpace(in.UserIdentifier)
		if ident == "" {
			return walletGetOut{}, errors.New("user_identifier is required")
		}
		var wallet rawWalletView
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaWalletGet,
			Params: map[string]string{"id": ident},
		}, &wallet); err != nil {
			return walletGetOut{}, err
		}
		out := walletGetOut{
			UserID:       wallet.UserID,
			TotalQuota:   wallet.Total,
			TotalUSD:     shape.QuotaToUSD(wallet.Total, deps.Config.QuotaPerUnit),
			ArrearsQuota: wallet.Arrears,
			ArrearsUSD:   shape.QuotaToUSD(wallet.Arrears, deps.Config.QuotaPerUnit),
			SourcesQuota: wallet.Sources,
			SourcesUSD:   sourcesToUSD(wallet.Sources, deps.Config.QuotaPerUnit),
		}

		q := url.Values{}
		if in.StartTimestamp > 0 {
			q.Set("start_timestamp", strconv.FormatInt(in.StartTimestamp, 10))
		}
		if in.EndTimestamp > 0 {
			q.Set("end_timestamp", strconv.FormatInt(in.EndTimestamp, 10))
		}
		var cons rawWalletConsumption
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaWalletConsumption,
			Params: map[string]string{"id": ident},
			Query:  q,
		}, &cons); err == nil {
			out.Consumption = &consumptionOut{
				TotalQuota:         cons.Total,
				TotalUSD:           shape.QuotaToUSD(cons.Total, deps.Config.QuotaPerUnit),
				UnpaidQuota:        cons.Unpaid,
				UnpaidUSD:          shape.QuotaToUSD(cons.Unpaid, deps.Config.QuotaPerUnit),
				SourcesQuota:       cons.Sources,
				SourcesUSD:         sourcesToUSD(cons.Sources, deps.Config.QuotaPerUnit),
				LedgerStartTime:    cons.LedgerStartTime,
				LedgerStartTimeStr: shape.FormatUnix(cons.LedgerStartTime, deps.Config.Timezone),
			}
		} else {
			out.ConsumptionNote = "consumption breakdown unavailable: " + err.Error()
		}
		return out, nil
	})
}

type walletAdjustIn struct {
	UserID           int      `json:"user_id" jsonschema:"Target numeric user ID."`
	Source           string   `json:"source" jsonschema:"Wallet ledger source: \"paid\" or \"gift\"."`
	DeltaUSD         *float64 `json:"delta_usd,omitempty" jsonschema:"Relative USD change (positive adds, negative deducts). Mutually exclusive with target_balance_usd."`
	TargetBalanceUSD *float64 `json:"target_balance_usd,omitempty" jsonschema:"Exact target USD balance for this ledger source (must be >= 0). Mutually exclusive with delta_usd."`
	Reason           string   `json:"reason,omitempty" jsonschema:"Internal audit reason."`
	PublicNote       string   `json:"public_note,omitempty" jsonschema:"Optional user-visible note (max 500 characters)."`
	ConfirmToken     string   `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func walletAdjustTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_wallet_adjust",
		Toolset:     "wallet_policy",
		Level:       config.LevelWrite,
		Title:       "Adjust user dual-ledger wallet balance (two-step)",
		Description: "Safely adjust a user's paid or gift wallet ledger via POST /api/mozia/wallet/users/:id/adjust using USD amounts. Enforces MaxQuotaDeltaUSD, optimistic locking, and flags requires_human_approval=true for balance decreases or |delta_usd| > 100.",
		Routes:      []newapi.Route{newapi.RouteMoziaWalletGet, newapi.RouteMoziaWalletAdjust},
	}, func(ctx context.Context, deps tools.Deps, in walletAdjustIn) (guard.Result, error) {
		if in.UserID <= 0 {
			return guard.Result{}, errors.New("user_id must be positive")
		}
		source := strings.ToLower(strings.TrimSpace(in.Source))
		if source != "paid" && source != "gift" {
			return guard.Result{}, errors.New("source must be \"paid\" or \"gift\"")
		}
		if (in.DeltaUSD == nil) == (in.TargetBalanceUSD == nil) {
			return guard.Result{}, errors.New("provide exactly one of delta_usd or target_balance_usd")
		}
		if in.TargetBalanceUSD != nil && *in.TargetBalanceUSD < 0 {
			return guard.Result{}, errors.New("target_balance_usd must be non-negative")
		}
		if utf8.RuneCountInString(strings.TrimSpace(in.PublicNote)) > 500 {
			return guard.Result{}, errors.New("public_note must not exceed 500 characters")
		}
		if in.DeltaUSD != nil && math.Abs(*in.DeltaUSD) > deps.Config.MaxQuotaDeltaUSD {
			return guard.Result{}, fmt.Errorf("delta_usd exceeds configured limit of $%.2f", deps.Config.MaxQuotaDeltaUSD)
		}

		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_wallet_adjust", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &walletAdjustMutation{
			deps:   deps,
			in:     in,
			source: source,
		})
	})
}

type walletAdjustMutation struct {
	deps   tools.Deps
	in     walletAdjustIn
	source string
	body   map[string]any
}

func (m *walletAdjustMutation) Load(ctx context.Context) (rawWalletView, error) {
	var wallet rawWalletView
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteMoziaWalletGet,
		Params: map[string]string{"id": strconv.Itoa(m.in.UserID)},
	}, &wallet)
	return wallet, err
}

func (m *walletAdjustMutation) Plan(cur rawWalletView) (guard.PlanResult[rawWalletView], error) {
	curSrcQuota := cur.Sources[m.source]
	curSrcUSD := shape.QuotaToUSD(curSrcQuota, m.deps.Config.QuotaPerUnit)
	var deltaQuota, nextQuota int64
	var err error

	body := map[string]any{
		"source":      m.source,
		"reason":      strings.TrimSpace(m.in.Reason),
		"public_note": strings.TrimSpace(m.in.PublicNote),
	}

	if m.in.DeltaUSD != nil {
		deltaQuota, err = shape.USDToQuota(*m.in.DeltaUSD, m.deps.Config.QuotaPerUnit)
		if err != nil {
			return guard.PlanResult[rawWalletView]{}, err
		}
		nextQuota = curSrcQuota + deltaQuota
		if nextQuota < 0 {
			return guard.PlanResult[rawWalletView]{}, fmt.Errorf("deducting $%.4f from %s would result in negative balance (current $%.4f)", -*m.in.DeltaUSD, m.source, curSrcUSD)
		}
		body["delta"] = deltaQuota
	} else {
		nextQuota, err = shape.USDToQuota(*m.in.TargetBalanceUSD, m.deps.Config.QuotaPerUnit)
		if err != nil {
			return guard.PlanResult[rawWalletView]{}, err
		}
		deltaQuota = nextQuota - curSrcQuota
		if math.Abs(shape.QuotaToUSD(deltaQuota, m.deps.Config.QuotaPerUnit)) > m.deps.Config.MaxQuotaDeltaUSD {
			return guard.PlanResult[rawWalletView]{}, fmt.Errorf("effective delta ($%.2f) exceeds configured limit of $%.2f", shape.QuotaToUSD(deltaQuota, m.deps.Config.QuotaPerUnit), m.deps.Config.MaxQuotaDeltaUSD)
		}
		body["target_balance"] = nextQuota
	}

	if deltaQuota == 0 {
		return guard.PlanResult[rawWalletView]{Next: cur, Summary: fmt.Sprintf("User %d %s balance is already $%.4f.", m.in.UserID, m.source, curSrcUSD)}, nil
	}

	deltaUSD := shape.QuotaToUSD(deltaQuota, m.deps.Config.QuotaPerUnit)
	nextUSD := shape.QuotaToUSD(nextQuota, m.deps.Config.QuotaPerUnit)
	requiresHuman := false
	var warnings []string
	if deltaQuota < 0 {
		requiresHuman = true
		warnings = append(warnings, fmt.Sprintf("decreasing user %d %s balance by $%.4f requires human approval", m.in.UserID, m.source, -deltaUSD))
	}
	if math.Abs(deltaUSD) > 100 {
		requiresHuman = true
		warnings = append(warnings, fmt.Sprintf("large %s balance adjustment ($%.2f) flagged for human approval", m.source, deltaUSD))
	}
	m.body = body
	return guard.PlanResult[rawWalletView]{
		Next:    cur,
		Summary: fmt.Sprintf("Adjust user %d %s wallet: $%.4f -> $%.4f (delta $%+.4f)", m.in.UserID, m.source, curSrcUSD, nextUSD, deltaUSD),
		Changes: []guard.Change{{
			Field:  fmt.Sprintf("wallet.%s_usd", m.source),
			Before: curSrcUSD,
			After:  nextUSD,
			Note:   fmt.Sprintf("internal quota %d -> %d (delta %+d)", curSrcQuota, nextQuota, deltaQuota),
		}},
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *walletAdjustMutation) Apply(ctx context.Context, _, _ rawWalletView) (any, error) {
	var updated rawWalletView
	if _, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteMoziaWalletAdjust,
		Params: map[string]string{"id": strconv.Itoa(m.in.UserID)},
		Body:   m.body,
	}, &updated); err != nil {
		return nil, err
	}
	return map[string]any{
		"user_id":       updated.UserID,
		"total_usd":     shape.QuotaToUSD(updated.Total, m.deps.Config.QuotaPerUnit),
		"arrears_usd":   shape.QuotaToUSD(updated.Arrears, m.deps.Config.QuotaPerUnit),
		"sources_usd":   sourcesToUSD(updated.Sources, m.deps.Config.QuotaPerUnit),
		"sources_quota": updated.Sources,
	}, nil
}

type quotaPolicyDTO struct {
	ID             int    `json:"id"`
	ModelPattern   string `json:"model_pattern"`
	MatchType      string `json:"match_type"`
	AllowedSources string `json:"allowed_sources"`
	ConsumeOrder   string `json:"consume_order"`
	Enabled        bool   `json:"enabled"`
	Priority       int    `json:"priority"`
	CreatedTime    int64  `json:"created_time,omitempty"`
	UpdatedTime    int64  `json:"updated_time,omitempty"`
}

type quotaPolicyListIn struct {
	ModelPattern string `json:"model_pattern,omitempty" jsonschema:"Optional substring filter on model_pattern."`
	EnabledOnly  bool   `json:"enabled_only,omitempty" jsonschema:"When true, return only enabled policies."`
}

func quotaPolicyListTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_quota_policy_list",
		Toolset:     "wallet_policy",
		Level:       config.LevelRead,
		Title:       "List Mozia model quota-source policies",
		Description: "Return model quota-source policies from GET /api/mozia/quota-policy/ showing which wallet sources (paid/gift) and consume order apply per model pattern.",
		Routes:      []newapi.Route{newapi.RouteMoziaQuotaPolicyList},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in quotaPolicyListIn) (map[string]any, error) {
		var rows []quotaPolicyDTO
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaQuotaPolicyList}, &rows); err != nil {
			return nil, err
		}
		needle := strings.ToLower(strings.TrimSpace(in.ModelPattern))
		out := make([]quotaPolicyDTO, 0, len(rows))
		for _, r := range rows {
			if in.EnabledOnly && !r.Enabled {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(r.ModelPattern), needle) {
				continue
			}
			out = append(out, r)
		}
		return map[string]any{"count": len(out), "policies": out}, nil
	})
}

type quotaPolicyManageIn struct {
	Action         string `json:"action" jsonschema:"Operation: create, update, or delete."`
	ID             int    `json:"id,omitempty" jsonschema:"Policy ID (required for update and delete)."`
	ModelPattern   string `json:"model_pattern,omitempty" jsonschema:"Model pattern (e.g. gpt-5, claude-*, *)."`
	MatchType      string `json:"match_type,omitempty" jsonschema:"Match type: exact, prefix, or wildcard."`
	AllowedSources string `json:"allowed_sources,omitempty" jsonschema:"Comma-separated wallet sources: paid, gift, or gift,paid."`
	ConsumeOrder   string `json:"consume_order,omitempty" jsonschema:"Consume order: gift_first or paid_first."`
	Enabled        *bool  `json:"enabled,omitempty" jsonschema:"Whether policy is enabled (default true on create)."`
	Priority       *int   `json:"priority,omitempty" jsonschema:"Higher priority matches first."`
	ConfirmToken   string `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func validateAllowedSources(raw string) (string, error) {
	var clean []string
	for part := range strings.SplitSeq(raw, ",") {
		s := strings.ToLower(strings.TrimSpace(part))
		if s == "" {
			continue
		}
		if s != "paid" && s != "gift" {
			return "", fmt.Errorf("invalid allowed_sources entry %q (must be paid or gift)", s)
		}
		if !slices.Contains(clean, s) {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return "", errors.New("allowed_sources must contain at least one of paid or gift")
	}
	return strings.Join(clean, ","), nil
}

func quotaPolicyManageTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_quota_policy_manage",
		Toolset:     "wallet_policy",
		Level:       config.LevelWrite,
		Title:       "Create, update, or delete model quota-source policy (two-step)",
		Description: "Manage Mozia model quota-source policies (/api/mozia/quota-policy/) with Diff preview and optimistic locking. Flags requires_human_approval=true on delete.",
		Routes: []newapi.Route{
			newapi.RouteMoziaQuotaPolicyList,
			newapi.RouteMoziaQuotaPolicyCreate,
			newapi.RouteMoziaQuotaPolicyUpdate,
			newapi.RouteMoziaQuotaPolicyDelete,
		},
		Destructive: true,
	}, func(ctx context.Context, deps tools.Deps, in quotaPolicyManageIn) (guard.Result, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action != "create" && action != "update" && action != "delete" {
			return guard.Result{}, errors.New("action must be create, update, or delete")
		}
		if (action == "update" || action == "delete") && in.ID <= 0 {
			return guard.Result{}, errors.New("id is required for update and delete")
		}
		if action == "create" || action == "update" {
			if strings.TrimSpace(in.ModelPattern) == "" {
				return guard.Result{}, errors.New("model_pattern is required")
			}
			mt := strings.ToLower(strings.TrimSpace(in.MatchType))
			if mt != "exact" && mt != "prefix" && mt != "wildcard" {
				return guard.Result{}, errors.New("match_type must be exact, prefix, or wildcard")
			}
			if _, err := validateAllowedSources(in.AllowedSources); err != nil {
				return guard.Result{}, err
			}
			co := strings.ToLower(strings.TrimSpace(in.ConsumeOrder))
			if co != "gift_first" && co != "paid_first" {
				return guard.Result{}, errors.New("consume_order must be gift_first or paid_first")
			}
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_quota_policy_manage", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &quotaPolicyMutation{
			deps:   deps,
			in:     in,
			action: action,
		})
	})
}

type quotaPolicyMutation struct {
	deps   tools.Deps
	in     quotaPolicyManageIn
	action string
	body   map[string]any
}

func (m *quotaPolicyMutation) Load(ctx context.Context) ([]quotaPolicyDTO, error) {
	var rows []quotaPolicyDTO
	_, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaQuotaPolicyList}, &rows)
	return rows, err
}

func (m *quotaPolicyMutation) Plan(rows []quotaPolicyDTO) (guard.PlanResult[[]quotaPolicyDTO], error) {
	if m.action == "delete" {
		for _, r := range rows {
			if r.ID == m.in.ID {
				return guard.PlanResult[[]quotaPolicyDTO]{
					Next:                  rows,
					Summary:               fmt.Sprintf("Delete quota policy #%d (%s)", r.ID, r.ModelPattern),
					Changes:               []guard.Change{{Field: fmt.Sprintf("quota_policy:#%d", r.ID), Before: r, After: nil}},
					Warnings:              []string{"Deleting a quota policy immediately changes which wallet sources can pay for matching models."},
					RequiresHumanApproval: true,
				}, nil
			}
		}
		return guard.PlanResult[[]quotaPolicyDTO]{}, fmt.Errorf("quota policy #%d not found", m.in.ID)
	}

	allowed, err := validateAllowedSources(m.in.AllowedSources)
	if err != nil {
		return guard.PlanResult[[]quotaPolicyDTO]{}, err
	}
	enabled := true
	if m.in.Enabled != nil {
		enabled = *m.in.Enabled
	}
	priority := 0
	if m.in.Priority != nil {
		priority = *m.in.Priority
	}
	m.body = map[string]any{
		"model_pattern":   strings.TrimSpace(m.in.ModelPattern),
		"match_type":      strings.ToLower(strings.TrimSpace(m.in.MatchType)),
		"allowed_sources": allowed,
		"consume_order":   strings.ToLower(strings.TrimSpace(m.in.ConsumeOrder)),
		"enabled":         enabled,
		"priority":        priority,
	}

	if m.action == "create" {
		return guard.PlanResult[[]quotaPolicyDTO]{
			Next:    rows,
			Summary: fmt.Sprintf("Create quota policy for %q (%s)", m.body["model_pattern"], m.body["allowed_sources"]),
			Changes: []guard.Change{{Field: "quota_policy.create", After: m.body}},
		}, nil
	}

	var cur *quotaPolicyDTO
	for i := range rows {
		if rows[i].ID == m.in.ID {
			cur = &rows[i]
			break
		}
	}
	if cur == nil {
		return guard.PlanResult[[]quotaPolicyDTO]{}, fmt.Errorf("quota policy #%d not found", m.in.ID)
	}
	var changes []guard.Change
	if cur.ModelPattern != m.body["model_pattern"] {
		changes = append(changes, guard.Change{Field: "model_pattern", Before: cur.ModelPattern, After: m.body["model_pattern"]})
	}
	if cur.MatchType != m.body["match_type"] {
		changes = append(changes, guard.Change{Field: "match_type", Before: cur.MatchType, After: m.body["match_type"]})
	}
	if cur.AllowedSources != m.body["allowed_sources"] {
		changes = append(changes, guard.Change{Field: "allowed_sources", Before: cur.AllowedSources, After: m.body["allowed_sources"]})
	}
	if cur.ConsumeOrder != m.body["consume_order"] {
		changes = append(changes, guard.Change{Field: "consume_order", Before: cur.ConsumeOrder, After: m.body["consume_order"]})
	}
	if cur.Enabled != enabled {
		changes = append(changes, guard.Change{Field: "enabled", Before: cur.Enabled, After: enabled})
	}
	if cur.Priority != priority {
		changes = append(changes, guard.Change{Field: "priority", Before: cur.Priority, After: priority})
	}
	return guard.PlanResult[[]quotaPolicyDTO]{
		Next:    rows,
		Summary: fmt.Sprintf("Update quota policy #%d (%d change(s))", cur.ID, len(changes)),
		Changes: changes,
	}, nil
}

func (m *quotaPolicyMutation) Apply(ctx context.Context, _, _ []quotaPolicyDTO) (any, error) {
	switch m.action {
	case "create":
		var saved quotaPolicyDTO
		_, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaQuotaPolicyCreate, Body: m.body}, &saved)
		return saved, err
	case "update":
		var saved quotaPolicyDTO
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaQuotaPolicyUpdate,
			Params: map[string]string{"id": strconv.Itoa(m.in.ID)},
			Body:   m.body,
		}, &saved)
		return saved, err
	case "delete":
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaQuotaPolicyDelete,
			Params: map[string]string{"id": strconv.Itoa(m.in.ID)},
		}, nil)
		return map[string]any{"deleted_id": m.in.ID}, err
	}
	return nil, errors.New("unsupported action")
}
