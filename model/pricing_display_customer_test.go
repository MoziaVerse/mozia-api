package model

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildPricingDisplayWholeOrderInsteadOfCheapestLines(t *testing.T) {
	const base = `tier("base", ceil(u("seconds")) * 1.5)`
	const contract = `tier("base", ceil(u("seconds")) * 0.9 + max(0, u("input_images") - 5) * 0.2)`
	old := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 1
	t.Cleanup(func() { operation_setting.USDExchangeRate = old })
	p := Pricing{ModelName: "whole-order-test", BillingMode: billing_setting.BillingModeTieredExpr, BillingExpr: base}
	r := MoziaResolvedCustomerPricing{Mode: MoziaPriceBookItemModeCustomExpr, CustomExpr: contract, CustomCurrency: "CNY", HasOverride: true, OverrideDiscount: 0.7}
	d := BuildPricingDisplayWithResolved(p, 1, r)
	require.Empty(t, d.Items)
	require.Len(t, d.Plans, 2)
	require.Len(t, d.Plans[0].Items, 2)
	require.Len(t, d.Plans[1].Items, 1)
	seconds, images, personal := d.Plans[0].Items[0], d.Plans[0].Items[1], d.Plans[1].Items[0]
	require.NotNil(t, seconds.OurAmountUSD)
	require.NotNil(t, images.OurAmountUSD)
	require.NotNil(t, personal.OurAmountUSD)
	require.NotNil(t, images.FreeCount)
	assert.Equal(t, 5, *images.FreeCount)
	assert.Equal(t, "second", seconds.Unit)
	assert.Equal(t, "image", images.Unit)
	assert.Equal(t, "second", personal.Unit)
	for _, tc := range []struct{ images, contractCost, personalCost, winner float64 }{{7, 5.8, 6.3, 5.8}, {10, 6.4, 6.3, 6.3}} {
		in := billingexpr.RequestInput{Usage: map[string]any{"seconds": 5.1, "input_images": tc.images}}
		c, _, err := billingexpr.RunExprWithRequest(contract, billingexpr.TokenParams{}, in)
		require.NoError(t, err)
		b, _, err := billingexpr.RunExprWithRequest(base, billingexpr.TokenParams{}, in)
		require.NoError(t, err)
		contractDisplay := 6*(*seconds.OurAmountUSD) + math.Max(0, tc.images-float64(*images.FreeCount))*(*images.OurAmountUSD)
		personalDisplay := 6 * (*personal.OurAmountUSD)
		assert.InDelta(t, tc.contractCost, contractDisplay, 1e-8)
		assert.InDelta(t, tc.personalCost, personalDisplay, 1e-8)
		assert.InDelta(t, c, contractDisplay, 1e-8)
		assert.InDelta(t, b*0.7, personalDisplay, 1e-8)
		assert.InDelta(t, tc.winner, math.Min(contractDisplay, personalDisplay), 1e-8)
	}
	encoded, err := json.Marshal(d)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "ceil(")
	assert.NotContains(t, string(encoded), "billing_expr")
	d.UseLegacyPlanSummary()
	require.Empty(t, d.Plans)
	require.Len(t, d.Items, 1)
	assert.Nil(t, d.Items[0].OurAmountUSD)
	assert.Contains(t, d.Items[0].Note, "按本次总费用较低")
}

func TestBuildPricingDisplayUsesCurrentAccountAndActiveDiscount(t *testing.T) {
	const m = "pricebook-switch-test"
	def := &MoziaPriceBookCacheEntry{Book: MoziaPriceBook{Id: 1, Enabled: true, IsDefault: true, DefaultOfficialDiscount: 0.8}}
	snap := emptyMoziaPriceBookSnapshot()
	snap.DefaultBook = def
	snap.BooksByID[2] = &MoziaPriceBookCacheEntry{Book: MoziaPriceBook{Id: 2, Enabled: true, DefaultOfficialDiscount: 0.3}, ItemsByModel: map[string]MoziaPriceBookItem{m: {Mode: MoziaPriceBookItemModeCustomExpr, Currency: "CNY", CustomExpr: `tier("base", ceil(u("seconds"))*0.9 + max(0,u("input_images")-5)*0.2)`}}}
	snap.UserBindings[2] = 2
	snap.UserOverrides[3] = map[string][]MoziaUserPriceOverride{m: {{OfficialDiscount: 0.7}}}
	snap.UserOverrides[4] = map[string][]MoziaUserPriceOverride{m: {{OfficialDiscount: 0.7, ExpiresAt: time.Now().Unix() - 1}}}
	old := SetMoziaPriceBookSnapshotForTest(snap)
	t.Cleanup(func() { SetMoziaPriceBookSnapshotForTest(old) })
	rate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 1
	t.Cleanup(func() { operation_setting.USDExchangeRate = rate })
	p := Pricing{ModelName: m, BillingMode: billing_setting.BillingModeTieredExpr, BillingExpr: `tier("base",ceil(u("seconds"))*1.5)`}
	check := func(id int, reseller bool, want float64, lines int) {
		t.Helper()
		d := BuildPricingDisplayWithResolved(p, 1, ResolveMoziaCustomerPricing(id, m, m, reseller))
		require.Len(t, d.Items, lines)
		require.NotNil(t, d.Items[0].OurAmountUSD)
		cost := 6 * (*d.Items[0].OurAmountUSD)
		if lines == 2 {
			require.NotNil(t, d.Items[1].OurAmountUSD)
			cost += 2 * (*d.Items[1].OurAmountUSD)
		}
		assert.InDelta(t, want, cost, 1e-8)
	}
	check(1, true, 9, 1)
	check(1, false, 7.2, 1)
	check(2, false, 5.8, 2)
	check(3, false, 6.3, 1)
	check(4, false, 7.2, 1)
	check(1, false, 7.2, 1)
	// Swap snapshots instead of mutating the published entry.
	disabled := *snap.BooksByID[2]
	disabled.Book.Enabled = false
	changed := *snap
	changed.BooksByID = map[int64]*MoziaPriceBookCacheEntry{2: &disabled}
	SetMoziaPriceBookSnapshotForTest(&changed)
	check(2, false, 7.2, 1)
}

func TestBuildPricingDisplayRejectsAmbiguousPluginAndMissingRatio(t *testing.T) {
	p := Pricing{BillingPluginVariants: []PricingPluginVariant{{BillingMode: billing_setting.BillingModeTieredExpr, BillingExpr: `tier("base",u("seconds")*0.4)`}}}
	r := MoziaResolvedCustomerPricing{OfficialFactor: 1}
	d := BuildPricingDisplayWithResolved(p, 1, r)
	require.Len(t, d.Items, 1)
	require.NotNil(t, d.Items[0].OurAmountUSD)
	assert.InDelta(t, 0.4, *d.Items[0].OurAmountUSD, 1e-8)
	p.BillingPluginVariants = append(p.BillingPluginVariants, PricingPluginVariant{BillingMode: billing_setting.BillingModeTieredExpr, BillingExpr: `tier("base",u("seconds")*0.8)`})
	d = BuildPricingDisplayWithResolved(p, 1, r)
	require.Len(t, d.Items, 1)
	assert.Nil(t, d.Items[0].OurAmountUSD)
	d = BuildPricingDisplayWithResolved(Pricing{missingRatio: true}, 1, r)
	require.Len(t, d.Items, 1)
	assert.Nil(t, d.Items[0].OurAmountUSD)
	d = BuildPricingDisplayWithResolved(Pricing{QuotaType: 1}, 1, r)
	require.Len(t, d.Items, 1)
	require.NotNil(t, d.Items[0].OurAmountUSD)
	assert.Zero(t, *d.Items[0].OurAmountUSD)
}

func TestBuildPricingDisplayDifferentReferenceUnitsStaySeparate(t *testing.T) {
	items := []PricingDisplayItem{pricingAmountItem("task:example-image", "生成图片", "image", "", "", 0.2)}
	items = attachOfficialItemsFromExpr(items, `tier("base",p*2+c*4)`, 1, nil)
	require.Len(t, items, 3)
	assert.Nil(t, items[0].OfficialAmountUSD)
	require.NotNil(t, items[0].OurAmountUSD)
	for _, ref := range items[1:] {
		assert.Equal(t, "million_tokens", ref.Unit)
		assert.Nil(t, ref.OurAmountUSD)
		require.NotNil(t, ref.OfficialAmountUSD)
		assert.Contains(t, ref.Note, "不计入客户费用")
	}
}
