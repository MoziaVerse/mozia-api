package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildPricingDisplayTimeTiers(t *testing.T) {
	const expression = `(weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18))) ? tier("peak", p * 3 + c * 9 + cr * 0.1) : tier("off_peak", p * 1.5 + c * 4.5 + cr * 0.05)`
	const schedule = "周一、周二、周三、周四、周五 09:00–12:00、14:00–18:00（北京时间）"
	for _, tc := range []struct {
		name, expression string
		customerRatio    float64
		prices           []float64
	}{
		{"flash", expression, 1, []float64{3, 9, 0.1, 1.5, 4.5, 0.05}},
		{"customer discount", expression, 0.5, []float64{1.5, 4.5, 0.05, 0.75, 2.25, 0.025}},
		{"zero customer rate", expression, 0, []float64{0, 0, 0, 0, 0, 0}},
		{"versioned reseller projection", "v1:(" + expression + ") * 1.2", 0.5, []float64{1.8, 5.4, 0.06, 0.9, 2.7, 0.03}},
		{"pro", strings.NewReplacer("p * 3", "p * 9", "c * 9", "c * 27", "cr * 0.1", "cr * 0.3", "p * 1.5", "p * 4.5", "c * 4.5", "c * 13.5", "cr * 0.05", "cr * 0.15").Replace(expression), 1, []float64{9, 27, 0.3, 4.5, 13.5, 0.15}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			display := BuildPricingDisplay(Pricing{
				ModelName: "time-pricing-display-test", BillingMode: billing_setting.BillingModeTieredExpr,
				BillingExpr: tc.expression,
			}, tc.customerRatio)
			require.Len(t, display.Items, 6)
			keys := []string{"input", "output", "cache_read"}
			for i, item := range display.Items {
				require.NotNil(t, item.OurAmountUSD)
				assert.InDelta(t, tc.prices[i], *item.OurAmountUSD, 1e-10)
				assert.Equal(t, "million_tokens", item.Unit)
				assert.Contains(t, item.Key, "token:"+keys[i%3]+":time_tier=")
				if i < 3 {
					assert.Contains(t, item.Item, "高峰")
					assert.Equal(t, schedule, item.Condition)
				} else {
					assert.Contains(t, item.Item, "空闲")
					assert.Equal(t, "除「"+schedule+"」以外的时段", item.Condition)
				}
				assert.Equal(t, "按结算时所在时段计费", item.Note)
			}
		})
	}
}

// A known time window and its complement are mutually exclusive. An unknown
// term in one window must not erase the other window's independently known rate.
func TestBuildPricingDisplayPartialTimeTiers(t *testing.T) {
	const day = "周一、周二、周三、周四、周五、周六、周日 00:00–12:00（北京时间）"
	const other = "除「" + day + "」以外的时段"
	type wantRow struct {
		key, unit, condition string
		rate                 float64
	}
	morningRate := wantRow{"token:input:time_tier=0", "million_tokens", day, 3}
	eveningRate := wantRow{"token:input:time_tier=1", "million_tokens", other, 1}
	unknownMorning := wantRow{"dynamic:time_tier=0", "dynamic", day, 0}
	for _, tc := range []struct {
		name, morning, evening string
		want                   []wantRow
	}{
		{"cross product", "p * c", "p * 1", []wantRow{unknownMorning, eveningRate}},
		{"independent known term", "p * 3 + 1", "p * 1", []wantRow{morningRate, {"partial:time_tier=0", "dynamic", day, 0}, eveningRate}},
		{"unknown usage", "len * 3", "p * 1", []wantRow{unknownMorning, eveningRate}},
		{"negative rate", "p * -3", "p * 1", []wantRow{unknownMorning, eveningRate}},
		{"unknown evening rate", "p * 3", `param("price") * p`, []wantRow{morningRate, {"dynamic:time_tier=1", "dynamic", other, 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expr := `hour("Asia/Shanghai") < 12 ? tier("peak", ` + tc.morning + `) : tier("off_peak", ` + tc.evening + `)`
			rows := BuildPricingDisplay(Pricing{ModelName: "time-pricing-display-test", BillingMode: billing_setting.BillingModeTieredExpr, BillingExpr: expr}, 1).Items
			require.Len(t, rows, len(tc.want))
			for i, want := range tc.want {
				got := rows[i]
				assert.Equal(t, want.key, got.Key)
				assert.Equal(t, want.condition, got.Condition)
				assert.Equal(t, want.unit, got.Unit)
				if want.unit == "dynamic" {
					assert.Nil(t, got.OurAmountUSD)
					assert.Nil(t, got.OfficialAmountUSD)
					assert.Contains(t, got.Item+got.Note, "待确认")
				} else {
					require.NotNil(t, got.OurAmountUSD)
					assert.InDelta(t, want.rate, *got.OurAmountUSD, 1e-10)
				}
			}
		})
	}
}

// If the predicate itself or a global modifier is unsupported, no rate can
// be assigned to a reliable window. The entire quote must remain amountless.
func TestBuildPricingDisplayRetainsDynamicForUnsupportedExpressions(t *testing.T) {
	for _, expression := range []string{
		`hour("Asia/Shanghai") < 12 ? tier("peak", p * 3) : tier("off_peak", p * 1)|||when(header("x-fast") has "yes") * 2`,
		`minute("Asia/Shanghai") < 30 ? tier("peak", p * 3) : tier("off_peak", p * 1)`,
		`hour("UTC") < 12 && weekday("Asia/Shanghai") == 1 ? tier("peak", p * 3) : tier("off_peak", p * 1)`,
		`hour("invalid/timezone") < 12 ? tier("peak", p * 3) : tier("off_peak", p * 1)`,
	} {
		t.Run(expression, func(t *testing.T) {
			display := BuildPricingDisplay(Pricing{
				ModelName: "dynamic-pricing-display-test", BillingMode: billing_setting.BillingModeTieredExpr,
				BillingExpr: expression,
			}, 1)
			require.Len(t, display.Items, 1)
			assert.Equal(t, "dynamic", display.Items[0].Key)
			assert.Nil(t, display.Items[0].OurAmountUSD)
		})
	}
}
