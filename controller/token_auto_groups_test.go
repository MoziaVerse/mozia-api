package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func configureTokenAutoGroupsTest(t *testing.T, maxCount string, autoGroups string) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups(maxCount))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(stringInt(originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func stringInt(value int) string {
	return fmt.Sprintf("%d", value)
}

func setupTokenAutoGroupsControllerTest(t *testing.T) *model.User {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	user := &model.User{
		Id:       101,
		Username: "token-auto-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func baseAutoTokenRequest(name string) map[string]any {
	return map[string]any{
		"name":              name,
		"expired_time":      -1,
		"remain_quota":      0,
		"unlimited_quota":   true,
		"group":             "auto",
		"cross_group_retry": true,
	}
}

func newTokenAutoGroupsAuthenticatedContext(t *testing.T, method string, target string, body any, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, method, target, body, userID)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	return ctx, recorder
}

func TestAddTokenEmptyAutoGroupsInheritGlobalAuto(t *testing.T) {
	tests := []struct {
		name         string
		includeField bool
		value        any
	}{
		{name: "omitted"},
		{name: "null", includeField: true, value: nil},
		{name: "empty array", includeField: true, value: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("create-" + test.name)
			if test.includeField {
				request["auto_groups"] = test.value
			}

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var token model.Token
			require.NoError(t, model.DB.Where("name = ?", request["name"]).First(&token).Error)
			assert.Empty(t, token.AutoGroups)
			assert.True(t, token.CrossGroupRetry)
			payload, err := common.Marshal(buildMaskedTokenResponse(&token))
			require.NoError(t, err)
			var responseData map[string]any
			require.NoError(t, common.Unmarshal(payload, &responseData))
			assert.Nil(t, responseData["auto_groups"])
		})
	}
}

func TestAddTokenPersistsOrderedAutoGroupsSnapshot(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("ordered-snapshot")
	request["auto_groups"] = []string{"vip", "default"}

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var token model.Token
	require.NoError(t, model.DB.Where("name = ?", "ordered-snapshot").First(&token).Error)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)

	getCtx, getRecorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/"+stringInt(token.Id), nil, user.Id)
	getCtx.Params = append(getCtx.Params, gin.Param{Key: "id", Value: stringInt(token.Id)})
	GetToken(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success)
	var data struct {
		AutoGroups []string `json:"auto_groups"`
	}
	require.NoError(t, common.Unmarshal(getResponse.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.AutoGroups)
}

func TestUpdateTokenAutoGroupsTriStateAndNonAutoCleanup(t *testing.T) {
	tests := []struct {
		name               string
		includeField       bool
		value              any
		group              string
		expectedAutoGroups string
		expectedRetry      bool
	}{
		{name: "omitted preserves", group: "auto", expectedAutoGroups: `["vip","default"]`, expectedRetry: true},
		{name: "null inherits", includeField: true, value: nil, group: "auto", expectedRetry: true},
		{name: "empty inherits", includeField: true, value: []string{}, group: "auto", expectedRetry: true},
		{name: "non auto clears and disables retry", includeField: true, value: []string{"vip"}, group: "default"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			token := seedToken(t, model.DB, user.Id, "update-auto", "update-auto-key")
			token.Group = "auto"
			token.CrossGroupRetry = true
			require.NoError(t, token.SetAutoGroups([]string{"vip", "default"}))
			require.NoError(t, model.DB.Save(token).Error)

			request := baseAutoTokenRequest("updated-auto")
			request["id"] = token.Id
			request["status"] = common.TokenStatusEnabled
			request["group"] = test.group
			if test.includeField {
				request["auto_groups"] = test.value
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)

			var updated model.Token
			require.NoError(t, model.DB.First(&updated, token.Id).Error)
			if test.expectedAutoGroups == "" {
				assert.Empty(t, updated.AutoGroups)
			} else {
				assert.JSONEq(t, test.expectedAutoGroups, updated.AutoGroups)
			}
			assert.Equal(t, test.expectedRetry, updated.CrossGroupRetry)
		})
	}
}

func TestAddTokenRejectsInvalidAutoGroups(t *testing.T) {
	tests := []struct {
		name     string
		maxCount string
		groups   []string
	}{
		{name: "over limit", maxCount: "1", groups: []string{"default", "vip"}},
		{name: "duplicate", maxCount: "5", groups: []string{"default", "default"}},
		{name: "auto pseudo group", maxCount: "5", groups: []string{"auto"}},
		{name: "unavailable", maxCount: "5", groups: []string{"missing"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, test.maxCount, `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("invalid-" + test.name)
			request["auto_groups"] = test.groups

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			assert.False(t, response.Success)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAddTokenRejectsFixedGroupModelLimitsThatCannotRoute(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "vip-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "default-model", ChannelId: 2, Enabled: true},
		{Group: "all", Model: "wildcard-model", ChannelId: 3, Enabled: true},
	}).Error)

	request := baseAutoTokenRequest("fixed-model-limits")
	request["group"] = "vip"
	request["model_limits_enabled"] = true
	request["model_limits"] = "vip-model,default-model,missing-model"
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/sso/token/", request, user.Id)
	ctx.Set("sso_sub", "test-subject")
	AddToken(ctx)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "固定分组")
	assert.Contains(t, response.Message, "default-model")
	assert.Contains(t, response.Message, "missing-model")
	var count int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestAddTokenAcceptsFixedGroupModelAliasesAndAllWildcard(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "alias-model", ChannelId: 1, Enabled: true},
		{Group: "all", Model: "wildcard-model", ChannelId: 2, Enabled: true},
	}).Error)

	request := baseAutoTokenRequest("fixed-model-limits-valid")
	request["group"] = "vip"
	request["model_limits_enabled"] = true
	request["model_limits"] = "alias-model@temperature:0.2,wildcard-model"
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var token model.Token
	require.NoError(t, db.Where("user_id = ? AND name = ?", user.Id, request["name"]).First(&token).Error)
	assert.Equal(t, "vip", token.Group)
	assert.Equal(t, "alias-model@temperature:0.2,wildcard-model", token.ModelLimits)
}

func TestGetTokenAutoGroupsReturnsFullFilteredGlobalOrderAndLimit(t *testing.T) {
	configureTokenAutoGroupsTest(t, "1", `["vip","missing","default"]`)
	user := setupTokenAutoGroupsControllerTest(t)

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups", nil, user.Id)
	GetTokenAutoGroups(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups   []string `json:"groups"`
		MaxCount int      `json:"max_count"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.Groups)
	assert.Equal(t, 1, data.MaxCount)
}

func addTokenWithIdempotencyKey(t *testing.T, userID int, request map[string]any, key string) tokenAPIResponse {
	t.Helper()
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, userID)
	if key != "" {
		ctx.Request.Header.Set(tokenCreateIdempotencyHeader, key)
	}
	AddToken(ctx)
	return decodeAPIResponse(t, recorder)
}

func setupTokenIdempotencyControllerTest(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TokenCreateIdempotency{}))
	return db
}

func TestAddTokenIdempotencyReplaysOneTokenAndRejectsChangedPayload(t *testing.T) {
	db := setupTokenIdempotencyControllerTest(t)
	request := baseAutoTokenRequest("idempotent")

	first := addTokenWithIdempotencyKey(t, 101, request, "create-1")
	require.True(t, first.Success, first.Message)
	second := addTokenWithIdempotencyKey(t, 101, request, "create-1")
	require.True(t, second.Success, second.Message)

	var tokenCount int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 101).Count(&tokenCount).Error)
	assert.Equal(t, int64(1), tokenCount)
	var idempotencyCount int64
	require.NoError(t, db.Model(&model.TokenCreateIdempotency{}).Where("user_id = ?", 101).Count(&idempotencyCount).Error)
	assert.Equal(t, int64(1), idempotencyCount)

	changed := baseAutoTokenRequest("idempotent-renamed")
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", changed, 101)
	ctx.Request.Header.Set(tokenCreateIdempotencyHeader, "create-1")
	AddToken(ctx)
	assert.Equal(t, http.StatusConflict, recorder.Code)
	conflict := decodeAPIResponse(t, recorder)
	assert.False(t, conflict.Success)
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 101).Count(&tokenCount).Error)
	assert.Equal(t, int64(1), tokenCount)
}

func TestAddTokenWithoutIdempotencyStillCreatesDuplicateNames(t *testing.T) {
	db := setupTokenIdempotencyControllerTest(t)
	request := baseAutoTokenRequest("same-name")
	first := addTokenWithIdempotencyKey(t, 101, request, "")
	require.True(t, first.Success, first.Message)
	second := addTokenWithIdempotencyKey(t, 101, request, "")
	require.True(t, second.Success, second.Message)
	var tokenCount int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ? AND name = ?", 101, "same-name").Count(&tokenCount).Error)
	assert.Equal(t, int64(2), tokenCount)
}

func TestAddTokenIdempotencyIsScopedPerUserAndReturnsOriginalToken(t *testing.T) {
	db := setupTokenIdempotencyControllerTest(t)
	request := baseAutoTokenRequest("tenant-scoped")
	first := addTokenWithIdempotencyKey(t, 101, request, "shared-key")
	require.True(t, first.Success, first.Message)
	secondUser := addTokenWithIdempotencyKey(t, 202, request, "shared-key")
	require.True(t, secondUser.Success, secondUser.Message)
	replayed := addTokenWithIdempotencyKey(t, 101, request, "shared-key")
	require.True(t, replayed.Success, replayed.Message)

	var records []model.TokenCreateIdempotency
	require.NoError(t, db.Order("user_id asc").Find(&records).Error)
	require.Len(t, records, 2)
	assert.NotEqual(t, records[0].TokenId, records[1].TokenId)
	var ownerOneCount, ownerTwoCount int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 101).Count(&ownerOneCount).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 202).Count(&ownerTwoCount).Error)
	assert.Equal(t, int64(1), ownerOneCount)
	assert.Equal(t, int64(1), ownerTwoCount)
}

func TestAddTokenIdempotencyReplaySurvivesGroupEntitlementChange(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	db := setupTokenIdempotencyControllerTest(t)
	request := baseAutoTokenRequest("fixed-route")
	request["group"] = "vip"
	first := addTokenWithIdempotencyKey(t, 101, request, "fixed-route-1")
	require.True(t, first.Success, first.Message)

	// The original result remains replayable even after the administrator removes
	// the group from the user's current entitlements.
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	replayed := addTokenWithIdempotencyKey(t, 101, request, "fixed-route-1")
	require.True(t, replayed.Success, replayed.Message)

	var token model.Token
	require.NoError(t, db.Where("user_id = ? AND name = ?", 101, "fixed-route").First(&token).Error)
	assert.Equal(t, "vip", token.Group)
	assert.False(t, token.CrossGroupRetry)
}

func TestAddTokenIdempotencyReplayPrecedesTokenCountLimit(t *testing.T) {
	db := setupTokenIdempotencyControllerTest(t)
	settings := operation_setting.GetTokenSetting()
	originalMax := settings.MaxUserTokens
	settings.MaxUserTokens = 1000
	t.Cleanup(func() { settings.MaxUserTokens = originalMax })
	request := baseAutoTokenRequest("limit-retry")
	first := addTokenWithIdempotencyKey(t, 101, request, "limit-retry-1")
	require.True(t, first.Success, first.Message)

	// Simulate the user reaching the configured limit after the first response.
	seedToken(t, db, 101, "filler", "filler-limit-key")
	settings.MaxUserTokens = 1
	replayed := addTokenWithIdempotencyKey(t, 101, request, "limit-retry-1")
	require.True(t, replayed.Success, replayed.Message)
	var tokenCount int64
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 101).Count(&tokenCount).Error)
	assert.Equal(t, int64(2), tokenCount)
}

func TestTokenRouteGroupDatabaseMatrix(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	for _, tc := range []struct {
		name, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, _ := newAuditTestDatabase(t, tc.name, dsn)
			previous := model.DB
			mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
			t.Cleanup(func() {
				model.DB = previous
				common.SetDatabaseTypes(mainType, logType)
			})
			model.DB = db
			common.SetDatabaseTypes(tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Ability{}))
			legacy := seedToken(t, db, 101, "existing", "route-legacy")
			for range 2 {
				require.NoError(t, db.AutoMigrate(&model.Token{}, &model.TokenCreateIdempotency{}))
			}
			var existing model.Token
			require.NoError(t, db.First(&existing, legacy.Id).Error)
			assert.Equal(t, legacy.Group, existing.Group)
			assert.Equal(t, legacy.RemainQuota, existing.RemainQuota)
			require.True(t, db.Migrator().HasIndex(&model.TokenCreateIdempotency{}, "uq_token_create_idempotency_user_key"))
			require.NoError(t, db.Create(&[]model.Ability{
				{Group: "vip", Model: "enabled", ChannelId: 1, Enabled: true},
				{Group: "vip", Model: "disabled", ChannelId: 2, Enabled: false},
				{Group: "default", Model: "disabled", ChannelId: 3, Enabled: true},
			}).Error)
			request := baseAutoTokenRequest("route-check")
			request["group"] = "vip"
			request["model_limits_enabled"] = true
			request["model_limits"] = "disabled"
			assert.False(t, addTokenWithIdempotencyKey(t, 101, request, "route-1").Success)
			request["model_limits"] = "enabled"
			for range 2 {
				response := addTokenWithIdempotencyKey(t, 101, request, "route-1")
				require.True(t, response.Success, response.Message)
			}
			var tokens []model.Token
			require.NoError(t, db.Where("name = ?", "route-check").Find(&tokens).Error)
			require.Len(t, tokens, 1)
			assert.Equal(t, "vip", tokens[0].Group)
			assert.False(t, tokens[0].CrossGroupRetry)
			var record model.TokenCreateIdempotency
			require.NoError(t, db.First(&record).Error)
			assert.Equal(t, tokens[0].Id, record.TokenId)
			assert.NotEqual(t, "route-1", record.KeyHash)
			// The other caller already passed preflight before the winner committed.
			retry := model.Token{UserId: 101, Key: "route-loser", Name: "route-check"}
			require.NoError(t, model.CreateTokenWithIdempotency(&retry, record.KeyHash, record.RequestHash))
			assert.Equal(t, record.TokenId, retry.Id)
			require.True(t, addTokenWithIdempotencyKey(t, 202, request, "route-1").Success)
			require.True(t, addTokenWithIdempotencyKey(t, 101, request, "ROUTE-1").Success)
			var count int64
			require.NoError(t, db.Model(&model.Token{}).Where("name = ?", "route-check").Count(&count).Error)
			assert.EqualValues(t, 3, count)
		})
	}
}

func TestFixedRouteRejectsUnauthorizedGroupsAndIncompatibleUpdates(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}))
	request := baseAutoTokenRequest("route-check")
	for _, group := range []string{"all", "  all ", "internal"} {
		request["group"] = group
		assert.False(t, addTokenWithIdempotencyKey(t, user.Id, request, "").Success)
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
	assert.Zero(t, count)

	token := seedToken(t, model.DB, user.Id, "original", "route-update")
	request["id"] = token.Id
	request["model_limits_enabled"] = true
	request["model_limits"] = "unsupported"
	for _, group := range []string{"internal", "vip"} {
		request["group"] = group
		ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
		UpdateToken(ctx)
		assert.False(t, decodeAPIResponse(t, rec).Success)
	}
	var unchanged model.Token
	require.NoError(t, model.DB.First(&unchanged, token.Id).Error)
	assert.Equal(t, token.Group, unchanged.Group)
	assert.Equal(t, token.ModelLimits, unchanged.ModelLimits)
}

func TestAddTokenWithoutGroupKeepsLegacyUserGroupRouting(t *testing.T) {
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("legacy")
	delete(request, "group")
	require.True(t, addTokenWithIdempotencyKey(t, user.Id, request, "").Success)
	var token model.Token
	require.NoError(t, model.DB.First(&token).Error)
	assert.Empty(t, token.Group)
	assert.False(t, token.CrossGroupRetry)
}

func TestAddTokenDefaultsToAutoForSSOAndDoesNotRecreateDeletedToken(t *testing.T) {
	db := setupTokenIdempotencyControllerTest(t)
	request := baseAutoTokenRequest("matrix")
	delete(request, "group")
	for _, first := range []bool{true, false} {
		ctx, rec := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/sso/token/", request, 101)
		ctx.Set("sso_sub", "test-subject")
		ctx.Request.Header.Set(tokenCreateIdempotencyHeader, "matrix-retry")
		AddToken(ctx)
		resp := decodeAPIResponse(t, rec)
		require.Equal(t, first, resp.Success, resp.Message)
		if first {
			var token model.Token
			require.NoError(t, db.First(&token).Error)
			assert.Equal(t, "auto", token.Group)
			require.NoError(t, db.Delete(&token).Error)
		}
	}
	var count int64
	require.NoError(t, db.Model(&model.Token{}).Count(&count).Error)
	assert.Zero(t, count)
}
