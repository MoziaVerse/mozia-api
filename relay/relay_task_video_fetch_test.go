package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	_ "github.com/QuantumNous/new-api/plugins"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSeedanceAndSoraOpenAIVideoFetch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/tasks.db"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	originalDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = originalDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}))

	require.NoError(t, db.Create(&model.Channel{
		Id: constant.ChannelTypeSora, Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled, Key: "test-key",
	}).Error)
	taskSora := &model.Task{
		TaskID: "task_sora_1", UserId: 42, ChannelId: constant.ChannelTypeSora,
		Platform:   constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSora)),
		Status:     model.TaskStatusQueued,
		Properties: model.Properties{OriginModelName: "public/sora", UpstreamModelName: "private-sora"},
		Data:       []byte(`{"model":"private-sora","status":"queued"}`),
	}
	require.NoError(t, taskSora.Insert())

	ctxSora, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctxSora.Request = httptest.NewRequest(http.MethodPost, "/v1/videos/"+taskSora.TaskID+"/remix", strings.NewReader(`{"prompt":"remix"}`))
	ctxSora.Request.Header.Set("Content-Type", "application/json")
	ctxSora.Params = gin.Params{{Key: "video_id", Value: taskSora.TaskID}}
	infoSora := &relaycommon.RelayInfo{UserId: 42, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{}}
	require.Nil(t, ResolveOriginTask(ctxSora, infoSora))
	assert.Equal(t, "public/sora", infoSora.OriginModelName)

	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMoziaSeedanceVideos))
	info := &relaycommon.RelayInfo{
		UserId: 42, OriginModelName: "public-model",
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_204"},
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: constant.ChannelTypeMoziaSeedanceVideos, ChannelType: constant.ChannelTypeMoziaSeedanceVideos, ChannelBaseUrl: "https://provider.example", ApiKey: "seedance-key"},
	}
	adaptor := GetTaskAdaptor(platform)
	require.NotNil(t, adaptor)
	adaptor.Init(info)
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"public-model","prompt":"a cat","duration":5}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	responseBody := `{"id":"cgt-204","status":"pending"}`
	submitResp, taskErr := adaptor.ParseResponse(ctx, &http.Response{
		StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(responseBody)),
	}, info)
	require.Nil(t, taskErr)
	require.NotNil(t, submitResp)
	assert.Equal(t, "cgt-204", submitResp.UpstreamTaskID)

	task204 := model.InitTask(platform, info)
	task204.PrivateData.UpstreamTaskID = submitResp.UpstreamTaskID
	task204.Data = submitResp.TaskData
	require.NoError(t, task204.Insert())
	require.NoError(t, db.Create(&model.Channel{Id: constant.ChannelTypeMoziaSeedanceVideos, Type: constant.ChannelTypeMoziaSeedanceVideos}).Error)

	for _, task := range []*model.Task{taskSora, task204} {
		fetchCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		fetchCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+task.TaskID, nil)
		fetchCtx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		fetchCtx.Set("id", 42)
		body, fetchErr := videoFetchByIDRespBodyBuilder(fetchCtx)
		require.Nil(t, fetchErr)
		var fetched dto.OpenAIVideo
		require.NoError(t, common.Unmarshal(body, &fetched))
		assert.Equal(t, task.TaskID, fetched.ID)
		assert.Equal(t, task.Properties.OriginModelName, fetched.Model)

		fetchCtx.Set("id", 99)
		_, fetchErr = videoFetchByIDRespBodyBuilder(fetchCtx)
		require.NotNil(t, fetchErr)
		assert.Equal(t, "task_not_exist", fetchErr.Code)
	}
}

func TestArtsapiPluginBuildAndPollContracts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adaptor := GetTaskAdaptor("artsapi")
	require.NotNil(t, adaptor)

	t.Run("preserves image role objects and explicit false booleans", func(t *testing.T) {
		rawJSON := `{
			"model":"public-model",
			"prompt":"animate the scene",
			"duration":4,
			"resolution":"480p",
			"ratio":"16:9",
			"generate_audio":false,
			"images":[{"url":"https://example.com/frame.png","role":"first_frame"}]
		}`
		var reqMap map[string]any
		require.NoError(t, common.Unmarshal([]byte(rawJSON), &reqMap))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(rawJSON))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("task_request", reqMap)

		info := &relaycommon.RelayInfo{
			OriginModelName: "public-model",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_arts_1"},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl:    "https://ai.artsapi.com",
				ApiKey:            "arts-key",
				UpstreamModelName: "artsdance-2-0",
				IsModelMapped:     true,
			},
		}
		adaptor.Init(info)
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
		assert.Empty(t, adaptor.EstimateBilling(c, info))

		reader, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		var payload map[string]any
		require.NoError(t, common.DecodeJson(reader, &payload))
		images, ok := payload["images"].([]any)
		require.True(t, ok)
		require.Len(t, images, 1)
		image, ok := images[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "https://example.com/frame.png", image["url"])
		assert.Equal(t, "first_frame", image["role"])
		assert.Equal(t, false, payload["generate_audio"])
		assert.Equal(t, true, payload["async"])
	})

	t.Run("normalizes content array and rejects invalid duration or duplicate text", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			raw         string
			wantContent string
			wantErr     string
		}{
			{
				name:        "top-level prompt overrides content text",
				raw:         `{"model":"doubao/seedance-2.0-fast","duration":5,"size":"16:9","prompt":"preferred prompt","content":[{"type":"text","text":"ignored"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/frame.jpg"}}]}`,
				wantContent: `[{"type":"text","text":"preferred prompt"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/frame.jpg"}}]`,
			},
			{
				name:    "rejects negative automatic duration",
				raw:     `{"model":"artsdance-2-0","prompt":"animate","duration":-1}`,
				wantErr: "duration is required and must be a positive number of seconds",
			},
			{
				name:    "rejects multiple text prompts in content",
				raw:     `{"model":"artsdance-2-0","duration":5,"content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}`,
				wantErr: "second text prompt",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var reqMap map[string]any
				require.NoError(t, common.Unmarshal([]byte(tc.raw), &reqMap))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(tc.raw))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set("task_request", reqMap)

				info := &relaycommon.RelayInfo{
					OriginModelName: "doubao/seedance-2.0-fast",
					TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_arts_2"},
					ChannelMeta: &relaycommon.ChannelMeta{
						ChannelBaseUrl:    "https://ai.artsapi.com",
						ApiKey:            "arts-key",
						UpstreamModelName: "artsdance-2-0-fast-260801",
						IsModelMapped:     true,
					},
				}
				pkt := GetTaskAdaptor("artsapi")
				pkt.Init(info)
				taskErr := pkt.ValidateRequestAndSetAction(c, info)
				if tc.wantErr != "" {
					require.NotNil(t, taskErr)
					assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
					assert.Contains(t, taskErr.Message, tc.wantErr)
					return
				}
				require.Nil(t, taskErr)
				reader, err := pkt.BuildRequestBody(c, info)
				require.NoError(t, err)
				var payload map[string]any
				require.NoError(t, common.DecodeJson(reader, &payload))
				contentBytes, err := common.Marshal(payload["content"])
				require.NoError(t, err)
				assert.JSONEq(t, tc.wantContent, string(contentBytes))
				assert.Equal(t, "artsdance-2-0-fast-260801", payload["model"])
				assert.Equal(t, "16:9", payload["ratio"])
				assert.NotContains(t, payload, "prompt")
				assert.NotContains(t, payload, "size")
			})
		}
	})

	t.Run("parses upstream poll status and token usage", func(t *testing.T) {
		pkt := GetTaskAdaptor("artsapi")
		pkt.Init(&relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://ai.artsapi.com", ApiKey: "arts-key"},
		})
		result, err := pkt.ParseTaskResult(&model.Task{TaskID: "task_arts_poll"}, nil, []byte(`{
			"id":"cgt-task",
			"status":"completed",
			"data":[{"url":"https://example.com/video.mp4"}],
			"usage":{"completion_tokens":52772,"total_tokens":52772}
		}`))
		require.NoError(t, err)
		assert.Equal(t, "cgt-task", result.TaskID)
		assert.Equal(t, string(model.TaskStatusSuccess), result.Status)
		assert.Equal(t, "https://example.com/video.mp4", result.Url)
		assert.Equal(t, 52772, result.CompletionTokens)
		assert.Equal(t, 52772, result.TotalTokens)
	})
}

func TestMoziaH3PluginRequestAndMaterialSecurityContracts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	buildH3 := func(t *testing.T, rawJSON, modelName string) (map[string]any, map[string]float64, *dto.TaskError) {
		t.Helper()
		var reqMap map[string]any
		require.NoError(t, common.Unmarshal([]byte(rawJSON), &reqMap))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(rawJSON))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("task_request", reqMap)

		info := &relaycommon.RelayInfo{
			OriginModelName: modelName,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_h3_test"},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl:    "https://h3.example",
				ApiKey:            "secret",
				UpstreamModelName: modelName,
			},
		}
		adaptor := GetTaskAdaptor("moziah3")
		require.NotNil(t, adaptor)
		adaptor.Init(info)
		if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
			return nil, nil, taskErr
		}
		ratios := adaptor.EstimateBilling(c, info)
		reader, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		var payload map[string]any
		require.NoError(t, common.DecodeJson(reader, &payload))
		return payload, ratios, nil
	}

	t.Run("fl2va keyframes and text-only downgrade to t2va", func(t *testing.T) {
		payload, ratios, taskErr := buildH3(t, `{
			"model":"minimax/minimax-h3-fl2va",
			"prompt":"animate the antlion",
			"duration":15,
			"size":"1344x768",
			"content":[
				{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/first.jpg"}},
				{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.com/last.jpg"}}
			]
		}`, "minimax/minimax-h3-fl2va")
		require.Nil(t, taskErr)
		assert.Equal(t, "MiniMax/MiniMax-H3", payload["model"])
		assert.Equal(t, "fl2va", payload["task"])
		assert.Equal(t, map[string]float64{"duration": 15}, ratios)
		conditions, ok := payload["conditions"].([]any)
		require.True(t, ok)
		require.Len(t, conditions, 2)
		assert.Equal(t, float64(0), conditions[0].(map[string]any)["frame_index"])
		assert.Equal(t, float64(-1), conditions[1].(map[string]any)["frame_index"])

		downgraded, _, taskErr := buildH3(t, `{
			"model":"minimax/minimax-h3-fl2va",
			"prompt":"waves rolling onto a quiet beach",
			"duration":4,
			"size":"1344x768"
		}`, "minimax/minimax-h3-fl2va")
		require.Nil(t, taskErr)
		assert.Equal(t, "t2va", downgraded["task"])
		assert.NotContains(t, downgraded, "conditions")
	})

	t.Run("ref2va fractional duration and preserve_reference_audio", func(t *testing.T) {
		payload, ratios, taskErr := buildH3(t, `{
			"model":"minimax/minimax-h3-ref2va",
			"prompt":"follow the reference motion",
			"content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/reference.mp4"}}],
			"metadata":{
				"target":{"short_edge":768,"aspect_ratio":"16:9"},
				"duration":13.667,
				"preserve_reference_audio":true
			}
		}`, "minimax/minimax-h3-ref2va")
		require.Nil(t, taskErr)
		assert.Equal(t, "ref2va", payload["task"])
		assert.Equal(t, float64(3), payload["audio_flow_shift"])
		assert.NotContains(t, payload, "seconds")
		assert.Equal(t, map[string]float64{"duration": 13.667}, ratios)
		conditions := payload["conditions"].([]any)
		require.Len(t, conditions, 1)
		assert.Equal(t, "video_audio", conditions[0].(map[string]any)["type"])
	})

	t.Run("rejects t2va with conditions and ref2va without material", func(t *testing.T) {
		_, _, errT2VA := buildH3(t, `{
			"model":"minimax/minimax-h3-t2va",
			"prompt":"animate",
			"conditions":[{"type":"image","uri":"https://example.com/first.jpg","role":"keyframe","frame_index":0}],
			"target":{"short_edge":768,"aspect_ratio":"16:9","duration_seconds":4}
		}`, "minimax/minimax-h3-t2va")
		require.NotNil(t, errT2VA)
		assert.Contains(t, errT2VA.Message, "MoziaH3 t2va task does not accept conditions")

		_, _, errRef := buildH3(t, `{
			"model":"minimax/minimax-h3-ref2va",
			"prompt":"follow motion",
			"duration":4
		}`, "minimax/minimax-h3-ref2va")
		require.NotNil(t, errRef)
		assert.Contains(t, errRef.Message, "MoziaH3 ref2va task requires reference material")
	})

	t.Run("rewrites valid platform material URL to internal endpoint and rejects tampered URL", func(t *testing.T) {
		uploadedAt := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
		now := uploadedAt
		storage := &service.MaterialObjectStorage{
			Endpoint:         "http://117.161.30.178:30333",
			InternalEndpoint: "http://172.16.10.151:30333",
			Bucket:           "h3-inputs",
			Region:           "us-east-1",
			AccessKeyID:      "ak",
			AccessKeySecret:  "sk",
			Now:              func() time.Time { return now },
		}
		service.SetMaterialObjectStorage(storage)
		t.Cleanup(func() { service.SetMaterialObjectStorage(nil) })

		publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
		require.NoError(t, err)
		publicParsed, err := url.Parse(publicURL)
		require.NoError(t, err)

		now = uploadedAt.Add(6 * 24 * time.Hour)
		payload, _, taskErr := buildH3(t, `{
			"model":"minimax/minimax-h3-ref2va",
			"prompt":"walk <Picture 1>",
			"duration":5,
			"size":"1344x768",
			"content":[
				{"type":"image_url","role":"reference_image","image_url":{"url":"`+publicURL+`"}},
				{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/other.png"}}
			]
		}`, "minimax/minimax-h3-ref2va")
		require.Nil(t, taskErr)
		conditions := payload["conditions"].([]any)
		require.Len(t, conditions, 2)
		internalParsed, err := url.Parse(conditions[0].(map[string]any)["uri"].(string))
		require.NoError(t, err)
		assert.Equal(t, "172.16.10.151:30333", internalParsed.Host)
		assert.Equal(t, "/h3-inputs/materials/2026/09/20/abc.png", internalParsed.Path)
		assert.NotEqual(t, publicParsed.Query().Get("X-Amz-Signature"), internalParsed.Query().Get("X-Amz-Signature"))
		assert.Equal(t, "86400", internalParsed.Query().Get("X-Amz-Expires"))
		assert.Equal(t, "https://example.com/other.png", conditions[1].(map[string]any)["uri"])

		unsigned := "http://117.161.30.178:30333/h3-inputs/materials/2026/09/20/abc.png"
		_, _, unsignedErr := buildH3(t, `{
			"model":"minimax/minimax-h3-ref2va",
			"prompt":"walk <Picture 1>",
			"duration":5,
			"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"`+unsigned+`"}}]
		}`, "minimax/minimax-h3-ref2va")
		require.NotNil(t, unsignedErr)
		assert.Equal(t, "invalid_material_url", unsignedErr.Code)
	})
}

func TestRelayTaskSubmitRejectsExpiredPlatformMaterialBeforeBillingAndUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uploadedAt := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := uploadedAt
	storage := &service.MaterialObjectStorage{
		Endpoint:         "http://117.161.30.178:30333",
		InternalEndpoint: "http://172.16.10.151:30333",
		Bucket:           "h3-inputs",
		Region:           "us-east-1",
		AccessKeyID:      "ak",
		AccessKeySecret:  "sk",
		Now:              func() time.Time { return now },
	}
	service.SetMaterialObjectStorage(storage)
	t.Cleanup(func() { service.SetMaterialObjectStorage(nil) })

	publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
	require.NoError(t, err)

	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/q23.db"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = origDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Option{},
		&model.MoziaWalletBalance{},
		&model.MoziaWalletTransaction{},
		&model.MoziaWalletReservation{},
		&model.MoziaModelQuotaPolicy{},
	))

	origRatios := ratio_setting.ModelRatio2JSONString()
	origPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateModelRatioByJSONString(origRatios)
		_ = ratio_setting.UpdateModelPriceByJSONString(origPrices)
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"minimax/minimax-h3-ref2va":1,"minimax/minimax-h3-fl2va":1}`))

	require.NoError(t, db.Create(&model.User{Id: 801, Username: "q23-user", Group: "default", Status: common.UserStatusEnabled, Quota: 500_000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 8001, UserId: 801, Key: "sk-q23-funded", Name: "pack", Status: common.TokenStatusEnabled, RemainQuota: 500_000, SelfFunded: true}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 8002, UserId: 801, Key: "sk-q23-wallet", Name: "wallet", Status: common.TokenStatusEnabled, UnlimitedQuota: true, SelfFunded: false}).Error)

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"should-not-be-created"}`))
	}))
	defer upstream.Close()

	now = uploadedAt.Add(8 * 24 * time.Hour)

	for _, tc := range []struct {
		name       string
		modelName  string
		tokenId    int
		tokenKey   string
		selfFunded bool
		body       string
	}{
		{
			name:       "expired reference image with self-funded token",
			modelName:  "minimax/minimax-h3-ref2va",
			tokenId:    8001,
			tokenKey:   "sk-q23-funded",
			selfFunded: true,
			body:       `{"model":"minimax/minimax-h3-ref2va","prompt":"walk <Picture 1>","duration":5,"size":"1344x768","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + publicURL + `"}}]}`,
		},
		{
			name:       "expired first frame URL with wallet token",
			modelName:  "minimax/minimax-h3-fl2va",
			tokenId:    8002,
			tokenKey:   "sk-q23-wallet",
			selfFunded: false,
			body:       `{"model":"minimax/minimax-h3-fl2va","prompt":"walk forward","duration":5,"size":"1344x768","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"` + publicURL + `"}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(tc.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			bodyStorage, err := common.GetBodyStorage(ctx)
			require.NoError(t, err)
			defer func() { _ = bodyStorage.Close() }()

			common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeTaskPlugin)
			ctx.Set("task_plugin_key", "moziah3")
			common.SetContextKey(ctx, constant.ContextKeyChannelId, 101)
			common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(ctx, constant.ContextKeyChannelKey, "secret")
			common.SetContextKey(ctx, constant.ContextKeyOriginalModel, tc.modelName)
			info := &relaycommon.RelayInfo{
				UserId:          801,
				UserGroup:       "default",
				UsingGroup:      "default",
				TokenId:         tc.tokenId,
				TokenKey:        tc.tokenKey,
				TokenUnlimited:  !tc.selfFunded,
				TokenSelfFunded: tc.selfFunded,
				RequestId:       "req-q23-" + tc.name,
				OriginModelName: tc.modelName,
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
			}

			res, taskErr := RelayTaskSubmit(ctx, info)
			require.Nil(t, res)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Equal(t, "material_url_expired", taskErr.Code)
			assert.True(t, taskErr.LocalError)
			assert.Contains(t, taskErr.Message, "已过期")
			assert.Zero(t, upstreamHits.Load())

			var user model.User
			require.NoError(t, db.First(&user, 801).Error)
			assert.Equal(t, 500_000, user.Quota)
			var fundedToken model.Token
			require.NoError(t, db.First(&fundedToken, 8001).Error)
			assert.Equal(t, 500_000, fundedToken.RemainQuota)
			var reservations int64
			require.NoError(t, db.Model(&model.MoziaWalletReservation{}).Count(&reservations).Error)
			assert.Zero(t, reservations)
		})
	}
}
