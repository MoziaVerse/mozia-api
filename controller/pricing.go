package controller

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func attachPricingDisplay(pricing []model.Pricing, groupRatio map[string]float64, userId int, isResellerCustomer bool) []model.Pricing {
	result := make([]model.Pricing, len(pricing))
	copy(result, pricing)
	groups := make(map[string]float64, len(groupRatio))
	for group, ratio := range groupRatio {
		if isCatalogPriceGroup(group, ratio) {
			groups[group] = ratio
		}
	}
	for i := range result {
		baseGroupRatio, note := catalogGroupPrice(result[i].EnableGroup, groups)
		if !isResellerCustomer && !math.IsInf(baseGroupRatio, 1) {
			modelName := result[i].ModelName
			result[i].DisplayPricing = result[i].CustomerPricingDisplayByGroup(groups, baseGroupRatio, func(group string) model.MoziaResolvedCustomerPricing {
				return model.ResolveMoziaCustomerPricingForGroup(userId, group, modelName, modelName, false)
			})
			continue
		}
		result[i].DisplayPricing = model.BuildPricingDisplayWithResolved(result[i], baseGroupRatio, model.MoziaResolvedCustomerPricing{OfficialFactor: 1})
		if note != "" {
			result[i].DisplayPricing.Notes = append(result[i].DisplayPricing.Notes, note)
		}
	}
	return result
}

func isCatalogPriceGroup(group string, rate float64) bool {
	return group != "all" && group != "auto" && rate >= 0 && !math.IsInf(rate, 0)
}

// Select only usable concrete groups. “all” is a routing wildcard, not a
// fictitious 1x group. A missing group cannot imply either zero or one.
func catalogGroupPrice(enabled []string, ratios map[string]float64) (float64, string) {
	minRate, maxRate := math.Inf(1), -1.0
	var lowest []string
	all := slices.Contains(enabled, "all")
	for group, rate := range ratios {
		if !isCatalogPriceGroup(group, rate) || (!all && !slices.Contains(enabled, group)) {
			continue
		}
		if rate < minRate {
			minRate = rate
			lowest = nil
		}
		if rate == minRate {
			lowest = append(lowest, group)
		}
		if rate > maxRate {
			maxRate = rate
		}
	}
	if minRate < maxRate {
		slices.Sort(lowest)
		return minRate, "所列单价为起价，适用于分组：" + strings.Join(lowest, "、") + "；其他分组按实际规则计费。"
	}
	return minRate, ""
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
	c.Header("Cache-Control", "private, no-store")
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
	for i := range pricing {
		if c.Query("pricing_plans") != "1" {
			pricing[i].DisplayPricing.UseLegacyPlanSummary()
		}
		// Matrix only needs the derived quote. Never send its SSO client the
		// raw customer contract, official expression or plugin configuration.
		if c.Request.URL.Path == "/api/sso/pricing" {
			pricing[i].BillingExpr = ""
			pricing[i].BillingPluginVariants = nil
			pricing[i].GroupBillingOverrides = nil
		}
	}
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

	payload := gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(userGroup),
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	}
	if !isResellerCustomer {
		if groupDiscounts := model.ResolveMoziaGroupDisplayDiscounts(displayUserId, usableGroup, false); len(groupDiscounts) > 0 {
			payload["group_discount_factors"] = groupDiscounts
		}
	}

	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, payload)
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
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
