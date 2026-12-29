package tasklimit

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		taskLimitOverviewTool(),
		taskLimitUserUsageTool(),
		taskLimitSyncClustersTool(),
		taskLimitOverrideSetTool(),
	}
}

type taskLimitOverrideDTO struct {
	ID          int     `json:"id"`
	UserID      int     `json:"user_id"`
	Running     int     `json:"running"`
	Queued      int     `json:"queued"`
	PerMinute   int     `json:"per_minute"`
	DailyYuan   float64 `json:"daily_yuan"`
	FailStreak  int     `json:"fail_streak"`
	Until       int64   `json:"until"`
	Reason      string  `json:"reason,omitempty"`
	Operator    string  `json:"operator,omitempty"`
	Active      bool    `json:"active"`
	Username    string  `json:"username,omitempty"`
	UpdatedTime int64   `json:"updated_time,omitempty"`
}

type overviewIn struct {
	IncludeCatalog bool `json:"include_catalog,omitempty" jsonschema:"Include subscription plans and group task-limit catalog from /api/mozia/task-limit/catalog."`
	ActiveOnly     bool `json:"active_only,omitempty" jsonschema:"When true, only return currently active user overrides."`
}

func taskLimitOverviewTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_task_limit_overview",
		Toolset:     "task_limit",
		Level:       config.LevelRead,
		Title:       "Async task worker snapshots & overrides overview",
		Description: "Combine GET /api/mozia/task-limit/workers, /overrides, and optionally /catalog into a single compact view.",
		Routes:      []newapi.Route{newapi.RouteMoziaTaskLimitWorkers, newapi.RouteMoziaTaskLimitOverrides, newapi.RouteMoziaTaskLimitCatalog},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in overviewIn) (map[string]any, error) {
		var workers any
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitWorkers}, &workers); err != nil {
			return nil, err
		}
		var overrides []taskLimitOverrideDTO
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitOverrides}, &overrides); err != nil {
			return nil, err
		}
		if in.ActiveOnly {
			filtered := make([]taskLimitOverrideDTO, 0, len(overrides))
			for _, o := range overrides {
				if o.Active {
					filtered = append(filtered, o)
				}
			}
			overrides = filtered
		}
		out := map[string]any{
			"workers":        workers,
			"override_count": len(overrides),
			"overrides":      overrides,
		}
		if in.IncludeCatalog {
			var cat any
			if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitCatalog}, &cat); err == nil {
				out["catalog"] = cat
			} else {
				out["catalog_error"] = err.Error()
			}
		}
		return out, nil
	})
}

type userUsageIn struct {
	UserID int    `json:"user_id" jsonschema:"Target numeric user ID."`
	Model  string `json:"model,omitempty" jsonschema:"Optional model name filter."`
}

func taskLimitUserUsageTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_task_limit_user_usage",
		Toolset:     "task_limit",
		Level:       config.LevelRead,
		Title:       "Inspect a user's active async task usage & limits",
		Description: "Call GET /api/mozia/task-limit/users/:user_id to see current running/queued tasks and effective limits.",
		Routes:      []newapi.Route{newapi.RouteMoziaTaskLimitUserUsage},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in userUsageIn) (any, error) {
		if in.UserID <= 0 {
			return nil, errors.New("user_id must be positive")
		}
		q := url.Values{}
		if strings.TrimSpace(in.Model) != "" {
			q.Set("model", strings.TrimSpace(in.Model))
		}
		var out any
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaTaskLimitUserUsage,
			Params: map[string]string{"user_id": strconv.Itoa(in.UserID)},
			Query:  q,
		}, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
}

type syncClustersIn struct {
	SinceMinutes int `json:"since_minutes,omitempty" jsonschema:"Lookback window in minutes (default 60, max 1440)."`
	MinUsers     int `json:"min_users,omitempty" jsonschema:"Minimum distinct users submitting within the same minute (default 4, min 2)."`
}

func taskLimitSyncClustersTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_task_limit_sync_clusters",
		Toolset:     "task_limit",
		Level:       config.LevelRead,
		Title:       "Detect synchronized multi-account task submission bursts",
		Description: "Call GET /api/mozia/task-limit/sync-clusters to find minute buckets where >= min_users distinct users submitted async tasks.",
		Routes:      []newapi.Route{newapi.RouteMoziaTaskLimitSyncClusters},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in syncClustersIn) (any, error) {
		since := in.SinceMinutes
		if since <= 0 {
			since = 60
		}
		since = min(since, 1440)
		minUsers := in.MinUsers
		if minUsers <= 0 {
			minUsers = 4
		}
		minUsers = max(minUsers, 2)

		q := url.Values{}
		q.Set("since_minutes", strconv.Itoa(since))
		q.Set("min_users", strconv.Itoa(minUsers))
		var out any
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitSyncClusters, Query: q}, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
}

type overrideSetIn struct {
	Action          string  `json:"action" jsonschema:"Operation: upsert or delete."`
	UserID          int     `json:"user_id" jsonschema:"Target numeric user ID."`
	Running         int     `json:"running,omitempty" jsonschema:"Max concurrent running tasks (0 inherits group limit unless queued is also 0 = pause/cooldown)."`
	Queued          int     `json:"queued,omitempty" jsonschema:"Max queued tasks (0 inherits group limit unless running is also 0 = pause/cooldown)."`
	PerMinute       int     `json:"per_minute,omitempty" jsonschema:"Per-minute submission cap (0 inherits)."`
	DailyYuan       float64 `json:"daily_yuan,omitempty" jsonschema:"Daily spend cap in CNY (0 inherits)."`
	FailStreak      int     `json:"fail_streak,omitempty" jsonschema:"Consecutive failure cooldown threshold (0 inherits)."`
	Until           int64   `json:"until,omitempty" jsonschema:"Expiry Unix seconds (0 = permanent unless duration_minutes is set)."`
	DurationMinutes int     `json:"duration_minutes,omitempty" jsonschema:"Alternative relative expiry duration in minutes (ignored when until > 0)."`
	Reason          string  `json:"reason,omitempty" jsonschema:"Operator reason for throttling/pausing/removing override."`
	ConfirmToken    string  `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func taskLimitOverrideSetTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_task_limit_override_set",
		Toolset:     "task_limit",
		Level:       config.LevelWrite,
		Title:       "Set or remove a per-user async task limit override (two-step)",
		Description: "Upsert or delete a user's async task limit override via /api/mozia/task-limit/overrides. Flags requires_human_approval=true for permanent pauses (running=0, queued=0, until=0, duration_minutes=0).",
		Routes: []newapi.Route{
			newapi.RouteMoziaTaskLimitOverrides,
			newapi.RouteMoziaTaskLimitOverrideUpsert,
			newapi.RouteMoziaTaskLimitOverrideDelete,
		},
		Destructive: true,
	}, func(ctx context.Context, deps tools.Deps, in overrideSetIn) (guard.Result, error) {
		if in.UserID <= 0 {
			return guard.Result{}, errors.New("user_id must be positive")
		}
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action != "upsert" && action != "delete" {
			return guard.Result{}, errors.New("action must be upsert or delete")
		}
		if action == "upsert" {
			if in.Running < 0 || in.Queued < 0 || in.PerMinute < 0 || in.DailyYuan < 0 || in.FailStreak < 0 || in.Until < 0 || in.DurationMinutes < 0 {
				return guard.Result{}, errors.New("limit and duration values cannot be negative")
			}
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_task_limit_override_set", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &overrideSetMutation{
			deps:   deps,
			in:     in,
			action: action,
		})
	})
}

type overrideSetMutation struct {
	deps   tools.Deps
	in     overrideSetIn
	action string
}

func (m *overrideSetMutation) Load(ctx context.Context) (*taskLimitOverrideDTO, error) {
	var rows []taskLimitOverrideDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitOverrides}, &rows); err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].UserID == m.in.UserID {
			cp := rows[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *overrideSetMutation) Plan(cur *taskLimitOverrideDTO) (guard.PlanResult[*taskLimitOverrideDTO], error) {
	if m.action == "delete" {
		if cur == nil {
			return guard.PlanResult[*taskLimitOverrideDTO]{Next: nil, Summary: fmt.Sprintf("User %d has no task-limit override.", m.in.UserID)}, nil
		}
		return guard.PlanResult[*taskLimitOverrideDTO]{
			Next:    cur,
			Summary: fmt.Sprintf("Remove task-limit override for user %d", m.in.UserID),
			Changes: []guard.Change{{Field: fmt.Sprintf("task_limit.override:%d", m.in.UserID), Before: cur, After: nil}},
		}, nil
	}

	isPermanentPause := m.in.Running == 0 && m.in.Queued == 0 && m.in.Until == 0 && m.in.DurationMinutes == 0
	var warnings []string
	if isPermanentPause {
		warnings = append(warnings, "running=0, queued=0, until=0, duration_minutes=0 will PERMANENTLY pause async task submissions for this user until manually removed")
	}
	after := map[string]any{
		"user_id":          m.in.UserID,
		"running":          m.in.Running,
		"queued":           m.in.Queued,
		"per_minute":       m.in.PerMinute,
		"daily_yuan":       m.in.DailyYuan,
		"fail_streak":      m.in.FailStreak,
		"until":            m.in.Until,
		"duration_minutes": m.in.DurationMinutes,
		"reason":           strings.TrimSpace(m.in.Reason),
	}
	var before any
	if cur != nil {
		before = cur
	}
	return guard.PlanResult[*taskLimitOverrideDTO]{
		Next:                  cur,
		Summary:               fmt.Sprintf("Upsert task-limit override for user %d", m.in.UserID),
		Changes:               []guard.Change{{Field: fmt.Sprintf("task_limit.override:%d", m.in.UserID), Before: before, After: after}},
		Warnings:              warnings,
		RequiresHumanApproval: isPermanentPause,
	}, nil
}

func (m *overrideSetMutation) Apply(ctx context.Context, _, _ *taskLimitOverrideDTO) (any, error) {
	if m.action == "delete" {
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaTaskLimitOverrideDelete,
			Params: map[string]string{"user_id": strconv.Itoa(m.in.UserID)},
		}, nil)
		return map[string]any{"deleted_user_id": m.in.UserID}, err
	}
	body := map[string]any{
		"user_id":          m.in.UserID,
		"running":          m.in.Running,
		"queued":           m.in.Queued,
		"per_minute":       m.in.PerMinute,
		"daily_yuan":       m.in.DailyYuan,
		"fail_streak":      m.in.FailStreak,
		"until":            m.in.Until,
		"duration_minutes": m.in.DurationMinutes,
		"reason":           strings.TrimSpace(m.in.Reason),
	}
	var saved any
	_, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaTaskLimitOverrideUpsert, Body: body}, &saved)
	return saved, err
}
