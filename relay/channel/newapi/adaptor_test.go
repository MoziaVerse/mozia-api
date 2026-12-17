package newapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupRequestHeaderUsesSingleProtocolAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name                 string
		relayFormat          types.RelayFormat
		clientHeaders        map[string]string
		wantAuthorization    string
		wantXAPIKey          string
		wantXGoogAPIKey      string
		wantAnthropicVersion string
	}{
		{
			name:                 "claude uses x-api-key only with default anthropic-version",
			relayFormat:          types.RelayFormatClaude,
			wantXAPIKey:          "sk-test-upstream",
			wantAnthropicVersion: "2023-06-01",
		},
		{
			name:                 "claude preserves client anthropic-version without Authorization",
			relayFormat:          types.RelayFormatClaude,
			clientHeaders:        map[string]string{"anthropic-version": "2024-06-01"},
			wantXAPIKey:          "sk-test-upstream",
			wantAnthropicVersion: "2024-06-01",
		},
		{
			name:            "gemini uses x-goog-api-key only",
			relayFormat:     types.RelayFormatGemini,
			wantXGoogAPIKey: "sk-test-upstream",
		},
		{
			name:              "openai chat uses bearer Authorization only",
			relayFormat:       types.RelayFormatOpenAI,
			wantAuthorization: "Bearer sk-test-upstream",
		},
		{
			name:              "openai responses uses bearer Authorization only",
			relayFormat:       types.RelayFormatOpenAIResponses,
			wantAuthorization: "Bearer sk-test-upstream",
		},
	}

	adaptor := &Adaptor{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header.Set("Content-Type", "application/json")
			for k, v := range tc.clientHeaders {
				c.Request.Header.Set(k, v)
			}

			info := &relaycommon.RelayInfo{
				RelayFormat: tc.relayFormat,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: constant.ChannelTypeNewAPI,
					ApiKey:      "sk-test-upstream",
				},
			}

			headers := http.Header{}
			require.NoError(t, adaptor.SetupRequestHeader(c, &headers, info))
			assert.Equal(t, tc.wantAuthorization, headers.Get("Authorization"))
			assert.Equal(t, tc.wantXAPIKey, headers.Get("x-api-key"))
			assert.Equal(t, tc.wantXGoogAPIKey, headers.Get("x-goog-api-key"))
			assert.Equal(t, tc.wantAnthropicVersion, headers.Get("anthropic-version"))
		})
	}
}
