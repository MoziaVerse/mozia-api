package relay

import (
	"net/http"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOverrideRejectionPreservesSourceAndPublicError(t *testing.T) {
	public := types.OpenAIError{Message: "stop must contain at most 5 strings", Type: "invalid_request_error", Code: "invalid_stop"}
	override := map[string]any{"operations": []any{map[string]any{
		"mode":  "return_error",
		"value": map[string]any{"message": public.Message, "type": public.Type, "code": public.Code, "status_code": 400, "skip_retry": true},
	}}}
	_, err := relaycommon.ApplyParamOverride([]byte(`{}`), override, nil)
	require.Error(t, err)
	blocked := newAPIErrorFromParamOverride(err)
	require.NotNil(t, blocked)
	assert.Equal(t, "local", service.RelayErrorSource(blocked))
	assert.Equal(t, http.StatusBadRequest, blocked.StatusCode)
	assert.True(t, types.IsSkipRetryError(blocked))
	assert.Equal(t, public, blocked.ToOpenAIError())
	assert.Equal(t, public.Message, blocked.ToClaudeError().Message)

	wrapped := types.NewErrorWithStatusCode(blocked, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	assert.Equal(t, "local", service.RelayErrorSource(wrapped))

	// The same status, code, and text can also come from an actual upstream.
	remote := types.WithOpenAIError(public, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	assert.Equal(t, "upstream", service.RelayErrorSource(remote))
}

// A param override failure is a request error when the request's own value
// broke a valid condition, and a channel error when the rule itself is
// invalid and would fail every request on the channel.
func TestParamOverrideFailureClassification(t *testing.T) {
	condition := func(mode string, value any) map[string]any {
		return map[string]any{"operations": []any{map[string]any{
			"path": "max_tokens", "mode": "set", "value": 512,
			"conditions": []any{map[string]any{"path": "temperature", "mode": mode, "value": value}},
		}}}
	}
	for _, tc := range []struct {
		name     string
		body     string
		override map[string]any
		code     types.ErrorCode
		status   int
		source   string
	}{
		{name: "numeric rule meets a string request value", body: `{"temperature":"hot"}`, override: condition("gt", 1), code: types.ErrorCodeInvalidRequest, status: http.StatusBadRequest, source: "local"},
		{name: "equality rule meets a request value of another type", body: `{"temperature":"1"}`, override: condition("full", 1), code: types.ErrorCodeInvalidRequest, status: http.StatusBadRequest, source: "local"},
		{name: "numeric rule with a non-numeric rule value", body: `{"temperature":2}`, override: condition("gt", "1"), code: types.ErrorCodeChannelParamOverrideInvalid, status: http.StatusInternalServerError, source: "channel"},
		{name: "unsupported comparison mode", body: `{"temperature":2}`, override: condition("between", 1), code: types.ErrorCodeChannelParamOverrideInvalid, status: http.StatusInternalServerError, source: "channel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := relaycommon.ApplyParamOverride([]byte(tc.body), tc.override, nil)
			require.Error(t, err)

			apiErr := newAPIErrorFromParamOverride(err)

			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.source, service.RelayErrorSource(apiErr))
		})
	}
}
