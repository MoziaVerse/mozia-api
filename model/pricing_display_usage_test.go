package model

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/require"
)

// Scale one lets the fixture compare amounts in the expression's own currency.
// The second check always calls the real evaluator with the plugin's numeric representation.
func TestBuildPricingDisplayUsageAcceptance(t *testing.T) {
	const round = `ceil(u("seconds")) * 0.9`
	const combined = `tier("base", ` + round + ` + max(0,u("input_images")-5) * 0.2)`
	cost := func(t *testing.T, expr string, usage map[string]any) float64 {
		t.Helper()
		value, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: usage})
		require.NoError(t, err)
		return value
	}
	t.Run("T01 round quantity not currency", func(t *testing.T) {
		items := extractExprPricingItems(round, 1, nil)
		require.Len(t, items, 1)
		require.Contains(t, items[0].Note, "不足一秒")
		require.Equal(t, "second", items[0].Unit)
		require.NotNil(t, items[0].OurAmountUSD)
		for seconds, want := range map[float64]float64{5: 4.5, 5.1: 5.4} {
			require.InDelta(t, want, math.Ceil(seconds)**items[0].OurAmountUSD, 1e-9)
			require.InDelta(t, want, cost(t, round, map[string]any{"seconds": seconds}), 1e-9)
		}
	})
	t.Run("T02 T03 independently scoped threshold with either multiplication order", func(t *testing.T) {
		for _, tc := range []struct {
			expr   string
			n      int
			rate   float64
			totals map[int]float64
		}{
			{combined, 5, .2, map[int]float64{0: 5.4, 4: 5.4, 5: 5.4, 6: 5.6, 7: 5.8}},
			{`tier("not_a_customer_title", 0.9*ceil(u("seconds")) + 0.3*max(u("input_images")-8,0))`, 8, .3, map[int]float64{8: 5.4, 9: 5.7}},
		} {
			items := extractExprPricingItems(tc.expr, 1, nil)
			require.Len(t, items, 2)
			video, images := items[0], items[1]
			require.Nil(t, video.FreeCount)
			require.Contains(t, video.Note, "不足一秒")
			require.NotNil(t, video.OurAmountUSD)
			require.Equal(t, "输入图片附加费", images.Item)
			require.Equal(t, "image", images.Unit)
			require.Empty(t, images.Note)
			require.NotNil(t, images.FreeCount)
			require.Equal(t, tc.n, *images.FreeCount)
			require.NotNil(t, images.OurAmountUSD)
			require.InDelta(t, tc.rate, *images.OurAmountUSD, 1e-9)
			for n, want := range tc.totals {
				charge := 6**video.OurAmountUSD + float64(max(0, n-*images.FreeCount))**images.OurAmountUSD
				require.InDelta(t, want, charge, 1e-9)
				require.InDelta(t, want, cost(t, tc.expr, map[string]any{"seconds": 5.1, "input_images": float64(n)}), 1e-9)
			}
		}
	})
	t.Run("T04 only selected tier contributes including its addon", func(t *testing.T) {
		expr := `u("resolution") == "480p" ? tier("a",u("seconds")*0.30) : (u("resolution") == "1080p" ? tier("b", u("seconds")*1.20 + max(0,u("input_images")-5)*0.20) : tier("720p",u("seconds")*0.60))`
		items := extractExprPricingItems(expr, .7, nil)
		require.Len(t, items, 4)
		for i, rate := range []float64{.21, .84, .14, .42} {
			require.NotNil(t, items[i].OurAmountUSD)
			require.InDelta(t, rate, *items[i].OurAmountUSD, 1e-9)
		}
		require.Equal(t, "分辨率为 480p", items[0].Condition)
		require.Contains(t, items[1].Condition, "分辨率为 1080p")
		require.Equal(t, items[1].Condition, items[2].Condition)
		require.Equal(t, "其他分辨率", items[3].Condition)
		require.NotNil(t, items[2].FreeCount)
		require.Equal(t, 5, *items[2].FreeCount)
		for resolution, want := range map[string]float64{"480p": .42, "1080p": 1.96, "1440p": .84} {
			require.InDelta(t, want, .7*cost(t, expr, map[string]any{"seconds": float64(2), "resolution": resolution, "input_images": float64(7)}), 1e-9)
		}
		logical := `!(u("resolution") == "480p" || u("resolution") == "1080p") && u("has_audio") == true ? tier("a",u("seconds")*2) : tier("b",u("seconds")*1)`
		rows := extractExprPricingItems(logical, 1, nil)
		require.Len(t, rows, 2)
		require.Contains(t, rows[0].Condition, "分辨率不为 480p 且 分辨率不为 1080p")
		require.Contains(t, rows[1].Condition, "分辨率为 480p 或 分辨率为 1080p")
		require.Contains(t, rows[1].Condition, "或 音频不为 是")
	})
	t.Run("T05 T09 unknowns and invalid thresholds", func(t *testing.T) {
		for _, term := range []string{`u("secret_metric")*0.4`, `ceil(u("seconds")*0.9)`, `max(0,u("input_images")-1.5)*2`} {
			rows := extractExprPricingItems(`tier("base", `+term+` + u("seconds")*0.4)`, 1, nil)
			require.Len(t, rows, 2)
			require.InDelta(t, .4, *rows[0].OurAmountUSD, 1e-9)
			require.Equal(t, "dynamic", rows[1].Unit)
			require.Contains(t, rows[1].Note, "无法完整报价")
			require.Nil(t, rows[1].OurAmountUSD)
			require.NotContains(t, rows[1].Item, "secret_metric")
		}
		for _, expr := range []string{`ceil(u("seconds")*0.4)`, `min(u("seconds")*0.4, 5)`, `u("secret_metric")=="x" ? tier("a",u("seconds")*0.4):tier("b",u("seconds")*0.6)`} {
			require.Empty(t, extractExprPricingItems(expr, 1, nil))
		}
		schema := map[string]jsplugin.UsageFieldSchema{"images_above_1_5k": {Type: "number", Unit: "count", Description: jsplugin.LocalizedText{"zh": "图片生成单价"}}, "images_up_to_1_5k": {Type: "number", Unit: "count", Description: jsplugin.LocalizedText{"zh": "图片生成单价"}}}
		rows := extractExprPricingItems(`u("images_above_1_5k")*0.4+u("images_up_to_1_5k")*0.2`, 1, schema)
		require.Len(t, rows, 2)
		require.NotEqual(t, rows[0].Condition, rows[1].Condition)
		require.Contains(t, rows[0].Condition, "超过 1.5K")
	})
}
