package model

import (
	"math"
	"strings"

	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const PricingDisplayVersion = "price-comparison-v1"

type PricingDisplay struct {
	Version  string                  `json:"version"`
	Items    []PricingDisplayItem    `json:"items"`
	Official *PricingDisplayOfficial `json:"official,omitempty"`
}

type PricingDisplayOfficial struct {
	Currency     string `json:"currency"`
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

func BuildPricingDisplay(pricing Pricing, customerRatio float64) *PricingDisplay {
	if customerRatio < 0 {
		customerRatio = 0
	}
	var items []PricingDisplayItem
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		items = buildTimePricingItems(pricing.BillingExpr, customerRatio)
		if len(items) == 0 {
			items = []PricingDisplayItem{{
				Key: "dynamic", Item: "动态计费", Unit: "dynamic",
				Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
			}}
		}
	} else if pricing.QuotaType == 1 {
		items = buildFixedPricingItems(pricing, customerRatio)
	} else {
		items = buildTokenPricingItems(pricing, customerRatio)
	}

	display := &PricingDisplay{Version: PricingDisplayVersion, Items: items}
	attachOfficialPricing(display, pricing.ModelName)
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
		rate := *item.OurAmountUSD / *item.OfficialAmountUSD * 10
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
	}
	if math.IsInf(minRate, 1) {
		return nil, 0
	}
	reference := &PricingOfficialDiscount{
		Editable: complete && maxRate-minRate < 0.000001,
		BaseMin:  formatOfficialDiscount(minRate),
		BaseMax:  formatOfficialDiscount(maxRate),
	}
	return reference, minRate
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
	if err != nil || discountPPM > 10*ResellerDefaultMultiplierPPM {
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

func attachOfficialPricing(display *PricingDisplay, modelName string) {
	official, ok := billing_setting.GetOfficialPricing(modelName)
	if !ok {
		return
	}
	display.Official = &PricingDisplayOfficial{
		Currency: strings.ToUpper(strings.TrimSpace(official.Currency)), SourceURL: official.SourceURL,
		VerifiedAt: official.VerifiedAt, NoteMarkdown: official.NoteMarkdown,
	}
	for index := range display.Items {
		item := &display.Items[index]
		amount, ok := official.Items[item.Key]
		if !ok || item.OurAmountUSD == nil {
			continue
		}
		officialUSD, ok := officialPriceToUSD(amount, official.Currency)
		if !ok {
			continue
		}
		item.OfficialAmountUSD = &officialUSD
	}
}

func officialPriceToUSD(amount float64, currency string) (float64, bool) {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "USD":
		return amount, true
	case "CNY":
		if operation_setting.USDExchangeRate <= 0 {
			return 0, false
		}
		return amount / operation_setting.USDExchangeRate, true
	default:
		return 0, false
	}
}

func pricingAmountItem(key string, item string, unit string, condition string, note string, amount float64) PricingDisplayItem {
	return PricingDisplayItem{
		Key: key, Item: item, Unit: unit, Condition: condition, Note: note, OurAmountUSD: &amount,
	}
}
