package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigValidation(t *testing.T) {
	lookup := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	t.Run("valid http mode strips trailing /api and defaults to read", func(t *testing.T) {
		cfg, err := Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://mozia-api:3000/api/",
		}))
		require.NoError(t, err)
		assert.Equal(t, "http://mozia-api:3000", cfg.BaseURL)
		assert.Equal(t, TransportHTTP, cfg.Transport)
		assert.Equal(t, LevelRead, cfg.Allow)
		assert.Equal(t, AllToolsets, cfg.Toolsets)
		assert.GreaterOrEqual(t, len(cfg.ConfirmSecret), 32)
	})

	t.Run("forbids NEWAPI_PAT in http mode", func(t *testing.T) {
		_, err := Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://mozia-api:3000",
			"MCP_TRANSPORT":   "http",
			"NEWAPI_PAT":      "nap_forbidden_in_http",
		}))
		require.ErrorContains(t, err, "must not be set in http mode")
	})

	t.Run("requires NEWAPI_PAT in stdio mode", func(t *testing.T) {
		_, err := Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://127.0.0.1:3369",
			"MCP_TRANSPORT":   "stdio",
		}))
		require.ErrorContains(t, err, "NEWAPI_PAT is required")

		cfg, err := Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://127.0.0.1:3369",
			"MCP_TRANSPORT":   "stdio",
			"NEWAPI_PAT":      "nap_stdio_token",
			"MCP_TOOLSETS":    "ops, wallet_policy, task_limit",
		}))
		require.NoError(t, err)
		assert.Equal(t, []string{"ops", "wallet_policy", "task_limit"}, cfg.Toolsets)
	})

	t.Run("rejects invalid allow level, unknown toolset, and short confirm secret", func(t *testing.T) {
		_, err := Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://mozia-api:3000",
			"MCP_ALLOW":       "admin",
		}))
		require.ErrorContains(t, err, "MCP_ALLOW")

		_, err = Load(lookup(map[string]string{
			"NEWAPI_BASE_URL": "http://mozia-api:3000",
			"MCP_TOOLSETS":    "ops,nonexistent",
		}))
		require.ErrorContains(t, err, "unknown toolset")

		_, err = Load(lookup(map[string]string{
			"NEWAPI_BASE_URL":    "http://mozia-api:3000",
			"MCP_CONFIRM_SECRET": "too-short",
		}))
		require.ErrorContains(t, err, "at least 32 bytes")
	})
}
