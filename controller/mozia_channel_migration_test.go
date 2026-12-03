package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	_ "github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMoziaTaskPluginChannelGradualMigration(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AuditLog{},
		&model.Channel{},
		&model.Ability{},
	))
	t.Cleanup(func() {
		model.InvalidateTaskAliasView()
		model.InvalidatePricingCache()
	})

	rootUser := &model.User{
		Username:    "root-channel-migrator",
		Password:    "password-hash-placeholder",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(rootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(rootUser.Id))

	seedanceURL := "https://seedance.provider.example"
	h3URL := "https://h3.worker.example"
	seedanceChannel := &model.Channel{
		Name:    "prod-seedance-204",
		Type:    constant.ChannelTypeMoziaSeedanceVideos,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-seedance",
		BaseURL: &seedanceURL,
		Models:  "doubao/seedance-2.0-pro",
		Group:   "default",
	}
	seedanceChannel.SetSetting(dto.ChannelSettings{Proxy: "http://proxy.internal:8080"})
	require.NoError(t, seedanceChannel.Insert())

	artsapiChannel := &model.Channel{
		Name:   "prod-artsapi-206-empty-url",
		Type:   constant.ChannelTypeMoziaArtsapi,
		Status: common.ChannelStatusEnabled,
		Key:    "sk-artsapi",
		Models: "doubao/seedance-2.0-fast,minimax/minimax-h3-2k",
		Group:  "default",
	}
	artsapiMapping := `{"doubao/seedance-2.0-fast":"artsdance-2-0-fast-260801","minimax/minimax-h3-2k":"MiniMax-H3"}`
	artsapiChannel.ModelMapping = &artsapiMapping
	require.NoError(t, artsapiChannel.Insert())

	qwenImageURL := "http://117.161.30.135:30968"
	qwenImageChannel := &model.Channel{
		Name:    "prod-qwen-image-edit-1",
		Type:    constant.ChannelTypeOpenAI,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-qwen",
		BaseURL: &qwenImageURL,
		Models:  "qwen/qwen-image-edit",
		Group:   "default",
	}
	require.NoError(t, qwenImageChannel.Insert())

	ttsURL := "http://tts-proxy:19300"
	ttsChannel := &model.Channel{
		Name:    "prod-matrix-tts-hd-1",
		Type:    constant.ChannelTypeOpenAI,
		Status:  common.ChannelStatusEnabled,
		Key:     "",
		BaseURL: &ttsURL,
		Models:  "matrix-tts-v1-hd",
		Group:   "default",
	}
	require.NoError(t, ttsChannel.Insert())

	h3Channel := &model.Channel{
		Name:    "prod-h3-207",
		Type:    constant.ChannelTypeMoziaH3,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-h3",
		BaseURL: &h3URL,
		Models:  "minimax-h3-prod-fl2va",
		Group:   "default",
	}
	require.NoError(t, h3Channel.Insert())

	vdnChannel := &model.Channel{
		Name:    "prod-h3-vdn-208",
		Type:    constant.ChannelTypeMoziaH3VDN,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-h3-vdn",
		BaseURL: &h3URL,
		Models:  "minimax-h3-prod-vdn",
		Group:   "default",
	}
	require.NoError(t, vdnChannel.Insert())

	openaiChannel := &model.Channel{
		Name:   "prod-openai-1",
		Type:   constant.ChannelTypeOpenAI,
		Status: common.ChannelStatusEnabled,
		Key:    "sk-openai",
		Models: "gpt-4o-mini",
		Group:  "default",
	}
	require.NoError(t, openaiChannel.Insert())

	engine := gin.New()
	moziaChannelGroup := engine.Group("/api/mozia/channels")
	moziaChannelGroup.Use(middleware.AdminAuth())
	moziaChannelGroup.GET("/migrate-task-plugins", middleware.RequirePermission(authz.ChannelRead), PreviewMoziaTaskPluginChannelMigration)
	moziaChannelGroup.POST("/migrate-task-plugins", middleware.RequirePermission(authz.ChannelWrite), MigrateMoziaTaskPluginChannels)

	readOnlyPAT := createTestScopedPAT(t, rootUser.Id, 0, "channel:read")
	writePAT := createTestScopedPAT(t, rootUser.Id, 0, "channel:read", "channel:write")

	// 1. Scoped PAT without channel:write is rejected on POST, allowed on GET preview.
	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/mozia/channels/migrate-task-plugins", nil)
	getReq.Header.Set("Authorization", "Bearer "+readOnlyPAT)
	engine.ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	var previewResp struct {
		Success bool                                        `json:"success"`
		Data    model.MoziaTaskPluginChannelMigrationResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(getRec.Body.Bytes(), &previewResp))
	require.True(t, previewResp.Success)
	assert.True(t, previewResp.Data.DryRun)
	assert.Equal(t, 6, previewResp.Data.CandidateCount)
	assert.Equal(t, 0, previewResp.Data.MigratedCount)

	forbiddenRec := httptest.NewRecorder()
	forbiddenReq := httptest.NewRequest(http.MethodPost, "/api/mozia/channels/migrate-task-plugins", bytes.NewBufferString(`{}`))
	forbiddenReq.Header.Set("Authorization", "Bearer "+readOnlyPAT)
	forbiddenReq.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(forbiddenRec, forbiddenReq)
	assert.Equal(t, http.StatusForbidden, forbiddenRec.Code)

	// 2. Gradual single-channel migration: migrate only artsapiChannel (206 -> 61 + default BaseURL backfill)
	//    and seedanceChannel (204 -> 61 + proxy setting preserved), leaving h3Channel on 207.
	partialBody, err := common.Marshal(map[string]any{
		"channel_ids": []int{seedanceChannel.Id, artsapiChannel.Id, openaiChannel.Id},
	})
	require.NoError(t, err)
	partialRec := httptest.NewRecorder()
	partialReq := httptest.NewRequest(http.MethodPost, "/api/mozia/channels/migrate-task-plugins", bytes.NewReader(partialBody))
	partialReq.Header.Set("Authorization", "Bearer "+writePAT)
	partialReq.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(partialRec, partialReq)
	require.Equal(t, http.StatusOK, partialRec.Code)

	var partialResp struct {
		Success bool                                        `json:"success"`
		Data    model.MoziaTaskPluginChannelMigrationResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(partialRec.Body.Bytes(), &partialResp))
	require.True(t, partialResp.Success)
	assert.Equal(t, 2, partialResp.Data.CandidateCount)
	assert.Equal(t, 2, partialResp.Data.MigratedCount)
	assert.Equal(t, 1, partialResp.Data.SkippedCount)

	var reloadedSeedance, reloadedArtsapi, reloadedH3 model.Channel
	require.NoError(t, db.First(&reloadedSeedance, seedanceChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedSeedance.Type)
	assert.Equal(t, "seedance", reloadedSeedance.GetSetting().TaskPluginKey)
	assert.Equal(t, "http://proxy.internal:8080", reloadedSeedance.GetSetting().Proxy)
	assert.Equal(t, seedanceURL, reloadedSeedance.GetBaseURL())

	require.NoError(t, db.First(&reloadedArtsapi, artsapiChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedArtsapi.Type)
	assert.Equal(t, "artsapi", reloadedArtsapi.GetSetting().TaskPluginKey)
	assert.Equal(t, "https://ai.artsapi.com", reloadedArtsapi.GetBaseURL())

	require.NoError(t, db.First(&reloadedH3, h3Channel.Id).Error)
	assert.Equal(t, constant.ChannelTypeMoziaH3, reloadedH3.Type, "unselected channel stays on 207 until migrated")

	abilitiesWithChannel, err := model.GetAllEnableAbilityWithChannels()
	require.NoError(t, err)
	foundSeedanceAbility := false
	for _, ability := range abilitiesWithChannel {
		if ability.ChannelId == seedanceChannel.Id && ability.Model == "doubao/seedance-2.0-pro" {
			assert.Equal(t, constant.ChannelTypeTaskPlugin, ability.ChannelType)
			foundSeedanceAbility = true
		}
	}
	assert.True(t, foundSeedanceAbility)

	// Task model alias view resolves exposed custom model on migrated seedance & artsapi type-61 channels!
	aliasTarget, ok := model.ResolveTaskModelAlias(jsplugin.DefaultRegistry.Generation(), "doubao/seedance-2.0-pro")
	require.True(t, ok)
	assert.Equal(t, "seedance", aliasTarget.PluginKey)
	assert.Equal(t, "seedance-compatible-videos", aliasTarget.Declared)

	h32kAlias, ok := model.ResolveTaskModelAlias(jsplugin.DefaultRegistry.Generation(), "minimax/minimax-h3-2k")
	require.True(t, ok, "ArtsAPI minimax/minimax-h3-2k mapped to MiniMax-H3 must not collide with hailuo")
	assert.Equal(t, "artsapi", h32kAlias.PluginKey)

	// 3. Migrate remaining channels (h3, h3-vdn, qwen-image, matrix-tts) and verify idempotency on repeat execution.
	restRec := httptest.NewRecorder()
	restReq := httptest.NewRequest(http.MethodPost, "/api/mozia/channels/migrate-task-plugins", bytes.NewBufferString(`{}`))
	restReq.Header.Set("Authorization", "Bearer "+writePAT)
	restReq.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(restRec, restReq)
	require.Equal(t, http.StatusOK, restRec.Code)
	require.NoError(t, common.Unmarshal(restRec.Body.Bytes(), &partialResp))
	assert.Equal(t, 4, partialResp.Data.MigratedCount)

	require.NoError(t, db.First(&reloadedH3, h3Channel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedH3.Type)
	assert.Equal(t, "moziah3", reloadedH3.GetSetting().TaskPluginKey)

	var reloadedVDN model.Channel
	require.NoError(t, db.First(&reloadedVDN, vdnChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedVDN.Type)
	assert.Equal(t, "moziah3", reloadedVDN.GetSetting().TaskPluginKey)

	var reloadedQwen, reloadedTTS, reloadedOpenAI model.Channel
	require.NoError(t, db.First(&reloadedQwen, qwenImageChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedQwen.Type)
	assert.Equal(t, "qwen-image", reloadedQwen.GetSetting().TaskPluginKey)

	require.NoError(t, db.First(&reloadedTTS, ttsChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeTaskPlugin, reloadedTTS.Type)
	assert.Equal(t, "matrix-tts", reloadedTTS.GetSetting().TaskPluginKey)

	require.NoError(t, db.First(&reloadedOpenAI, openaiChannel.Id).Error)
	assert.Equal(t, constant.ChannelTypeOpenAI, reloadedOpenAI.Type, "ordinary OpenAI channel stays untouched")

	h3Alias, ok := model.ResolveTaskModelAlias(jsplugin.DefaultRegistry.Generation(), "minimax-h3-prod-fl2va")
	require.True(t, ok)
	assert.Equal(t, "moziah3", h3Alias.PluginKey)
	assert.Equal(t, "minimax/minimax-h3-fl2va", h3Alias.Declared)

	vdnAlias, ok := model.ResolveTaskModelAlias(jsplugin.DefaultRegistry.Generation(), "minimax-h3-prod-vdn")
	require.True(t, ok)
	assert.Equal(t, "moziah3", vdnAlias.PluginKey)
	assert.Equal(t, "minimax/minimax-h3-fl2va-vdn", vdnAlias.Declared)

	// Shared undeclared alias + cross-plugin declared model fallback:
	backupSeedance := &model.Channel{
		Name:    "backup-seedance-shared",
		Type:    constant.ChannelTypeTaskPlugin,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-seedance-backup",
		BaseURL: &seedanceURL,
		Models:  "doubao/seedance-2.0-fast",
		Group:   "default",
	}
	backupSeedance.SetSetting(dto.ChannelSettings{TaskPluginKey: "seedance"})
	require.NoError(t, backupSeedance.Insert())

	backupArtsH3 := &model.Channel{
		Name:    "backup-artsapi-h3",
		Type:    constant.ChannelTypeTaskPlugin,
		Status:  common.ChannelStatusEnabled,
		Key:     "sk-arts-backup",
		BaseURL: &seedanceURL,
		Models:  "minimax/minimax-h3-fl2va",
		Group:   "default",
	}
	backupArtsH3.SetSetting(dto.ChannelSettings{TaskPluginKey: "artsapi"})
	require.NoError(t, backupArtsH3.Insert())
	model.InvalidateTaskAliasView()

	gen := jsplugin.DefaultRegistry.Generation()
	sharedTargets := model.ResolveTaskModelAliasTargets(gen, "doubao/seedance-2.0-fast")
	require.Len(t, sharedTargets, 2, "undeclared alias shared across artsapi and seedance must keep both targets")
	assert.Equal(t, "artsapi", sharedTargets[0].PluginKey)
	assert.Equal(t, "seedance", sharedTargets[1].PluginKey)

	artsPlugin, _ := gen.Get("artsapi")
	moziah3Plugin, _ := gen.Get("moziah3")
	servedArts, _, ownedArts := model.ResolveTaskPluginModel(gen, "minimax/minimax-h3-fl2va", artsPlugin.Meta.Models)
	servedH3, _, ownedH3 := model.ResolveTaskPluginModel(gen, "minimax/minimax-h3-fl2va", moziah3Plugin.Meta.Models)
	assert.True(t, ownedArts)
	assert.True(t, ownedH3)
	assert.Equal(t, "minimax/minimax-h3-fl2va", servedArts)
	assert.Equal(t, "minimax/minimax-h3-fl2va", servedH3)

	repeatResult, err := model.MigrateLegacyMoziaTaskPluginChannels([]int{seedanceChannel.Id, artsapiChannel.Id, h3Channel.Id, vdnChannel.Id, qwenImageChannel.Id, ttsChannel.Id}, false)
	require.NoError(t, err)
	assert.Equal(t, 0, repeatResult.CandidateCount)
	assert.Equal(t, 0, repeatResult.MigratedCount)
	assert.Equal(t, 6, repeatResult.SkippedCount)
	for _, item := range repeatResult.Items {
		assert.Equal(t, "already_migrated", item.SkippedReason)
	}
}
