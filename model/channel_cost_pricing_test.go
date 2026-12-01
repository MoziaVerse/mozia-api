package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	_ "github.com/QuantumNous/new-api/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelCostPricingUpsertAndValidation(t *testing.T) {
	db := setupResellerPricingTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &ChannelCostPricing{}))
	channel := Channel{Name: "cost source", Key: "test", Models: "video-model,chat-model"}
	require.NoError(t, db.Create(&channel).Error)

	basePrice := 0.18
	cost := ChannelCostPricing{
		ChannelId: channel.Id,
		ModelName: "video-model",
		Currency:  "cny",
		Mode:      ChannelCostModePerRequest,
		Config: ChannelCostConfig{
			BasePrice: &basePrice,
		},
	}
	require.NoError(t, UpsertChannelCostPricing(db, &cost))
	assert.Equal(t, "CNY", cost.Currency)

	basePrice = 0.16
	cost.Config.BasePrice = &basePrice
	require.NoError(t, UpsertChannelCostPricing(db, &cost))
	costs, err := ListChannelCostPricing()
	require.NoError(t, err)
	require.Len(t, costs, 1)
	require.NotNil(t, costs[0].Config.BasePrice)
	assert.Equal(t, 0.16, *costs[0].Config.BasePrice)

	cost.ModelName = "unrelated-ocr"
	assert.ErrorContains(t, UpsertChannelCostPricing(db, &cost), "model does not belong")
	cost.ModelName = "video-model"
	require.NoError(t, db.Model(&channel).Update("deployment_type", ChannelDeploymentSelfHosted).Error)
	assert.ErrorContains(t, UpsertChannelCostPricing(db, &cost), "self-hosted")
	costs, err = ListChannelCostPricing()
	require.NoError(t, err)
	require.Len(t, costs, 1)
	assert.Equal(t, 0.16, *costs[0].Config.BasePrice)
	require.NoError(t, db.Model(&channel).Update("deployment_type", ChannelDeploymentThirdParty).Error)

	cost.Mode = "per_second"
	assert.ErrorContains(t, UpsertChannelCostPricing(db, &cost), "unsupported pricing mode")

	cost.Mode = ChannelCostModeTieredExpr
	cost.Config = ChannelCostConfig{
		BillingExpr: `u("resolution") == "720p" ? tier("720p", u("total_tokens") * 0.12 / 1000000) : tier("1080p", u("total_tokens") * 0.24 / 1000000)`,
	}
	require.NoError(t, UpsertChannelCostPricing(db, &cost))
	costs, err = ListChannelCostPricing()
	require.NoError(t, err)
	require.Len(t, costs, 1)
	assert.Equal(t, ChannelCostModeTieredExpr, costs[0].Mode)
	assert.Contains(t, costs[0].Config.BillingExpr, `u("total_tokens")`)

	chatCost := ChannelCostPricing{
		ChannelId: channel.Id,
		ModelName: "chat-model",
		Currency:  "USD",
		Mode:      ChannelCostModeTieredExpr,
		Config: ChannelCostConfig{
			BillingExpr: `tier("base", p * 2.5 + c * 10)`,
		},
	}
	require.NoError(t, UpsertChannelCostPricing(db, &chatCost))

	chatCost.Config.BillingExpr = `tier("bad", p * 2.5 + u("seconds") * 0.1)`
	assert.ErrorContains(t, UpsertChannelCostPricing(db, &chatCost), "invalid billing expression")

	deleted, err := DeleteChannelCostPricing(cost.Id)
	require.NoError(t, err)
	assert.True(t, deleted)

	seedreamMapping := `{"doubao/seedream-4.5":"doubao-seedream-4-5-251128"}`
	volcChannel := Channel{
		Name:         "volcengine seedream",
		Key:          "test",
		Type:         constant.ChannelTypeVolcEngine,
		Models:       "doubao/seedream-4.5",
		ModelMapping: &seedreamMapping,
	}
	require.NoError(t, db.Create(&volcChannel).Error)
	seedreamCost := ChannelCostPricing{
		ChannelId: volcChannel.Id,
		ModelName: "doubao/seedream-4.5",
		Currency:  "CNY",
		Mode:      ChannelCostModeTieredExpr,
		Config: ChannelCostConfig{
			BillingExpr: `tier("base", u("images_above_1_5k") * 0.25)`,
		},
	}
	require.NoError(t, UpsertChannelCostPricing(db, &seedreamCost))
}

func TestChannelDeploymentUpdatesPreserveRouting(t *testing.T) {
	db := setupResellerPricingTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	channel := Channel{Name: "source", Key: "test", Models: "model", Type: 1}
	require.NoError(t, channel.Insert())
	assert.Equal(t, ChannelDeploymentUnknown, channel.DeploymentType)
	for _, deployment := range []string{ChannelDeploymentSelfHosted, ChannelDeploymentThirdParty, ChannelDeploymentUnknown} {
		patch := Channel{Id: channel.Id, DeploymentType: deployment}
		require.NoError(t, patch.Update())
		assert.Equal(t, deployment, patch.DeploymentType)
		assert.Equal(t, channel.Models, patch.Models)
		assert.Equal(t, channel.Key, patch.Key)
		assert.Equal(t, channel.Status, patch.Status)
		omitted := Channel{Id: channel.Id, Name: "renamed"}
		require.NoError(t, omitted.Update())
		assert.Equal(t, deployment, omitted.DeploymentType)
	}
}
