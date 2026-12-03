package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func seedMoziaWalletUser(t *testing.T, id int, quota int) {
	t.Helper()
	user := &User{
		Id:       id,
		Username: fmt.Sprintf("mozia_wallet_user_%d", id),
		AffCode:  fmt.Sprintf("mw%d", id),
		Quota:    quota,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, DB.Create(user).Error)
}

func getMoziaSourceBalance(t *testing.T, userId int, source string) int {
	t.Helper()
	var balance MoziaWalletBalance
	require.NoError(t, DB.Where("user_id = ? AND source = ?", userId, source).First(&balance).Error)
	return balance.Balance
}

func getMoziaUserQuota(t *testing.T, userId int) int {
	t.Helper()
	var user User
	require.NoError(t, DB.Select("quota").Where("id = ?", userId).First(&user).Error)
	return user.Quota
}

func TestMoziaQuotaPolicyPaidOnlyRejectsGiftOnly(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1001, 200)
	require.NoError(t, RecordMoziaInitialGiftQuota(1001, 200, "test", "gift-only"))
	require.NoError(t, CreateMoziaModelQuotaPolicy(&MoziaModelQuotaPolicy{
		ModelPattern:   "paid-only-model",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: MoziaWalletSourcePaid,
		ConsumeOrder:   MoziaQuotaPolicyConsumePaidFirst,
		Enabled:        true,
	}))

	err := CheckMoziaQuotaPolicyAccess(1001, "paid-only-model")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrMoziaWalletSourceForbidden))

	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        1001,
		Source:        MoziaWalletSourcePaid,
		Amount:        50,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid-topup",
	}))
	require.NoError(t, CheckMoziaQuotaPolicyAccess(1001, "paid-only-model"))
}

func TestMoziaWalletReservationUsesPaidOnlyPolicy(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1002, 100)
	require.NoError(t, RecordMoziaInitialGiftQuota(1002, 100, "test", "gift"))
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        1002,
		Source:        MoziaWalletSourcePaid,
		Amount:        50,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid",
	}))
	require.NoError(t, CreateMoziaModelQuotaPolicy(&MoziaModelQuotaPolicy{
		ModelPattern:   "premium-model",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: MoziaWalletSourcePaid,
		ConsumeOrder:   MoziaQuotaPolicyConsumePaidFirst,
		Enabled:        true,
	}))

	require.NoError(t, ReserveMoziaWalletQuota("req-paid-only", 1002, "premium-model", 30))
	assert.Equal(t, 100, getMoziaSourceBalance(t, 1002, MoziaWalletSourceGift))
	assert.Equal(t, 20, getMoziaSourceBalance(t, 1002, MoziaWalletSourcePaid))
	assert.Equal(t, 120, getMoziaUserQuota(t, 1002))

	require.NoError(t, SettleMoziaWalletReservation("req-paid-only", 1002, "premium-model", 10))
	assert.Equal(t, 100, getMoziaSourceBalance(t, 1002, MoziaWalletSourceGift))
	assert.Equal(t, 40, getMoziaSourceBalance(t, 1002, MoziaWalletSourcePaid))
	assert.Equal(t, 140, getMoziaUserQuota(t, 1002))

	require.NoError(t, RefundMoziaWalletReservation("req-paid-only", 1002))
	assert.Equal(t, 100, getMoziaSourceBalance(t, 1002, MoziaWalletSourceGift))
	assert.Equal(t, 50, getMoziaSourceBalance(t, 1002, MoziaWalletSourcePaid))
	assert.Equal(t, 150, getMoziaUserQuota(t, 1002))
}

func TestAdjustMoziaWalletBalance(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1003, 100)
	require.NoError(t, RecordMoziaInitialGiftQuota(1003, 100, "test", "gift"))

	delta := 50
	wallet, err := AdjustMoziaWalletBalance(MoziaWalletAdjustInput{
		UserId: 1003,
		Source: MoziaWalletSourceGift,
		Delta:  &delta,
		Reason: "support adjustment",
	})
	require.NoError(t, err)
	assert.Equal(t, 150, wallet.Sources[MoziaWalletSourceGift])
	assert.Equal(t, 150, wallet.Total)
	assert.Equal(t, 150, getMoziaUserQuota(t, 1003))

	target := 20
	wallet, err = AdjustMoziaWalletBalance(MoziaWalletAdjustInput{
		UserId:        1003,
		Source:        MoziaWalletSourcePaid,
		TargetBalance: &target,
		Reason:        "paid correction",
	})
	require.NoError(t, err)
	assert.Equal(t, 20, wallet.Sources[MoziaWalletSourcePaid])
	assert.Equal(t, 170, wallet.Total)
	assert.Equal(t, 170, getMoziaUserQuota(t, 1003))

	tooMuch := -200
	_, err = AdjustMoziaWalletBalance(MoziaWalletAdjustInput{
		UserId: 1003,
		Source: MoziaWalletSourceGift,
		Delta:  &tooMuch,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrMoziaWalletInsufficient))
}

func TestGetMoziaWalletConsumptionNetsRefundAgainstConsume(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1010, 0)
	require.NoError(t, RecordMoziaInitialGiftQuota(1010, 100, "test", "gift"))
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        1010,
		Source:        MoziaWalletSourcePaid,
		Amount:        200,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid",
	}))
	require.NoError(t, DB.Model(&User{}).Where("id = ?", 1010).Update("quota", 300).Error)

	// 预扣 150:先扣完 100 赠送,再扣 50 付费(默认 gift_first)
	require.NoError(t, ReserveMoziaWalletQuota("req-consume", 1010, "any-model", 150))
	// 实际只用了 120,多预扣的 30 退回付费来源
	require.NoError(t, SettleMoziaWalletReservation("req-consume", 1010, "any-model", 120))

	view, err := GetMoziaWalletConsumption(1010, 0, 0)
	require.NoError(t, err)
	// 净消费必须是 120 而不是预扣的 150 —— 只累加 consume 会高估
	assert.Equal(t, 120, view.Total)
	assert.Equal(t, 100, view.Sources[MoziaWalletSourceGift])
	assert.Equal(t, 20, view.Sources[MoziaWalletSourcePaid])
	_, hasLegacy := view.Sources["legacy"]
	assert.False(t, hasLegacy)
	assert.Positive(t, view.LedgerStartTime)
}

func TestGetMoziaWalletConsumptionExcludesTopUpAndAdjust(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1011, 0)
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        1011,
		Source:        MoziaWalletSourcePaid,
		Amount:        500,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid",
	}))
	delta := 300
	_, err := AdjustMoziaWalletBalance(MoziaWalletAdjustInput{
		UserId: 1011,
		Source: MoziaWalletSourcePaid,
		Delta:  &delta,
		Reason: "人工调账",
	})
	require.NoError(t, err)

	view, err := GetMoziaWalletConsumption(1011, 0, 0)
	require.NoError(t, err)
	// 充值与人工调账都不是消费。这也是不能用「充值合计 - 当前余额」推导消费的原因:
	// 调账会让推导值失真,而这里按事件类型统计不受影响。
	assert.Equal(t, 0, view.Total)
}

func TestGetMoziaWalletConsumptionRespectsTimeRange(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 1012, 0)
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        1012,
		Source:        MoziaWalletSourcePaid,
		Amount:        500,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid",
	}))
	require.NoError(t, ReserveMoziaWalletQuota("req-range", 1012, "any-model", 80))
	require.NoError(t, SettleMoziaWalletReservation("req-range", 1012, "any-model", 80))

	now := common.GetTimestamp()
	view, err := GetMoziaWalletConsumption(1012, 0, now)
	require.NoError(t, err)
	assert.Equal(t, 80, view.Total)

	// 窗口落在消费之后,统计为 0
	view, err = GetMoziaWalletConsumption(1012, now+3600, 0)
	require.NoError(t, err)
	assert.Equal(t, 0, view.Total)
}

func TestGetMoziaWalletConsumptionRejectsEmptyUser(t *testing.T) {
	_, err := GetMoziaWalletConsumption(0, 0, 0)
	assert.Error(t, err)
}

func TestMoziaWalletArrearsCancelUnpaidFirstOnSettleAndRefund(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 2001, 0)
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        2001,
		Source:        MoziaWalletSourcePaid,
		Amount:        100,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "topup-100",
	}))

	// Strict pre-consume rejects shortfall before submit.
	err := ReserveMoziaWalletQuota("req-strict-fail", 2001, "std-model", 150)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrMoziaWalletInsufficient))

	// Initial admission reserves 100 strictly; cross-group retry adds 50 via arrears.
	require.NoError(t, ReserveMoziaWalletQuota("req-arrears", 2001, "std-model", 100))
	require.NoError(t, IncreaseMoziaWalletReservationWithArrears("req-arrears", 2001, "std-model", 50))

	assert.Equal(t, 0, getMoziaSourceBalance(t, 2001, MoziaWalletSourcePaid))
	assert.Equal(t, -50, getMoziaUserQuota(t, 2001))

	// Partial settle to 120 must cancel 30 UnpaidQuota first and NEVER mint positive paid balance.
	require.NoError(t, SettleMoziaWalletReservation("req-arrears", 2001, "std-model", 120))
	assert.Equal(t, 0, getMoziaSourceBalance(t, 2001, MoziaWalletSourcePaid))
	assert.Equal(t, -20, getMoziaUserQuota(t, 2001))

	walletView, err := GetMoziaWalletView(2001)
	require.NoError(t, err)
	assert.Equal(t, 20, walletView.Arrears)
	assert.Equal(t, -20, walletView.Total)
	assert.Equal(t, 0, walletView.Sources[MoziaWalletSourcePaid])

	// Full refund cancels remaining 20 UnpaidQuota and refunds 100 paid balance.
	require.NoError(t, RefundMoziaWalletReservation("req-arrears", 2001))
	assert.Equal(t, 100, getMoziaSourceBalance(t, 2001, MoziaWalletSourcePaid))
	assert.Equal(t, 100, getMoziaUserQuota(t, 2001))
}

func TestMoziaWalletArrearsPolicyIsolationAndCrossMonthConsumption(t *testing.T) {
	truncateTables(t)

	seedMoziaWalletUser(t, 2002, 0)
	require.NoError(t, CreateMoziaModelQuotaPolicy(&MoziaModelQuotaPolicy{
		ModelPattern:   "paid-only-pro",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: MoziaWalletSourcePaid,
		ConsumeOrder:   MoziaQuotaPolicyConsumePaidFirst,
		Enabled:        true,
	}))

	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        2002,
		Source:        MoziaWalletSourcePaid,
		Amount:        2000,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "init-paid",
	}))

	// Paid-only model reserves 2000 strictly, then settles at 12000 -> 10000 paid-only arrears.
	require.NoError(t, ReserveMoziaWalletQuota("req-paid-debt", 2002, "paid-only-pro", 2000))
	require.NoError(t, SettleMoziaWalletReservation("req-paid-debt", 2002, "paid-only-pro", 12000))

	month1Time := int64(1700000000)
	require.NoError(t, DB.Model(&MoziaWalletReservation{}).
		Where("request_id = ?", "req-paid-debt").
		Update("created_time", month1Time).Error)

	assert.Equal(t, -10000, getMoziaUserQuota(t, 2002))

	// Granting 6000 gift MUST NOT offset paid-only arrears, and MUST remain spendable on gift-allowed models!
	applied, err := GrantMoziaWalletQuotaIdempotent(MoziaWalletGrantInput{
		UserId:         2002,
		Source:         MoziaWalletSourceGift,
		Amount:         6000,
		EventType:      MoziaWalletEventInviteGift,
		IdempotencyKey: "gift-grant-1",
		ReferenceType:  "invite",
		ReferenceId:    "inv-1",
	})
	require.NoError(t, err)
	assert.True(t, applied)

	// Duplicate IdempotencyKey is a no-op.
	appliedAgain, err := GrantMoziaWalletQuotaIdempotent(MoziaWalletGrantInput{
		UserId:         2002,
		Source:         MoziaWalletSourceGift,
		Amount:         6000,
		EventType:      MoziaWalletEventInviteGift,
		IdempotencyKey: "gift-grant-1",
		ReferenceType:  "invite",
		ReferenceId:    "inv-1",
	})
	require.NoError(t, err)
	assert.False(t, appliedAgain)

	assert.Equal(t, 6000, getMoziaSourceBalance(t, 2002, MoziaWalletSourceGift))
	assert.Equal(t, -4000, getMoziaUserQuota(t, 2002))

	spendableNormal, err := GetMoziaSpendableQuotaForModel(2002, "normal-gift-allowed")
	require.NoError(t, err)
	assert.Equal(t, 6000, spendableNormal)
	spendablePaidOnly, err := GetMoziaSpendableQuotaForModel(2002, "paid-only-pro")
	require.NoError(t, err)
	assert.Equal(t, 0, spendablePaidOnly)

	// User can spend their 6000 gift on normal-gift-allowed even though users.quota is -4000!
	require.NoError(t, ReserveMoziaWalletQuota("req-gift-spend", 2002, "normal-gift-allowed", 1500))
	require.NoError(t, SettleMoziaWalletReservation("req-gift-spend", 2002, "normal-gift-allowed", 1500))
	month2Time := int64(1703000000)
	require.NoError(t, DB.Model(&MoziaWalletReservation{}).
		Where("request_id = ?", "req-gift-spend").
		Update("created_time", month2Time).Error)
	assert.Equal(t, 4500, getMoziaSourceBalance(t, 2002, MoziaWalletSourceGift))
	assert.Equal(t, -5500, getMoziaUserQuota(t, 2002))

	// Month 1 consumption before paid top-up: 2000 paid + 10000 unpaid = 12000 total.
	m1Before, err := GetMoziaWalletConsumption(2002, month1Time-10, month1Time+10)
	require.NoError(t, err)
	assert.Equal(t, 12000, m1Before.Total)
	assert.Equal(t, 2000, m1Before.Sources[MoziaWalletSourcePaid])
	assert.Equal(t, 10000, m1Before.Unpaid)

	// Month 2 paid top-up of 15000 offsets the 10000 paid-only arrears and leaves 5000 available paid balance.
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        2002,
		Source:        MoziaWalletSourcePaid,
		Amount:        15000,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "sso",
		ReferenceId:   "topup-repay",
	}))
	assert.Equal(t, 5000, getMoziaSourceBalance(t, 2002, MoziaWalletSourcePaid))
	assert.Equal(t, 9500, getMoziaUserQuota(t, 2002))

	// Wallet history exposes Delta=15000, ArrearsOffset=10000, AvailableDelta=5000, BalanceAfter=5000.
	history, err := GetMoziaWalletHistory(2002, 0, 10)
	require.NoError(t, err)
	require.NotEmpty(t, history.Items)
	assert.Equal(t, 15000, history.Items[0].Delta)
	assert.Equal(t, 10000, history.Items[0].ArrearsOffset)
	assert.Equal(t, 5000, history.Items[0].AvailableDelta)
	assert.Equal(t, 5000, history.Items[0].BalanceAfter)

	// Month 1 consumption now attributes all 12000 to paid with 0 unpaid, and Month 2 is NOT inflated by repayment!
	m1After, err := GetMoziaWalletConsumption(2002, month1Time-10, month1Time+10)
	require.NoError(t, err)
	assert.Equal(t, 12000, m1After.Total)
	assert.Equal(t, 12000, m1After.Sources[MoziaWalletSourcePaid])
	assert.Equal(t, 0, m1After.Unpaid)

	m2After, err := GetMoziaWalletConsumption(2002, month2Time-10, month2Time+10)
	require.NoError(t, err)
	assert.Equal(t, 1500, m2After.Total)
	assert.Equal(t, 1500, m2After.Sources[MoziaWalletSourceGift])

	allTime, err := GetMoziaWalletConsumption(2002, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 13500, allTime.Total)
}

func TestPurchaseSubscriptionWithBalanceForbidsGiftCredits(t *testing.T) {
	truncateTables(t)
	origQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500
	t.Cleanup(func() {
		common.QuotaPerUnit = origQuotaPerUnit
	})

	allowBalance := true
	plan := &SubscriptionPlan{
		Title:            "Pro Monthly",
		PriceAmount:      10, // 10 * 500 = 5000 quota
		Currency:         "USD",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      50000,
		QuotaResetPeriod: SubscriptionResetMonthly,
		AllowBalancePay:  &allowBalance,
		Enabled:          true,
	}
	require.NoError(t, DB.Create(plan).Error)

	// User has 6000 gift and 0 paid/legacy -> rejected with explicit gift-credits error.
	seedMoziaWalletUser(t, 2003, 6000)
	require.NoError(t, RecordMoziaInitialGiftQuota(2003, 6000, "test", "gift-6000"))

	err := PurchaseSubscriptionWithBalance(2003, plan.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Gift credits cannot be used to purchase subscriptions")
	assert.Equal(t, 6000, getMoziaSourceBalance(t, 2003, MoziaWalletSourceGift))

	// Add 3000 paid (< 5000 required) + 2500 untracked quota (syncs to gift, NOT eligible) -> still rejected!
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        2003,
		Source:        MoziaWalletSourcePaid,
		Amount:        3000,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid-3000",
	}))
	require.NoError(t, DB.Model(&User{}).Where("id = ?", 2003).Update("quota", 11500).Error)
	err = PurchaseSubscriptionWithBalance(2003, plan.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Gift credits cannot be used to purchase subscriptions")
	assert.Equal(t, 3000, getMoziaSourceBalance(t, 2003, MoziaWalletSourcePaid))

	// Add 2500 paid -> 5500 paid >= 5000 required -> succeeds, syncs 2500 untracked into gift (8500), and deducts 5000 solely from paid.
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        2003,
		Source:        MoziaWalletSourcePaid,
		Amount:        2500,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid-2500",
	}))
	require.NoError(t, PurchaseSubscriptionWithBalance(2003, plan.Id))
	assert.Equal(t, 8500, getMoziaSourceBalance(t, 2003, MoziaWalletSourceGift))
	assert.Equal(t, 500, getMoziaSourceBalance(t, 2003, MoziaWalletSourcePaid))
	assert.Equal(t, 9000, getMoziaUserQuota(t, 2003))

	history, err := GetMoziaWalletHistory(2003, 0, 10)
	require.NoError(t, err)
	var subPurchaseTotal int
	for _, item := range history.Items {
		if item.EventType == MoziaWalletEventSubscriptionPurchase {
			subPurchaseTotal += -item.Delta
		}
	}
	assert.Equal(t, 5000, subPurchaseTotal)
}

func TestMigrateMoziaLegacyWalletToGiftIdempotency(t *testing.T) {
	truncateTables(t)

	// User 3001 has 100 gift + 50 paid + 250 legacy (= 400 total) and an in-flight reserved legacy_quota.
	seedMoziaWalletUser(t, 3001, 370)
	require.NoError(t, DB.Create(&MoziaWalletBalance{UserId: 3001, Source: MoziaWalletSourceGift, Balance: 100}).Error)
	require.NoError(t, DB.Create(&MoziaWalletBalance{UserId: 3001, Source: MoziaWalletSourcePaid, Balance: 50}).Error)
	require.NoError(t, DB.Create(&MoziaWalletBalance{UserId: 3001, Source: "legacy", Balance: 250}).Error)
	require.NoError(t, DB.Create(&MoziaWalletReservation{
		RequestId:        "req-inflight-legacy",
		UserId:           3001,
		ModelName:        "gpt-4o-mini",
		Status:           MoziaWalletReservationReserved,
		PreConsumedQuota: 30,
		ActualQuota:      30,
		LegacyQuota:      30,
		ConsumeOrder:     MoziaQuotaPolicyConsumeGiftFirst,
	}).Error)
	require.NoError(t, DB.Create(&MoziaModelQuotaPolicy{
		ModelPattern:   "legacy-only-policy",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: "legacy",
		ConsumeOrder:   MoziaQuotaPolicyConsumeGiftFirst,
		Enabled:        true,
	}).Error)

	// Run migration twice to prove idempotency.
	require.NoError(t, MigrateMoziaLegacyWalletToGift())
	require.NoError(t, MigrateMoziaLegacyWalletToGift())

	var legacyBalances int64
	require.NoError(t, DB.Model(&MoziaWalletBalance{}).Where("source = ?", "legacy").Count(&legacyBalances).Error)
	assert.Zero(t, legacyBalances)

	view, err := GetMoziaWalletView(3001)
	require.NoError(t, err)
	assert.Equal(t, 350, view.Sources[MoziaWalletSourceGift])
	assert.Equal(t, 50, view.Sources[MoziaWalletSourcePaid])
	assert.Equal(t, 400, view.Total)
	_, hasLegacy := view.Sources["legacy"]
	assert.False(t, hasLegacy)

	// Refunding the pre-migration in-flight reservation refunds cleanly into gift without creating a legacy row.
	require.NoError(t, RefundMoziaWalletReservation("req-inflight-legacy", 3001))
	assert.Equal(t, 380, getMoziaSourceBalance(t, 3001, MoziaWalletSourceGift))
	assert.Equal(t, 400, getMoziaUserQuota(t, 3001))
	require.NoError(t, DB.Model(&MoziaWalletBalance{}).Where("source = ?", "legacy").Count(&legacyBalances).Error)
	assert.Zero(t, legacyBalances)

	// Policy with "legacy" was normalized to "gift".
	var policy MoziaModelQuotaPolicy
	require.NoError(t, DB.Where("model_pattern = ?", "legacy-only-policy").First(&policy).Error)
	assert.Equal(t, MoziaWalletSourceGift, policy.AllowedSources)

	// Attempting to grant or adjust "legacy" is strictly rejected.
	err = GrantMoziaWalletQuota(MoziaWalletGrantInput{UserId: 3001, Source: "legacy", Amount: 10})
	assert.Error(t, err)
}

type walletSQLRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *walletSQLRecorder) LogMode(gormlogger.LogLevel) gormlogger.Interface { return r }
func (r *walletSQLRecorder) Info(context.Context, string, ...any)             {}
func (r *walletSQLRecorder) Warn(context.Context, string, ...any)             {}
func (r *walletSQLRecorder) Error(context.Context, string, ...any)            {}
func (r *walletSQLRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sqlText, _ := fc()
	r.mu.Lock()
	r.queries = append(r.queries, sqlText)
	r.mu.Unlock()
}

func (r *walletSQLRecorder) reset() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.queries...)
	r.queries = nil
	return out
}

func withWalletSQLRecorder(t *testing.T) *walletSQLRecorder {
	t.Helper()
	recorder := &walletSQLRecorder{}
	prevDB := DB
	DB = DB.Session(&gorm.Session{Logger: recorder})
	t.Cleanup(func() {
		DB = prevDB
	})
	return recorder
}

func TestMoziaWalletHotPathAvoidsLocksAndRedundantScans(t *testing.T) {
	truncateTables(t)
	prevMemCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = prevMemCache
		InvalidateMoziaQuotaPolicyCache()
	})
	InvalidateMoziaQuotaPolicyCache()

	seedMoziaWalletUser(t, 4001, 0)
	require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
		UserId:        4001,
		Source:        MoziaWalletSourcePaid,
		Amount:        1000,
		EventType:     MoziaWalletEventTopUp,
		ReferenceType: "test",
		ReferenceId:   "paid-1000",
	}))
	require.NoError(t, CreateMoziaModelQuotaPolicy(&MoziaModelQuotaPolicy{
		ModelPattern:   "hot-path-model",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: MoziaWalletSourcePaid,
		ConsumeOrder:   MoziaQuotaPolicyConsumePaidFirst,
		Enabled:        true,
	}))
	// Warm policy cache once.
	require.NoError(t, CheckMoziaQuotaPolicyAccess(4001, "hot-path-model"))

	recorder := withWalletSQLRecorder(t)

	// 1. Read/pre-check paths must not take FOR UPDATE locks or write to DB,
	//    must filter unpaid_quota > 0, and must reuse the policy cache.
	view, err := GetMoziaWalletView(4001)
	require.NoError(t, err)
	assert.Equal(t, 1000, view.Sources[MoziaWalletSourcePaid])
	assert.Equal(t, 1000, view.Total)
	require.NoError(t, CheckMoziaQuotaPolicyAccess(4001, "hot-path-model"))
	spendable, err := GetMoziaSpendableQuotaForModel(4001, "hot-path-model")
	require.NoError(t, err)
	assert.Equal(t, 1000, spendable)

	readQueries := recorder.reset()
	require.NotEmpty(t, readQueries)
	for _, q := range readQueries {
		upper := strings.ToUpper(q)
		assert.NotContains(t, upper, "FOR UPDATE", "read path must not lock rows: %s", q)
		assert.False(t, strings.HasPrefix(upper, "UPDATE "), "read path must not update rows: %s", q)
		assert.False(t, strings.HasPrefix(upper, "INSERT "), "read path must not insert rows: %s", q)
		assert.False(t, strings.HasPrefix(upper, "DELETE "), "read path must not delete rows: %s", q)
		assert.NotContains(t, q, "mozia_model_quota_policies", "policy cache must serve hot reads without querying policies table")
		if strings.Contains(q, "mozia_wallet_reservations") {
			assert.Contains(t, strings.ToLower(q), "unpaid_quota > 0", "unpaid aggregation must filter unpaid_quota > 0: %s", q)
		}
	}

	// 2. Reserve + Settle write paths must filter unpaid_quota > 0 and load
	//    mozia_wallet_balances once per transaction rather than per source.
	require.NoError(t, ReserveMoziaWalletQuota("req-hot-1", 4001, "hot-path-model", 300))
	reserveQueries := recorder.reset()
	balanceSelects := 0
	for _, q := range reserveQueries {
		upper := strings.ToUpper(q)
		if strings.HasPrefix(upper, "SELECT ") && strings.Contains(q, "mozia_wallet_balances") {
			balanceSelects++
		}
		if strings.Contains(strings.ToLower(q), "sum(unpaid_quota)") {
			assert.Contains(t, strings.ToLower(q), "unpaid_quota > 0", "reserve unpaid check must filter unpaid_quota > 0: %s", q)
		}
		assert.NotContains(t, q, "mozia_model_quota_policies", "reserve must reuse cached policy")
	}
	assert.Equal(t, 1, balanceSelects, "reserve should batch-load mozia_wallet_balances in a single SELECT")

	require.NoError(t, SettleMoziaWalletReservation("req-hot-1", 4001, "hot-path-model", 200))
	settleQueries := recorder.reset()
	settleBalanceSelects := 0
	for _, q := range settleQueries {
		upper := strings.ToUpper(q)
		if strings.HasPrefix(upper, "SELECT ") && strings.Contains(q, "mozia_wallet_balances") {
			settleBalanceSelects++
		}
	}
	assert.Equal(t, 1, settleBalanceSelects, "settle refund should batch-load mozia_wallet_balances in a single SELECT")
	assert.Equal(t, 800, getMoziaSourceBalance(t, 4001, MoziaWalletSourcePaid))
	assert.Equal(t, 800, getMoziaUserQuota(t, 4001))

	// 3. Untracked users.quota without arrears is reflected accurately on read without writes.
	seedMoziaWalletUser(t, 4002, 250)
	recorder.reset()
	untrackedView, err := GetMoziaWalletView(4002)
	require.NoError(t, err)
	assert.Equal(t, 250, untrackedView.Sources[MoziaWalletSourceGift])
	assert.Equal(t, 250, untrackedView.Total)
	for _, q := range recorder.reset() {
		upper := strings.ToUpper(q)
		assert.False(t, strings.HasPrefix(upper, "INSERT "), "untracked read without arrears must not write: %s", q)
		assert.False(t, strings.HasPrefix(upper, "UPDATE "), "untracked read without arrears must not write: %s", q)
	}
}

func TestHasMoziaWalletTablesCachesPerDatabase(t *testing.T) {
	truncateTables(t)

	// Warm on current test DB.
	require.True(t, HasMoziaWalletTables())
	recorder := withWalletSQLRecorder(t)
	assert.True(t, HasMoziaWalletTables())
	assert.True(t, HasMoziaWalletTables())
	assert.Empty(t, recorder.reset(), "cached HasMoziaWalletTables must emit zero SQL queries")

	// Swapping to a fresh DB without wallet tables must return false until migrated.
	prevDB := DB
	freshDB, err := gorm.Open(sqlite.Open("file:mozia_wallet_tables_cache_test?mode=memory&cache=shared"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlFresh, err := freshDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB = prevDB
		_ = sqlFresh.Close()
	})

	DB = freshDB
	assert.False(t, HasMoziaWalletTables())
	require.NoError(t, freshDB.AutoMigrate(&MoziaWalletBalance{}, &MoziaWalletReservation{}))
	assert.True(t, HasMoziaWalletTables())
}

func TestMoziaQuotaPolicyCacheInvalidatesOnMutations(t *testing.T) {
	truncateTables(t)
	prevMemCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = prevMemCache
		InvalidateMoziaQuotaPolicyCache()
	})
	InvalidateMoziaQuotaPolicyCache()

	seedMoziaWalletUser(t, 4003, 100)
	require.NoError(t, RecordMoziaInitialGiftQuota(4003, 100, "test", "gift-only"))

	// Initially no policy -> allowed.
	require.NoError(t, CheckMoziaQuotaPolicyAccess(4003, "cached-policy-model"))

	// Creating a paid-only policy must immediately invalidate the cache.
	policy := &MoziaModelQuotaPolicy{
		ModelPattern:   "cached-policy-model",
		MatchType:      MoziaQuotaPolicyMatchExact,
		AllowedSources: MoziaWalletSourcePaid,
		ConsumeOrder:   MoziaQuotaPolicyConsumePaidFirst,
		Enabled:        true,
	}
	require.NoError(t, CreateMoziaModelQuotaPolicy(policy))
	err := CheckMoziaQuotaPolicyAccess(4003, "cached-policy-model")
	require.ErrorIs(t, err, ErrMoziaWalletSourceForbidden)

	// Updating policy to allow gift must immediately invalidate the cache.
	policy.AllowedSources = MoziaWalletSourceGift
	require.NoError(t, UpdateMoziaModelQuotaPolicy(policy))
	require.NoError(t, CheckMoziaQuotaPolicyAccess(4003, "cached-policy-model"))

	// Switching back to paid-only, then deleting policy must immediately allow again.
	policy.AllowedSources = MoziaWalletSourcePaid
	require.NoError(t, UpdateMoziaModelQuotaPolicy(policy))
	require.ErrorIs(t, CheckMoziaQuotaPolicyAccess(4003, "cached-policy-model"), ErrMoziaWalletSourceForbidden)

	require.NoError(t, DeleteMoziaModelQuotaPolicy(policy.Id))
	require.NoError(t, CheckMoziaQuotaPolicyAccess(4003, "cached-policy-model"))
}

func TestCompactMoziaWalletHistoryPreservesConsumptionReportAndReceipts(t *testing.T) {
	truncateTables(t)

	const userID = 4101
	seedMoziaWalletUser(t, userID, 0)

	// Anchor around a UTC+8 (Beijing) month boundary:
	// 2026-10-31 16:00:00 UTC == 2026-11-01 00:00:00 CST (exact hour multiple).
	octLastHourCST := time.Date(2026, 10, 31, 15, 30, 0, 0, time.UTC).Unix()
	novStartCST := time.Date(2026, 10, 31, 16, 0, 0, 0, time.UTC).Unix()
	novHour1 := novStartCST + 120 // 2026-11-01 00:02:00 CST
	novHour1Later := novStartCST + 900
	novHour2 := novStartCST + 3600 + 45 // 2026-11-01 01:00:45 CST
	cutoff := novStartCST + 7200        // 2026-11-01 02:00:00 CST (exact hour boundary)
	afterCutoff := cutoff + 300         // 2026-11-01 02:05:00 CST
	novEndCST := novStartCST + 30*86400 - 1

	// Reservations:
	// - 3 old settled (unpaid=0) across Oct CST and Nov CST hours -> MUST compact & delete
	// - 1 old refunded (unpaid=0) -> MUST delete without adding consumption
	// - 1 old in-flight reserved -> MUST keep
	// - 1 old settled with unpaid_quota > 0 -> MUST keep
	// - 1 recent settled (>= cutoff) -> MUST keep
	reservations := []MoziaWalletReservation{
		{
			RequestId: "compact-oct-settled", UserId: userID, ModelName: "gpt-4o",
			Status: MoziaWalletReservationSettled, PreConsumedQuota: 100, ActualQuota: 100,
			GiftQuota: 40, PaidQuota: 60, ConsumeOrder: MoziaQuotaPolicyConsumeGiftFirst,
			CreatedTime: octLastHourCST, UpdatedTime: octLastHourCST,
		},
		{
			RequestId: "compact-nov-h1-a", UserId: userID, ModelName: "gpt-4o",
			Status: MoziaWalletReservationSettled, PreConsumedQuota: 150, ActualQuota: 150,
			GiftQuota: 50, PaidQuota: 70, LegacyQuota: 30, ConsumeOrder: MoziaQuotaPolicyConsumeGiftFirst,
			CreatedTime: novHour1, UpdatedTime: novHour1,
		},
		{
			RequestId: "compact-nov-h1-b", UserId: userID, ModelName: "claude-sonnet",
			Status: MoziaWalletReservationSettled, PreConsumedQuota: 80, ActualQuota: 80,
			PaidQuota: 80, ConsumeOrder: MoziaQuotaPolicyConsumePaidFirst,
			CreatedTime: novHour1Later, UpdatedTime: novHour1Later,
		},
		{
			RequestId: "compact-nov-h2-refunded", UserId: userID, ModelName: "gpt-4o",
			Status: MoziaWalletReservationRefunded, PreConsumedQuota: 0, ActualQuota: 0,
			ConsumeOrder: MoziaQuotaPolicyConsumeGiftFirst,
			CreatedTime:  novHour2, UpdatedTime: novHour2,
		},
		{
			RequestId: "keep-inflight-reserved", UserId: userID, ModelName: "video-gen",
			Status: MoziaWalletReservationReserved, PreConsumedQuota: 200, ActualQuota: 200,
			PaidQuota: 200, ConsumeOrder: MoziaQuotaPolicyConsumePaidFirst,
			CreatedTime: novHour2, UpdatedTime: novHour2,
		},
		{
			RequestId: "keep-unpaid-arrears", UserId: userID, ModelName: "paid-pro",
			Status: MoziaWalletReservationSettled, PreConsumedQuota: 500, ActualQuota: 500,
			PaidQuota: 100, UnpaidQuota: 400, ConsumeOrder: MoziaQuotaPolicyConsumePaidFirst,
			CreatedTime: novHour2, UpdatedTime: novHour2,
		},
		{
			RequestId: "keep-recent-settled", UserId: userID, ModelName: "gpt-4o",
			Status: MoziaWalletReservationSettled, PreConsumedQuota: 90, ActualQuota: 90,
			GiftQuota: 90, ConsumeOrder: MoziaQuotaPolicyConsumeGiftFirst,
			CreatedTime: afterCutoff, UpdatedTime: afterCutoff,
		},
	}
	require.NoError(t, DB.Create(&reservations).Error)

	// Transactions:
	// - Reservation-scoped consume/refund before cutoff (including negative net refund & legacy source) -> MUST compact & delete
	// - Non-reservation receipts (topup, adjust, standalone refund) before cutoff -> MUST keep intact
	// - Reservation-scoped tx after cutoff -> MUST keep intact
	txRows := []MoziaWalletTransaction{
		{
			UserId: userID, Source: MoziaWalletSourcePaid, Delta: 1000, BalanceAfter: 1000,
			EventType: MoziaWalletEventTopUp, ReferenceType: "order", ReferenceId: "ord-1",
			CreatedTime: octLastHourCST - 60,
		},
		{
			UserId: userID, Source: MoziaWalletSourcePaid, Delta: -60, BalanceAfter: 940,
			EventType: MoziaWalletEventConsume, ReferenceType: "reservation", ReferenceId: "compact-oct-settled",
			RequestId: "compact-oct-settled", ModelName: "gpt-4o", CreatedTime: octLastHourCST,
		},
		{
			UserId: userID, Source: MoziaWalletSourcePaid, Delta: -100, BalanceAfter: 840,
			EventType: MoziaWalletEventConsume, ReferenceType: "reservation", ReferenceId: "compact-nov-h1-a",
			RequestId: "compact-nov-h1-a", ModelName: "gpt-4o", CreatedTime: novHour1,
		},
		{
			UserId: userID, Source: MoziaWalletSourcePaid, Delta: 30, BalanceAfter: 870,
			EventType: MoziaWalletEventRefund, ReferenceType: "reservation", ReferenceId: "compact-nov-h1-a",
			RequestId: "compact-nov-h1-a", ModelName: "gpt-4o", CreatedTime: novHour1Later,
		},
		{
			UserId: userID, Source: mozLegacyWalletSource, Delta: -30, BalanceAfter: 0,
			EventType: MoziaWalletEventConsume, ReferenceType: "reservation", ReferenceId: "compact-nov-h1-a",
			RequestId: "compact-nov-h1-a", ModelName: "gpt-4o", CreatedTime: novHour1,
		},
		{
			// Refund of an earlier day's reservation -> negative net report row must stay negative after compaction.
			UserId: userID, Source: MoziaWalletSourcePaid, Delta: 45, BalanceAfter: 915,
			EventType: MoziaWalletEventRefund, ReferenceType: "reservation", ReferenceId: "prior-day-req",
			RequestId: "prior-day-req", ModelName: "claude-sonnet", CreatedTime: novHour2,
		},
		{
			UserId: userID, Source: MoziaWalletSourceGift, Delta: 200, BalanceAfter: 200,
			EventType: MoziaWalletEventAdjust, ReferenceType: "admin_adjust", ReferenceId: "bonus",
			Metadata: `{"public_note":"welcome bonus"}`, CreatedTime: novHour2,
		},
		{
			UserId: userID, Source: MoziaWalletSourceGift, Delta: -90, BalanceAfter: 110,
			EventType: MoziaWalletEventConsume, ReferenceType: "reservation", ReferenceId: "keep-recent-settled",
			RequestId: "keep-recent-settled", ModelName: "gpt-4o", CreatedTime: afterCutoff,
		},
	}
	require.NoError(t, DB.Create(&txRows).Error)

	// Capture exact pre-compaction baselines.
	allTimeBefore, err := GetMoziaWalletConsumption(userID, 0, 0)
	require.NoError(t, err)
	novCSTBefore, err := GetMoziaWalletConsumption(userID, novStartCST, novEndCST)
	require.NoError(t, err)
	reportStart := novStartCST
	reportEnd := afterCutoff + 3600 // spans right across the compaction cutoff!
	reportBefore, err := GetMoziaConsumptionReport(reportStart, reportEnd)
	require.NoError(t, err)
	historyBefore, err := GetMoziaWalletHistory(userID, 0, 20)
	require.NoError(t, err)

	// Pass 1: intentionally capped at 3 rows per table with BatchSize 2 to exercise
	// multi-batch cursor pagination and cross-run rollup upsert accumulation.
	pass1, err := CompactMoziaWalletHistory(context.Background(), MoziaWalletCompactionOptions{
		CutoffTime:    cutoff,
		BatchSize:     2,
		MaxRowsPerRun: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), pass1.ReservationsCompacted)
	assert.Equal(t, int64(3), pass1.TransactionsCompacted)
	assert.True(t, pass1.ReachedRowLimit)

	// Even mid-compaction, raw + rollup reads must stay 100% consistent.
	midAllTime, err := GetMoziaWalletConsumption(userID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, allTimeBefore, midAllTime)

	// Pass 2: finish draining all eligible rows before cutoff.
	pass2, err := CompactMoziaWalletHistory(context.Background(), MoziaWalletCompactionOptions{
		CutoffTime:    cutoff,
		BatchSize:     2,
		MaxRowsPerRun: 100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), pass2.ReservationsCompacted)
	assert.Equal(t, int64(2), pass2.TransactionsCompacted)
	assert.Equal(t, int64(2), pass2.ReservationsSkipped) // in-flight + unpaid arrears
	assert.False(t, pass2.ReachedRowLimit)

	// Pass 3: idempotent no-op.
	pass3, err := CompactMoziaWalletHistory(context.Background(), MoziaWalletCompactionOptions{
		CutoffTime:    cutoff,
		BatchSize:     2,
		MaxRowsPerRun: 100,
	})
	require.NoError(t, err)
	assert.Zero(t, pass3.ReservationsCompacted)
	assert.Zero(t, pass3.TransactionsCompacted)

	// Verify exact remaining raw rows.
	var remainingRes []MoziaWalletReservation
	require.NoError(t, DB.Order("id ASC").Find(&remainingRes).Error)
	remainingReqIDs := make([]string, 0, len(remainingRes))
	for _, r := range remainingRes {
		remainingReqIDs = append(remainingReqIDs, r.RequestId)
	}
	assert.ElementsMatch(t, []string{
		"keep-inflight-reserved",
		"keep-unpaid-arrears",
		"keep-recent-settled",
	}, remainingReqIDs)

	var remainingTx []MoziaWalletTransaction
	require.NoError(t, DB.Order("id ASC").Find(&remainingTx).Error)
	require.Len(t, remainingTx, 3) // topup, adjust, recent reservation consume

	// Verify all read views match pre-compaction baselines to the exact quota unit.
	allTimeAfter, err := GetMoziaWalletConsumption(userID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, allTimeBefore, allTimeAfter)

	novCSTAfter, err := GetMoziaWalletConsumption(userID, novStartCST, novEndCST)
	require.NoError(t, err)
	assert.Equal(t, novCSTBefore, novCSTAfter)

	reportAfter, err := GetMoziaConsumptionReport(reportStart, reportEnd)
	require.NoError(t, err)
	assert.ElementsMatch(t, reportBefore, reportAfter)

	historyAfter, err := GetMoziaWalletHistory(userID, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, historyBefore, historyAfter)
}
