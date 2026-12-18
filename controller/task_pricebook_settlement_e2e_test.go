package controller

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	quoteModel    = "sample-video"
	quoteBase     = `tier("base", ceil(u("seconds")) * 1.5)`
	quoteContract = `tier("base", ceil(u("seconds")) * 0.9 + max(0, u("input_images") - 5) * 0.2)`
	quotePlugin   = `
export const meta = {apiVersion:1, key:"quote-meter", name:"Sample video meter", version:"1.0.0", author:{name:"Test"},
  models:["sample-video"], fetchMode:"per_task", usageSchema:{
    seconds:{type:"number", unit:"second", description:{en:"Video generation unit price", zh:"视频生成单价"}},
    input_images:{type:"number", unit:"count", unitLabel:{en:"image", zh:"张"}, description:{en:"Input image processing unit price", zh:"输入图片处理单价"}}}};
export function buildSubmitRequest(ctx) { return {url:ctx.baseUrl+"/jobs", method:"POST", body:ctx.requestBody}; }
export function parseSubmitResponse(ctx, resp) { return {taskId:resp.body.id}; }
export function extractUsage(ctx) {
  if (ctx.usagePurpose !== "facts") throw new Error("expected task expression billing");
  const body = ctx.requestBody;
  return body.usage || {seconds:body.seconds, input_images:body.inputs.length};
}
export function buildQueryRequest(ctx) { return {url:ctx.baseUrl+"/jobs/"+ctx.taskId}; }
export function parseTaskResult(ctx, body) { return {status:body.status}; }
export function extractUsageOnComplete(ctx, result, body) { return {seconds:body.measured_seconds}; }
`
)

// Four direct customers share a single model, channel, group and catalog cache.
// Only their price-book binding and personal discount differ.
type taskQuoteFixture struct {
	db                           *gorm.DB
	plugin                       *pluginruntime.LoadedPlugin
	channel                      model.Channel
	contract                     model.MoziaPriceBook
	base, standard, custom, both model.User
}

func newTaskQuoteFixture(t *testing.T) *taskQuoteFixture {
	t.Helper()
	oldDB, oldLog := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMemory, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldConsume, oldExport := common.LogConsumeEnabled, common.DataExportEnabled
	oldRate, oldQPU := operation_setting.USDExchangeRate, common.QuotaPerUnit
	oldPoll, oldLimit := service.GetTaskAdaptorFunc, constant.TaskQueryLimit
	oldBook := model.SetMoziaPriceBookSnapshotForTest(nil)
	groups, ratios, groupOverrides := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLog
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldMemory, oldBatch
		common.LogConsumeEnabled, common.DataExportEnabled = oldConsume, oldExport
		operation_setting.USDExchangeRate, common.QuotaPerUnit = oldRate, oldQPU
		service.GetTaskAdaptorFunc, constant.TaskQueryLimit = oldPoll, oldLimit
		model.SetMoziaPriceBookSnapshotForTest(oldBook)
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(groupOverrides))
		model.InvalidatePricingCache()
	})
	db := openNativeRouteTestDB(t) // :memory:, one connection; never selects a DSN from the environment.
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false, false
	common.LogConsumeEnabled, common.DataExportEnabled = true, false
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 1, 500_000
	service.GetTaskAdaptorFunc = func(p constant.TaskPlatform) service.TaskPollingAdaptor { return relay.GetTaskAdaptor(p) }
	constant.TaskQueryLimit = 1
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.Ability{}, &model.UserSubscription{},
		&model.MoziaModelQuotaPolicy{}, &model.MoziaWalletBalance{}, &model.MoziaWalletReservation{}, &model.MoziaWalletTransaction{},
		&model.MoziaPriceBook{}, &model.MoziaPriceBookItem{}, &model.MoziaUserPriceBookBinding{}, &model.MoziaUserPriceOverride{}))
	plugin, err := pluginruntime.DefaultRegistry.Register(quotePlugin, pluginruntime.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pluginruntime.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	withTieredBillingConfig(t, map[string]string{quoteModel: billing_setting.BillingModeTieredExpr}, map[string]string{quoteModel: quoteBase})
	official, err := common.Marshal(map[string]billing_setting.OfficialPricing{quoteModel: {
		Currency: "CNY", BillingExpr: quoteBase, SourceURL: "https://catalog.example.invalid/sample-video", VerifiedAt: "2026-01-01",
	}})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.OfficialPricingOptionKey: string(official)}))
	f := &taskQuoteFixture{db: db, plugin: plugin, channel: model.Channel{Name: "sample upstream", Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Models: quoteModel, Group: "default"}}
	f.channel.SetSetting(dto.ChannelSettings{TaskPluginKey: plugin.Meta.Key})
	require.NoError(t, db.Create(&f.channel).Error)
	require.NoError(t, db.Create(&model.Ability{Model: quoteModel, Group: "default", ChannelId: f.channel.Id, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: quoteModel, Tags: "category:video,视频", Status: 1, NameRule: model.NameRuleExact}).Error)
	book := func(code string, rate float64, isDefault bool) model.MoziaPriceBook {
		b := model.MoziaPriceBook{Code: code, Name: code, Kind: model.MoziaPriceBookKindPlatformDirect, IsDefault: isDefault, DefaultOfficialDiscount: rate, Enabled: true}
		require.NoError(t, db.Create(&b).Error)
		return b
	}
	book(model.MoziaPlatformDefaultPriceBookCode, 0.8, true)
	full := book("sample-full", 1, false)
	f.contract = book("sample-contract", 0.5, false) // The custom item must not also receive this factor.
	require.NoError(t, db.Create(&model.MoziaPriceBookItem{PriceBookId: f.contract.Id, ModelName: quoteModel, Mode: model.MoziaPriceBookItemModeCustomExpr, Currency: "CNY", CustomExpr: quoteContract}).Error)
	customer := func(label string, bookID int64) model.User {
		u := model.User{Username: "sample-" + label, AffCode: label, Group: "default", Status: common.UserStatusEnabled, Quota: 30_000_000}
		require.NoError(t, db.Create(&u).Error)
		if bookID != 0 {
			require.NoError(t, db.Create(&model.MoziaUserPriceBookBinding{UserId: u.Id, PriceBookId: bookID}).Error)
		}
		return u
	}
	f.base, f.standard = customer("base", full.Id), customer("standard", 0)
	f.custom, f.both = customer("custom", f.contract.Id), customer("both", f.contract.Id)
	require.NoError(t, db.Create(&model.MoziaUserPriceOverride{UserId: f.both.Id, ModelName: quoteModel, Source: "sample", OfficialDiscount: 0.7}).Error)
	require.NoError(t, model.LoadMoziaPriceBookCache())
	return f
}

// Call the handler registered by SetSSOApiRouter, with the same context ID as
// the SSO middleware supplies. No replacement route or authentication token.
func taskSSOQuote(t *testing.T, userID int, plans bool) (*model.PricingDisplay, *httptest.ResponseRecorder) {
	t.Helper()
	path := "/api/sso/pricing?include_inaccessible=true"
	if plans {
		path += "&pricing_plans=1"
	}
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	c.Set("id", userID)
	GetPricing(c)
	rows := decodePricingResponse(t, r)
	require.Len(t, rows, 1)
	require.Equal(t, quoteModel, rows[0].ModelName)
	require.NotNil(t, rows[0].DisplayPricing)
	require.NotNil(t, rows[0].Access)
	assert.True(t, rows[0].Access.Available)
	assert.Contains(t, r.Header().Get("Cache-Control"), "no-store")
	// "custom_expr" is a valid discount source value. Raw formula fields and
	// per-group overrides must never reach the SSO client.
	for _, internal := range []string{`"billing_expr"`, `"billing_plugin_variants"`, `"custom_expr":`, `"group_billing_overrides"`, `"user_id"`, `"price_book_id"`, `ceil(`} {
		assert.NotContains(t, r.Body.String(), internal)
	}
	return rows[0].DisplayPricing, r
}

// Read a quote as a client: only customer amounts count, never official
// reference prices. The per-image allowance is not a waiver of the time fee.
func taskQuoteCost(t *testing.T, items []model.PricingDisplayItem, seconds float64, images int, secondRate float64, overage bool) float64 {
	t.Helper()
	n := 1
	if overage {
		n++
	}
	require.Len(t, items, n)
	var total float64
	units := make(map[string]bool)
	for _, row := range items {
		require.False(t, units[row.Unit], "duplicate %s line", row.Unit)
		units[row.Unit] = true
		require.NotNil(t, row.OurAmountUSD)
		switch row.Unit {
		case "second":
			assert.InDelta(t, secondRate, *row.OurAmountUSD, 1e-12)
			assert.Contains(t, row.Note, "不足一秒")
			assert.Nil(t, row.FreeCount)
			total += math.Ceil(seconds) * *row.OurAmountUSD
		case "image":
			require.True(t, overage)
			assert.Contains(t, row.Item, "输入图片")
			require.NotNil(t, row.FreeCount)
			assert.Equal(t, 5, *row.FreeCount)
			assert.InDelta(t, 0.2, *row.OurAmountUSD, 1e-12)
			total += float64(max(0, images-*row.FreeCount)) * *row.OurAmountUSD
		default:
			t.Fatalf("unexpected quote unit %q", row.Unit)
		}
	}
	return total
}

func TestTaskPriceBookSettlementMatchesSSO(t *testing.T) {
	f := newTaskQuoteFixture(t)
	for _, tc := range []struct {
		name                                      string
		user                                      model.User
		images                                    int
		estimate                                  float64
		useJSONCount, disableAfterSubmit          bool
		winner                                    string
		ratio, singleRate, wantReserve, wantFinal float64
	}{
		{name: "T06_base", user: f.base, images: 7, estimate: 5.1, winner: quoteBase, ratio: 1, singleRate: 1.5, wantReserve: 9, wantFinal: 9},
		{name: "T06_eight_tenths", user: f.standard, images: 7, estimate: 5.1, winner: quoteBase, ratio: 0.8, singleRate: 1.2, wantReserve: 7.2, wantFinal: 7.2},
		{name: "T06_contract_only", user: f.custom, images: 7, estimate: 5.1, winner: quoteContract, ratio: 1, singleRate: 0.9, wantReserve: 5.8, wantFinal: 5.8},
		{name: "T07_seven_JS_count", user: f.both, images: 7, estimate: 5.1, winner: quoteContract, ratio: 1, wantReserve: 5.8, wantFinal: 5.8},
		{name: "T07_seven_JSON_count", user: f.both, images: 7, estimate: 5.1, useJSONCount: true, winner: quoteContract, ratio: 1, wantReserve: 5.8, wantFinal: 5.8},
		{name: "T07_ten", user: f.both, images: 10, estimate: 5.1, winner: quoteBase, ratio: 0.7, wantReserve: 6.3, wantFinal: 6.3},
		{name: "T06_frozen_contract_after_disable", user: f.custom, images: 7, estimate: 6.1, disableAfterSubmit: true, winner: quoteContract, ratio: 1, singleRate: 0.9, wantReserve: 6.7, wantFinal: 5.8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const measured = 5.1
			display, _ := taskSSOQuote(t, tc.user.Id, true)
			legacy, _ := taskSSOQuote(t, tc.user.Id, false)
			var quoted float64
			if tc.user.Id == f.both.Id {
				require.Len(t, display.Plans, 2)
				assert.Empty(t, display.Items)
				costs := map[string]float64{}
				for _, plan := range display.Plans {
					switch plan.Label {
					case "合同价":
						costs[plan.Label] = taskQuoteCost(t, plan.Items, measured, tc.images, 0.9, true)
					case "个人优惠价":
						costs[plan.Label] = taskQuoteCost(t, plan.Items, measured, tc.images, 1.05, false)
					default:
						t.Fatalf("unexpected plan %q", plan.Label)
					}
				}
				assert.InDelta(t, map[int]float64{7: 5.8, 10: 6.4}[tc.images], costs["合同价"], 1e-12)
				assert.InDelta(t, 6.3, costs["个人优惠价"], 1e-12)
				quoted = min(costs["合同价"], costs["个人优惠价"])
				require.Empty(t, legacy.Plans)
				require.Len(t, legacy.Items, 1)
				assert.Equal(t, "dynamic", legacy.Items[0].Unit)
				assert.Contains(t, legacy.Items[0].Note, "按本次总费用较低")
				assert.Nil(t, legacy.Items[0].OurAmountUSD)
				assert.Nil(t, legacy.Items[0].OfficialAmountUSD)
			} else {
				require.Empty(t, display.Plans)
				assert.Equal(t, display, legacy)
				quoted = taskQuoteCost(t, display.Items, measured, tc.images, tc.singleRate, tc.winner == quoteContract)
			}
			assert.InDelta(t, tc.wantFinal, quoted, 1e-12)

			body := map[string]any{"model": quoteModel}
			if tc.useJSONCount {
				body["usage"] = map[string]any{"seconds": tc.estimate, "input_images": tc.images}
			} else {
				refs := make([]string, tc.images)
				for i := range refs {
					refs[i] = fmt.Sprintf("sample-%d", i)
				}
				body["seconds"], body["inputs"] = tc.estimate, refs
			}
			wire, err := common.Marshal(body)
			require.NoError(t, err)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/jobs":
					got, readErr := io.ReadAll(r.Body)
					assert.NoError(t, readErr)
					assert.JSONEq(t, string(wire), string(got))
					_, _ = io.WriteString(w, `{"id":"sample-job"}`)
				case r.Method == http.MethodGet && r.URL.Path == "/jobs/sample-job":
					_, _ = io.WriteString(w, `{"status":"SUCCESS","measured_seconds":5.1}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			require.NoError(t, f.db.Model(&f.channel).Update("base_url", upstream.URL).Error)
			r := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(r)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/tasks/"+f.plugin.Meta.Key, bytes.NewReader(wire))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Params = gin.Params{{Key: "key", Value: f.plugin.Meta.Key}}
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			middleware.PrepareTaskPluginSubmit()(c)
			require.False(t, c.IsAborted(), r.Body.String())
			// Inspect the actual JS return before validation (JSON round trips would erase this distinction).
			raw, err := f.plugin.CallUsage(t.Context(), "extractUsage", map[string]any{"requestBody": c.MustGet("task_request"), "usagePurpose": "facts"})
			require.NoError(t, err)
			if tc.useJSONCount {
				assert.Equal(t, float64(tc.images), raw["input_images"])
			} else {
				assert.Equal(t, int64(tc.images), raw["input_images"])
			}
			assert.Equal(t, tc.estimate, raw["seconds"])
			common.SetContextKey(c, constant.ContextKeyUserId, tc.user.Id)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, quoteModel)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyChannelId, f.channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelType, f.channel.Type)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			info := taskSubmissionRelayInfo(nil)
			info.UserId, info.UserGroup, info.OriginModelName = tc.user.Id, "default", quoteModel
			info.RequestId, info.PublicTaskID, info.LockedChannel = common.NewRequestId(), model.GenerateTaskID(), &f.channel
			info.IsPlayground, info.UserSetting.BillingPreference = true, "wallet_only" // Real wallet; no API token.
			var before model.User
			require.NoError(t, f.db.First(&before, tc.user.Id).Error)
			outcome, taskErr := executeTaskSubmission(c, info) // RelayTaskSubmit -> ExtractUsageFactsValidated -> BillingSession
			require.Nil(t, taskErr, "%+v", taskErr)
			require.NotNil(t, outcome)
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, map[string]any{"input_images": float64(tc.images), "seconds": tc.estimate}, info.TieredBillingSnapshot.UsageFacts)
			assert.Equal(t, common.QuotaRound(tc.wantReserve*common.QuotaPerUnit), outcome.Result.Quota)
			var submitted model.Task
			require.NoError(t, f.db.First(&submitted, outcome.Task.ID).Error)
			require.NotNil(t, submitted.PrivateData.BillingContext)
			snap := submitted.PrivateData.BillingContext.TieredSnapshot
			require.NotNil(t, snap)
			assert.Equal(t, tc.winner, snap.ExprString)
			assert.Equal(t, tc.ratio, snap.GroupRatio)
			assert.Equal(t, outcome.Result.Quota, snap.EstimatedQuotaAfterGroup)
			if tc.disableAfterSubmit {
				t.Cleanup(func() {
					require.NoError(t, f.db.Model(&f.contract).Update("enabled", true).Error)
					require.NoError(t, model.LoadMoziaPriceBookCache())
				})
				require.NoError(t, f.db.Model(&f.contract).Update("enabled", false).Error)
				require.NoError(t, model.LoadMoziaPriceBookCache())
				live, _ := taskSSOQuote(t, tc.user.Id, true)
				assert.InDelta(t, 7.2, taskQuoteCost(t, live.Items, measured, tc.images, 1.2, false), 1e-12)
			}
			// The production poller reloads the saved task and overlays only measured seconds.
			require.Equal(t, 1, service.RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
			var final model.Task
			require.NoError(t, f.db.First(&final, submitted.ID).Error)
			require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), final.Status)
			want := common.QuotaRound(tc.wantFinal * common.QuotaPerUnit)
			assert.Equal(t, want, final.Quota)
			assert.Equal(t, common.QuotaRound(quoted*common.QuotaPerUnit), final.Quota)
			var reservation model.MoziaWalletReservation
			require.NoError(t, f.db.Where("request_id = ? AND user_id = ?", info.RequestId, tc.user.Id).First(&reservation).Error)
			assert.Equal(t, model.MoziaWalletReservationSettled, reservation.Status)
			assert.Equal(t, want, reservation.ActualQuota)
			var after model.User
			require.NoError(t, f.db.First(&after, tc.user.Id).Error)
			assert.Equal(t, want, before.Quota-after.Quota)
			assert.Equal(t, want, after.UsedQuota-before.UsedQuota)
		})
	}
	t.Run("T06_personal_discount_expires", func(t *testing.T) {
		promo := model.MoziaUserPriceOverride{UserId: f.standard.Id, ModelName: quoteModel, Source: "sample-promotion", OfficialDiscount: 0.7}
		require.NoError(t, f.db.Create(&promo).Error)
		require.NoError(t, model.LoadMoziaPriceBookCache())
		active, _ := taskSSOQuote(t, f.standard.Id, true)
		assert.InDelta(t, 6.3, taskQuoteCost(t, active.Items, 5.1, 7, 1.05, false), 1e-12)
		require.NoError(t, f.db.Model(&promo).Update("expires_at", 1).Error)
		require.NoError(t, model.LoadMoziaPriceBookCache())
		expired, _ := taskSSOQuote(t, f.standard.Id, true)
		assert.InDelta(t, 7.2, taskQuoteCost(t, expired.Items, 5.1, 7, 1.2, false), 1e-12)
	})
}
