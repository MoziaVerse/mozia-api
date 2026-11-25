package moziah3

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestMaterialStorage(t *testing.T, nowFn func() time.Time) *service.MaterialObjectStorage {
	t.Helper()
	storage := &service.MaterialObjectStorage{
		Endpoint:         "http://117.161.30.178:30333",
		InternalEndpoint: "http://172.16.10.151:30333",
		Bucket:           "h3-inputs",
		Region:           "us-east-1",
		AccessKeyID:      "ak",
		AccessKeySecret:  "sk",
		Now:              nowFn,
	}
	service.SetMaterialObjectStorage(storage)
	t.Cleanup(func() { service.SetMaterialObjectStorage(nil) })
	return storage
}

// 平台素材存储的有效公网 URL 在提交给自托管 H3 时必须换成集群内门；其它 URL 原样透传。
func TestBuildRequestRewritesPlatformMaterialURLsToInternalEndpoint(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	storage := newTestMaterialStorage(t, func() time.Time { return now })

	publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
	require.NoError(t, err)
	publicParsed, err := url.Parse(publicURL)
	require.NoError(t, err)

	// 上传后第 6 天仍在 7 天有效期内，应允许提交并签发新的 24 小时工作节点内网链接
	now = now.Add(6 * 24 * time.Hour)

	body := `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[
			{"type":"image_url","role":"reference_image","image_url":{"url":"` + publicURL + `"}},
			{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/other.png"}}
		]
	}`
	request, _, _ := buildUpstreamRequest(t, body, "minimax/minimax-h3-ref2va")
	require.Len(t, request.Conditions, 2)

	internal, err := url.Parse(request.Conditions[0].URI)
	require.NoError(t, err)
	assert.Equal(t, "172.16.10.151:30333", internal.Host)
	assert.Equal(t, "/h3-inputs/materials/2026/09/20/abc.png", internal.Path)
	assert.NotEqual(t, publicParsed.Query().Get("X-Amz-Signature"), internal.Query().Get("X-Amz-Signature"))
	assert.Equal(t, "20260926T120000Z", internal.Query().Get("X-Amz-Date"))
	assert.Equal(t, "86400", internal.Query().Get("X-Amz-Expires"))

	assert.Equal(t, "https://example.com/other.png", request.Conditions[1].URI)
}

func TestRejectTamperedOrUnsignedPlatformMaterialURL(t *testing.T) {
	uploadedAt := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := uploadedAt
	storage := newTestMaterialStorage(t, func() time.Time { return now })

	publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
	require.NoError(t, err)

	now = uploadedAt.Add(8 * 24 * time.Hour)
	expiredErr := validateUpstreamRequest(t, `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"`+publicURL+`"}}]
	}`, "minimax/minimax-h3-ref2va")
	require.NotNil(t, expiredErr)
	assert.Equal(t, http.StatusBadRequest, expiredErr.StatusCode)
	assert.Equal(t, "material_url_expired", expiredErr.Code)

	// 篡改 X-Amz-Date 伪造未过期时间或去掉签名也必须拒绝，不能绕过过期检查
	parsed, err := url.Parse(publicURL)
	require.NoError(t, err)
	q := parsed.Query()
	q.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	parsed.RawQuery = q.Encode()
	tamperedErr := validateUpstreamRequest(t, `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"`+parsed.String()+`"}}]
	}`, "minimax/minimax-h3-ref2va")
	require.NotNil(t, tamperedErr)
	assert.Equal(t, http.StatusBadRequest, tamperedErr.StatusCode)
	assert.Equal(t, "invalid_material_url", tamperedErr.Code)

	unsignedErr := validateUpstreamRequest(t, `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"http://117.161.30.178:30333/h3-inputs/materials/2026/09/20/abc.png"}}]
	}`, "minimax/minimax-h3-ref2va")
	require.NotNil(t, unsignedErr)
	assert.Equal(t, http.StatusBadRequest, unsignedErr.StatusCode)
	assert.Equal(t, "invalid_material_url", unsignedErr.Code)
}

func TestAcceptedH3TaskRemainsValidAfterPublicMaterialURLExpires(t *testing.T) {
	uploadedAt := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := uploadedAt
	storage := newTestMaterialStorage(t, func() time.Time { return now })

	publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
	require.NoError(t, err)

	// 在公网链接到期前 1 分钟提交：受理通过并签发独立 24h 内网取件链接
	now = uploadedAt.Add(7*24*time.Hour - time.Minute)
	body := `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + publicURL + `"}}]
	}`
	request, adaptor, _ := buildUpstreamRequest(t, body, "minimax/minimax-h3-ref2va")
	require.Len(t, request.Conditions, 1)
	require.NoError(t, storage.ValidateTaskMaterialURL(request.Conditions[0].URI))

	// 2 小时后公网链接已过期，但已派发的内网链接仍在有效期内，任务轮询也不因原公网链接过期而判失败
	now = now.Add(2 * time.Hour)
	assert.ErrorIs(t, storage.ValidateTaskMaterialURL(publicURL), service.ErrMaterialURLExpired)
	assert.NoError(t, storage.ValidateTaskMaterialURL(request.Conditions[0].URI))

	status, err := adaptor.ParseTaskResult(nil, nil, []byte(`{"id":"vid-1","status":"waiting_decode","progress":100}`))
	require.NoError(t, err)
	assert.Equal(t, string(model.TaskStatusInProgress), status.Status)
}

func TestBuildRequestLeavesURLsUntouchedWithoutMaterialStorage(t *testing.T) {
	service.SetMaterialObjectStorage(nil)
	body := `{
		"model":"minimax/minimax-h3-ref2va",
		"prompt":"walk <Picture 1>",
		"duration":5,
		"size":"1344x768",
		"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"http://117.161.30.178:30333/h3-inputs/materials/x.png?sig=1"}}]
	}`
	request, _, _ := buildUpstreamRequest(t, body, "minimax/minimax-h3-ref2va")
	require.Len(t, request.Conditions, 1)
	assert.Equal(t, "http://117.161.30.178:30333/h3-inputs/materials/x.png?sig=1", request.Conditions[0].URI)
}
