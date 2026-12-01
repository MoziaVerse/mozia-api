package jsplugin

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
)

func validateMoziaH3SubmitMaterials(submit *requestDescriptor) *dto.TaskError {
	if submit == nil {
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
		if err := service.ValidateMaterialURLForTask(uri); err != nil {
			code := "invalid_material_url"
			if errors.Is(err, service.ErrMaterialURLExpired) {
				code = "material_url_expired"
			}
			taskErr := service.TaskErrorWrapperLocal(err, code, http.StatusBadRequest)
			taskErr.NoRetry = true
			return taskErr
		}
	}
	return nil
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
