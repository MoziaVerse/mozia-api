package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/taskbilling"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
)

func TestConfiguredTaskBillingQuotaAddsSurchargeBeforeGroupRatio(t *testing.T) {
	priceData := types.PriceData{
		ModelPrice:           0.1,
		TaskBillingSurcharge: &taskbilling.SurchargeResult{Price: 0.4},
		GroupRatioInfo:       types.GroupRatioInfo{GroupRatio: 1.2},
	}
	priceData.AddOtherRatio("duration", 15)

	quota, clamp := configuredTaskBillingQuota(priceData)

	expectedPrice := (0.1*15 + 0.4) * 1.2
	assert.Nil(t, clamp)
	assert.Equal(t, int(expectedPrice*common.QuotaPerUnit), quota)
}

func TestConfiguredTaskTokenPreconsumeQuotaUsesQuarterMillionTokens(t *testing.T) {
	assert.Equal(t, int(0.5*common.QuotaPerUnit), configuredTaskTokenPreconsumeQuota(2, 1))
	assert.Zero(t, configuredTaskTokenPreconsumeQuota(2, 0))
}
