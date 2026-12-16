package types

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewAPIErrorToClaudeErrorTypeResolution(t *testing.T) {
	tests := []struct {
		name     string
		err      *NewAPIError
		wantType string
		wantMsg  string
	}{
		{
			name: "nil code falls back to OpenAI error type",
			err: WithOpenAIError(OpenAIError{
				Type:    "invalid_request_error",
				Message: "thinking.budget_tokens must be >= 1024",
				Code:    nil,
			}, http.StatusBadRequest),
			wantType: "invalid_request_error",
			wantMsg:  "thinking.budget_tokens must be >= 1024",
		},
		{
			name: "empty code falls back to OpenAI error type",
			err: WithOpenAIError(OpenAIError{
				Type:    "authentication_error",
				Message: "invalid api key",
				Code:    "   ",
			}, http.StatusUnauthorized),
			wantType: "authentication_error",
			wantMsg:  "invalid api key",
		},
		{
			name: "non-empty code takes precedence",
			err: WithOpenAIError(OpenAIError{
				Type:    "rate_limit_error",
				Message: "too many requests",
				Code:    "rate_limit_exceeded",
			}, http.StatusTooManyRequests),
			wantType: "rate_limit_exceeded",
			wantMsg:  "too many requests",
		},
		{
			name: "both nil code and empty type default to upstream_error",
			err: WithOpenAIError(OpenAIError{
				Type:    "",
				Message: "unexpected failure",
				Code:    nil,
			}, http.StatusBadGateway),
			wantType: string(ErrorTypeUpstreamError),
			wantMsg:  "unexpected failure",
		},
		{
			name: "network error detail in code is masked to upstream_error",
			err: WithOpenAIError(OpenAIError{
				Type:    "invalid_request_error",
				Message: "upstream rejected request",
				Code:    map[string]any{"host": "redis.internal"},
			}, http.StatusBadGateway),
			wantType: string(ErrorTypeUpstreamError),
			wantMsg:  "upstream rejected request",
		},
		{
			name: "network error detail in fallback type is masked to upstream_error",
			err: WithOpenAIError(OpenAIError{
				Type:    "dial tcp 10.0.0.1:6379: i/o timeout",
				Message: "upstream rejected request",
				Code:    nil,
			}, http.StatusBadGateway),
			wantType: string(ErrorTypeUpstreamError),
			wantMsg:  "upstream rejected request",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.err.ToClaudeError()
			assert.Equal(t, tc.wantType, got.Type)
			assert.Equal(t, tc.wantMsg, got.Message)
		})
	}
}
