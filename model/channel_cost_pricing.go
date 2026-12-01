package model

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"

	"gorm.io/gorm"
)

const (
	ChannelCostModePerToken   = "per_token"
	ChannelCostModePerRequest = "per_request"
	ChannelCostModeTieredExpr = "tiered_expr"
)

type ChannelCostConfig struct {
	Items       map[string]float64 `json:"items,omitempty"`
	BasePrice   *float64           `json:"base_price,omitempty"`
	BillingExpr string             `json:"billing_expr,omitempty"`
}

type ChannelCostPricing struct {
	Id         int64             `json:"id" gorm:"primaryKey;autoIncrement"`
	ChannelId  int               `json:"channel_id" gorm:"not null;uniqueIndex:uq_channel_cost_pricing,priority:1"`
	ModelName  string            `json:"model_name" gorm:"type:varchar(191);not null;uniqueIndex:uq_channel_cost_pricing,priority:2"`
	Currency   string            `json:"currency" gorm:"type:varchar(3);not null"`
	Mode       string            `json:"mode" gorm:"type:varchar(32);not null"`
	ConfigJson string            `json:"-" gorm:"type:text;not null"`
	Note       string            `json:"note" gorm:"type:text;not null"`
	Config     ChannelCostConfig `json:"config" gorm:"-"`
}

func validateChannelCostPricing(db *gorm.DB, cost *ChannelCostPricing) error {
	cost.ModelName = strings.TrimSpace(cost.ModelName)
	cost.Currency = strings.ToUpper(strings.TrimSpace(cost.Currency))
	cost.Mode = strings.TrimSpace(cost.Mode)
	cost.Note = strings.TrimSpace(cost.Note)
	if cost.ChannelId <= 0 {
		return fmt.Errorf("channel is required")
	}
	if cost.ModelName == "" || len(cost.ModelName) > 191 {
		return fmt.Errorf("model name is invalid")
	}
	if cost.Currency != "CNY" && cost.Currency != "USD" {
		return fmt.Errorf("currency must be CNY or USD")
	}
	if len(cost.Note) > 20000 {
		return fmt.Errorf("note is too long")
	}
	var channel Channel
	if err := db.Select("id", "type", "models", "model_mapping", "deployment_type", "setting").First(&channel, cost.ChannelId).Error; err != nil {
		return fmt.Errorf("channel does not exist: %w", err)
	}
	if !slices.Contains(channel.GetModels(), cost.ModelName) {
		return fmt.Errorf("model does not belong to this channel")
	}
	if channel.DeploymentType == ChannelDeploymentSelfHosted {
		return fmt.Errorf("self-hosted channel costs are not configured")
	}

	validatePrice := func(name string, value *float64) error {
		if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
			return fmt.Errorf("%s must be a non-negative number", name)
		}
		return nil
	}

	switch cost.Mode {
	case ChannelCostModePerToken:
		if len(cost.Config.Items) == 0 {
			return fmt.Errorf("per-token pricing requires at least one price item")
		}
		for name, price := range cost.Config.Items {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("price item name is required")
			}
			if err := validatePrice("price item", &price); err != nil {
				return err
			}
		}
	case ChannelCostModePerRequest:
		if err := validatePrice("base price", cost.Config.BasePrice); err != nil {
			return err
		}
	case ChannelCostModeTieredExpr:
		cost.Config.BillingExpr = strings.TrimSpace(cost.Config.BillingExpr)
		if cost.Config.BillingExpr == "" {
			return fmt.Errorf("billing expression is required")
		}
		if err := validateChannelCostBillingExpr(&channel, cost.ModelName, cost.Config.BillingExpr); err != nil {
			return fmt.Errorf("invalid billing expression: %w", err)
		}
	default:
		return fmt.Errorf("unsupported pricing mode %q", cost.Mode)
	}
	return nil
}

func validateChannelCostBillingExpr(channel *Channel, modelName, expr string) error {
	usedUsageKeys := billingexpr.UsedUsageKeys(expr)
	if len(usedUsageKeys) == 0 && !billingexpr.UsedVars(expr)["u"] {
		return billing_setting.SmokeTestExpr(expr)
	}
	if billingexpr.UsesFixedPricing(expr) {
		return fmt.Errorf("fixed pricing is not supported in task usage expressions")
	}
	if billingexpr.UsesChatQuantities(expr) {
		return fmt.Errorf("task usage expressions cannot reference chat token quantities")
	}

	if generation := jsplugin.DefaultRegistry.Generation(); generation != nil && channel != nil {
		var plugin *jsplugin.LoadedPlugin
		if channel.Type == constant.ChannelTypeTaskPlugin {
			if key := strings.TrimSpace(channel.GetSetting().TaskPluginKey); key != "" {
				plugin, _ = generation.Get(key)
			}
		} else {
			plugins := generation.PluginsByChannelType(channel.Type)
			if len(plugins) > 0 {
				plugin = plugins[0]
			}
		}
		if plugin != nil {
			targetModel := modelName
			if mappingJSON := channel.GetModelMapping(); mappingJSON != "" && mappingJSON != "{}" {
				modelMap := make(map[string]string)
				if err := common.UnmarshalJsonStr(mappingJSON, &modelMap); err == nil {
					if mappedTail, cyclic := followChannelModelMapping(modelMap, modelName); !cyclic && mappedTail != "" {
						if canon, found := generation.CanonicalModel(mappedTail); found && slices.Contains(plugin.Meta.Models, canon) {
							targetModel = canon
						}
					}
				}
			}
			schema, _ := plugin.Meta.UsageForModel(targetModel)
			if len(schema) > 0 {
				return billing_setting.SmokeTestTaskExpr(expr, schema)
			}
		}
	}

	if _, err := billingexpr.CompileFromCache(expr); err != nil {
		return err
	}
	for _, sampleValue := range []float64{0, 1} {
		usage := make(map[string]any, len(usedUsageKeys))
		for key := range usedUsageKeys {
			usage[key] = sampleValue
		}
		result, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: usage})
		if err != nil {
			return err
		}
		if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
			return fmt.Errorf("expression evaluated to invalid cost %v", result)
		}
	}
	return nil
}

func ListChannelCostPricing() ([]ChannelCostPricing, error) {
	var costs []ChannelCostPricing
	if err := DB.Order("model_name ASC").Order("channel_id ASC").Find(&costs).Error; err != nil {
		return nil, err
	}
	for i := range costs {
		if err := common.UnmarshalJsonStr(costs[i].ConfigJson, &costs[i].Config); err != nil {
			return nil, fmt.Errorf("decode channel cost %d: %w", costs[i].Id, err)
		}
	}
	return costs, nil
}

func UpsertChannelCostPricing(db *gorm.DB, cost *ChannelCostPricing) error {
	if err := validateChannelCostPricing(db, cost); err != nil {
		return err
	}
	config, err := common.Marshal(cost.Config)
	if err != nil {
		return err
	}
	cost.ConfigJson = string(config)
	return db.Where("channel_id = ? AND model_name = ?", cost.ChannelId, cost.ModelName).
		Assign(map[string]any{
			"currency":    cost.Currency,
			"mode":        cost.Mode,
			"config_json": cost.ConfigJson,
			"note":        cost.Note,
		}).FirstOrCreate(cost).Error
}

func DeleteChannelCostPricing(id int64) (bool, error) {
	if id <= 0 {
		return false, gorm.ErrRecordNotFound
	}
	result := DB.Delete(&ChannelCostPricing{}, id)
	return result.RowsAffected > 0, result.Error
}
