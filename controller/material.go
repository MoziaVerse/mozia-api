package controller

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

type materialImportRequest struct {
	URL      string `json:"url"`
	Filename string `json:"filename,omitempty"`
}

func UploadMaterial(c *gin.Context) {
	contentType, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "multipart/form-data" {
		materialError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be multipart/form-data")
		return
	}
	if strings.TrimSpace(params["boundary"]) == "" {
		materialError(c, http.StatusBadRequest, "invalid_request_error", "multipart boundary is required")
		return
	}

	oss := service.GetMaterialObjectStorage()
	if oss == nil {
		materialError(c, http.StatusServiceUnavailable, "material_channel_unavailable", "Material service is unavailable")
		return
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		materialBodyError(c, err)
		return
	}
	defer common.CleanupBodyStorage(c)
	uploadMaterialToStorage(c, storage, params["boundary"], oss)
}

func ImportMaterial(c *gin.Context) {
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		materialError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}

	if _, err := common.GetBodyStorage(c); err != nil {
		materialBodyError(c, err)
		return
	}
	defer common.CleanupBodyStorage(c)
	var request materialImportRequest
	if err = common.UnmarshalBodyReusable(c, &request); err != nil {
		materialError(c, http.StatusBadRequest, "invalid_request_error", "Invalid JSON request body")
		return
	}

	request.URL = strings.TrimSpace(request.URL)
	parsedURL, err := url.Parse(request.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Hostname() == "" || parsedURL.User != nil {
		materialError(c, http.StatusBadRequest, "invalid_request_error", "url must be a public HTTP(S) URL")
		return
	}
	fetchSetting := system_setting.GetFetchSetting()
	if err = common.ValidateURLWithFetchSetting(request.URL, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Material import URL rejected: %v", err))
		materialError(c, http.StatusBadRequest, "invalid_request_error", "url is not allowed")
		return
	}

	oss := service.GetMaterialObjectStorage()
	if oss == nil {
		materialError(c, http.StatusServiceUnavailable, "material_channel_unavailable", "Material service is unavailable")
		return
	}
	importMaterialToStorage(c, request.URL, strings.TrimSpace(request.Filename), oss)
}

func materialBodyError(c *gin.Context, err error) {
	if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
		materialError(c, http.StatusRequestEntityTooLarge, "request_too_large", "Request body is too large")
		return
	}
	materialError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
}

func materialError(c *gin.Context, status int, errorType string, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errorType,
		},
	})
}
