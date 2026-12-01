package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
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
				"source_url": "https://example.com/pricing",
				"verified_at": "2026-08-31",
				"items": {
					"task:request": 0.6
				}
			}
		}`,
	}))

	display := BuildPricingDisplay(Pricing{
		ModelName:  "fixed-model",
		QuotaType:  1,
		ModelPrice: 0.462,
	}, 0.5)

	require.Equal(t, PricingDisplayVersion, display.Version)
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
	assert.Equal(t, "token:output", tokenDisplay.Items[1].Key)
	assert.InDelta(t, 12, *tokenDisplay.Items[1].OurAmountUSD, 0.000001)
	assert.Equal(t, "token:cache_read", tokenDisplay.Items[2].Key)
	assert.InDelta(t, 1, *tokenDisplay.Items[2].OurAmountUSD, 0.000001)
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
				"source_url":"https://example.com/pricing",
				"verified_at":"2026-08-31",
				"items":{"token:input":2,"token:output":4}
			}
		}`,
	}))
	pricing := Pricing{ModelName: "discount-model", QuotaType: 0, ModelRatio: 0.5, CompletionRatio: 2}

	reference, baseRate := pricingOfficialDiscount(pricing)
	require.NotNil(t, reference)
	assert.True(t, reference.Editable)
	assert.Equal(t, "5", reference.BaseMin)
	assert.InDelta(t, 5, baseRate, 0.000001)
	multiplier, err := resellerMultiplierFromOfficialDiscount(pricing, "7.5")
	require.NoError(t, err)
	assert.Equal(t, int64(1_500_000), multiplier)

	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{
		"official_pricing": `{
			"discount-model": {
				"currency":"USD",
				"source_url":"https://example.com/pricing",
				"verified_at":"2026-08-31",
				"items":{"token:input":2,"token:output":5}
			}
		}`,
	}))
	reference, _ = pricingOfficialDiscount(pricing)
	assert.False(t, reference.Editable)
}
