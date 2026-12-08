package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedResellerBillingFixture(t *testing.T, userID int, initialQuota int, modelName string) (model.Reseller, model.ResellerCustomer) {
	t.Helper()
	seedUser(t, userID, initialQuota)
	require.NoError(t, model.RecordMoziaInitialGiftQuota(userID, initialQuota, "test", "reseller-billing"))
	subject := "reseller-billing-subject-" + common.GetRandomString(8)
	reseller := model.Reseller{Name: "Billing Reseller", Status: model.ResellerStatusActive}
	require.NoError(t, model.DB.Create(&reseller).Error)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Update("reseller_id", reseller.Id).Error)
	require.NoError(t, model.DB.Create(&model.UserSSO{ResellerId: reseller.Id, SSOSub: subject, UserId: userID}).Error)
	customer := model.ResellerCustomer{ResellerId: reseller.Id, Subject: subject, UserId: userID, Status: model.ResellerCustomerStatusActive}
	require.NoError(t, model.DB.Create(&customer).Error)
	_, _, _, err := model.AdjustResellerWholesaleBalance(model.ResellerAccountAdjustParams{
		ResellerId:     reseller.Id,
		DeltaQuota:     100_000,
		IdempotencyKey: "seed-topup-" + common.GetRandomString(8),
		ReferenceType:  "test",
		ReferenceId:    "seed",
		Operator:       "test",
	})
	require.NoError(t, err)
	zero := 0
	_, err = model.CreateResellerPriceRule(model.CreateResellerPriceRuleParams{
		ResellerId: reseller.Id, Kind: model.ResellerPriceRuleKindWholesale, ModelName: modelName,
		MultiplierPPM: 800_000, ExpectedVersion: &zero, Enabled: true,
		EffectiveAt: common.GetTimestamp(), CreatedBy: "test",
	})
	require.NoError(t, err)
	_, err = model.CreateResellerPriceRule(model.CreateResellerPriceRuleParams{
		ResellerId: reseller.Id, Kind: model.ResellerPriceRuleKindRetail, ModelName: modelName,
		MultiplierPPM: 1_200_000, ExpectedVersion: &zero, Enabled: true,
		EffectiveAt: common.GetTimestamp(), CreatedBy: "test",
	})
	require.NoError(t, err)
	return reseller, customer
}

func resellerBillingRelay(userID int, requestID string, modelName string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId: userID, RequestId: requestID, OriginModelName: modelName, IsPlayground: true,
		UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
	}
}

func testGinContext() *gin.Context {
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	return context
}

func TestResellerBillingLifecycleRejectsReplayAndFreezesRules(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const userID, initialQuota = 61, 1_000
	const modelName = "reseller-billing-model"
	reseller, _ := seedResellerBillingFixture(t, userID, initialQuota, modelName)
	relayInfo := resellerBillingRelay(userID, "reseller-billing-request_61", modelName)

	require.Nil(t, PreConsumeBilling(testGinContext(), 100, relayInfo))
	assert.Equal(t, 120, relayInfo.FinalPreConsumedQuota)
	assert.Equal(t, initialQuota-120, getUserQuota(t, userID))
	settlement, err := model.GetResellerRequestSettlement(relayInfo.RequestId)
	require.NoError(t, err)
	assert.Equal(t, model.ResellerSettlementStatusReserved, settlement.Status)
	assert.Equal(t, int64(100), settlement.EstimatedBaseQuota)
	assert.Equal(t, int64(120), settlement.EstimatedCustomerQuota)
	assert.Equal(t, int64(80), settlement.EstimatedWholesaleQuota)

	replay := resellerBillingRelay(userID, relayInfo.RequestId, modelName)
	replayErr := PreConsumeBilling(testGinContext(), 100, replay)
	require.NotNil(t, replayErr)
	assert.Equal(t, initialQuota-120, getUserQuota(t, userID), "request replay must not reserve funds twice")

	CaptureResellerBillingUsage(relayInfo, map[string]any{"kind": "tokens", "total_tokens": 150})
	require.NoError(t, SettleBilling(testGinContext(), relayInfo, 150))
	assert.Equal(t, initialQuota-180, getUserQuota(t, userID))
	settlement, err = model.GetResellerRequestSettlement(relayInfo.RequestId)
	require.NoError(t, err)
	assert.Equal(t, model.ResellerSettlementStatusSettled, settlement.Status)
	assert.Equal(t, int64(150), settlement.ActualBaseQuota)
	assert.Equal(t, int64(180), settlement.ActualCustomerQuota)
	assert.Equal(t, int64(120), settlement.ActualWholesaleQuota)
	assert.JSONEq(t, `{"kind":"tokens","total_tokens":150}`, settlement.UsageJSON)

	one := 1
	_, err = model.CreateResellerPriceRule(model.CreateResellerPriceRuleParams{
		ResellerId: reseller.Id, Kind: model.ResellerPriceRuleKindRetail, ModelName: modelName,
		MultiplierPPM: 2_000_000, ExpectedVersion: &one, Enabled: true,
		EffectiveAt: common.GetTimestamp(), CreatedBy: "later-change",
	})
	require.NoError(t, err)
	require.NoError(t, SettleBilling(testGinContext(), relayInfo, 150))
	assert.Equal(t, initialQuota-180, getUserQuota(t, userID), "settlement replay must not charge again")
	settlement, err = model.GetResellerRequestSettlement(relayInfo.RequestId)
	require.NoError(t, err)
	assert.Equal(t, int64(1_200_000), settlement.RetailMultiplierPPM, "future rules must not rewrite a snapshot")
}

func TestPrepareResellerBillingRejectsRuntimeNegativeMargin(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const userID, initialQuota = 62, 1_000
	const modelName = "runtime-margin-model"
	reseller, _ := seedResellerBillingFixture(t, userID, initialQuota, "fixture-model")
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&[]model.ResellerPriceRule{
		{ResellerId: reseller.Id, Kind: model.ResellerPriceRuleKindWholesale, ModelName: modelName, Version: 1, MultiplierPPM: 1_200_000, Enabled: true, EffectiveAt: now, CreatedBy: "legacy-import"},
		{ResellerId: reseller.Id, Kind: model.ResellerPriceRuleKindRetail, ModelName: modelName, Version: 1, MultiplierPPM: 800_000, Enabled: true, EffectiveAt: now, CreatedBy: "legacy-import"},
	}).Error)
	relayInfo := resellerBillingRelay(userID, "runtime-margin-request_62", modelName)

	apiErr := PreConsumeBilling(testGinContext(), 100, relayInfo)
	require.NotNil(t, apiErr)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Nil(t, relayInfo.ResellerBilling)
	_, err := model.GetResellerRequestSettlement(relayInfo.RequestId)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestResellerBillingRefundIncludesZeroQuotaSnapshot(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const userID, initialQuota = 63, 1_000
	const modelName = "reseller-refund-model"
	seedResellerBillingFixture(t, userID, initialQuota, modelName)

	for _, test := range []struct {
		name      string
		requestID string
		baseQuota int
	}{
		{name: "reserved funds", requestID: "reseller-refund-request_63", baseQuota: 50},
		{name: "zero quota snapshot", requestID: "reseller-zero-request_63", baseQuota: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := getUserQuota(t, userID)
			relayInfo := resellerBillingRelay(userID, test.requestID, modelName)
			require.Nil(t, PreConsumeBilling(testGinContext(), test.baseQuota, relayInfo))
			require.NotNil(t, relayInfo.Billing)
			relayInfo.Billing.Refund(testGinContext())
			require.Eventually(t, func() bool {
				settlement, err := model.GetResellerRequestSettlement(test.requestID)
				return err == nil && settlement.Status == model.ResellerSettlementStatusRefunded
			}, 2*time.Second, 10*time.Millisecond)
			assert.Equal(t, before, getUserQuota(t, userID))
		})
	}
}

func TestOrdinaryBillingPathKeepsBaseQuotaAndNoSettlement(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const userID, initialQuota = 64, 1_000
	seedUser(t, userID, initialQuota)
	require.NoError(t, model.RecordMoziaInitialGiftQuota(userID, initialQuota, "test", "ordinary-billing"))
	relayInfo := resellerBillingRelay(userID, "ordinary-billing-request_64", "ordinary-model")

	require.Nil(t, PreConsumeBilling(testGinContext(), 100, relayInfo))
	assert.Nil(t, relayInfo.ResellerBilling)
	assert.Equal(t, 100, relayInfo.FinalPreConsumedQuota)
	require.NoError(t, SettleBilling(testGinContext(), relayInfo, 150))
	assert.Equal(t, initialQuota-150, getUserQuota(t, userID))
	_, err := model.GetResellerRequestSettlement(relayInfo.RequestId)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestRealtimeReserveUsesRetailQuotaAndFinalSettleDoesNotDoubleCharge(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const userID, tokenID, initialQuota = 67, 67, 1_000
	const modelName = "reseller-realtime-model"
	seedResellerBillingFixture(t, userID, initialQuota, modelName)
	seedToken(t, tokenID, userID, "reseller-wss-key", initialQuota)
	originalRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(originalRatios))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"reseller-realtime-model":1}`))

	relayInfo := resellerBillingRelay(userID, "reseller-wss-request_67", modelName)
	relayInfo.IsPlayground = false
	relayInfo.TokenId = tokenID
	relayInfo.TokenKey = "reseller-wss-key"
	relayInfo.PriceData.GroupRatioInfo.GroupRatio = 1
	require.Nil(t, PreConsumeBilling(testGinContext(), 100, relayInfo))
	assert.Equal(t, 120, relayInfo.FinalPreConsumedQuota)

	usage := &dto.RealtimeUsage{
		TotalTokens: 50, InputTokens: 50,
		InputTokenDetails: dto.InputTokenDetails{TextTokens: 50},
	}
	chargedWssQuota, err := PreWssConsumeQuota(testGinContext(), relayInfo, usage)
	require.NoError(t, err)
	assert.Equal(t, 60, chargedWssQuota)
	assert.Equal(t, 180, relayInfo.FinalPreConsumedQuota, "50 base quota must reserve 60 retail quota")
	assert.Equal(t, initialQuota-180, getUserQuota(t, userID))
	assert.Equal(t, initialQuota-180, getTokenRemainQuota(t, tokenID))

	require.NoError(t, SettleBilling(testGinContext(), relayInfo, 150))
	assert.Equal(t, initialQuota-180, getUserQuota(t, userID), "final settle must target total retail quota, not add it again")
	assert.Equal(t, initialQuota-180, getTokenRemainQuota(t, tokenID))
	settlement, err := model.GetResellerRequestSettlement(relayInfo.RequestId)
	require.NoError(t, err)
	assert.Equal(t, int64(150), settlement.ActualBaseQuota)
	assert.Equal(t, int64(180), settlement.ActualCustomerQuota)
	assert.Equal(t, int64(120), settlement.ActualWholesaleQuota)
}

func TestResellerDualLedgerCreditLimitPricePlansAndUsagePreAggregation(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	originalQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = originalQuotaPerUnit })

	const userID, initialQuota = 71, 5_000
	const modelName = "reseller-dual-ledger-model"
	reseller, customer := seedResellerBillingFixture(t, userID, initialQuota, modelName)

	// Drain seeded balance down to 50 and set credit limit to 20 (available = 70).
	_, _, _, err := model.AdjustResellerWholesaleBalance(model.ResellerAccountAdjustParams{
		ResellerId:     reseller.Id,
		DeltaQuota:     -99_950,
		IdempotencyKey: "drain-to-50",
		Operator:       "test",
	})
	require.NoError(t, err)
	credit20 := int64(20)
	acctView, err := model.UpdateResellerAccountPolicy(model.UpdateResellerAccountPolicyParams{
		ResellerId:       reseller.Id,
		CreditLimitQuota: &credit20,
		Operator:         "test",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(50), acctView.WholesaleBalanceQuota)
	assert.Equal(t, int64(70), acctView.AvailableWholesaleQuota)

	// 1. Insufficient wholesale pool (needs 80 > 70 available) rejects with 403 local quota error and zero customer charge.
	blockedRelay := resellerBillingRelay(userID, "dual-ledger-blocked_71", modelName)
	apiErr := PreConsumeBilling(testGinContext(), 100, blockedRelay)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, ErrorCodeInsufficientResellerWholesaleQuota, apiErr.GetErrorCode())
	assert.True(t, isLocalBillingQuotaError(apiErr), "wholesale pool exhaustion must not blame or auto-ban upstream channels")
	assert.False(t, ShouldRetryRelayError(testGinContext(), apiErr, 3))
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	_, err = model.GetResellerRequestSettlement(blockedRelay.RequestId)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// 2. Increase credit limit to 100 (available = 150) -> reservation, settlement into credit line, ledger, and daily usage rollup.
	credit100 := int64(100)
	_, err = model.UpdateResellerAccountPolicy(model.UpdateResellerAccountPolicyParams{
		ResellerId:       reseller.Id,
		CreditLimitQuota: &credit100,
		Operator:         "test",
	})
	require.NoError(t, err)

	activeRelay := resellerBillingRelay(userID, "dual-ledger-settle_71", modelName)
	require.Nil(t, PreConsumeBilling(testGinContext(), 100, activeRelay))
	acctDuring, err := model.GetResellerAccountView(reseller.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(80), acctDuring.ReservedWholesaleQuota)
	assert.Equal(t, int64(70), acctDuring.AvailableWholesaleQuota)

	CaptureResellerBillingUsage(activeRelay, &relaydto.Usage{
		PromptTokens:     90,
		CompletionTokens: 60,
		TotalTokens:      150,
		PromptTokensDetails: relaydto.InputTokenDetails{
			CachedTokens: 30,
		},
	})
	require.NoError(t, SettleBilling(testGinContext(), activeRelay, 150))
	assert.Equal(t, initialQuota-180, getUserQuota(t, userID))

	acctAfter, err := model.GetResellerAccountView(reseller.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(-70), acctAfter.WholesaleBalanceQuota, "50 balance - 120 wholesale cost settles to -70 within 100 credit limit")
	assert.Equal(t, int64(0), acctAfter.ReservedWholesaleQuota)
	assert.Equal(t, int64(120), acctAfter.TotalConsumedQuota)

	ledgers, err := model.ListResellerAccountLedgers(reseller.Id, 1, 10, model.ResellerAccountLedgerTypeConsume)
	require.NoError(t, err)
	require.Equal(t, int64(1), ledgers.Total)
	assert.Equal(t, int64(-120), ledgers.Items[0].DeltaQuota)
	assert.Equal(t, int64(50), ledgers.Items[0].BalanceBeforeQuota)
	assert.Equal(t, int64(-70), ledgers.Items[0].BalanceAfterQuota)

	report, err := model.ListResellerUsage(reseller.Id, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), report.Summary.RequestCount)
	assert.Equal(t, int64(90), report.Summary.PromptTokens)
	assert.Equal(t, int64(60), report.Summary.CompletionTokens)
	assert.Equal(t, int64(150), report.Summary.TotalTokens)
	assert.Equal(t, int64(180), report.Summary.CustomerQuota)
	assert.Equal(t, int64(120), report.Summary.WholesaleQuota)

	// 3. Hierarchical default wholesale discount (0.70x) + cost-plus wholesale_markup (1.5x -> 1.05x) & custom_expr price plan.
	_, _, _, err = model.AdjustResellerWholesaleBalance(model.ResellerAccountAdjustParams{
		ResellerId:     reseller.Id,
		DeltaQuota:     10_000,
		IdempotencyKey: "replenish-71",
		Operator:       "test",
	})
	require.NoError(t, err)
	defaultDiscountPPM := int64(700_000)
	_, err = model.UpdateResellerAccountPolicy(model.UpdateResellerAccountPolicyParams{
		ResellerId:                          reseller.Id,
		DefaultWholesaleOfficialDiscountPPM: &defaultDiscountPPM,
		Operator:                            "test",
	})
	require.NoError(t, err)

	plan, err := model.CreateResellerPricePlan(model.SaveResellerPricePlanParams{
		ResellerId:    reseller.Id,
		Code:          "enterprise_plus",
		Name:          "Enterprise Cost-Plus",
		DefaultMode:   model.ResellerPriceModeWholesaleMarkup,
		DefaultFactor: "1.5",
	})
	require.NoError(t, err)
	_, err = model.UpsertResellerPricePlanItem(model.UpsertResellerPricePlanItemParams{
		ResellerId:  reseller.Id,
		PricePlanId: plan.Id,
		ModelName:   "custom-expr-model",
		Mode:        model.ResellerPriceModeCustomExpr,
		Currency:    "USD",
		CustomExpr:  `tier("base", p * 4 + c * 8)`,
	})
	require.NoError(t, err)
	_, err = model.AssignResellerCustomerPricePlan(reseller.Id, customer.Id, plan.Id, false)
	require.NoError(t, err)

	// Unlisted model inherits 0.70x wholesale and 1.5x wholesale_markup (= 1.05x official -> 200 base => 140 wholesale, 210 retail).
	markupRelay := resellerBillingRelay(userID, "dual-ledger-markup_71", "unlisted-new-model")
	require.Nil(t, PreConsumeBilling(testGinContext(), 200, markupRelay))
	assert.Equal(t, 210, markupRelay.FinalPreConsumedQuota)
	require.NoError(t, SettleBilling(testGinContext(), markupRelay, 200))
	markupSettle, err := model.GetResellerRequestSettlement(markupRelay.RequestId)
	require.NoError(t, err)
	assert.Equal(t, int64(140), markupSettle.ActualWholesaleQuota)
	assert.Equal(t, int64(210), markupSettle.ActualCustomerQuota)
	assert.Equal(t, plan.Id, markupSettle.PricePlanId)

	// custom_expr model evaluates USD expression directly: p=100, c=50 => (400+400)/1e6 * 500_000 = 400 retail quota (wholesale = 200 * 0.7 = 140).
	customRelay := resellerBillingRelay(userID, "dual-ledger-custom-expr_71", "custom-expr-model")
	customRelay.SetEstimatePromptTokens(50)
	require.Nil(t, PreConsumeBilling(testGinContext(), 200, customRelay))
	CaptureResellerBillingUsage(customRelay, &relaydto.Usage{
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
	})
	require.NoError(t, SettleBilling(testGinContext(), customRelay, 200))
	customSettle, err := model.GetResellerRequestSettlement(customRelay.RequestId)
	require.NoError(t, err)
	assert.Equal(t, int64(140), customSettle.ActualWholesaleQuota)
	assert.Equal(t, int64(400), customSettle.ActualCustomerQuota)

	// Refunding the first settled request reverses both ResellerAccount balance (+120) and ResellerUsageDaily counters.
	acctBeforeRefund, err := model.GetResellerAccountView(reseller.Id)
	require.NoError(t, err)
	require.NoError(t, model.RefundResellerSettlement(activeRelay.RequestId))
	acctAfterRefund, err := model.GetResellerAccountView(reseller.Id)
	require.NoError(t, err)
	assert.Equal(t, acctBeforeRefund.WholesaleBalanceQuota+120, acctAfterRefund.WholesaleBalanceQuota)
	reportAfterRefund, err := model.ListResellerUsage(reseller.Id, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(2), reportAfterRefund.Summary.RequestCount)
	assert.Equal(t, int64(610), reportAfterRefund.Summary.CustomerQuota)
	assert.Equal(t, int64(280), reportAfterRefund.Summary.WholesaleQuota)
}
