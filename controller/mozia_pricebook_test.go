package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func setupMoziaPriceBookControllerTest(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRedis := common.RedisEnabled
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevRate := operation_setting.USDExchangeRate
	prevSnap := model.SetMoziaPriceBookSnapshotForTest(nil)

	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	common.OptionMapRWMutex.Lock()
	prevOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()

	dbPath := filepath.Join(t.TempDir(), "mozia-pricebook.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	model.DB = db
	model.LOG_DB = db
	operation_setting.USDExchangeRate = 1.0

	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.AuditLog{},
		&model.SystemTask{},
		&model.User{},
		&model.Channel{},
		&model.Reseller{},
		&model.ResellerCustomer{},
		&model.ResellerPriceRule{},
		&model.UserSSO{},
		&model.MoziaPriceBook{},
		&model.MoziaPriceBookItem{},
		&model.MoziaUserPriceBookBinding{},
		&model.MoziaUserPriceOverride{},
	))

	t.Cleanup(func() {
		model.SetMoziaPriceBookSnapshotForTest(prevSnap)
		operation_setting.USDExchangeRate = prevRate
		_ = config.GlobalConfig.LoadFromDB(savedConfig)
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptionMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RedisEnabled = prevRedis
		common.SetDatabaseTypes(prevMainType, prevLogType)
	})
	return db
}

func performJSONRequest(
	t *testing.T,
	method string,
	target string,
	params gin.Params,
	body any,
	handler gin.HandlerFunc,
) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = common.Marshal(body)
		require.NoError(t, err)
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(method, target, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Params = params
	handler(ctx)
	return recorder
}

func TestMoziaPriceBookFoundationMigrationSingleTrackAndMinOverride(t *testing.T) {
	db := setupMoziaPriceBookControllerTest(t)

	// Seed pre-migration state:
	// - User 101 in legacy discounted group "vip_legacy" (GroupRatio = 0.9)
	// - User 202 in "default" with legacy user_model_ratios:
	//     1) model rule 0.75 on "deepseek-v3" (where old gateway price was 0.8x of official ¥2/¥8)
	//     2) channel rule 0.5 on channel 35 serving "vendor/video-v1"
	// - Asymmetric model "glm-asym" (official ¥10/¥20, old gateway ¥8/¥18 -> migrates to custom_expr)
	require.NoError(t, db.Create(&model.User{Id: 101, Username: "vip_user", Group: "vip_legacy", Status: common.UserStatusEnabled, AffCode: "U101"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 202, Username: "pack_user", Group: "default", Status: common.UserStatusEnabled, AffCode: "U202"}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 35, Name: "video-ch", Type: 1, Status: 1, Models: "vendor/video-v1", Group: "default"}).Error)

	seedOptions := map[string]string{
		"USDExchangeRate":                        "1",
		billing_setting.OfficialUSDRateOptionKey: "7.3",
		billing_setting.OfficialPricingOptionKey: `{
			"deepseek-v3": {
				"currency": "CNY",
				"billing_expr": "tier(\"base\", p * 2 + c * 8)",
				"source_url": "https://api-docs.deepseek.com/pricing",
				"verified_at": "2026-12-08"
			},
			"claude-sonnet": {
				"currency": "USD",
				"billing_expr": "tier(\"base\", p * 3 + c * 15)",
				"source_url": "https://anthropic.com/pricing",
				"verified_at": "2026-12-08"
			},
			"glm-asym": {
				"currency": "CNY",
				"billing_expr": "tier(\"base\", p * 10 + c * 20)",
				"source_url": "https://bigmodel.cn/pricing",
				"verified_at": "2026-12-08"
			}
		}`,
		billing_setting.BillingModeOptionKey: `{"deepseek-v3":"tiered_expr","glm-asym":"tiered_expr"}`,
		billing_setting.BillingExprOptionKey: `{
			"deepseek-v3":"tier(\"base\", p * 1.6 + c * 6.4)",
			"glm-asym":"tier(\"base\", p * 8 + c * 18)"
		}`,
		"GroupRatio":                      `{"default":1,"vip_legacy":0.9}`,
		"mozia_setting.user_model_ratios": `{"202:deepseek-v3#ka":{"user_id":202,"scope":"model","model":"deepseek-v3","ratio":0.75,"source":"ka"},"channel:202:35":{"user_id":202,"scope":"channel","channel_id":35,"ratio":0.5}}`,
	}
	for k, v := range seedOptions {
		require.NoError(t, db.Create(&model.Option{Key: k, Value: v}).Error)
	}

	model.InitOptionMap()
	require.NoError(t, model.MigrateMoziaPricingFoundation())
	// Second run proves full idempotency.
	require.NoError(t, model.MigrateMoziaPricingFoundation())

	// 1. Legacy mozia_setting.user_model_ratios option is permanently deleted.
	var retiredOptCount int64
	require.NoError(t, db.Model(&model.Option{}).Where("`key` = ?", "mozia_setting.user_model_ratios").Count(&retiredOptCount).Error)
	assert.Zero(t, retiredOptCount)

	// 2. OfficialPricing is now the sole 1.0x base expr for deepseek-v3, claude-sonnet, and glm-asym.
	expr, ok := billing_setting.GetBillingExpr("deepseek-v3")
	require.True(t, ok)
	assert.Equal(t, `tier("base", p * 2 + c * 8)`, expr)

	// 3. Unbound C-end customer preserves exact 0.8x on deepseek-v3 and custom_expr on glm-asym.
	unboundDeepseek := model.ResolveMoziaCustomerPricing(999, "deepseek-v3", "deepseek-v3")
	assert.Equal(t, model.MoziaPriceBookItemModeOfficialDiscount, unboundDeepseek.Mode)
	assert.InDelta(t, 0.8, unboundDeepseek.OfficialFactor, 1e-6)

	unboundAsym := model.ResolveMoziaCustomerPricing(999, "glm-asym", "glm-asym")
	assert.Equal(t, model.MoziaPriceBookItemModeCustomExpr, unboundAsym.Mode)
	assert.Equal(t, `tier("base", p * 8 + c * 18)`, unboundAsym.CustomExpr)

	// 4. User 101 from vip_legacy (0.9) was bound to migrated group PriceBook: 0.8 * 0.9 = 0.72 on deepseek-v3!
	vipResolved := model.ResolveMoziaCustomerPricing(101, "deepseek-v3", "deepseek-v3")
	assert.InDelta(t, 0.72, vipResolved.OfficialFactor, 1e-6)

	// 5. User 202's 0.75 ratio on 0.8x base migrated to 0.60x official discount,
	//    and channel 35 rule expanded to per-model override on vendor/video-v1 (0.5x).
	u202Deepseek := model.ResolveMoziaCustomerPricing(202, "deepseek-v3", "deepseek-v3")
	assert.InDelta(t, 0.60, u202Deepseek.OfficialFactor, 1e-6)
	u202Video := model.ResolveMoziaCustomerPricing(202, "vendor/video-v1", "vendor/video-v1")
	assert.InDelta(t, 0.50, u202Video.OfficialFactor, 1e-6)

	// 6. Display pricing in 1:1 CNY mode converts USD official price ($3 * 7.3 = ¥21.9) accurately.
	claudePricing := model.Pricing{
		ModelName:   "claude-sonnet",
		EnableGroup: []string{"default"},
		BillingMode: billing_setting.BillingModeTieredExpr,
		BillingExpr: `tier("base", p * 3 + c * 15)`,
	}
	projected := attachPricingDisplay([]model.Pricing{claudePricing}, map[string]float64{"default": 1}, 101, false)
	require.Len(t, projected, 1)
	require.NotNil(t, projected[0].DisplayPricing)
	require.NotEmpty(t, projected[0].DisplayPricing.Items)
	assert.InDelta(t, 21.9, *projected[0].DisplayPricing.Items[0].OfficialAmountUSD, 1e-6)
	assert.InDelta(t, 21.9*0.9, *projected[0].DisplayPricing.Items[0].OurAmountUSD, 1e-6)
}

func TestCustomerCatalogChoosesOneWholeQuote(t *testing.T) {
	setupMoziaPriceBookControllerTest(t)
	operation_setting.USDExchangeRate = 7.3
	const official = `tier("official", fixed(0.02))`
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"flat":"tiered_expr","tokens":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"flat":"tier(\"official\", fixed(0.02))","tokens":"tier(\"official\", p * 10 + c * 2)"}`,
	}))
	groups := map[string]float64{"default": 1, "free": 0}
	resolved := model.MoziaResolvedCustomerPricing{Mode: model.MoziaPriceBookItemModeCustomExpr, CustomExpr: `tier("contract", fixed(0.016))`, CustomCurrency: "USD", HasOverride: true, OverrideDiscount: 0.5}
	flat := model.Pricing{ModelName: "flat"}
	flat.ApplyCustomerPricing(groups, resolved)
	assert.Equal(t, official, flat.BillingExpr)
	assert.Equal(t, 0.5, flat.GroupRatio["default"])
	assert.Zero(t, flat.GroupRatio["free"])
	assert.Equal(t, 1.0, groups["default"])
	resolved.CustomExpr = `tier("contract", p * 2 + c * 8)`
	tokens := model.Pricing{ModelName: "tokens"}
	tokens.ApplyCustomerPricing(groups, resolved)
	assert.True(t, tokens.CompareWholeRequest)
	assert.Equal(t, resolved.CustomExpr, tokens.BillingExpr)
}

func TestMoziaPriceBookControllerCRUDAndScenarioPackCompatAlias(t *testing.T) {
	db := setupMoziaPriceBookControllerTest(t)
	require.NoError(t, db.Create(&model.User{Id: 396, Username: "customer396", Group: "default", Status: common.UserStatusEnabled, AffCode: "U396"}).Error)

	// 1. GET /api/mozia/price-books/ auto-creates platform_default.
	rec := performJSONRequest(t, http.MethodGet, "/api/mozia/price-books/", nil, nil, GetMoziaPriceBooks)
	var listResp struct {
		Success bool                            `json:"success"`
		Data    []model.MoziaPriceBookWithItems `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &listResp))
	require.True(t, listResp.Success)
	require.Len(t, listResp.Data, 1)
	defaultBookID := listResp.Data[0].Id
	assert.True(t, listResp.Data[0].IsDefault)
	options := performJSONRequest(t, http.MethodGet, "/api/mozia/price-books/bindings?view=options", nil, nil, GetMoziaUserPriceBookBindings)
	var choices struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(options.Body.Bytes(), &choices))
	require.Len(t, choices.Data, 1)
	assert.Equal(t, map[string]any{"id": float64(defaultBookID), "name": listResp.Data[0].Name, "code": listResp.Data[0].Code, "is_default": true}, choices.Data[0])

	// Default price book cannot be deleted.
	delDefault := performJSONRequest(t, http.MethodDelete, "/api/mozia/price-books/1", gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, nil, DeleteMoziaPriceBook)
	var errResp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(delDefault.Body.Bytes(), &errResp))
	assert.False(t, errResp.Success)

	// 2. Create KA price book (0.75 default), add 0.62 rule on vendor/video-v1, and bind user 396.
	createRec := performJSONRequest(t, http.MethodPost, "/api/mozia/price-books/", nil, map[string]any{
		"code":                      "ka_vip",
		"name":                      "KA VIP 价目表",
		"default_official_discount": 0.75,
		"description":               "VIP contract",
	}, CreateMoziaPriceBook)
	var createResp struct {
		Success bool                 `json:"success"`
		Data    model.MoziaPriceBook `json:"data"`
	}
	require.NoError(t, common.Unmarshal(createRec.Body.Bytes(), &createResp))
	require.True(t, createResp.Success)
	kaBookID := createResp.Data.Id

	itemRec := performJSONRequest(
		t,
		http.MethodPut,
		"/api/mozia/price-books/items",
		gin.Params{{Key: "id", Value: strconv.FormatInt(kaBookID, 10)}},
		map[string]any{
			"model_name":        "vendor/video-v1",
			"mode":              "official_discount",
			"official_discount": 0.62,
		},
		UpsertMoziaPriceBookItem,
	)
	require.Contains(t, itemRec.Body.String(), `"success":true`)

	bindRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/bindings", nil, map[string]any{
		"user_id":       396,
		"price_book_id": kaBookID,
		"note":          "Enterprise KA",
	}, UpsertMoziaUserPriceBookBinding)
	require.Contains(t, bindRec.Body.String(), `"success":true`)

	assert.InDelta(t, 0.62, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.75, model.ResolveMoziaCustomerPricing(396, "other-model", "other-model").OfficialFactor, 1e-9)

	// 3. Matrix scenario-pack compatibility endpoint (/api/mozia/user-model-ratio/):
	//    - rejects retired channel scope
	//    - accepts model scope with source + expires_at, taking MIN(0.62, 0.00001) = 0.00001 without compounding!
	rejectChan := performJSONRequest(t, http.MethodPost, "/api/mozia/user-model-ratio/", nil, map[string]any{
		"user_id":    396,
		"scope":      "channel",
		"channel_id": 35,
		"ratio":      0.5,
	}, UpsertCompatScenarioPackOverride)
	require.NoError(t, common.Unmarshal(rejectChan.Body.Bytes(), &errResp))
	assert.False(t, errResp.Success)
	assert.Contains(t, errResp.Message, "channel scope has been removed")

	futureUnix := time.Now().Add(24 * time.Hour).Unix()
	packUpsert := performJSONRequest(t, http.MethodPost, "/api/mozia/user-model-ratio/", nil, map[string]any{
		"user_id":    396,
		"scope":      "model",
		"model":      "vendor/video-v1",
		"ratio":      0.00001,
		"source":     "scenario_pack:tts",
		"expires_at": futureUnix,
	}, UpsertCompatScenarioPackOverride)
	require.Contains(t, packUpsert.Body.String(), `"success":true`)
	assert.InDelta(t, 0.00001, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-12)

	// A worse promotional override (0.80) does NOT overwrite or compound with KA's 0.62 after pack deletion!
	delPack := performJSONRequest(
		t,
		http.MethodDelete,
		"/api/mozia/user-model-ratio/396?scope=model&model="+url.QueryEscape("vendor/video-v1")+"&source="+url.QueryEscape("scenario_pack:tts"),
		gin.Params{{Key: "user_id", Value: "396"}},
		nil,
		DeleteCompatScenarioPackOverride,
	)
	require.Contains(t, delPack.Body.String(), `"success":true`)

	worsePromo := performJSONRequest(t, http.MethodPost, "/api/mozia/user-price-overrides/", nil, map[string]any{
		"user_id":           396,
		"model_name":        "vendor/video-v1",
		"official_discount": 0.80,
		"source":            "promo",
	}, UpsertMoziaUserPriceOverride)
	require.Contains(t, worsePromo.Body.String(), `"success":true`)
	// MIN(0.62 KA PriceBook, 0.80 promo) == 0.62!
	assert.InDelta(t, 0.62, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-9)
}

func TestMoziaPriceBookGroupDimensionPrecedenceCloneAndDisplay(t *testing.T) {
	db := setupMoziaPriceBookControllerTest(t)
	require.NoError(t, db.Create(&model.User{Id: 401, Username: "direct401", Group: "default", Status: common.UserStatusEnabled, AffCode: "U401"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 402, Username: "promo402", Group: "default", Status: common.UserStatusEnabled, AffCode: "U402"}).Error)

	// Ensure default price book exists.
	rec := performJSONRequest(t, http.MethodGet, "/api/mozia/price-books/", nil, nil, GetMoziaPriceBooks)
	var listResp struct {
		Success bool                            `json:"success"`
		Data    []model.MoziaPriceBookWithItems `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &listResp))
	require.True(t, listResp.Success)
	require.Len(t, listResp.Data, 1)
	defaultBookID := listResp.Data[0].Id

	// Validation guards: reject group_name="*", ("", "*"), and custom_expr on "*".
	for _, invalidBody := range []map[string]any{
		{"group_name": "*", "model_name": "claude-opus-4-7", "mode": "official_discount", "official_discount": 0.5},
		{"group_name": "", "model_name": "*", "mode": "official_discount", "official_discount": 0.5},
		{"group_name": "Claude优质", "model_name": "*", "mode": "custom_expr", "currency": "USD", "custom_expr": `tier("x", p * 1 + c * 2)`},
	} {
		invalidRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, invalidBody, UpsertMoziaPriceBookItem)
		assert.Contains(t, invalidRec.Body.String(), `"success":false`)
	}

	// Seed 4-level precedence rules on default book:
	// - P3 ("", claude-opus-4-7) = 0.50
	// - P2 (Claude优质, *) = 0.35
	// - P1 (Claude优质, claude-opus-4-8) = 0.40 (explicitly higher than P2 to verify precedence > min)
	// - P2 (AWS Bedrock, *) = 0.64
	for _, item := range []map[string]any{
		{"group_name": "", "model_name": "claude-opus-4-7", "mode": "official_discount", "official_discount": 0.50},
		{"group_name": "Claude优质", "model_name": "*", "mode": "official_discount", "official_discount": 0.35},
		{"group_name": "Claude优质", "model_name": "claude-opus-4-8", "mode": "official_discount", "official_discount": 0.40},
		{"group_name": "AWS Bedrock", "model_name": "*", "mode": "official_discount", "official_discount": 0.64},
	} {
		itemRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, item, UpsertMoziaPriceBookItem)
		require.Contains(t, itemRec.Body.String(), `"success":true`)
	}

	// Verify 4-level precedence for direct user 401:
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-opus-4-7", "claude-opus-4-7", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 0.40, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-opus-4-8", "claude-opus-4-8", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 0.64, model.ResolveMoziaCustomerPricingForGroup(401, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 0.50, model.ResolveMoziaCustomerPricingForGroup(401, "default", "claude-opus-4-7", "claude-opus-4-7", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 1.00, model.ResolveMoziaCustomerPricingForGroup(401, "default", "unlisted-model", "unlisted-model", false).OfficialFactor, 1e-9)

	// Group-scoped user overrides: MIN across matching overrides, isolated from other groups.
	for _, ov := range []map[string]any{
		{"user_id": 402, "group_name": "AWS Bedrock", "model_name": "*", "official_discount": 0.55, "source": "promo"},
		{"user_id": 402, "group_name": "Claude优质", "model_name": "claude-opus-4-8", "official_discount": 0.28, "source": "vip"},
		{"user_id": 402, "group_name": "Claude优质", "model_name": "*", "official_discount": 0.50, "source": "worse"},
	} {
		ovRec := performJSONRequest(t, http.MethodPost, "/api/mozia/user-price-overrides/", nil, ov, UpsertMoziaUserPriceOverride)
		require.Contains(t, ovRec.Body.String(), `"success":true`)
	}
	assert.InDelta(t, 0.55, model.ResolveMoziaCustomerPricingForGroup(402, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 0.28, model.ResolveMoziaCustomerPricingForGroup(402, "Claude优质", "claude-opus-4-8", "claude-opus-4-8", false).OfficialFactor, 1e-9)
	// Worse override (0.50) does not raise Claude优质 wildcard (0.35), and AWS override does not leak into Claude优质.
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(402, "Claude优质", "claude-opus-4-7", "claude-opus-4-7", false).OfficialFactor, 1e-9)

	// Clone default price book and verify all 4 items are duplicated atomically.
	cloneRec := performJSONRequest(t, http.MethodPost, "/api/mozia/price-books/clone", gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, map[string]any{
		"code":                      "ka_clone",
		"name":                      "KA Clone",
		"default_official_discount": 0.9,
		"description":               "Cloned from default",
	}, CloneMoziaPriceBook)
	var cloneResp struct {
		Success bool                          `json:"success"`
		Data    model.MoziaPriceBookWithItems `json:"data"`
	}
	require.NoError(t, common.Unmarshal(cloneRec.Body.Bytes(), &cloneResp))
	require.True(t, cloneResp.Success)
	assert.Equal(t, "ka_clone", cloneResp.Data.Code)
	assert.Len(t, cloneResp.Data.Items, 4)

	// Add a group-specific custom_expr on cloned book for AWS Bedrock and bind user 401.
	customRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: strconv.FormatInt(cloneResp.Data.Id, 10)}}, map[string]any{
		"group_name":  "AWS Bedrock",
		"model_name":  "claude-opus-4-7",
		"mode":        "custom_expr",
		"currency":    "USD",
		"custom_expr": `tier("ka_aws", p * 2.4 + c * 12)`,
	}, UpsertMoziaPriceBookItem)
	require.Contains(t, customRec.Body.String(), `"success":true`)
	bindRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/bindings", nil, map[string]any{
		"user_id":       401,
		"price_book_id": cloneResp.Data.Id,
	}, UpsertMoziaUserPriceBookBinding)
	require.Contains(t, bindRec.Body.String(), `"success":true`)

	// Per-group pricing display preserves both Claude优质 discount and AWS Bedrock custom_expr override,
	// while reseller customers stay isolated from platform direct group discounts.
	catalog := []model.Pricing{{
		ModelName:       "claude-opus-4-7",
		EnableGroup:     []string{"Claude优质", "AWS Bedrock"},
		ModelRatio:      7.5,
		CompletionRatio: 5,
	}}
	groupRatios := map[string]float64{"Claude优质": 1, "AWS Bedrock": 1}
	projected := attachPricingDisplay(catalog, groupRatios, 401, false)
	require.Len(t, projected, 1)
	assert.InDelta(t, 0.35, projected[0].GroupRatio["Claude优质"], 1e-9)
	assert.InDelta(t, 0.35, projected[0].GroupDiscountFactors["Claude优质"], 1e-9)
	assert.Equal(t, "price_book", projected[0].GroupDiscountSources["Claude优质"])
	assert.Equal(t, "custom_expr", projected[0].GroupDiscountSources["AWS Bedrock"])
	require.Contains(t, projected[0].GroupBillingOverrides, "AWS Bedrock")
	assert.Equal(t, `tier("ka_aws", p * 2.4 + c * 12)`, projected[0].GroupBillingOverrides["AWS Bedrock"].BillingExpr)
	assert.InDelta(t, 0.35, projected[0].CustomerDiscountFactor, 1e-9)
	require.NotNil(t, projected[0].DisplayPricing)
	require.NotEmpty(t, projected[0].DisplayPricing.Items)
	assert.InDelta(t, 7.5*2*0.35, *projected[0].DisplayPricing.Items[0].OurAmountUSD, 1e-6)

	resellerProjected := attachPricingDisplay(catalog, groupRatios, 401, true)
	assert.Empty(t, resellerProjected[0].GroupDiscountFactors)
	assert.Empty(t, resellerProjected[0].GroupBillingOverrides)
	assert.InDelta(t, 7.5*2, *resellerProjected[0].DisplayPricing.Items[0].OurAmountUSD, 1e-6)

	// Group-scoped deletion removes only the targeted (group_name, model_name) item/override.
	delItem := performJSONRequest(t, http.MethodDelete, "/api/mozia/price-books/items?group_name="+url.QueryEscape("Claude优质")+"&model_name="+url.QueryEscape("claude-opus-4-8"), gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, nil, DeleteMoziaPriceBookItem)
	require.Contains(t, delItem.Body.String(), `"deleted":true`)
	// Unbound user falls back to P2 (Claude优质, *) = 0.35, while user 402 still keeps 0.28 override until deleted.
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(999, "Claude优质", "claude-opus-4-8", "claude-opus-4-8", false).OfficialFactor, 1e-9)
	assert.InDelta(t, 0.28, model.ResolveMoziaCustomerPricingForGroup(402, "Claude优质", "claude-opus-4-8", "claude-opus-4-8", false).OfficialFactor, 1e-9)
	delOv := performJSONRequest(t, http.MethodDelete, "/api/mozia/user-price-overrides/402?group_name="+url.QueryEscape("Claude优质")+"&model_name="+url.QueryEscape("claude-opus-4-8")+"&source=vip", gin.Params{{Key: "user_id", Value: "402"}}, nil, DeleteMoziaUserPriceOverride)
	require.Contains(t, delOv.Body.String(), `"success":true`)
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(402, "Claude优质", "claude-opus-4-8", "claude-opus-4-8", false).OfficialFactor, 1e-9)
}
