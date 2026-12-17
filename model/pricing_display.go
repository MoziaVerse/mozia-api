package model

import (
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

const PricingDisplayVersion = "price-comparison-v1"

type PricingDisplayPlan struct {
	Label string               `json:"label"`
	Items []PricingDisplayItem `json:"items"`
	Notes []string             `json:"notes,omitempty"`
}

type PricingDisplay struct {
	Plans    []PricingDisplayPlan    `json:"plans,omitempty"`
	Notes    []string                `json:"notes,omitempty"`
	Version  string                  `json:"version"`
	Items    []PricingDisplayItem    `json:"items"`
	Official *PricingDisplayOfficial `json:"official,omitempty"`
}

type PricingDisplayOfficial struct {
	Currency     string `json:"currency"`
	BillingExpr  string `json:"-"`
	SourceURL    string `json:"source_url"`
	VerifiedAt   string `json:"verified_at"`
	NoteMarkdown string `json:"note_markdown,omitempty"`
}

type PricingDisplayItem struct {
	Key               string   `json:"key"`
	Item              string   `json:"item"`
	Unit              string   `json:"unit"`
	Condition         string   `json:"condition,omitempty"`
	Note              string   `json:"note,omitempty"`
	FreeCount         *int     `json:"free_count,omitempty"`
	OurAmountUSD      *float64 `json:"our_amount_usd,omitempty"`
	OfficialAmountUSD *float64 `json:"official_amount_usd,omitempty"`
}

type PricingOfficialDiscount struct {
	Editable bool   `json:"editable"`
	BaseMin  string `json:"base_min"`
	BaseMax  string `json:"base_max"`
}

// Ordinary requests compete against the same expression used for settlement,
// including converted per-request and token prices. Task quotes use the
// executing provider's expression and cannot compete against a chat price.
func personalPricingBaseline(pricing Pricing, contract string) (string, float64, error) {
	if pricing.taskPricing || billingexpr.UsedVars(contract)["u"] || billingexpr.UsedVars(pricing.BillingExpr)["u"] {
		if pricing.BillingMode != billing_setting.BillingModeTieredExpr ||
			!billing_setting.TaskPriceExpr(pricing.BillingExpr, true, false) || billingexpr.UsesFixedPricing(pricing.BillingExpr) {
			return "", 0, nil
		}
		return pricing.BillingExpr, platformExprBaseUnitScale(pricing), nil
	}
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		return pricing.BillingExpr, platformExprBaseUnitScale(pricing), nil
	}
	image := slices.Contains(pricing.SupportedEndpointTypes, constant.EndpointTypeImageGeneration) || common.IsImageGenerationModel(pricing.ModelName)
	return ActivePriceBookBaseline(pricing.ModelName, image, nil)
}

func comparableFixedPrices(contract, offer []PricingDisplayItem) bool {
	return len(contract) == 1 && len(offer) == 1 && contract[0].Key == offer[0].Key &&
		(contract[0].Key == "task:request" || contract[0].Key == "task:image") &&
		contract[0].OurAmountUSD != nil && offer[0].OurAmountUSD != nil
}

func resolveCustomerPricingDisplay(
	pricing Pricing,
	baseExprScale float64,
	resolved MoziaResolvedCustomerPricing,
) (factor float64, discountFactor float64, discountSource string, customExpr string, compareWholeRequest bool) {
	factor = resolved.OfficialFactor * baseExprScale
	if resolved.Mode == MoziaPriceBookItemModeCustomExpr && resolved.CustomExpr != "" {
		factor, _ = billing_setting.CurrencyToBaseUnitScale(resolved.CustomCurrency)
		if factor <= 0 {
			factor = 1
		}
		customExpr = resolved.CustomExpr
		discountSource = "custom_expr"
		if resolved.HasOverride && resolved.OverrideDiscount > 0 {
			base, scale, err := personalPricingBaseline(pricing, resolved.CustomExpr)
			if err == nil && base != "" {
				offerFactor := scale * resolved.OverrideDiscount
				contract := extractExprPricingItems(resolved.CustomExpr, factor, pricing.BillingUsageSchema)
				offer := extractExprPricingItems(base, offerFactor, pricing.BillingUsageSchema)
				if comparableFixedPrices(contract, offer) {
					if *offer[0].OurAmountUSD < *contract[0].OurAmountUSD {
						customExpr, factor = base, offerFactor
						discountFactor = resolved.OverrideDiscount
						discountSource = "user_override"
					}
				} else {
					compareWholeRequest = true
				}
			}
		}
		return factor, discountFactor, discountSource, customExpr, compareWholeRequest
	}
	if resolved.OfficialFactor > 0 && math.Abs(resolved.OfficialFactor-1.0) > 1e-9 {
		discountFactor = resolved.OfficialFactor
		if resolved.HasOverride && math.Abs(resolved.OfficialFactor-resolved.OverrideDiscount) <= 1e-9 {
			discountSource = "user_override"
		} else if resolved.PriceBookCode != "" && !resolved.IsDefaultPriceBook {
			discountSource = "price_book"
		} else {
			discountSource = "default_price_book"
		}
	}
	return factor, discountFactor, discountSource, "", false
}

func (pricing *Pricing) ApplyCustomerPricing(groups map[string]float64, resolved MoziaResolvedCustomerPricing) float64 {
	pricing.CustomerDiscountFactor = 0
	pricing.CustomerDiscountSource = ""
	pricing.GroupDiscountFactors = nil
	pricing.GroupDiscountSources = nil
	pricing.GroupBillingOverrides = nil
	pricing.CompareWholeRequest = false
	factor, discountFactor, discountSource, customExpr, compareWholeRequest := resolveCustomerPricingDisplay(
		*pricing,
		platformExprBaseUnitScale(*pricing),
		resolved,
	)
	if customExpr != "" {
		pricing.BillingMode = billing_setting.BillingModeTieredExpr
		pricing.BillingExpr = customExpr
		pricing.BillingPluginVariants = nil
		pricing.CompareWholeRequest = compareWholeRequest
	}
	pricing.CustomerDiscountFactor = discountFactor
	pricing.CustomerDiscountSource = discountSource
	if factor != 1 && len(groups) > 0 {
		pricing.GroupRatio = make(map[string]float64, len(groups))
		for group, ratio := range groups {
			pricing.GroupRatio[group] = ratio * factor
		}
	}
	return factor
}

func (pricing *Pricing) ApplyCustomerPricingByGroup(
	groups map[string]float64,
	resolveForGroup func(group string) MoziaResolvedCustomerPricing,
) {
	pricing.applyCustomerPricingByGroup(groups, resolveForGroup)
}

func (pricing *Pricing) applyCustomerPricingByGroup(
	groups map[string]float64,
	resolveForGroup func(group string) MoziaResolvedCustomerPricing,
) (string, MoziaResolvedCustomerPricing) {
	pricing.CustomerDiscountFactor = 0
	pricing.CustomerDiscountSource = ""
	pricing.GroupDiscountFactors = nil
	pricing.GroupDiscountSources = nil
	pricing.GroupBillingOverrides = nil
	pricing.CompareWholeRequest = false

	targetGroups := make([]string, 0, len(groups))
	if len(pricing.EnableGroup) > 0 && !slices.Contains(pricing.EnableGroup, "all") {
		for _, g := range pricing.EnableGroup {
			if _, ok := groups[g]; ok && !slices.Contains(targetGroups, g) {
				targetGroups = append(targetGroups, g)
			}
		}
	}
	if len(targetGroups) == 0 {
		for g := range groups {
			targetGroups = append(targetGroups, g)
		}
	}
	if len(targetGroups) == 0 {
		if resolveForGroup != nil {
			resolved := resolveForGroup("")
			pricing.ApplyCustomerPricing(groups, resolved)
			return "", resolved
		}
		return "", MoziaResolvedCustomerPricing{OfficialFactor: 1.0}
	}
	slices.Sort(targetGroups)

	baseExprScale := platformExprBaseUnitScale(*pricing)
	effectiveRatios := make(map[string]float64, len(targetGroups))
	resolvedByGroup := make(map[string]MoziaResolvedCustomerPricing, len(targetGroups))
	groupDiscountFactors := make(map[string]float64)
	groupDiscountSources := make(map[string]string)
	groupBillingOverrides := make(map[string]PricingGroupBillingOverride)

	anyFactorDiffers := false
	allSameCustomExpr := true
	sharedCustomExpr := ""
	sharedCompareWhole := false

	for _, group := range targetGroups {
		resolved := resolveForGroup(group)
		resolvedByGroup[group] = resolved
		factor, discFactor, discSource, customExpr, compareWhole := resolveCustomerPricingDisplay(
			*pricing,
			baseExprScale,
			resolved,
		)
		baseRatio := groups[group]
		effectiveRatios[group] = baseRatio * factor
		if math.Abs(factor-1.0) > 1e-12 {
			anyFactorDiffers = true
		}
		if discFactor > 0 {
			groupDiscountFactors[group] = discFactor
		}
		if discSource != "" {
			groupDiscountSources[group] = discSource
		}
		if customExpr != "" {
			groupBillingOverrides[group] = PricingGroupBillingOverride{
				BillingExpr:         customExpr,
				Factor:              factor,
				CompareWholeRequest: compareWhole,
			}
			if sharedCustomExpr == "" {
				sharedCustomExpr = customExpr
				sharedCompareWhole = compareWhole
			} else if sharedCustomExpr != customExpr || sharedCompareWhole != compareWhole {
				allSameCustomExpr = false
			}
		} else {
			allSameCustomExpr = false
		}
	}

	if anyFactorDiffers {
		pricing.GroupRatio = effectiveRatios
	}
	if len(groupDiscountFactors) > 0 {
		pricing.GroupDiscountFactors = groupDiscountFactors
	}
	if len(groupDiscountSources) > 0 {
		pricing.GroupDiscountSources = groupDiscountSources
	}
	if len(groupBillingOverrides) > 0 {
		if allSameCustomExpr && sharedCustomExpr != "" {
			pricing.BillingMode = billing_setting.BillingModeTieredExpr
			pricing.BillingExpr = sharedCustomExpr
			pricing.BillingPluginVariants = nil
			pricing.CompareWholeRequest = sharedCompareWhole
		} else {
			pricing.GroupBillingOverrides = groupBillingOverrides
		}
	}

	bestGroup := ""
	bestRatio := math.Inf(1)
	for _, passPositiveOnly := range []bool{true, false} {
		for _, group := range targetGroups {
			if passPositiveOnly && groups[group] <= 0 {
				continue
			}
			if ratio := effectiveRatios[group]; ratio < bestRatio {
				bestRatio = ratio
				bestGroup = group
			}
		}
		if bestGroup != "" {
			break
		}
	}
	if bestGroup != "" {
		pricing.CustomerDiscountFactor = groupDiscountFactors[bestGroup]
		pricing.CustomerDiscountSource = groupDiscountSources[bestGroup]
		return bestGroup, resolvedByGroup[bestGroup]
	}
	return "", MoziaResolvedCustomerPricing{OfficialFactor: 1.0}
}

func (pricing *Pricing) CustomerPricingDisplayByGroup(
	groups map[string]float64,
	fallbackBaseGroupRatio float64,
	resolveForGroup func(group string) MoziaResolvedCustomerPricing,
) *PricingDisplay {
	basePricing := *pricing
	bestGroup, bestResolved := pricing.applyCustomerPricingByGroup(groups, resolveForGroup)
	bestBaseRatio := fallbackBaseGroupRatio
	if bestGroup != "" {
		if ratio, ok := groups[bestGroup]; ok {
			bestBaseRatio = ratio
		}
	}
	// Keep the original baseline for the personal offer. The projected row may
	// already contain a contract or a group-specific discount.
	display := BuildPricingDisplayWithResolved(basePricing, bestBaseRatio, bestResolved)
	if bestGroup == "" || len(groups) < 2 {
		return display
	}
	all := len(pricing.EnableGroup) == 0 || slices.Contains(pricing.EnableGroup, "all")
	var different, freeGroup bool
	for group, ratio := range groups {
		if group == bestGroup || (!all && !slices.Contains(pricing.EnableGroup, group)) {
			continue
		}
		freeGroup = freeGroup || ratio == 0
		different = different || ratio != bestBaseRatio || pricing.GroupDiscountFactors[group] != pricing.GroupDiscountFactors[bestGroup]
	}
	if len(pricing.GroupBillingOverrides) > 0 || (different && freeGroup) {
		display.Notes = append(display.Notes, "所列单价适用于分组："+bestGroup+"；其他分组按实际规则计费。")
	} else if different {
		display.Notes = append(display.Notes, "所列单价为起价，适用于分组："+bestGroup+"；其他分组按实际规则计费。")
	}
	return display
}

func platformExprBaseUnitScale(pricing Pricing) float64 {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		expr := pricing.BillingExpr
		if pricing.unprojectedExpr != "" {
			expr = pricing.unprojectedExpr
		}
		return billing_setting.GetExprBaseUnitScaleForModel(pricing.displayExprModel(), expr)
	}
	return 1.0
}

func buildPlatformDisplayItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	if customerRatio < 0 || math.IsNaN(customerRatio) || math.IsInf(customerRatio, 0) {
		return unavailableItems(pricing.ModelName, "missing_configuration", "当前客户的计费倍率待确认")
	}
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr {
		if strings.TrimSpace(pricing.BillingExpr) == "" {
			return unavailableItems(pricing.ModelName, "missing_configuration", "尚无有效的计费配置")
		}
		exprScale := platformExprBaseUnitScale(pricing)
		if pricing.customExprCurrency != "" {
			if scale, ok := billing_setting.CurrencyToBaseUnitScale(pricing.customExprCurrency); ok && scale > 0 {
				exprScale = scale
			} else {
				return unavailableItems(pricing.ModelName, "missing_configuration", "零售价的币种待确认")
			}
		}
		items := extractExprPricingItems(pricing.BillingExpr, exprScale*customerRatio, pricing.BillingUsageSchema)
		if len(items) > 0 {
			return items
		}
		return unavailableItems(pricing.ModelName, "unsupported_expression", "现有规则无法提前拆出完整单价")
	}
	if pricing.QuotaType == 1 {
		return buildFixedPricingItems(pricing, customerRatio)
	}
	if pricing.missingRatio {
		return unavailableItems(pricing.ModelName, "missing_configuration", "尚无有效的计费配置")
	}
	return buildTokenPricingItems(pricing, customerRatio)
}

func BuildPricingDisplay(pricing Pricing, customerRatio float64) *PricingDisplay {
	display := &PricingDisplay{
		Version: PricingDisplayVersion,
		Items:   buildPlatformDisplayItems(pricing, customerRatio),
	}
	attachOfficialPricing(display, pricing)
	return display
}

func (pricing *Pricing) CustomerPricingDisplay(groups map[string]float64, baseGroupRatio float64, resolved MoziaResolvedCustomerPricing) *PricingDisplay {
	basePricing := *pricing
	pricing.ApplyCustomerPricing(groups, resolved)
	return BuildPricingDisplayWithResolved(basePricing, baseGroupRatio, resolved)
}

func BuildPricingDisplayWithResolved(pricing Pricing, baseGroupRatio float64, resolved MoziaResolvedCustomerPricing) *PricingDisplay {
	if baseGroupRatio < 0 || math.IsNaN(baseGroupRatio) || math.IsInf(baseGroupRatio, 0) {
		return &PricingDisplay{Version: PricingDisplayVersion, Items: unavailableItems(pricing.ModelName, "missing_configuration", "当前分组价格待确认")}
	}
	// The catalog has no selected provider. An override for a unique provider is
	// authoritative; different executable prices must never be silently mixed.
	if len(pricing.BillingPluginVariants) > 0 && pricing.customExprCurrency == "" {
		var first *PricingDisplay
		for _, variant := range pricing.BillingPluginVariants {
			candidate := pricing
			candidate.BillingPluginVariants = nil
			candidate.unprojectedExpr = ""
			candidate.taskPricing = true
			candidate.BillingMode, candidate.BillingExpr = variant.BillingMode, variant.BillingExpr
			candidate.BillingUsageSchema = variant.BillingUsageSchema
			variantGroup := baseGroupRatio
			if candidate.BillingMode == billing_setting.BillingModeTieredExpr && pricing.customerPriceMultiplier > 0 {
				// Legacy fixed/token rows were already scaled by the reseller projector;
				// provider expressions have not been.
				variantGroup *= pricing.customerPriceMultiplier
			}
			next := buildResolvedDisplay(candidate, variantGroup, resolved)
			if first == nil {
				first = next
			} else if !reflect.DeepEqual(first, next) {
				return routeDependentDisplay(pricing.ModelName)
			}
		}
		if pricing.OrdinaryPricing && !reflect.DeepEqual(first, buildResolvedDisplay(pricing, baseGroupRatio, resolved)) {
			return routeDependentDisplay(pricing.ModelName)
		}
		return first
	}
	return buildResolvedDisplay(pricing, baseGroupRatio, resolved)
}

func routeDependentDisplay(name string) *PricingDisplay {
	return &PricingDisplay{Version: PricingDisplayVersion, Items: unavailableItems(name, "route_dependent", "不同调用方式的收费规则不同，当前无法确定适用价目")}
}

func unavailableItems(modelName, reason, note string) []PricingDisplayItem {
	// Diagnostics are intentionally free of contract text, user IDs and request data.
	common.SysLog(common.LogText("pricing display: reason=%s model=%q", reason, modelName))
	return []PricingDisplayItem{{Key: "dynamic", Item: "暂时无法完整报价", Unit: "dynamic", Note: note}}
}

const wholeOrderNote = "按本次总费用较低的方案结算，两套价目不叠加。"

func buildResolvedDisplay(pricing Pricing, group float64, resolved MoziaResolvedCustomerPricing) *PricingDisplay {
	if resolved.Mode != MoziaPriceBookItemModeCustomExpr {
		return BuildPricingDisplay(pricing, group*resolved.OfficialFactor)
	}
	customScale, ok := billing_setting.CurrencyToBaseUnitScale(resolved.CustomCurrency)
	if !ok || customScale <= 0 || strings.TrimSpace(resolved.CustomExpr) == "" {
		return &PricingDisplay{Version: PricingDisplayVersion, Items: unavailableItems(pricing.ModelName, "missing_configuration", "合同价的币种或规则待确认")}
	}
	task := pricing.taskPricing || billingexpr.UsedVars(pricing.BillingExpr)["u"]
	if task && (!billingexpr.UsedVars(resolved.CustomExpr)["u"] || billingexpr.UsesFixedPricing(resolved.CustomExpr) ||
		billingexpr.UsesChatQuantities(resolved.CustomExpr) || len(pricing.BillingUsageSchema) > 0 && !billing_setting.TaskExprCompatible(resolved.CustomExpr, pricing.BillingUsageSchema)) {
		return &PricingDisplay{Version: PricingDisplayVersion, Items: unavailableItems(pricing.ModelName, "unsupported_expression", "合同规则与当前任务的计费方式不一致")}
	}
	items := extractExprPricingItems(resolved.CustomExpr, customScale*group, pricing.BillingUsageSchema)
	if len(items) == 0 {
		items = unavailableItems(pricing.ModelName, "unsupported_expression", "合同规则无法提前拆出完整单价")
	}
	display := &PricingDisplay{Version: PricingDisplayVersion, Items: items}
	if !resolved.HasOverride || resolved.OverrideDiscount <= 0 {
		attachOfficialPricing(display, pricing)
		return display
	}
	base, scale, err := personalPricingBaseline(pricing, resolved.CustomExpr)
	if err != nil || (task && base != "" && len(pricing.BillingUsageSchema) > 0 && !billing_setting.TaskExprCompatible(base, pricing.BillingUsageSchema)) {
		return &PricingDisplay{Version: PricingDisplayVersion, Items: unavailableItems(pricing.ModelName, "missing_configuration", "个人优惠的基础计费规则待确认")}
	}
	if base == "" {
		attachOfficialPricing(display, pricing)
		return display
	}
	offer := extractExprPricingItems(base, scale*group*resolved.OverrideDiscount, pricing.BillingUsageSchema)
	if comparableFixedPrices(items, offer) {
		if *offer[0].OurAmountUSD < *items[0].OurAmountUSD {
			display.Items = offer
		}
		attachOfficialPricing(display, pricing)
		return display
	}
	if len(offer) == 0 {
		offer = unavailableItems(pricing.ModelName, "unsupported_expression", "个人优惠规则无法提前拆出完整单价")
	}
	personal := &PricingDisplay{Items: offer}
	attachOfficialPricing(display, pricing)
	attachOfficialPricing(personal, pricing)
	display.Plans = []PricingDisplayPlan{{Label: "合同价", Items: display.Items}, {Label: "个人优惠价", Items: personal.Items}}
	display.Notes = []string{wholeOrderNote}
	display.Items = []PricingDisplayItem{}
	return display
}

// Legacy clients require at least one item and cannot represent mutually
// exclusive plans. Return a non-monetary explanation rather than flat prices.
func (d *PricingDisplay) UseLegacyPlanSummary() {
	if len(d.Plans) > 0 {
		d.Plans = nil
		d.Items = []PricingDisplayItem{{Key: "dynamic", Item: "整单择优", Unit: "dynamic", Note: strings.Join(d.Notes, " ")}}
	}
}

func pricingOfficialDiscount(pricing Pricing) (*PricingOfficialDiscount, float64) {
	display := BuildPricingDisplay(pricing, 1)
	if display.Official == nil {
		return nil, 0
	}
	minRate := math.Inf(1)
	maxRate := 0.0
	complete := len(display.Items) > 0
	for _, item := range display.Items {
		if item.OurAmountUSD == nil || *item.OurAmountUSD <= 0 || item.OfficialAmountUSD == nil || *item.OfficialAmountUSD <= 0 {
			complete = false
			continue
		}
		rate := *item.OurAmountUSD / *item.OfficialAmountUSD
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
	}
	if !math.IsInf(minRate, 1) {
		return &PricingOfficialDiscount{
			Editable: complete && maxRate-minRate < 0.000001,
			BaseMin:  formatOfficialDiscount(minRate),
			BaseMax:  formatOfficialDiscount(maxRate),
		}, minRate
	}

	official, ok := billing_setting.GetOfficialPricing(pricing.displayExprModel())
	if !ok {
		return nil, 0
	}
	officialScale, ok := currencyToUSDScale(official.Currency)
	if !ok {
		return nil, 0
	}
	return compareExpressionsByProbes(platformEffectiveExpr(pricing), platformExprBaseUnitScale(pricing), official.BillingExpr, officialScale)
}

func GetPricingOfficialDiscount(modelName string) *PricingOfficialDiscount {
	for _, pricing := range GetPricing() {
		if pricing.ModelName == modelName {
			reference, _ := pricingOfficialDiscount(pricing)
			return reference
		}
	}
	return nil
}

func ResellerMultiplierFromOfficialDiscount(modelName string, discount string) (int64, error) {
	for _, pricing := range GetPricing() {
		if pricing.ModelName != modelName {
			continue
		}
		return resellerMultiplierFromOfficialDiscount(pricing, discount)
	}
	return 0, ErrInvalidResellerPriceRule
}

func resellerMultiplierFromOfficialDiscount(pricing Pricing, discount string) (int64, error) {
	reference, baseRate := pricingOfficialDiscount(pricing)
	if reference == nil || !reference.Editable || baseRate <= 0 {
		return 0, ErrInvalidResellerPriceRule
	}
	discountPPM, err := ParseResellerMultiplier(discount)
	if err != nil || discountPPM <= 0 || discountPPM > ResellerMaxOfficialDiscountPPM {
		return 0, ErrInvalidResellerPriceRule
	}
	multiplier := math.Round(float64(discountPPM) / baseRate)
	if multiplier <= 0 || multiplier > math.MaxInt64 {
		return 0, ErrInvalidResellerPriceRule
	}
	return int64(multiplier), nil
}

func formatOfficialDiscount(rate float64) string {
	return FormatResellerMultiplier(int64(math.Round(rate * float64(ResellerDefaultMultiplierPPM))))
}

func buildTokenPricingItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	inputPrice := pricing.ModelRatio * 2 * customerRatio
	items := []PricingDisplayItem{
		pricingAmountItem("token:input", "输入 Token", "million_tokens", "全部请求", "", inputPrice),
		pricingAmountItem("token:output", "输出 Token", "million_tokens", "全部请求", "", inputPrice*pricing.CompletionRatio),
	}
	optional := []struct {
		key   string
		item  string
		ratio *float64
	}{
		{key: "token:cache_read", item: "缓存读取", ratio: pricing.CacheRatio},
		{key: "token:cache_write", item: "缓存写入", ratio: pricing.CreateCacheRatio},
		{key: "token:image_input", item: "图片输入", ratio: pricing.ImageRatio},
		{key: "token:audio_input", item: "音频输入", ratio: pricing.AudioRatio},
		{key: "token:audio_output", item: "音频输出", ratio: pricing.AudioCompletionRatio},
	}
	for _, rate := range optional {
		if rate.ratio == nil {
			continue
		}
		items = append(items, pricingAmountItem(rate.key, rate.item, "million_tokens", "全部请求", "", inputPrice**rate.ratio))
	}
	return items
}

func buildFixedPricingItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	return []PricingDisplayItem{
		pricingAmountItem("task:request", "模型调用", "request", "", "", pricing.ModelPrice*customerRatio),
	}
}

func attachOfficialPricing(display *PricingDisplay, pricing Pricing) {
	official, ok := billing_setting.GetOfficialPricing(pricing.displayExprModel())
	if !ok {
		return
	}
	normalized := billing_setting.NormalizeOfficialPricing(official)
	display.Official = &PricingDisplayOfficial{
		Currency:     normalized.Currency,
		BillingExpr:  normalized.BillingExpr,
		SourceURL:    normalized.SourceURL,
		VerifiedAt:   normalized.VerifiedAt,
		NoteMarkdown: normalized.NoteMarkdown,
	}
	officialScale, ok := currencyToUSDScale(normalized.Currency)
	if !ok || normalized.BillingExpr == "" {
		return
	}
	display.Items = attachOfficialItemsFromExpr(display.Items, normalized.BillingExpr, officialScale, pricing.BillingUsageSchema)
}

func attachOfficialItemsFromExpr(
	items []PricingDisplayItem, officialExpr string, officialUSDScale float64, usageSchema map[string]jsplugin.UsageFieldSchema,
) []PricingDisplayItem {
	refs := extractExprPricingItems(officialExpr, officialUSDScale, usageSchema)
	byKey := make(map[string]PricingDisplayItem, len(refs))
	for _, ref := range refs {
		if ref.OurAmountUSD != nil {
			byKey[ref.Key] = ref
		}
	}
	matched := make(map[string]bool, len(byKey))
	hasCustomerAmount := false
	for i := range items {
		item := &items[i]
		if item.OurAmountUSD == nil {
			continue
		}
		hasCustomerAmount = true
		ref, ok := byKey[item.Key]
		if !ok || ref.Unit != item.Unit || !reflect.DeepEqual(ref.FreeCount, item.FreeCount) {
			continue
		}
		item.OfficialAmountUSD = ref.OurAmountUSD
		matched[ref.Key] = true
	}
	// A reference priced in a different unit belongs on its own line. Without a
	// comparable customer amount there is no discount and it is not payable.
	if hasCustomerAmount {
		for _, ref := range refs {
			if ref.OurAmountUSD == nil || matched[ref.Key] {
				continue
			}
			ref.Key = "reference:" + ref.Key
			ref.Item = "官方参考：" + ref.Item
			ref.Note = strings.TrimSpace(ref.Note + " 仅作官方参考，不计入客户费用。")
			ref.OfficialAmountUSD = ref.OurAmountUSD
			ref.OurAmountUSD = nil
			items = append(items, ref)
		}
	}
	return items
}

func officialPriceToUSD(amount float64, currency string) (float64, bool) {
	scale, ok := currencyToUSDScale(currency)
	if !ok {
		return 0, false
	}
	return amount * scale, true
}

func pricingAmountItem(key string, item string, unit string, condition string, note string, amount float64) PricingDisplayItem {
	return PricingDisplayItem{
		Key: key, Item: item, Unit: unit, Condition: condition, Note: note, OurAmountUSD: &amount,
	}
}
