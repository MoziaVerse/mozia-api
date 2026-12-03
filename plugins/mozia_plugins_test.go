package plugins

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func callPluginJSON(t *testing.T, plugin *jsplugin.LoadedPlugin, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.Call(t.Context(), hook, args...)
	require.NoError(t, err, hook)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(encoded, &out))
	return out
}

func callProtocolJSON(t *testing.T, plugin *jsplugin.LoadedPlugin, protocol, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{protocol, hook}, args...)
	require.NoError(t, err, protocol+"."+hook)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(encoded, &out))
	return out
}

func TestBuiltInQwenImagePluginContracts(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	plugin, found := generation.Get("qwen-image")
	require.True(t, found)

	for _, model := range []string{"qwen/qwen-image", "qwen/qwen-image-edit", "Qwen-Image-2512", "Qwen-Image-Edit-2511"} {
		binding, ok := generation.LookupEndpoint("POST", "/v1/images/generations", model)
		require.True(t, ok, model)
		assert.Equal(t, "qwen-image", binding.Plugin.Meta.Key)
		editBinding, editOK := generation.LookupEndpoint("POST", "/v1/images/edits", model)
		require.True(t, editOK, model)
		assert.Equal(t, "qwen-image", editBinding.Plugin.Meta.Key)
	}

	t.Run("text-to-image preserves explicit zero values", func(t *testing.T) {
		intent := callProtocolJSON(t, plugin, "openai_image", "decodeRequest", map[string]any{
			"model":     "qwen/qwen-image",
			"operation": "generate",
			"body": map[string]any{
				"kind": "json",
				"value": map[string]any{
					"model":               "qwen/qwen-image",
					"prompt":              "blue teapot",
					"num_inference_steps": 0,
					"guidance_scale":      0,
					"true_cfg_scale":      0,
					"seed":                0,
					"negative_prompt":     "",
					"response_format":     "b64_json",
				},
			},
		})
		assert.Equal(t, "submit", intent["kind"])
		assert.Equal(t, "text_to_image", intent["action"])

		submit := callPluginJSON(t, plugin, "buildSubmitRequest", map[string]any{
			"baseUrl":       "http://10.0.0.8:8000",
			"apiKey":        "sglang-key",
			"authHeader":    "Bearer sglang-key",
			"model":         "qwen/qwen-image",
			"upstreamModel": "Qwen-Image-2512",
			"action":        intent["action"],
			"requestBody":   intent["requestBody"],
		})
		assert.Equal(t, "http://10.0.0.8:8000/v1/images/generations", submit["url"])
		body, ok := submit["body"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "Qwen-Image-2512", body["model"])
		assert.Equal(t, float64(0), body["num_inference_steps"])
		assert.Equal(t, float64(0), body["guidance_scale"])
		assert.Equal(t, float64(0), body["true_cfg_scale"])
		assert.Equal(t, float64(0), body["seed"])
		assert.Equal(t, "", body["negative_prompt"])
	})

	t.Run("image edit supports URL-only multipart input and rejects missing or relative URLs", func(t *testing.T) {
		intent := callProtocolJSON(t, plugin, "openai_image", "decodeRequest", map[string]any{
			"model":     "qwen/qwen-image-edit",
			"operation": "edit",
			"body": map[string]any{
				"kind": "multipart",
				"fields": map[string]any{
					"model":               []string{"qwen/qwen-image-edit"},
					"prompt":              []string{"replace the background"},
					"url":                 []string{"https://example.com/one.png", "https://example.com/two.png"},
					"num_inference_steps": []string{"0"},
					"negative_prompt":     []string{""},
				},
				"files": []any{},
			},
		})
		assert.Equal(t, "image_to_image", intent["action"])

		submit := callPluginJSON(t, plugin, "buildSubmitRequest", map[string]any{
			"baseUrl":       "http://10.0.0.8:8000/v1",
			"apiKey":        "sglang-key",
			"authHeader":    "Bearer sglang-key",
			"model":         "qwen/qwen-image-edit",
			"upstreamModel": "Qwen-Image-Edit-2511",
			"action":        intent["action"],
			"requestBody":   intent["requestBody"],
		})
		assert.Equal(t, "http://10.0.0.8:8000/v1/images/edits", submit["url"])
		assert.Equal(t, "multipart", submit["bodyType"])
		parts, ok := submit["parts"].([]any)
		require.True(t, ok)
		assert.Contains(t, parts, map[string]any{"name": "model", "value": "Qwen-Image-Edit-2511"})
		assert.Contains(t, parts, map[string]any{"name": "url", "value": "https://example.com/one.png"})
		assert.Contains(t, parts, map[string]any{"name": "url", "value": "https://example.com/two.png"})
		assert.Contains(t, parts, map[string]any{"name": "num_inference_steps", "value": "0"})
		assert.Contains(t, parts, map[string]any{"name": "negative_prompt", "value": ""})

		_, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_image", "decodeRequest"}, map[string]any{
			"model":     "qwen/qwen-image-edit",
			"operation": "edit",
			"body": map[string]any{
				"kind":   "multipart",
				"fields": map[string]any{"model": []string{"qwen/qwen-image-edit"}, "prompt": []string{"edit"}},
				"files":  []any{},
			},
		})
		require.ErrorContains(t, err, "image or url is required")

		_, err = plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_image", "decodeRequest"}, map[string]any{
			"model":     "qwen/qwen-image-edit",
			"operation": "edit",
			"body": map[string]any{
				"kind":   "multipart",
				"fields": map[string]any{"model": []string{"qwen/qwen-image-edit"}, "prompt": []string{"edit"}, "url": []string{"/local/path.png"}},
				"files":  []any{},
			},
		})
		require.ErrorContains(t, err, "url must be an absolute HTTP(S) URL")
	})

	t.Run("synchronous Base64 response completes immediately and strips null url", func(t *testing.T) {
		upstreamBody := map[string]any{
			"created": 1787738693,
			"data": []any{
				map[string]any{"url": nil, "b64_json": "QUJDRA==", "revised_prompt": ""},
			},
		}
		parsed := callPluginJSON(t, plugin, "parseSubmitResponse",
			map[string]any{"publicTaskId": "task_img_1"},
			map[string]any{"statusCode": 200, "body": upstreamBody},
		)
		immediate, ok := parsed["immediate"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "SUCCESS", immediate["status"])

		rendered := callProtocolJSON(t, plugin, "openai_image", "render",
			map[string]any{"model": "qwen/qwen-image"},
			map[string]any{"task_id": "task_img_1", "created_at": 1787738000, "data": upstreamBody},
		)
		assert.Equal(t, float64(1787738693), rendered["created"])
		data, ok := rendered["data"].([]any)
		require.True(t, ok)
		require.Len(t, data, 1)
		first, ok := data[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "QUJDRA==", first["b64_json"])
		assert.NotContains(t, first, "url")
	})
}

func TestBuiltInMatrixTTSProviderPluginContracts(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	plugin, found := generation.Get("matrix-tts")
	require.True(t, found)
	require.True(t, plugin.Meta.HasProviderPart())
	assert.False(t, plugin.Meta.HasTaskPart())

	for _, model := range []string{"matrix-tts-v1", "matrix-tts-v1-hd", "matrix-tts-v1-test", "voxcpm2", "index-tts-v2"} {
		route, ok := plugin.Meta.RelayRoute("/v1/audio/speech", model)
		require.True(t, ok, model)
		assert.Equal(t, "/v1/audio/speech", route.UpstreamPath)
		assert.Equal(t, "plugin", route.Converter)
	}

	convertedReq, err := plugin.CallConvertRequest(t.Context(), jsplugin.HookContext{
		BaseURL: "http://tts.internal:8000",
		Path:    "/v1/audio/speech",
	}, jsplugin.ConvertInput{
		Path:  "/v1/audio/speech",
		Model: "voxcpm2",
		Body:  []byte(`{"model":"voxcpm2","input":"你好","voice":"","ref_audio":"data:audio/wav;base64,UklGRg==","ref_text":"示例"}`),
	})
	require.NoError(t, err)
	require.NotNil(t, convertedReq.Stream)
	assert.False(t, *convertedReq.Stream)
	var outBody map[string]any
	require.NoError(t, common.Unmarshal(convertedReq.Body, &outBody))
	assert.NotContains(t, outBody, "voice", "empty voice injected by AudioRequest must be stripped")
	assert.Equal(t, "UklGRg==", outBody["ref_audio"], "voxcpm2 strips data URL prefix to pure base64")
	assert.Equal(t, "示例", outBody["ref_text"])

	convertedAudio, upstreamErr, err := plugin.CallConvertResponse(t.Context(), jsplugin.HookContext{
		BaseURL: "http://tts.internal:8000",
		Path:    "/v1/audio/speech",
	}, 200, map[string]string{"Content-Type": "audio/wav"}, []byte{0x52, 0x49, 0x46, 0x46, 0xff})
	require.NoError(t, err)
	require.Nil(t, upstreamErr)
	assert.Equal(t, "audio/wav", convertedAudio.ContentType)
	assert.Equal(t, []byte{0x52, 0x49, 0x46, 0x46, 0xff}, convertedAudio.Body)

	_, fastAPIErr, err := plugin.CallConvertResponse(t.Context(), jsplugin.HookContext{
		BaseURL: "http://tts.internal:8000",
		Path:    "/v1/audio/speech",
	}, 400, map[string]string{"Content-Type": "application/json"}, []byte(`{"detail":"preset voice not allowed: my-voice"}`))
	require.NoError(t, err)
	require.NotNil(t, fastAPIErr)
	assert.Equal(t, 400, fastAPIErr.Status)
	assert.Equal(t, "preset voice not allowed: my-voice", fastAPIErr.Message)
}

func TestBuiltInSeedancePluginContracts(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	plugin, found := generation.Get("seedance")
	require.True(t, found)

	submit := callPluginJSON(t, plugin, "buildSubmitRequest", map[string]any{
		"baseUrl":        "https://provider.example",
		"apiKey":         "seed-key",
		"authHeader":     "Bearer seed-key",
		"publicTaskId":   "task_pub_204",
		"model":          "MiniMax-H3",
		"upstreamModel":  "MiniMax-H3",
		"requestHeaders": map[string]any{},
		"requestBody": map[string]any{
			"model":      "MiniMax-H3",
			"prompt":     "animate the frame",
			"duration":   5,
			"resolution": "768P",
			"ratio":      "21:9",
			"content": []any{
				map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://cdn.example/ref.png"}},
			},
		},
	})
	assert.Equal(t, "https://provider.example/v1/videos", submit["url"])
	headers, _ := submit["headers"].(map[string]any)
	assert.Equal(t, "task_pub_204", headers["Idempotency-Key"])
	body, _ := submit["body"].(map[string]any)
	assert.Equal(t, "minimax/minimax-h3-ref2va", body["model"])
	assert.Equal(t, "1344x576", body["size"])
	assert.Equal(t, []any{"https://cdn.example/ref.png"}, body["images"])
	assert.Equal(t, true, body["async"])
}

func TestBuiltInArtsAPIInputImagesAndProductionExpressions(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	artsapi, ok := generation.Get("artsapi")
	require.True(t, ok)
	moziah3, ok := generation.Get("moziah3")
	require.True(t, ok)
	seedance, ok := generation.Get("seedance")
	require.True(t, ok)
	qwenImage, ok := generation.Get("qwen-image")
	require.True(t, ok)

	usage := callPluginJSON(t, artsapi, "extractUsage", map[string]any{
		"model":         "minimax/minimax-h3-2k",
		"upstreamModel": "MiniMax-H3",
		"requestBody": map[string]any{
			"model":    "minimax/minimax-h3-2k",
			"prompt":   "cinematic pan",
			"duration": 5,
			"images": []any{
				"https://cdn.example/1.png",
				"https://cdn.example/2.png",
				"https://cdn.example/3.png",
				"https://cdn.example/4.png",
				"https://cdn.example/5.png",
				"https://cdn.example/6.png",
				"https://cdn.example/7.png",
			},
		},
	})
	assert.Equal(t, float64(5), usage["seconds"])
	assert.Equal(t, float64(7), usage["input_images"])
	assert.Equal(t, "768p", usage["resolution"])

	resUsage := callPluginJSON(t, artsapi, "extractUsage", map[string]any{
		"model":         "doubao/seedance-2.0-pro-1080p",
		"upstreamModel": "artsdance-2-0-pro-260801",
		"requestBody": map[string]any{
			"model":    "doubao/seedance-2.0-pro-1080p",
			"prompt":   "ocean waves",
			"duration": 5,
		},
	})
	assert.Equal(t, "1080p", resUsage["resolution"])

	prodExprs := []struct {
		plugin *jsplugin.LoadedPlugin
		expr   string
		facts  map[string]any
		want   float64
	}{
		{
			plugin: artsapi,
			expr:   `tier("base", ceil(u("seconds")) * 0.9 + max(0, u("input_images") - 5) * 0.2)`,
			facts:  map[string]any{"seconds": float64(5), "input_images": float64(7), "completion_tokens": float64(0), "total_tokens": float64(0), "resolution": "768p", "video_input": "none"},
			want:   4.9,
		},
		{
			plugin: artsapi,
			expr:   `u("resolution") == "4k" ? (u("video_input") == "video" ? tier("4k_ref", u("completion_tokens") * 16 / 1000000) : tier("4k", u("completion_tokens") * 26 / 1000000)) : (u("resolution") == "1080p" ? (u("video_input") == "video" ? tier("1080p_ref", u("completion_tokens") * 31 / 1000000) : tier("1080p", u("completion_tokens") * 51 / 1000000)) : (u("video_input") == "video" ? tier("720p_ref", u("completion_tokens") * 28 / 1000000) : tier("720p", u("completion_tokens") * 46 / 1000000)))`,
			facts:  map[string]any{"seconds": float64(5), "input_images": float64(0), "completion_tokens": float64(500000), "total_tokens": float64(500000), "resolution": "1080p", "video_input": "video"},
			want:   15.5,
		},
		{
			plugin: artsapi,
			expr:   `u("resolution") == "1080p" ? tier("1080p", ceil(u("seconds")) * 0.84) : (u("resolution") == "480p" ? tier("480p", ceil(u("seconds")) * 0.21) : tier("720p", ceil(u("seconds")) * 0.42))`,
			facts:  map[string]any{"seconds": float64(5), "input_images": float64(0), "completion_tokens": float64(0), "total_tokens": float64(0), "resolution": "1080p", "video_input": "none"},
			want:   4.2,
		},
		{
			plugin: moziah3,
			expr:   `tier("base", ceil(u("seconds")) * 0.1)`,
			facts:  map[string]any{"seconds": float64(14.375), "input_images": float64(0), "task": "fl2va"},
			want:   1.5,
		},
		{
			plugin: seedance,
			expr:   `tier("base", ceil(u("seconds")) * 0.2)`,
			facts:  map[string]any{"seconds": float64(16), "completion_tokens": float64(0), "total_tokens": float64(0), "resolution": "720p", "video_input": "none"},
			want:   3.2,
		},
		{
			plugin: qwenImage,
			expr:   `tier("base", u("image_count") * 0.15)`,
			facts:  map[string]any{"image_count": float64(2), "input_images": float64(1)},
			want:   0.3,
		},
	}

	for _, tc := range prodExprs {
		schema, _ := tc.plugin.Meta.UsageForModel(tc.plugin.Meta.Models[0])
		require.NoError(t, billing_setting.SmokeTestTaskExpr(tc.expr, schema), tc.expr)
		cost, _, err := billingexpr.RunExprWithRequest(tc.expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: tc.facts})
		require.NoError(t, err)
		assert.InDelta(t, tc.want, cost, 1e-9, tc.expr)
	}

	t.Run("artsapi and seedance preserve multipart file placeholders and bound billing_ratios", func(t *testing.T) {
		for _, plug := range []*jsplugin.LoadedPlugin{artsapi, seedance} {
			decoded := callProtocolJSON(t, plug, "openai_video", "decodeRequest", map[string]any{
				"model":         "doubao/seedance-2.0",
				"upstreamModel": "doubao/seedance-2.0",
				"body": map[string]any{
					"kind": "multipart",
					"fields": map[string]any{
						"model":    []string{"doubao/seedance-2.0"},
						"prompt":   []string{"animate reference frame"},
						"duration": []string{"5"},
					},
					"files": []any{
						map[string]any{
							"ref":      "request_file:input_reference",
							"field":    "input_reference",
							"filename": "frame.png",
							"mimeType": "image/png",
							"size":     128,
						},
					},
				},
			})
			submit := callPluginJSON(t, plug, "buildSubmitRequest", map[string]any{
				"baseUrl":        "https://provider.example",
				"apiKey":         "k",
				"authHeader":     "Bearer k",
				"model":          "doubao/seedance-2.0",
				"upstreamModel":  "doubao/seedance-2.0",
				"requestHeaders": map[string]any{},
				"requestBody":    decoded["requestBody"],
			})
			body, ok := submit["body"].(map[string]any)
			require.True(t, ok, plug.Meta.Key)
			placeholder, ok := body["image"].(map[string]any)
			require.True(t, ok, "%s must keep __fileRef object instead of [object Object]: %#v", plug.Meta.Key, body["image"])
			assert.Equal(t, "request_file:input_reference", placeholder["__fileRef"])
			assert.Equal(t, "dataUrl", placeholder["encoding"])

			usage := callPluginJSON(t, plug, "extractUsage", map[string]any{
				"model":         "doubao/seedance-2.0",
				"upstreamModel": "doubao/seedance-2.0",
				"requestBody":   decoded["requestBody"],
			})
			assert.Equal(t, float64(1), usage["input_images"])
		}

		h3Ratios := callPluginJSON(t, artsapi, "extractUsage", map[string]any{
			"usagePurpose":  "billing_ratios",
			"model":         "minimax/minimax-h3-2k",
			"upstreamModel": "MiniMax-H3",
			"requestBody":   map[string]any{"model": "minimax/minimax-h3-2k", "prompt": "pan", "duration": 6},
		})
		assert.Equal(t, map[string]any{"duration": float64(6)}, h3Ratios)

		seedanceRatios := callPluginJSON(t, artsapi, "extractUsage", map[string]any{
			"usagePurpose":  "billing_ratios",
			"model":         "artsdance-2-0",
			"upstreamModel": "artsdance-2-0",
			"requestBody":   map[string]any{"model": "artsdance-2-0", "prompt": "pan", "duration": 6},
		})
		assert.Empty(t, seedanceRatios)

		_, err := artsapi.Engine.Call(t.Context(), "extractUsage", map[string]any{
			"usagePurpose":  "billing_ratios",
			"model":         "artsdance-2-0",
			"upstreamModel": "artsdance-2-0",
			"requestBody":   map[string]any{"model": "artsdance-2-0", "prompt": "pan", "duration": -1},
		})
		require.ErrorContains(t, err, "duration is required")
	})

	t.Run("moziah3 supports VDN multipart, custom alias mode inference, start_time_seconds, and new_api content fetch", func(t *testing.T) {
		// 1. VDN multipart on native /v1/video/generations without duration
		nativeIntentVal, err := moziah3.Engine.CallPath(t.Context(), "native", []string{"createVideo"}, map[string]any{
			"body": map[string]any{
				"kind": "multipart",
				"fields": map[string]any{
					"model":  []string{"minimax/minimax-h3-fl2va-vdn"},
					"prompt": []string{"smooth camera dolly"},
					"seed":   []string{"0"},
				},
				"files": []any{
					map[string]any{"ref": "request_file:first_frame", "field": "first_frame", "filename": "start.png"},
					map[string]any{"ref": "request_file:last_frame", "field": "last_frame", "filename": "end.png"},
				},
			},
		})
		require.NoError(t, err)
		encodedIntent, err := common.Marshal(nativeIntentVal)
		require.NoError(t, err)
		var vdnIntent map[string]any
		require.NoError(t, common.Unmarshal(encodedIntent, &vdnIntent))
		assert.Equal(t, "image_to_video", vdnIntent["action"])

		vdnSubmit := callPluginJSON(t, moziah3, "buildSubmitRequest", map[string]any{
			"baseUrl":       "http://10.0.0.9:8000",
			"apiKey":        "h3-key",
			"model":         "minimax/minimax-h3-fl2va-vdn",
			"upstreamModel": "vdn-worker-model",
			"upstream":      map[string]any{"kind": "vendor"},
			"requestBody":   vdnIntent["requestBody"],
		})
		assert.Equal(t, "multipart", vdnSubmit["bodyType"])
		parts, ok := vdnSubmit["parts"].([]any)
		require.True(t, ok)
		assert.Contains(t, parts, map[string]any{"name": "model", "value": "vdn-worker-model"})
		assert.Contains(t, parts, map[string]any{"name": "prompt", "value": "smooth camera dolly"})
		assert.Contains(t, parts, map[string]any{"name": "seed", "value": "0"})
		assert.Contains(t, parts, map[string]any{"name": "first_frame", "fileRef": "request_file:first_frame", "filename": "start.png"})
		assert.Contains(t, parts, map[string]any{"name": "last_frame", "fileRef": "request_file:last_frame", "filename": "end.png"})

		vdnUsage := callPluginJSON(t, moziah3, "extractUsage", map[string]any{
			"model":         "minimax/minimax-h3-fl2va-vdn",
			"upstreamModel": "minimax/minimax-h3-fl2va-vdn",
			"requestBody":   vdnIntent["requestBody"],
		})
		assert.Equal(t, 14.375, vdnUsage["seconds"])
		assert.Equal(t, float64(2), vdnUsage["input_images"])
		assert.Equal(t, "fl2va", vdnUsage["task"])

		// 2. MiniMax-H3 / custom alias mode inference with default t2va upstream pin + start_time_seconds passthrough
		customSubmit := callPluginJSON(t, moziah3, "buildSubmitRequest", map[string]any{
			"baseUrl":       "http://10.0.0.9:8000",
			"apiKey":        "h3-key",
			"model":         "MiniMax-H3",
			"upstreamModel": "minimax/minimax-h3-t2va",
			"upstream":      map[string]any{"kind": "vendor"},
			"requestBody": map[string]any{
				"model":    "MiniMax-H3",
				"prompt":   "continue scene",
				"duration": 5,
				"conditions": []any{
					map[string]any{
						"type":               "video",
						"uri":                "https://cdn.example/clip.mp4",
						"role":               "reference",
						"start_time_seconds": 1.5,
					},
				},
			},
		})
		customBody, ok := customSubmit["body"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "fl2va", customBody["task"])
		conds, ok := customBody["conditions"].([]any)
		require.True(t, ok)
		require.Len(t, conds, 1)
		firstCond, _ := conds[0].(map[string]any)
		assert.Equal(t, 1.5, firstCond["start_time_seconds"])

		// Explicit t2va model still rejects conditions
		_, err = moziah3.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{
			"baseUrl":       "http://10.0.0.9:8000",
			"apiKey":        "h3-key",
			"model":         "minimax/minimax-h3-t2va",
			"upstreamModel": "minimax/minimax-h3-t2va",
			"requestBody": map[string]any{
				"model":    "minimax/minimax-h3-t2va",
				"prompt":   "no conditions allowed",
				"duration": 5,
				"images":   []any{"https://cdn.example/frame.png"},
			},
		})
		require.ErrorContains(t, err, "MoziaH3 t2va task does not accept conditions")

		// 3. Cascaded new_api content request prefers trusted baseUrl over credentialless downstream content.url
		cascadedContent := callPluginJSON(t, moziah3, "buildContentRequest", map[string]any{
			"artifactKey":    "video",
			"baseUrl":        "https://upstream-gateway.example/",
			"apiKey":         "sk-upstream",
			"upstreamTaskId": "task_up_123",
			"upstream":       map[string]any{"kind": "new_api"},
			"data": map[string]any{
				"content": map[string]any{"url": "http://localhost:3000/v1/tasks/task_up_123/artifacts/video/content?access=abc"},
			},
			"clientRequest": map[string]any{"method": "GET", "headers": map[string]any{}},
		})
		assert.Equal(t, "https://upstream-gateway.example/v1/videos/task_up_123/content", cascadedContent["url"])
		assert.Nil(t, cascadedContent["credentialless"])
	})
}
