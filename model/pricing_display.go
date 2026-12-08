package model

import (
	"math"
	"strings"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

const PricingDisplayVersion = "price-comparison-v1"

type PricingDisplay struct {
	Version  string                  `json:"version"`
	Items    []PricingDisplayItem    `json:"items"`
	Official *PricingDisplayOfficial `json:"official,omitempty"`
}

type PricingDisplayOfficial struct {
	Currency     string `json:"currency"`
	BillingExpr  string `json:"billing_expr,omitempty"`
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

func platformExprBaseUnitScale(pricing Pricing) float64 {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		return billing_setting.GetExprBaseUnitScaleForModel(pricing.ModelName, pricing.BillingExpr)
	}
	return 1.0
}

func buildPlatformDisplayItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	if customerRatio < 0 {
		customerRatio = 0
	}
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		exprScale := billing_setting.GetExprBaseUnitScaleForModel(pricing.ModelName, pricing.BillingExpr)
		if pricing.customExprCurrency != "" {
			if scale, ok := billing_setting.CurrencyToBaseUnitScale(pricing.customExprCurrency); ok && scale > 0 {
				exprScale = scale
			}
		}
		items := extractExprPricingItems(pricing.BillingExpr, exprScale*customerRatio, pricing.BillingUsageSchema)
		if len(items) > 0 {
			return items
		}
		return []PricingDisplayItem{{
			Key: "dynamic", Item: "动态计费", Unit: "dynamic",
			Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
		}}
	}
	if pricing.QuotaType == 1 {
		return buildFixedPricingItems(pricing, customerRatio)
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

func BuildPricingDisplayWithResolved(pricing Pricing, baseGroupRatio float64, resolved MoziaResolvedCustomerPricing) *PricingDisplay {
	if baseGroupRatio < 0 {
		baseGroupRatio = 0
	}
	if resolved.Mode != MoziaPriceBookItemModeCustomExpr || strings.TrimSpace(resolved.CustomExpr) == "" {
		return BuildPricingDisplay(pricing, baseGroupRatio*resolved.OfficialFactor)
	}
	customScale, ok := billing_setting.CurrencyToBaseUnitScale(resolved.CustomCurrency)
	if !ok || customScale <= 0 {
		customScale = 1.0
	}
	items := extractExprPricingItems(resolved.CustomExpr, customScale*baseGroupRatio, pricing.BillingUsageSchema)
	if len(items) == 0 {
		items = []PricingDisplayItem{{
			Key: "dynamic", Item: "动态计费", Unit: "dynamic",
			Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
		}}
	}
	display := &PricingDisplay{
		Version: PricingDisplayVersion,
		Items:   items,
	}
	attachOfficialPricing(display, pricing)
	if resolved.HasOverride && resolved.OverrideDiscount > 0 {
		for i := range display.Items {
			item := &display.Items[i]
			if item.OurAmountUSD == nil || item.OfficialAmountUSD == nil {
				continue
			}
			overridePrice := *item.OfficialAmountUSD * resolved.OverrideDiscount * baseGroupRatio
			if overridePrice < *item.OurAmountUSD {
				item.OurAmountUSD = &overridePrice
			}
		}
	}
	return display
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

	official, ok := billing_setting.GetOfficialPricing(pricing.ModelName)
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
	official, ok := billing_setting.GetOfficialPricing(pricing.ModelName)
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
	attachOfficialItemsFromExpr(display.Items, normalized.BillingExpr, officialScale, pricing.BillingUsageSchema)
}

func attachOfficialItemsFromExpr(
	items []PricingDisplayItem,
	officialExpr string,
	officialUSDScale float64,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) {
	officialItems := extractExprPricingItems(officialExpr, officialUSDScale, usageSchema)
	if len(officialItems) == 0 {
		return
	}
	byKey := make(map[string]float64, len(officialItems))
	for _, item := range officialItems {
		if item.OurAmountUSD != nil {
			byKey[item.Key] = *item.OurAmountUSD
		}
	}
	for index := range items {
		item := &items[index]
		if item.OurAmountUSD == nil {
			continue
		}
		officialUSD, exists := byKey[item.Key]
		if !exists {
			continue
		}
		value := officialUSD
		item.OfficialAmountUSD = &value
	}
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
