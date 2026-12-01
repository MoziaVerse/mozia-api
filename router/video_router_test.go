package router

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVideoContentRouteAliases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetTaskPluginProtocolRouter(r)
	SetVideoRouter(r)

	routes := map[string]bool{}
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}

	assert.True(t, routes["POST /v1/video/generations"])
	assert.True(t, routes["GET /v1/video/generations/:task_id"])
	assert.True(t, routes["GET /v1/video/generations/:task_id/content"])
	assert.True(t, routes["HEAD /v1/video/generations/:task_id/content"])
	assert.True(t, routes["GET /v1/video/generations/:task_id/content/:filename"])
	assert.True(t, routes["HEAD /v1/video/generations/:task_id/content/:filename"])
	assert.True(t, routes["POST /v1/videos"])
	assert.True(t, routes["GET /v1/videos/:task_id"])
	assert.True(t, routes["GET /v1/videos/:task_id/content"])
	assert.True(t, routes["HEAD /v1/videos/:task_id/content"])
	assert.True(t, routes["GET /v1/videos/:task_id/content/:filename"])
	assert.True(t, routes["HEAD /v1/videos/:task_id/content/:filename"])
}

func TestVideoTaskFetchWithDistribution(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/tasks.db"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}))
	require.NoError(t, db.Create(&model.Channel{Id: 1, Type: constant.ChannelTypeMoziaH3}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 2, Type: constant.ChannelTypeMoziaH3, Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true},
	}).Error)
	task := model.Task{
		TaskID: "task_existing", UserId: 42, ChannelId: 1,
		Platform:   constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMoziaH3)),
		Status:     model.TaskStatusQueued,
		Properties: model.Properties{OriginModelName: "public/h3"},
		Data:       []byte(`{"status":"queued"}`),
	}
	require.NoError(t, db.Create(&task).Error)
	for _, tc := range []struct {
		name, allowedModel, specificChannel, errorText string
		userID, status                                 int
	}{
		{name: "owner", userID: 42, status: http.StatusOK},
		{name: "allowed model", userID: 42, allowedModel: "public/h3", status: http.StatusOK},
		{name: "other user", userID: 99, status: http.StatusBadRequest, errorText: "task_not_exist"},
		{name: "blocked model", userID: 42, allowedModel: "other-model", status: http.StatusForbidden},
		{name: "selected channel has no keys", userID: 42, specificChannel: "2", status: http.StatusInternalServerError, errorText: "no keys available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/v1/videos/:task_id", func(c *gin.Context) {
				c.Set("id", tc.userID)
				if tc.allowedModel != "" {
					common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
					common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{tc.allowedModel: true})
				}
				if tc.specificChannel != "" {
					channelID, err := strconv.Atoi(tc.specificChannel)
					require.NoError(t, err)
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{
						ChannelId: channelID,
						Source:    dto.PinSourceToken,
						Rank:      dto.PinRankToken,
						RetryMode: dto.PinRetrySingleAttempt,
					})
				}
			}, middleware.Distribute(), controller.RelayTaskFetch)
			response := httptest.NewRecorder()
			r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/videos/"+task.TaskID, nil))
			require.Equal(t, tc.status, response.Code, response.Body.String())
			if tc.status == http.StatusOK {
				var result struct{ ID, Model, Status string }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.Equal(t, task.TaskID, result.ID)
				assert.Equal(t, "public/h3", result.Model)
				assert.Equal(t, "queued", result.Status)
			} else if tc.errorText != "" {
				assert.Contains(t, response.Body.String(), tc.errorText)
			}
		})
	}
}

func TestTaskRoutesDeferChannelSelection(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/suno/fetch/task_existing"},
		{http.MethodPost, "/suno/fetch"},
		{http.MethodGet, "/mj/task/task_existing/fetch"},
		{http.MethodPost, "/mj/task/list-by-condition"},
		{http.MethodPost, "/v1/videos/task_existing/remix"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			r := gin.New()
			r.Handle(tc.method, tc.path, middleware.Distribute(), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			r.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
			assert.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
		})
	}
}

func TestGetOpenAIVideoRouteRendersJimengTask(t *testing.T) {
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousSQLitePath := common.SQLitePath
	previousMasterNode := common.IsMasterNode
	previousRedisEnabled := common.RedisEnabled
	common.SQLitePath = t.TempDir() + "/router-video.db"
	common.IsMasterNode = false
	common.RedisEnabled = false
	t.Setenv("SQL_DSN", "")
	require.NoError(t, model.InitDB())
	database := model.DB
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Task{}))
	t.Cleanup(func() {
		sqlDB, closeErr := database.DB()
		require.NoError(t, closeErr)
		require.NoError(t, sqlDB.Close())
		model.DB = previousDB
		common.SetDatabaseTypes(previousDatabaseType, previousLogDatabaseType)
		common.SQLitePath = previousSQLitePath
		common.IsMasterNode = previousMasterNode
		common.RedisEnabled = previousRedisEnabled
	})

	require.NoError(t, database.Create(&model.User{
		Id:          91,
		Username:    "jimeng-fetch-user",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Quota:       100,
		Group:       "default",
		AuthVersion: 1,
	}).Error)
	require.NoError(t, database.Create(&model.Token{
		Id:             1,
		UserId:         91,
		Key:            "jimengfetch",
		Status:         common.TokenStatusEnabled,
		Name:           "jimeng fetch",
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)
	require.NoError(t, database.Create(&model.Channel{
		Id:     17,
		Type:   constant.ChannelTypeJimeng,
		Key:    "unused",
		Status: common.ChannelStatusEnabled,
		Name:   "jimeng fetch",
		Models: "jimeng_vgfm_t2v_l20",
		Group:  "default",
	}).Error)

	task := &model.Task{
		CreatedAt: 1710000000,
		UpdatedAt: 1710000060,
		TaskID:    "task_jimeng_public",
		Platform:  constant.TaskPlatform("jimeng"),
		UserId:    91,
		Group:     "default",
		ChannelId: 17,
		Status:    model.TaskStatusSuccess,
		Progress:  "100%",
		PrivateData: model.TaskPrivateData{
			ResultURL: "data:video/mp4;base64,ZGF0YQ==",
		},
	}
	task.SetData(map[string]any{
		"code": 10000,
		"data": map[string]any{
			"status":    "done",
			"task_id":   "jimeng-private-1",
			"video_url": "https://cdn.example/video.mp4",
		},
		"message": "success",
	})
	require.NoError(t, database.Create(task).Error)

	engine := gin.New()
	SetVideoRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	request := httptest.NewRequest(http.MethodGet, "/v1/videos/task_jimeng_public", nil)
	request.Header.Set("Authorization", "Bearer sk-jimengfetch")
	recorder := httptest.NewRecorder()

	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		ID          string `json:"id"`
		Object      string `json:"object"`
		Status      string `json:"status"`
		Progress    int    `json:"progress"`
		CreatedAt   int64  `json:"created_at"`
		CompletedAt int64  `json:"completed_at"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "task_jimeng_public", response.ID)
	assert.Equal(t, "video", response.Object)
	assert.Equal(t, "completed", response.Status)
	assert.Equal(t, 100, response.Progress)
	assert.Equal(t, int64(1710000000), response.CreatedAt)
	assert.Equal(t, int64(1710000060), response.CompletedAt)
	assert.NotContains(t, recorder.Body.String(), "cdn.example")
	assert.NotContains(t, recorder.Body.String(), "jimeng-private-1")

	for _, testCase := range []struct {
		name          string
		authorization string
		query         string
		wantStatus    int
	}{
		{name: "missing credential rejected", wantStatus: http.StatusUnauthorized},
		{name: "access rejected", query: "?access=not-a-video-credential", wantStatus: http.StatusUnauthorized},
		{name: "bearer accepted", authorization: "Bearer sk-jimengfetch", wantStatus: http.StatusOK},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(
				http.MethodGet,
				"/v1/videos/task_jimeng_public/content"+testCase.query,
				nil,
			)
			if testCase.authorization != "" {
				request.Header.Set("Authorization", testCase.authorization)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			assert.Equal(t, testCase.wantStatus, recorder.Code, recorder.Body.String())
			if testCase.wantStatus == http.StatusOK {
				assert.Equal(t, "data", recorder.Body.String())
			}
		})
	}
}

func TestGetOpenAIVideoRouteHandsNativeXAITaskToPluginQuery(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Task{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 92, Username: "xai-fetch-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: 92, Key: "xaifetch", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
	for taskID, requestPath := range map[string]string{"task_xai_native": "/v1/videos/generations", "task_xai_pinned": "/xai/v1/videos/generations", "task_xai_openai": "/v1/videos"} {
		task := &model.Task{
			CreatedAt:  1710000000,
			UpdatedAt:  1710000060,
			TaskID:     taskID,
			Platform:   constant.TaskPlatform("xai"),
			UserId:     92,
			Group:      "default",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Properties: model.Properties{OriginModelName: "grok-imagine-video"},
			PrivateData: model.TaskPrivateData{
				UpstreamTaskID: "xai-private-1",
				Execution: &model.TaskExecutionSnapshot{
					RequestPath: requestPath,
					TaskPlugin:  &model.TaskPluginSnapshot{Key: "xai"},
				},
			},
		}
		task.SetData(map[string]any{
			"request_id": "xai-private-1",
			"status":     "done",
			"model":      "grok-imagine-video",
			"video":      map[string]any{"url": "https://cdn.example/xai.mp4", "duration": 8},
		})
		require.NoError(t, model.DB.Create(task).Error)
	}

	engine := gin.New()
	SetVideoRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	source, err := plugins.Source("xai")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "xai"})
	require.NoError(t, err)
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, productionPluginRouteHandlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })

	for _, testCase := range []struct {
		taskID     string
		wantStatus string
		wantObject any
	}{
		// Submitted on the xAI route: xAI's own query response.
		{taskID: "task_xai_native", wantStatus: "done"},
		// The same under /xai.
		{taskID: "task_xai_pinned", wantStatus: "done"},
		// Submitted through POST /v1/videos: the OpenAI video object.
		{taskID: "task_xai_openai", wantStatus: "completed", wantObject: "video"},
	} {
		t.Run(testCase.taskID, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/v1/videos/"+testCase.taskID, nil)
			request.Header.Set("Authorization", "Bearer sk-xaifetch")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var response map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, testCase.wantStatus, response["status"])
			assert.Equal(t, testCase.wantObject, response["object"])
			assert.NotContains(t, recorder.Body.String(), "xai-private-1")
		})
	}
}

func TestVideoGenerationsPluginRoutesAndLegacyFlatContract(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.Task{}, &model.Log{}, &model.Model{},
		&model.Reseller{}, &model.ResellerCustomer{}, &model.UserSSO{}, &model.MoziaModelQuotaPolicy{},
		&model.MoziaWalletReservation{}, &model.MoziaWalletTransaction{}, &model.UserSubscription{},
	))
	oldLogDB, oldCache, oldRedis, oldBatch := model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldServerAddress := system_setting.ServerAddress
	model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = model.DB, false, false, false
	system_setting.ServerAddress = "https://gateway.example"
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"doubao/seedance-2.0-fast":0,"minimax/minimax-h3-t2va":0}`))
	t.Cleanup(func() {
		model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldLogDB, oldCache, oldRedis, oldBatch
		system_setting.ServerAddress = oldServerAddress
		_ = ratio_setting.UpdateModelPriceByJSONString(oldPrices)
	})
	service.InitHttpClient()

	require.NoError(t, model.DB.Create(&model.User{Id: 95, Username: "video-gen-owner", AffCode: "aff95", Status: common.UserStatusEnabled, Group: "default", Quota: 100000}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 96, Username: "video-gen-other", AffCode: "aff96", Status: common.UserStatusEnabled, Group: "default", Quota: 100000}).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: 95, Key: "videogenowner", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"}).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: 95, Key: "videogenblocked", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default", ModelLimitsEnabled: true, ModelLimits: "unrelated-model"}).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: 96, Key: "videogenother", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"}).Error)

	artsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/video/generations", r.URL.Path)
		assert.Equal(t, "Bearer arts-secret", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cgt-arts-1","status":"pending"}`))
	}))
	defer artsUpstream.Close()

	h3Upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/videos", r.URL.Path)
		assert.Equal(t, "Bearer h3-secret", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"h3-job-1","status":"queued"}`))
	}))
	defer h3Upstream.Close()

	artsBase, artsMap := artsUpstream.URL, `{"doubao/seedance-2.0-fast":"artsdance-2-0-fast-260801"}`
	artsChannel := model.Channel{
		Id: 206, Type: constant.ChannelTypeMoziaArtsapi, Key: "arts-secret",
		BaseURL: &artsBase, ModelMapping: &artsMap, Models: "doubao/seedance-2.0-fast",
		Group: "default", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, model.DB.Create(&artsChannel).Error)
	require.NoError(t, artsChannel.AddAbilities(model.DB))

	h3Base := h3Upstream.URL
	h3Channel := model.Channel{
		Id: 207, Type: constant.ChannelTypeMoziaH3, Key: "h3-secret",
		BaseURL: &h3Base, Models: "minimax/minimax-h3-t2va",
		Group: "default", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, model.DB.Create(&h3Channel).Error)
	require.NoError(t, h3Channel.AddAbilities(model.DB))

	// Pre-upgrade legacy DB tasks (Platform = "206" and "207")
	legacyH3 := &model.Task{
		TaskID: "task_legacy_h3", UserId: 95, ChannelId: 207,
		Platform:   constant.TaskPlatform("207"),
		Status:     model.TaskStatusSuccess,
		Progress:   "30%",
		CreatedAt:  100,
		UpdatedAt:  200,
		Properties: model.Properties{OriginModelName: "minimax/minimax-h3-t2va", UpstreamModelName: "MiniMax/MiniMax-H3"},
	}
	legacyH3.SetData(map[string]any{
		"ratio":  "16:9",
		"usage":  map[string]any{"completion_tokens": 68361, "total_tokens": 68361},
		"result": map[string]any{"duration": 5.5, "resolution": "720p"},
	})
	require.NoError(t, model.DB.Create(legacyH3).Error)

	legacyArts := &model.Task{
		TaskID: "task_legacy_arts", UserId: 95, ChannelId: 206,
		Platform:   constant.TaskPlatform("206"),
		Status:     model.TaskStatusSuccess,
		CreatedAt:  110,
		UpdatedAt:  210,
		Properties: model.Properties{OriginModelName: "doubao/seedance-2.0-fast", UpstreamModelName: "artsdance-2-0-fast-260801"},
	}
	legacyArts.SetData(map[string]any{
		"status": "succeeded",
		"result": map[string]any{"data": []any{map[string]any{"url": "https://upstream.example/video.mp4?token=secret"}}},
	})
	require.NoError(t, model.DB.Create(legacyArts).Error)

	engine := gin.New()
	SetVideoRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"artsapi", "moziah3"} {
		source, err := plugins.Source(key)
		require.NoError(t, err)
		_, err = registry.RegisterFactory(source, jsplugin.Options{Key: key})
		require.NoError(t, err)
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, productionPluginRouteHandlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	require.Empty(t, registry.Generation().SkippedRoutes())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute((&pluginRouteDispatcher{registry: registry}).dispatch, controller.RelayNotFound)

	// 1. Submit via POST /v1/video/generations for both Artsapi (custom alias) and MoziaH3
	for _, submitCase := range []struct {
		model string
		body  string
	}{
		{"doubao/seedance-2.0-fast", `{"model":"doubao/seedance-2.0-fast","prompt":"a cabin","duration":5,"size":"16:9"}`},
		{"minimax/minimax-h3-t2va", `{"model":"minimax/minimax-h3-t2va","prompt":"ocean waves","duration":5}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(submitCase.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-videogenowner")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var created map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &created))
		assert.NotEmpty(t, created["id"])
		assert.Equal(t, created["id"], created["task_id"])
		assert.Equal(t, "video", created["object"])
		assert.Equal(t, "queued", created["status"])
		assert.Equal(t, submitCase.model, created["model"])
	}

	// 2. Query GET /v1/video/generations/:task_id for H3 -> flat PublicVideoTaskResponse with signed gateway artifact URL
	recH3 := httptest.NewRecorder()
	reqH3 := httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_legacy_h3", nil)
	reqH3.Header.Set("Authorization", "Bearer sk-videogenowner")
	engine.ServeHTTP(recH3, reqH3)
	require.Equal(t, http.StatusOK, recH3.Code, recH3.Body.String())

	var flatH3 map[string]any
	require.NoError(t, common.Unmarshal(recH3.Body.Bytes(), &flatH3))
	assert.Equal(t, "task_legacy_h3", flatH3["id"])
	assert.Equal(t, "task_legacy_h3", flatH3["task_id"])
	assert.Equal(t, "video", flatH3["object"])
	assert.Equal(t, "minimax/minimax-h3-t2va", flatH3["model"])
	assert.Equal(t, "succeeded", flatH3["status"])
	assert.Equal(t, float64(100), flatH3["progress"])
	assert.Equal(t, "720p", flatH3["resolution"])
	assert.Equal(t, "16:9", flatH3["ratio"])
	assert.Equal(t, 5.5, flatH3["duration"])
	assert.NotContains(t, flatH3, "user_id")
	assert.NotContains(t, flatH3, "channel_id")
	contentH3, ok := flatH3["content"].(map[string]any)
	require.True(t, ok)
	signedURL, err := url.Parse(contentH3["url"].(string))
	require.NoError(t, err)
	assert.Equal(t, "/v1/tasks/task_legacy_h3/artifacts/video/content", signedURL.Path)
	assert.NotEmpty(t, signedURL.Query().Get("access"))

	// 3. Query GET /v1/video/generations/:task_id for ArtsAPI -> raw provider URL preserved
	recArts := httptest.NewRecorder()
	reqArts := httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_legacy_arts", nil)
	reqArts.Header.Set("Authorization", "Bearer sk-videogenowner")
	engine.ServeHTTP(recArts, reqArts)
	require.Equal(t, http.StatusOK, recArts.Code, recArts.Body.String())

	var flatArts map[string]any
	require.NoError(t, common.Unmarshal(recArts.Body.Bytes(), &flatArts))
	assert.Equal(t, "doubao/seedance-2.0-fast", flatArts["model"])
	assert.Equal(t, "succeeded", flatArts["status"])
	contentArts, ok := flatArts["content"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://upstream.example/video.mp4?token=secret", contentArts["url"])

	// 4. Token model limit & other-user isolation on GET /v1/video/generations/:task_id
	recBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_legacy_h3", nil)
	reqBlocked.Header.Set("Authorization", "Bearer sk-videogenblocked")
	engine.ServeHTTP(recBlocked, reqBlocked)
	assert.Equal(t, http.StatusForbidden, recBlocked.Code, recBlocked.Body.String())

	recOther := httptest.NewRecorder()
	reqOther := httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_legacy_h3", nil)
	reqOther.Header.Set("Authorization", "Bearer sk-videogenother")
	engine.ServeHTTP(recOther, reqOther)
	assert.Equal(t, http.StatusBadRequest, recOther.Code, recOther.Body.String())
	assert.Contains(t, recOther.Body.String(), "task_not_exist")
}
