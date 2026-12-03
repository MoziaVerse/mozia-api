package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteOfficialPricingPreservesOtherModels(t *testing.T) {
	originalOfficial, err := common.Marshal(billing_setting.GetOfficialPricingCopy())
	require.NoError(t, err)
	common.OptionMapRWMutex.Lock()
	originalOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, DB.AutoMigrate(&Option{}))
	require.NoError(t, DB.Delete(&Option{}, "key = ?", billing_setting.OfficialPricingOptionKey).Error)
	t.Cleanup(func() {
		DB.Delete(&Option{}, "key = ?", billing_setting.OfficialPricingOptionKey)
		_ = updateOptionMap(billing_setting.OfficialPricingOptionKey, string(originalOfficial))
		common.OptionMapRWMutex.Lock()
		common.OptionMap = originalOptionMap
		common.OptionMapRWMutex.Unlock()
	})

	require.NoError(t, UpsertOfficialPricing("added", billing_setting.OfficialPricing{
		Currency:    "USD",
		BillingExpr: `tier("base", u("seconds") * 0.2)`,
		SourceURL:   "https://example.com/pricing",
		VerifiedAt:  "2026-12-03",
	}))
	value := `{
		"remove":{"currency":"USD","billing_expr":"tier(\"base\", p * 1)"},
		"keep":{"currency":"CNY","billing_expr":"tier(\"base\", p * 2)","future_field":true},
		"added":{"currency":"USD","billing_expr":"tier(\"base\", u(\"seconds\") * 0.2)","source_url":"https://example.com/pricing","verified_at":"2026-12-03"}
	}`
	require.NoError(t, UpdateOption(billing_setting.OfficialPricingOptionKey, value))

	deleted, err := DeleteOfficialPricing("remove")
	require.NoError(t, err)
	assert.True(t, deleted)

	var option Option
	require.NoError(t, DB.First(&option, "key = ?", billing_setting.OfficialPricingOptionKey).Error)
	assert.JSONEq(t, `{
		"keep":{"currency":"CNY","billing_expr":"tier(\"base\", p * 2)","future_field":true},
		"added":{"currency":"USD","billing_expr":"tier(\"base\", u(\"seconds\") * 0.2)","source_url":"https://example.com/pricing","verified_at":"2026-12-03"}
	}`, option.Value)

	deleted, err = DeleteOfficialPricing("remove")
	require.NoError(t, err)
	assert.False(t, deleted)
}
