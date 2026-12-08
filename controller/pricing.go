package controller

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func attachPricingDisplay(pricing []model.Pricing, groupRatio map[string]float64, userId int, isResellerCustomer bool) []model.Pricing {
	result := make([]model.Pricing, len(pricing))
	copy(result, pricing)
	for i := range result {
		baseGroupRatio := math.Inf(1)
		for _, group := range result[i].EnableGroup {
			if ratio, ok := groupRatio[group]; ok && ratio >= 0 && ratio < baseGroupRatio {
				baseGroupRatio = ratio
			}
		}
		if math.IsInf(baseGroupRatio, 1) {
			baseGroupRatio = 1
		}
		resolved := model.ResolveMoziaCustomerPricing(userId, result[i].ModelName, result[i].ModelName, isResellerCustomer)
		result[i].DisplayPricing = model.BuildPricingDisplayWithResolved(result[i], baseGroupRatio, resolved)
		if resolved.Mode == model.MoziaPriceBookItemModeCustomExpr && resolved.CustomExpr != "" && !isResellerCustomer {
			result[i].BillingMode = billing_setting.BillingModeTieredExpr
			result[i].BillingExpr = resolved.CustomExpr
		}
	}
	return result
}

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	includeInaccessible := c.Query("include_inaccessible") == "true"
	userId, exists := c.Get("id")
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if userGroup == "" && exists {
		if id, ok := userId.(int); ok && id > 0 {
			if user, err := model.GetUserCache(id); err == nil {
				userGroup = user.Group
			}
		}
	}
	usableGroup := service.GetUserUsableGroups(userGroup)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	isResellerCustomer := false
	if exists {
		if id, ok := userId.(int); ok && id > 0 {
			policy, err := model.GetUserResellerModelAccess(id)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			pricing = lo.Filter(pricing, func(item model.Pricing, _ int) bool {
				return policy.Allows(item.ModelName)
			})
			if includeInaccessible {
				pricing = model.AnnotatePricingByMoziaWalletAccess(id, pricing)
			} else {
				pricing = model.FilterPricingByMoziaWalletAccess(id, pricing)
			}
			projectedPricing, resellerMatched, err := model.ProjectResellerCustomerPricing(id, pricing)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			isResellerCustomer = resellerMatched
			pricing = projectedPricing
		}
	}
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
			continue
		}
		if userGroup != "" {
			if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
				groupRatio[group] = ratio
			}
		}
	}
	displayUserId := 0
	if id, ok := userId.(int); ok {
		displayUserId = id
	}
	pricing = attachPricingDisplay(pricing, groupRatio, displayUserId, isResellerCustomer)
	if c.Query("include_performance") == "true" && len(pricing) > 0 {
		summary, err := perfmetrics.QuerySummaryAll(24, lo.Keys(usableGroup))
		if err != nil {
			// Performance data is optional; an unavailable metrics store must not
			// prevent customers from viewing prices or choosing a model.
			common.SysError("failed to load catalog performance metrics: " + err.Error())
		} else {
			byModel := make(map[string]model.PricingPerformance, len(summary.Models))
			for _, metric := range summary.Models {
				byModel[metric.ModelName] = model.PricingPerformance{
					WindowHours: 24, AvgLatencyMs: metric.AvgLatencyMs,
					SuccessRate: metric.SuccessRate, AvgTps: metric.AvgTps,
				}
			}
			for i := range pricing {
				if metric, ok := byModel[pricing[i].ModelName]; ok {
					pricing[i].Performance = &metric
				}
			}
		}
	}

	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(userGroup),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
