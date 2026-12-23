package model

import (
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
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
	encoded, err := common.Marshal(d)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "ceil(")
	assert.NotContains(t, string(encoded), "billing_expr")
	d.UseLegacyPlanSummary()
	require.Empty(t, d.Plans)
	require.Len(t, d.Items, 1)
	assert.Nil(t, d.Items[0].OurAmountUSD)
	assert.Contains(t, d.Items[0].Note, "按本次总费用较低")
}

func TestBuildPricingDisplayLegacyPersonalOffer(t *testing.T) {
	prices, ratios := ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
	oldRate, oldQuota := operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() {
		operation_setting.USDExchangeRate, common.QuotaPerUnit = oldRate, oldQuota
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
	})
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 1, 500000
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"legacy-call":1}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"legacy-input":3}`))
	r := MoziaResolvedCustomerPricing{Mode: MoziaPriceBookItemModeCustomExpr, CustomCurrency: "CNY", HasOverride: true, OverrideDiscount: 0.5}
	for _, tc := range []struct {
		contract, unit string
		want           float64
	}{
		{`tier("contract", fixed(0.9))`, "request", 0.5},
		{`tier("contract", fixed(0.25))`, "request", 0.25},
		{`tier("contract", fixed(0.9)) * image_count`, "image", 0.5},
	} {
		p := Pricing{ModelName: "legacy-call", QuotaType: 1, ModelPrice: 1}
		if tc.unit == "image" {
			p.SupportedEndpointTypes = []constant.EndpointType{constant.EndpointTypeImageGeneration}
		}
		r.CustomExpr = tc.contract
		d := p.CustomerPricingDisplayByGroup(map[string]float64{"standard": 1}, 1, func(string) MoziaResolvedCustomerPricing { return r })
		require.Empty(t, d.Plans)
		require.Len(t, d.Items, 1)
		require.NotNil(t, d.Items[0].OurAmountUSD)
		assert.Equal(t, tc.unit, d.Items[0].Unit)
		assert.InDelta(t, tc.want, *d.Items[0].OurAmountUSD, 1e-9)
	}
	r.CustomExpr = `tier("contract", p * 2 + c * 10)`
	d := BuildPricingDisplayWithResolved(Pricing{ModelName: "legacy-input", ModelRatio: 3}, 0.8, r)
	require.Len(t, d.Plans, 2)
	require.NotEmpty(t, d.Plans[1].Items)
	input := d.Plans[1].Items[0]
	assert.Equal(t, "token:input", input.Key)
	require.NotNil(t, input.OurAmountUSD)
	assert.InDelta(t, 2.4, *input.OurAmountUSD, 1e-9)
}

func TestBuildPricingDisplayOnlyEligibleTaskOffers(t *testing.T) {
	r := MoziaResolvedCustomerPricing{Mode: MoziaPriceBookItemModeCustomExpr, CustomCurrency: "CNY", CustomExpr: `tier("contract", u("seconds") * 2)`, HasOverride: true, OverrideDiscount: 0.5}
	p := Pricing{taskPricing: true, BillingMode: billing_setting.BillingModeTieredExpr, BillingUsageSchema: map[string]jsplugin.UsageFieldSchema{"seconds": {Type: "number", Unit: "second"}}}
	for _, base := range []string{"", `tier("call", fixed(1))`, `tier("chat", p * 0.2)`} {
		p.BillingExpr = base
		d := BuildPricingDisplayWithResolved(p, 1, r)
		require.Empty(t, d.Plans)
		require.Len(t, d.Items, 1)
		assert.Equal(t, "second", d.Items[0].Unit)
	}
	p.BillingExpr = `tier("base", u("seconds") * 3)`
	d := BuildPricingDisplayWithResolved(p, 1, r)
	require.Len(t, d.Plans, 2)
	r.CustomExpr = `tier("contract", u("unknown") * 0.5)`
	d = BuildPricingDisplayWithResolved(p, 1, r)
	require.Empty(t, d.Plans)
	require.Len(t, d.Items, 1)
	assert.Equal(t, "dynamic", d.Items[0].Unit)
}

func TestBuildPricingDisplayUsesCurrentAccountAndActiveDiscount(t *testing.T) {
	const m = "pricebook-switch-test"
	def := &MoziaPriceBookCacheEntry{Book: MoziaPriceBook{Id: 1, Enabled: true, IsDefault: true, DefaultOfficialDiscount: 0.8}}
	snap := emptyMoziaPriceBookSnapshot()
	snap.DefaultBook = def
	snap.BooksByID[2] = &MoziaPriceBookCacheEntry{
		Book: MoziaPriceBook{Id: 2, Enabled: true, DefaultOfficialDiscount: 0.3},
		ItemsByKey: map[MoziaPriceBookItemKey]MoziaPriceBookItem{
			{ModelName: m}: {Mode: MoziaPriceBookItemModeCustomExpr, Currency: "CNY", CustomExpr: `tier("base", ceil(u("seconds"))*0.9 + max(0,u("input_images")-5)*0.2)`},
		},
	}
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
