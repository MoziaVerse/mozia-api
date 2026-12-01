package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupMaterialControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	model.DB = db

	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func newMaterialContext(method string, target string, contentType string, body io.Reader) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(method, target, body)
	ctx.Request.Header.Set("Content-Type", contentType)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	return ctx, recorder
}

func TestImportMaterialRejectsInvalidURLsBeforeStorageCheck(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{"url":`},
		{name: "missing URL", body: `{}`},
		{name: "unsupported scheme", body: `{"url":"file:///etc/passwd"}`},
		{name: "relative URL", body: `{"url":"/reference.png"}`},
		{name: "embedded credentials", body: `{"url":"https://user:password@1.1.1.1/reference.png"}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, recorder := newMaterialContext(http.MethodPost, "/v1/sd/upload_url", "application/json", strings.NewReader(test.body))
			ImportMaterial(ctx)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, recorder.Body.String(), "invalid_request_error")
		})
	}
}

func TestImportMaterialRejectsOversizedRequestBody(t *testing.T) {
	ctx, recorder := newMaterialContext(
		http.MethodPost,
		"/v1/sd/upload_url",
		"application/json",
		strings.NewReader(`{"url":"https://1.1.1.1/reference.png"}`),
	)
	ctx.Request.Body = http.MaxBytesReader(recorder, ctx.Request.Body, 8)

	ImportMaterial(ctx)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "request_too_large")
}

func TestMaterialEndpointsRejectUnexpectedContentTypes(t *testing.T) {
	tests := []struct {
		name        string
		target      string
		contentType string
		handler     gin.HandlerFunc
	}{
		{name: "local upload", target: "/v1/sd/upload", contentType: "application/json", handler: UploadMaterial},
		{name: "URL import", target: "/v1/sd/upload_url", contentType: "text/plain", handler: ImportMaterial},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, recorder := newMaterialContext(http.MethodPost, test.target, test.contentType, strings.NewReader("{}"))
			test.handler(ctx)

			assert.Equal(t, http.StatusUnsupportedMediaType, recorder.Code)
			assert.Contains(t, recorder.Body.String(), "unsupported_media_type")
		})
	}
}

func TestMaterialEndpointsReturnServiceUnavailableWithoutObjectStorage(t *testing.T) {
	service.SetMaterialObjectStorage(nil)

	ctx, recorder := newMaterialContext(http.MethodPost, "/v1/sd/upload_url", "application/json", strings.NewReader(`{"url":"https://1.1.1.1/a.png"}`))
	ImportMaterial(ctx)

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "material_channel_unavailable")
}
