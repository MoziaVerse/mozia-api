package jsplugin

import (
	"fmt"
	"maps"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func paramOverrideTaskError(err error) *dto.TaskError {
	taskErr := service.TaskErrorWrapperLocal(err, "channel_param_override_invalid", http.StatusBadRequest)
	taskErr.NoRetry = true
	if fixed, ok := relaycommon.AsParamOverrideReturnError(err); ok {
		taskErr.Code, taskErr.Message = fixed.Code, fixed.Message
		taskErr.StatusCode, taskErr.NoRetry = fixed.StatusCode, fixed.SkipRetry
	}
	return taskErr
}

// applyProtocolParamOverride derives an attempt-local protocol request before
// the plugin's final decoder, so validation, usage, upstream payload and
// response rendering agree. The original request and its file references
// remain available for retries.
func applyProtocolParamOverride(request pluginruntime.ProtocolRequestContext, info *relaycommon.RelayInfo) (pluginruntime.ProtocolRequestContext, error) {
	if info != nil && info.UpstreamModelName != "" {
		request.UpstreamModel = info.UpstreamModelName
	}
	routeRequest, err := applyRouteParamOverride(request.RouteRequestContext, request.Model, true, info)
	if err != nil {
		return request, err
	}
	request.RouteRequestContext = routeRequest
	return request, nil
}

// applyRouteParamOverride derives an attempt-local route request before the
// plugin's final decoder while keeping the original request immutable across
// channel retries.
func applyRouteParamOverride(request pluginruntime.RouteRequestContext, pinnedModel string, requireBodyModel bool, info *relaycommon.RelayInfo) (pluginruntime.RouteRequestContext, error) {
	if info == nil || info.ChannelMeta == nil || len(info.ParamOverride) == 0 {
		return request, nil
	}
	body, ok := request.Body.(map[string]any)
	if !ok {
		return request, fmt.Errorf("invalid task protocol request body")
	}
	var data []byte
	var err error
	fields, _ := body["fields"].(map[string][]string)
	switch body["kind"] {
	case string(pluginruntime.BodyJSON):
		if len(request.BodyText) > 0 {
			data = append([]byte(nil), request.BodyText...)
		} else {
			data, err = common.Marshal(body["value"])
		}
	case string(pluginruntime.BodyMultipart), string(pluginruntime.BodyForm):
		values := make(map[string]any, len(fields))
		for key, entries := range fields {
			if len(entries) == 1 {
				values[key] = entries[0]
			} else {
				values[key] = entries
			}
		}
		data, err = common.Marshal(values)
	default:
		return request, fmt.Errorf("unsupported task protocol request body")
	}
	if err != nil {
		return request, err
	}
	// Match model conditions against the mapped name, as ordinary relay does.
	// The decoder still receives the pinned client model afterwards.
	origModel := gjson.GetBytes(data, "model")
	hasBodyModel := requireBodyModel || origModel.Exists()
	restoreModel := pinnedModel
	if !requireBodyModel && origModel.Type == gjson.String && origModel.String() != "" {
		restoreModel = origModel.String()
	}
	upstreamModel := info.UpstreamModelName
	if upstreamModel == "" {
		upstreamModel = restoreModel
	}
	if hasBodyModel {
		data, err = sjson.SetBytes(data, "model", upstreamModel)
		if err != nil {
			return request, err
		}
	}
	data, err = relaycommon.ApplyParamOverrideWithRelayInfo(data, info)
	if err != nil {
		return request, err
	}
	model := gjson.GetBytes(data, "model")
	if hasBodyModel {
		if model.Type != gjson.String || model.String() != upstreamModel {
			return request, fmt.Errorf("task protocol parameter overrides cannot change the pinned model; use channel model mapping")
		}
		data, err = sjson.SetBytes(data, "model", restoreModel)
		if err != nil {
			return request, err
		}
	} else if model.Exists() {
		return request, fmt.Errorf("task protocol parameter overrides cannot change the pinned model; use channel model mapping")
	}
	// Never mutate maps that have already been exposed to a plugin hook.
	body = maps.Clone(body)
	if body["kind"] == string(pluginruntime.BodyJSON) {
		var value map[string]any
		if err = common.Unmarshal(data, &value); err != nil {
			return request, err
		}
		body["value"] = value
		request.BodyText = data
		request.RequestBody = value
	} else {
		values := gjson.ParseBytes(data)
		if !values.IsObject() {
			return request, fmt.Errorf("task protocol parameter overrides must preserve an object request")
		}
		effectiveFields := make(map[string][]string)
		for key, value := range values.Map() {
			if value.Type == gjson.String {
				effectiveFields[key] = []string{value.String()}
			} else if len(fields[key]) > 1 && value.IsArray() {
				var entries []string
				if err = common.Unmarshal([]byte(value.Raw), &entries); err != nil {
					return request, err
				}
				effectiveFields[key] = entries
			} else {
				// Multipart scalars, objects and arrays reach the decoder in the
				// same text form as fields supplied by the client.
				effectiveFields[key] = []string{value.Raw}
			}
		}
		body["fields"] = effectiveFields
		request.BodyText = nil
		request.RequestBody = effectiveFields
	}
	request.Body = body
	return request, nil
}
