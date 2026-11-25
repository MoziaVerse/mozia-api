package model

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCaptureRequestBodyLogRedactsSecretsAndInlineData(t *testing.T) {
	body := `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"a lighthouse in a storm",
		"max_tokens":64,
		"api_key":"secret-key",
		"accessToken":"secret-token",
		"client_password":"secret-password",
		"reference_image":"https://cdn.example.com/ref.png?signature=secret#fragment",
		"image":"data:image/png;base64,AAAA"
	}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/video/generations", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")

	CaptureRequestBodyLog(c)
	other := NewLogOther()
	attachRequestBodyLog(c, other)

	requestBody, ok := other.Snapshot()["request_body"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "minimax/minimax-h3-ref2va", requestBody["model"])
	assert.Equal(t, "a lighthouse in a storm", requestBody["prompt"])
	assert.Equal(t, float64(64), requestBody["max_tokens"])
	assert.Equal(t, "[REDACTED]", requestBody["api_key"])
	assert.Equal(t, "[REDACTED]", requestBody["accessToken"])
	assert.Equal(t, "[REDACTED]", requestBody["client_password"])
	assert.Equal(t, "https://cdn.example.com/ref.png?redacted", requestBody["reference_image"])
	assert.Contains(t, requestBody["image"], "[REDACTED inline data")
}

func TestCaptureRequestBodyLogOmitsOversizedBody(t *testing.T) {
	const size = 1536*1024 + 1
	body := `{"prompt":"` + strings.Repeat("a", size-len(`{"prompt":""}`)) + `"}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	CaptureRequestBodyLog(c)
	other := NewLogOther()
	attachRequestBodyLog(c, other)

	requestBody, ok := other.Snapshot()["request_body"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "request body exceeds 1572864 byte log limit", requestBody["_omitted"])
	assert.Equal(t, int64(len(body)), requestBody["_size_bytes"])
}

func TestCaptureRequestBodyLogCapturesBodyAtSizeLimit(t *testing.T) {
	const size = 1536 * 1024
	body := `{"prompt":"` + strings.Repeat("a", size-len(`{"prompt":""}`)) + `"}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	CaptureRequestBodyLog(c)
	other := NewLogOther()
	attachRequestBodyLog(c, other)

	requestBody, ok := other.Snapshot()["request_body"].(map[string]any)
	require.True(t, ok)
	assert.Len(t, requestBody["prompt"], size-len(`{"prompt":""}`))
}

func TestFormatUserLogsRemovesAdminRequestBody(t *testing.T) {
	storedOther := NewLogOther()
	storedOther.SetPublic("model_price", 0.1)
	storedOther.SetAdmin("channel_id", 7)
	storedOther.SetRoot("diagnostic", "internal")
	storedOther.SetRequestBody(map[string]any{"prompt": "private"})
	rawJSON := storedOther.JSONString()

	userLogs := []*Log{{Other: rawJSON}}
	formatUserLogs(userLogs, 0)
	userMap, err := common.StrToMap(userLogs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userMap, "request_body")
	assert.NotContains(t, userMap, "admin_info")
	assert.NotContains(t, userMap, "root_info")
	assert.Equal(t, 0.1, userMap["model_price"])

	adminLogs := []*Log{{Other: rawJSON}}
	FormatAdminLogs(adminLogs)
	adminMap, err := common.StrToMap(adminLogs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, adminMap, "request_body")
	assert.NotContains(t, adminMap, "root_info")
	assert.Contains(t, adminMap, "admin_info")

	generalAdminLogs := []*Log{{Other: rawJSON}}
	FormatAdminLogsWithRequestBody(generalAdminLogs)
	generalAdminMap, err := common.StrToMap(generalAdminLogs[0].Other)
	require.NoError(t, err)
	assert.Contains(t, generalAdminMap, "request_body")
	assert.NotContains(t, generalAdminMap, "root_info")
	assert.Contains(t, generalAdminMap, "admin_info")

	exportedJSON := formatLogOtherJSON(rawJSON, logOtherVisibilityRootExport)
	exportMap, err := common.StrToMap(exportedJSON)
	require.NoError(t, err)
	assert.NotContains(t, exportMap, "request_body")
	assert.Contains(t, exportMap, "root_info")
}
