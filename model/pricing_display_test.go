package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildPricingDisplayShowsFixedAndTokenOfficialPrices(t *testing.T) {
	originalOfficial, err := common.Marshal(billing_setting.GetOfficialPricingCopy())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
			"official_pricing": string(originalOfficial),
		}))
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
		"official_pricing": `{
			"fixed-model": {
				"currency": "USD",
				"billing_expr": "tier(\"request\", fixed(0.6))",
				"source_url": "https://example.com/pricing",
				"verified_at": "2026-12-03"
			},
			"token-model": {
				"currency": "USD",
				"billing_expr": "tier(\"base\", p * 8 + c * 24 + cr * 2)",
				"source_url": "https://example.com/pricing",
				"verified_at": "2026-12-03"
			}
		}`,
	}))

	display := BuildPricingDisplay(Pricing{
		ModelName:  "fixed-model",
		QuotaType:  1,
		ModelPrice: 0.462,
	}, 0.5)

	require.Equal(t, PricingDisplayVersion, display.Version)
	require.NotNil(t, display.Official)
	assert.Equal(t, `tier("request", fixed(0.6))`, display.Official.BillingExpr)
	require.Len(t, display.Items, 1)
	assert.Equal(t, "task:request", display.Items[0].Key)
	assert.InDelta(t, 0.231, *display.Items[0].OurAmountUSD, 0.000001)
	assert.InDelta(t, 0.6, *display.Items[0].OfficialAmountUSD, 0.000001)

	cacheRatio := 0.25
	tokenDisplay := BuildPricingDisplay(Pricing{
		ModelName:       "token-model",
		QuotaType:       0,
		ModelRatio:      2,
		CompletionRatio: 3,
		CacheRatio:      &cacheRatio,
	}, 1)
	require.Len(t, tokenDisplay.Items, 3)
	assert.Equal(t, "token:input", tokenDisplay.Items[0].Key)
	assert.InDelta(t, 4, *tokenDisplay.Items[0].OurAmountUSD, 0.000001)
	assert.InDelta(t, 8, *tokenDisplay.Items[0].OfficialAmountUSD, 0.000001)
	assert.Equal(t, "token:output", tokenDisplay.Items[1].Key)
	assert.InDelta(t, 12, *tokenDisplay.Items[1].OurAmountUSD, 0.000001)
	assert.InDelta(t, 24, *tokenDisplay.Items[1].OfficialAmountUSD, 0.000001)
	assert.Equal(t, "token:cache_read", tokenDisplay.Items[2].Key)
	assert.InDelta(t, 1, *tokenDisplay.Items[2].OurAmountUSD, 0.000001)
	assert.InDelta(t, 2, *tokenDisplay.Items[2].OfficialAmountUSD, 0.000001)
}

func TestBuildPricingDisplayContextTiersAndTaskUsage(t *testing.T) {
	originalOfficial, err := common.Marshal(billing_setting.GetOfficialPricingCopy())
	require.NoError(t, err)
	originalRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7.2
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = originalRate
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
			"official_pricing": string(originalOfficial),
		}))
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
		"official_pricing": `{
			"claude-sonnet": {
				"currency": "USD",
				"billing_expr": "len <= 200000 ? tier(\"standard\", p * 3 + c * 15 + cr * 0.3) : tier(\"long_context\", p * 6 + c * 22.5 + cr * 0.6)",
				"source_url": "https://anthropic.com/pricing",
				"verified_at": "2026-12-03"
			},
			"video-pro": {
				"currency": "CNY",
				"billing_expr": "u(\"resolution\") == \"1080p\" ? tier(\"1080p\", u(\"seconds\") * 7.2) : tier(\"720p\", u(\"seconds\") * 3.6)",
				"source_url": "https://provider.example/video",
				"verified_at": "2026-12-03"
			}
		}`,
	}))

	// Context-length tiered pricing (platform is 50% of official, even with different tier names)
	claude := Pricing{
		ModelName:   "claude-sonnet",
		BillingMode: billing_setting.BillingModeTieredExpr,
		BillingExpr: `len <= 200000 ? tier("short", p * 1.5 + c * 7.5 + cr * 0.15) : tier("long", p * 3 + c * 11.25 + cr * 0.3)`,
	}
	display := BuildPricingDisplay(claude, 1)
	require.Len(t, display.Items, 6)
	assert.Equal(t, "token:input:len<=200000", display.Items[0].Key)
	assert.InDelta(t, 1.5, *display.Items[0].OurAmountUSD, 1e-6)
	assert.InDelta(t, 3.0, *display.Items[0].OfficialAmountUSD, 1e-6)
	assert.Equal(t, "token:output:len>200000", display.Items[4].Key)
	assert.InDelta(t, 11.25, *display.Items[4].OurAmountUSD, 1e-6)
	assert.InDelta(t, 22.5, *display.Items[4].OfficialAmountUSD, 1e-6)

	ref, baseRate := pricingOfficialDiscount(claude)
	require.NotNil(t, ref)
	assert.True(t, ref.Editable)
	assert.Equal(t, "0.5", ref.BaseMin)
	assert.InDelta(t, 0.5, baseRate, 1e-6)

	// Task usage expression with CNY official pricing (¥7.2 = $1.0, ¥3.6 = $0.5; platform is 80%)
	video := Pricing{
		ModelName:   "video-pro",
		BillingMode: billing_setting.BillingModeTieredExpr,
		BillingExpr: `u("resolution") == "1080p" ? tier("1080p", u("seconds") * 0.8) : tier("720p", u("seconds") * 0.4)`,
	}
	videoDisplay := BuildPricingDisplay(video, 1)
	require.Len(t, videoDisplay.Items, 2)
	assert.Equal(t, "task:usage:seconds:resolution=1080p", videoDisplay.Items[0].Key)
	assert.Equal(t, "second", videoDisplay.Items[0].Unit)
	assert.InDelta(t, 0.8, *videoDisplay.Items[0].OurAmountUSD, 1e-6)
	assert.InDelta(t, 1.0, *videoDisplay.Items[0].OfficialAmountUSD, 1e-6)
	assert.Equal(t, "task:usage:seconds:default", videoDisplay.Items[1].Key)
	assert.InDelta(t, 0.4, *videoDisplay.Items[1].OurAmountUSD, 1e-6)
	assert.InDelta(t, 0.5, *videoDisplay.Items[1].OfficialAmountUSD, 1e-6)

	videoRef, _ := pricingOfficialDiscount(video)
	require.NotNil(t, videoRef)
	assert.True(t, videoRef.Editable)
	assert.Equal(t, "0.8", videoRef.BaseMin)
}

func TestBuildPricingDisplayUsesTaskUsageDescriptions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		field      string
		schema     jsplugin.UsageFieldSchema
		expression string
		wantLabel  string
		wantUnit   string
		wantAmount float64
	}{
		{
			name:  "image uses plugin description",
			field: "images_above_1_5k",
			schema: jsplugin.UsageFieldSchema{
				Type:        "number",
				Unit:        "count",
				Description: jsplugin.LocalizedText{"en": "Image generation unit price", "zh": "图片生成单价"},
			},
			expression: `tier("base", u("images_above_1_5k") * 0.5)`,
			wantLabel:  "图片生成单价",
			wantUnit:   "image",
			wantAmount: 0.25,
		},
		{
			name:  "video uses plugin description for a known usage field",
			field: "seconds",
			schema: jsplugin.UsageFieldSchema{
				Type:        "number",
				Unit:        "second",
				Description: jsplugin.LocalizedText{"zh-CN": "视频生成单价"},
			},
			expression: `tier("base", u("seconds") * 0.8)`,
			wantLabel:  "视频生成单价",
			wantUnit:   "second",
			wantAmount: 0.4,
		},
		{
			name:       "legacy schema without description keeps default label",
			field:      "seconds",
			schema:     jsplugin.UsageFieldSchema{Type: "number", Unit: "second"},
			expression: `tier("base", u("seconds") * 0.8)`,
			wantLabel:  "视频时长",
			wantUnit:   "second",
			wantAmount: 0.4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			display := BuildPricingDisplay(Pricing{
				BillingMode:        billing_setting.BillingModeTieredExpr,
				BillingExpr:        tc.expression,
				BillingUsageSchema: map[string]jsplugin.UsageFieldSchema{tc.field: tc.schema},
			}, 0.5)
			require.Len(t, display.Items, 1)
			item := display.Items[0]
			assert.Equal(t, "task:usage:"+tc.field, item.Key)
			assert.Equal(t, tc.wantLabel, item.Item)
			assert.Equal(t, tc.wantUnit, item.Unit)
			require.NotNil(t, item.OurAmountUSD)
			assert.InDelta(t, tc.wantAmount, *item.OurAmountUSD, 1e-6)
		})
	}
}

func TestBuildPricingDisplayTaskSecondsRounding(t *testing.T) {
	t.Run("simple rounded rate", func(t *testing.T) {
		display := BuildPricingDisplay(Pricing{
			BillingMode: billing_setting.BillingModeTieredExpr,
			BillingExpr: `ceil(u("seconds")) * 0.5`,
		}, 1)
		require.Len(t, display.Items, 1)
		item := display.Items[0]
		assert.Equal(t, "second", item.Unit)
		assert.Contains(t, item.Note, "不足一秒的部分按一秒计")
		require.NotNil(t, item.OurAmountUSD)
		assert.InDelta(t, 0.5, *item.OurAmountUSD, 1e-9)
	})

	t.Run("rounded and measured seconds are separate charges", func(t *testing.T) {
		expression := `tier("base", u("seconds") * 0.25 + ceil(u("seconds")) * 0.5)`
		display := BuildPricingDisplay(Pricing{
			BillingMode: billing_setting.BillingModeTieredExpr,
			BillingExpr: expression,
		}, 1)
		require.Len(t, display.Items, 2)
		measured, rounded := display.Items[0], display.Items[1]
		assert.NotEqual(t, measured.Key, rounded.Key)
		assert.Equal(t, "second", measured.Unit)
		assert.Equal(t, "second", rounded.Unit)
		assert.Empty(t, measured.Note)
		assert.Contains(t, rounded.Note, "不足一秒的部分按一秒计")
		require.NotNil(t, measured.OurAmountUSD)
		require.NotNil(t, rounded.OurAmountUSD)
		assert.InDelta(t, 0.25, *measured.OurAmountUSD, 1e-9)
		assert.InDelta(t, 0.5, *rounded.OurAmountUSD, 1e-9)

		cost, _, err := billingexpr.RunExprWithRequest(expression, billingexpr.TokenParams{}, billingexpr.RequestInput{
			Usage: map[string]any{"seconds": 8.2},
		})
		require.NoError(t, err)
		assert.InDelta(t, 6.55, cost, 1e-9) // 8.2 × 0.25 + 9 × 0.5

		attachOfficialItemsFromExpr(display.Items, `tier("base", u("seconds") * 0.4)`, 1, nil)
		require.NotNil(t, display.Items[0].OfficialAmountUSD)
		assert.InDelta(t, 0.4, *display.Items[0].OfficialAmountUSD, 1e-9)
		assert.Nil(t, display.Items[1].OfficialAmountUSD)
	})

	t.Run("resolution tiers use a plugin duration field", func(t *testing.T) {
		display := BuildPricingDisplay(Pricing{
			BillingMode: billing_setting.BillingModeTieredExpr,
			BillingExpr: `u("resolution") == "1080p" ? tier("1080p", 0.8 * ceil(u("clip_length"))) : tier("720p", ceil(u("clip_length")) * 0.4)`,
			BillingUsageSchema: map[string]jsplugin.UsageFieldSchema{
				"clip_length": {Type: "number", Unit: "second"},
			},
		}, 1)
		require.Len(t, display.Items, 2)
		assert.Equal(t, "resolution = 1080p", display.Items[0].Condition)
		assert.Equal(t, "其他参数", display.Items[1].Condition)
		for _, item := range display.Items {
			assert.Equal(t, "second", item.Unit)
			assert.Contains(t, item.Note, "不足一秒的部分按一秒计")
			require.NotNil(t, item.OurAmountUSD)
		}
		assert.InDelta(t, 0.8, *display.Items[0].OurAmountUSD, 1e-9)
		assert.InDelta(t, 0.4, *display.Items[1].OurAmountUSD, 1e-9)
	})

	for _, expression := range []string{
		`tier("base", ceil(u("seconds") * 0.5))`,
		`tier("base", ceil(u("credits")) * 0.5)`,
		`tier("base", ceil(u("seconds")) * 0.5 + max(0, u("input_images") - 5) * 0.2)`,
	} {
		t.Run(expression, func(t *testing.T) {
			display := BuildPricingDisplay(Pricing{
				BillingMode: billing_setting.BillingModeTieredExpr,
				BillingExpr: expression,
			}, 1)
			require.Len(t, display.Items, 1)
			assert.Equal(t, "dynamic", display.Items[0].Unit)
			assert.Nil(t, display.Items[0].OurAmountUSD)
		})
	}
}

func TestOfficialPriceToUSDUsesConfiguredExchangeRate(t *testing.T) {
	originalRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7.2
	t.Cleanup(func() { operation_setting.USDExchangeRate = originalRate })

	amount, ok := officialPriceToUSD(7.2, "CNY")
	require.True(t, ok)
	assert.InDelta(t, 1, amount, 0.000001)
}

func TestPricingOfficialDiscountRequiresOneUniformCompleteRate(t *testing.T) {
	originalOfficial, err := common.Marshal(billing_setting.GetOfficialPricingCopy())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
			"official_pricing": string(originalOfficial),
		}))
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
		"official_pricing": `{
			"discount-model": {
				"currency":"USD",
				"billing_expr":"tier(\"base\", p * 2 + c * 4)",
				"source_url":"https://example.com/pricing",
				"verified_at":"2026-12-03"
			}
		}`,
	}))
	pricing := Pricing{ModelName: "discount-model", QuotaType: 0, ModelRatio: 0.5, CompletionRatio: 2}

	reference, baseRate := pricingOfficialDiscount(pricing)
	require.NotNil(t, reference)
	assert.True(t, reference.Editable)
	assert.Equal(t, "0.5", reference.BaseMin)
	assert.InDelta(t, 0.5, baseRate, 0.000001)
	multiplier, err := resellerMultiplierFromOfficialDiscount(pricing, "0.75")
	require.NoError(t, err)
	assert.Equal(t, int64(1_500_000), multiplier)
	_, err = resellerMultiplierFromOfficialDiscount(pricing, "7.5")
	assert.ErrorIs(t, err, ErrInvalidResellerPriceRule)

	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
		"official_pricing": `{
			"discount-model": {
				"currency":"USD",
				"billing_expr":"tier(\"base\", p * 2 + c * 5)",
				"source_url":"https://example.com/pricing",
				"verified_at":"2026-12-03"
			}
		}`,
	}))
	reference, _ = pricingOfficialDiscount(pricing)
	assert.False(t, reference.Editable)
}

func TestPreviewBillingExpressionValidatesAndCompares(t *testing.T) {
	originalRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7.2
	t.Cleanup(func() { operation_setting.USDExchangeRate = originalRate })

	preview := PreviewBillingExpression(BillingExprPreviewRequest{
		ModelName:       "custom-cost",
		BillingExpr:     `tier("base", p * 7.2 + c * 36)`,
		Currency:        "CNY",
		CompareTarget:   "expr",
		CompareExpr:     `tier("base", p * 2 + c * 10)`,
		CompareCurrency: "USD",
	})
	require.True(t, preview.Valid)
	assert.False(t, preview.IsDynamicFallback)
	require.Len(t, preview.Items, 2)
	assert.InDelta(t, 1.0, *preview.Items[0].OurAmountUSD, 1e-6)
	assert.InDelta(t, 5.0, *preview.Items[1].OurAmountUSD, 1e-6)
	require.NotNil(t, preview.Comparison)
	assert.True(t, preview.Comparison.Matched)
	assert.True(t, preview.Comparison.Uniform)
	assert.Equal(t, "0.5", preview.Comparison.MinDiscount)

	invalid := PreviewBillingExpression(BillingExprPreviewRequest{
		BillingExpr: "p *",
		Currency:    "USD",
	})
	assert.False(t, invalid.Valid)
	assert.NotEmpty(t, invalid.Error)
}
