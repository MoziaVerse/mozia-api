package jsplugin

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
)

const (
	moziaH3VDNMaxImageBytes   = 10 << 20
	moziaH3VDNMaxRequestBytes = 21 << 20
)

func moziaH3VDNFrameSource(value any) (string, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return "", false
	}
	src, ok := obj["__vdnFrameSource"].(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(src), true
}

func validateMoziaH3MaterialURI(uri string) *dto.TaskError {
	if err := service.ValidateMaterialURLForTask(uri); err != nil {
		code := "invalid_material_url"
		if errors.Is(err, service.ErrMaterialURLExpired) {
			code = "material_url_expired"
		}
		taskErr := service.TaskErrorWrapperLocal(err, code, http.StatusBadRequest)
		taskErr.NoRetry = true
		return taskErr
	}
	return nil
}

func validateMoziaH3SubmitMaterials(submit *requestDescriptor) *dto.TaskError {
	if submit == nil {
		return nil
	}
	if submit.BodyType == "multipart" {
		for _, part := range submit.Parts {
			src, ok := moziaH3VDNFrameSource(part.Value)
			if !ok || src == "" || strings.HasPrefix(src, "data:image/") {
				continue
			}
			if taskErr := validateMoziaH3MaterialURI(src); taskErr != nil {
				return taskErr
			}
		}
		return nil
	}
	var payload map[string]any
	switch typed := submit.Body.(type) {
	case map[string]any:
		payload = typed
	default:
		if len(submit.BodyText) > 0 {
			_ = common.Unmarshal(submit.BodyText, &payload)
		}
	}
	if payload == nil {
		return nil
	}
	conditions, ok := payload["conditions"].([]any)
	if !ok {
		return nil
	}
	for _, item := range conditions {
		cond, ok := item.(map[string]any)
		if !ok {
			continue
		}
		uri, ok := cond["uri"].(string)
		if !ok || uri == "" {
			continue
		}
		if taskErr := validateMoziaH3MaterialURI(uri); taskErr != nil {
			return taskErr
		}
	}
	return nil
}

func loadMoziaH3VDNFrame(source string) ([]byte, error) {
	source = strings.TrimSpace(source)
	if strings.HasPrefix(source, "data:image/") {
		header, encoded, ok := strings.Cut(source, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return nil, fmt.Errorf("image data URL must use base64")
		}
		data, err := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)), moziaH3VDNMaxImageBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > moziaH3VDNMaxImageBytes {
			return nil, fmt.Errorf("frame image exceeds 10 MiB")
		}
		return data, nil
	}
	if !strings.HasPrefix(source, "http://") && !strings.HasPrefix(source, "https://") {
		return nil, fmt.Errorf("image must use an HTTP(S) URL or image data URL")
	}
	if err := service.ValidateMaterialURLForTask(source); err != nil {
		return nil, err
	}
	downloadURL := source
	if storage := service.GetMaterialObjectStorage(); storage != nil {
		if key, matched := storage.ObjectKeyFromURL(source); matched {
			internalURL, err := storage.InternalURL(key)
			if err != nil {
				return nil, err
			}
			downloadURL = internalURL
		}
	}
	resp, err := service.DoDownloadRequest(downloadURL, "MoziaH3-VDN frame")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image download returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, moziaH3VDNMaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > moziaH3VDNMaxImageBytes {
		return nil, fmt.Errorf("frame image exceeds 10 MiB")
	}
	return data, nil
}

func writeMoziaH3VDNSourcePart(writer *multipart.Writer, name, source string) error {
	data, err := loadMoziaH3VDNFrame(source)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	mimeType := http.DetectContentType(data)
	if !strings.HasPrefix(mimeType, "image/") {
		return fmt.Errorf("%s must be an image (PNG or JPEG recommended)", name)
	}
	filename := name + "." + strings.TrimPrefix(mimeType, "image/")
	disposition := mime.FormatMediaType("form-data", map[string]string{"name": name, "filename": filename})
	if disposition == "" {
		return fmt.Errorf("invalid multipart name or filename")
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", disposition)
	header.Set("Content-Type", mimeType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

// rewriteMoziaH3SubmitMaterials replaces valid platform material S3 URLs with
// fresh internal SeaweedFS presigned URLs for self-hosted H3 workers, leaving
// external HTTP/data URLs untouched.
func rewriteMoziaH3SubmitMaterials(value any) error {
	storage := service.GetMaterialObjectStorage()
	if storage == nil {
		return nil
	}
	payload, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	conditions, ok := payload["conditions"].([]any)
	if !ok {
		return nil
	}
	for _, item := range conditions {
		cond, ok := item.(map[string]any)
		if !ok {
			continue
		}
		uri, ok := cond["uri"].(string)
		if !ok || uri == "" {
			continue
		}
		key, matched := storage.ObjectKeyFromURL(uri)
		if !matched {
			continue
		}
		internalURL, err := storage.InternalURL(key)
		if err != nil {
			return err
		}
		cond["uri"] = internalURL
	}
	return nil
}
