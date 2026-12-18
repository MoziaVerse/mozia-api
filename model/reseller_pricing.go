package model

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"gorm.io/gorm"
)

const (
	ResellerPriceRuleKindWholesale = "wholesale"
	ResellerPriceRuleKindRetail    = "retail"

	ResellerDefaultMultiplierPPM int64 = 1_000_000

	ResellerSettlementStatusReserved = "reserved"
	ResellerSettlementStatusSettling = "settling"
	ResellerSettlementStatusSettled  = "settled"
	ResellerSettlementStatusRefunded = "refunded"
	ResellerSettlementStatusFailed   = "failed"
)

var (
	ErrInvalidResellerPriceRule         = errors.New("invalid reseller price rule")
	ErrResellerPricingModelUnavailable  = errors.New("reseller pricing model unavailable")
	ErrResellerPriceRuleVersionConflict = errors.New("reseller price rule version conflict")
	ErrResellerPriceMarginConflict      = errors.New("reseller price margin conflict")
	ErrResellerBillingIdentityConflict  = errors.New("reseller billing identity conflict")
	ErrResellerSettlementConflict       = errors.New("reseller settlement conflict")
	ErrResellerQuotaOverflow            = errors.New("reseller quota overflow")
)

// ResellerPriceRule is an immutable rule version. A new price always creates a
// new row; existing versions are never updated in place.
type ResellerPriceRule struct {
	Id            int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId    int    `json:"reseller_id" gorm:"not null;index;uniqueIndex:uq_reseller_price_rule_version,priority:1"`
	Kind          string `json:"kind" gorm:"type:varchar(16);not null;index;uniqueIndex:uq_reseller_price_rule_version,priority:2"`
	ModelName     string `json:"model_name" gorm:"type:varchar(191);not null;index;uniqueIndex:uq_reseller_price_rule_version,priority:3"`
	CustomerId    int    `json:"customer_id" gorm:"not null;index;uniqueIndex:uq_reseller_price_rule_version,priority:4"`
	Version       int    `json:"version" gorm:"not null;uniqueIndex:uq_reseller_price_rule_version,priority:5"`
	MultiplierPPM int64  `json:"-" gorm:"type:bigint;not null"`
	Enabled       bool   `json:"enabled" gorm:"not null"`
	EffectiveAt   int64  `json:"effective_at" gorm:"not null;index"`
	CreatedBy     string `json:"created_by" gorm:"type:varchar(255);not null"`
	CreatedAt     int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
}

type ResellerPriceRuleRecord struct {
	Id          int64  `json:"id"`
	Kind        string `json:"kind"`
	Model       string `json:"model"`
	Multiplier  string `json:"multiplier"`
	CustomerId  *int   `json:"customer_id"`
	Version     int    `json:"version"`
	Enabled     bool   `json:"enabled"`
	EffectiveAt int64  `json:"effective_at"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   int64  `json:"created_at"`
}

type CreateResellerPriceRuleParams struct {
	ResellerId      int
	Kind            string
	ModelName       string
	CustomerId      int
	MultiplierPPM   int64
	ExpectedVersion *int
	Enabled         bool
	EffectiveAt     int64
	CreatedBy       string
}

type ResellerEffectivePrice struct {
	RuleId        int64
	RuleVersion   int
	PricePlanId   int64
	Mode          string
	MultiplierPPM int64
	CustomExpr    string
	Currency      string
	Source        string
}

type ResellerBillingCustomer struct {
	ResellerId  int
	CustomerId  int
	UserId      int
	PricePlanId int64
}

// ResellerRequestSettlement is the main-database financial snapshot. All rule
// identifiers, price plan references, structured token counters, and multipliers
// are persisted alongside the wholesale & customer retail quotas.
type ResellerRequestSettlement struct {
	Id                      int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	RequestId               string `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	ResellerId              int    `json:"reseller_id" gorm:"not null;index:idx_reseller_settlement_query,priority:1"`
	CustomerId              int    `json:"customer_id" gorm:"not null;index"`
	UserId                  int    `json:"user_id" gorm:"not null;index"`
	PricePlanId             int64  `json:"price_plan_id" gorm:"type:bigint;not null;default:0"`
	ModelName               string `json:"model_name" gorm:"type:varchar(191);not null;index"`
	WholesaleRuleId         int64  `json:"wholesale_rule_id" gorm:"type:bigint;not null"`
	WholesaleRuleVersion    int    `json:"wholesale_rule_version" gorm:"not null"`
	WholesaleMultiplierPPM  int64  `json:"-" gorm:"type:bigint;not null"`
	RetailRuleId            int64  `json:"retail_rule_id" gorm:"type:bigint;not null"`
	RetailRuleVersion       int    `json:"retail_rule_version" gorm:"not null"`
	RetailMultiplierPPM     int64  `json:"-" gorm:"type:bigint;not null"`
	EstimatedBaseQuota      int64  `json:"estimated_base_quota" gorm:"type:bigint;not null"`
	EstimatedCustomerQuota  int64  `json:"estimated_customer_quota" gorm:"type:bigint;not null"`
	EstimatedWholesaleQuota int64  `json:"estimated_wholesale_quota" gorm:"type:bigint;not null"`
	ActualBaseQuota         int64  `json:"actual_base_quota" gorm:"type:bigint;not null"`
	ActualCustomerQuota     int64  `json:"actual_customer_quota" gorm:"type:bigint;not null"`
	ActualWholesaleQuota    int64  `json:"actual_wholesale_quota" gorm:"type:bigint;not null"`
	UpstreamCostQuota       int64  `json:"upstream_cost_quota" gorm:"type:bigint;not null;default:0"`
	PromptTokens            int64  `json:"prompt_tokens" gorm:"type:bigint;not null;default:0"`
	CompletionTokens        int64  `json:"completion_tokens" gorm:"type:bigint;not null;default:0"`
	CachedTokens            int64  `json:"cached_tokens" gorm:"type:bigint;not null;default:0"`
	TotalTokens             int64  `json:"total_tokens" gorm:"type:bigint;not null;default:0"`
	FundingSource           string `json:"funding_source,omitempty" gorm:"type:varchar(32);not null;default:''"`
	UsageJSON               string `json:"usage_json,omitempty" gorm:"type:text;not null"`
	Status                  string `json:"status" gorm:"type:varchar(16);not null;index:idx_reseller_settlement_query,priority:2"`
	CreatedAt               int64  `json:"created_at" gorm:"autoCreateTime;column:created_at;index:idx_reseller_settlement_query,priority:3"`
	UpdatedAt               int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
	SettledAt               int64  `json:"settled_at" gorm:"type:bigint;not null"`
	RefundedAt              int64  `json:"refunded_at" gorm:"type:bigint;not null"`
}

func (s *ResellerRequestSettlement) BeforeCreate(*gorm.DB) error {
	if s.PromptTokens == 0 && s.CompletionTokens == 0 && s.TotalTokens == 0 && strings.TrimSpace(s.UsageJSON) != "" {
		s.PromptTokens, s.CompletionTokens, s.CachedTokens, s.TotalTokens = parseResellerUsageTokenDetails(s.UsageJSON)
	}
	return nil
}

func (s *ResellerRequestSettlement) AfterCreate(tx *gorm.DB) error {
	if s.Status != ResellerSettlementStatusSettled {
		return nil
	}
	return adjustResellerUsageDailyTx(tx, resellerUsageDailyDelta{
		ResellerId:        s.ResellerId,
		CustomerId:        s.CustomerId,
		ModelName:         s.ModelName,
		Timestamp:         s.CreatedAt,
		RequestCountDelta: 1,
		PromptTokensDelta: s.PromptTokens,
		CompletionDelta:   s.CompletionTokens,
		CachedTokensDelta: s.CachedTokens,
		TotalTokensDelta:  s.TotalTokens,
		CustomerDelta:     s.ActualCustomerQuota,
		WholesaleDelta:    s.ActualWholesaleQuota,
		UpstreamCostDelta: s.UpstreamCostQuota,
	})
}

func ParseResellerMultiplier(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") || strings.Count(value, ".") > 1 {
		return 0, ErrInvalidResellerPriceRule
	}
	wholePart, fracPart, hasDot := strings.Cut(value, ".")
	if wholePart == "" || (hasDot && fracPart == "") {
		return 0, ErrInvalidResellerPriceRule
	}
	for _, character := range wholePart {
		if character < '0' || character > '9' {
			return 0, ErrInvalidResellerPriceRule
		}
	}
	for _, character := range fracPart {
		if character < '0' || character > '9' {
			return 0, ErrInvalidResellerPriceRule
		}
	}

	whole := new(big.Int)
	if _, ok := whole.SetString(wholePart, 10); !ok {
		return 0, ErrInvalidResellerPriceRule
	}
	ppm := new(big.Int).Mul(whole, big.NewInt(ResellerDefaultMultiplierPPM))
	if hasDot {
		kept := fracPart
		if len(kept) > 6 {
			kept = kept[:6]
		}
		kept += strings.Repeat("0", 6-len(kept))
		fractionPPM, err := strconv.ParseInt(kept, 10, 64)
		if err != nil {
			return 0, ErrInvalidResellerPriceRule
		}
		ppm.Add(ppm, big.NewInt(fractionPPM))
		if len(fracPart) > 6 && fracPart[6] >= '5' {
			ppm.Add(ppm, big.NewInt(1))
		}
	}
	if !ppm.IsInt64() || ppm.Sign() <= 0 {
		return 0, ErrInvalidResellerPriceRule
	}
	return ppm.Int64(), nil
}

func FormatResellerMultiplier(multiplierPPM int64) string {
	if multiplierPPM <= 0 {
		return ""
	}
	whole := multiplierPPM / ResellerDefaultMultiplierPPM
	fraction := multiplierPPM % ResellerDefaultMultiplierPPM
	if fraction == 0 {
		return strconv.FormatInt(whole, 10)
	}
	fractionString := strings.TrimRight(fmt.Sprintf("%06d", fraction), "0")
	return strconv.FormatInt(whole, 10) + "." + fractionString
}

func ApplyResellerMultiplier(baseQuota int64, multiplierPPM int64) (int64, error) {
	if baseQuota < 0 || multiplierPPM <= 0 {
		return 0, ErrInvalidResellerPriceRule
	}
	if baseQuota == 0 {
		return 0, nil
	}
	product := new(big.Int).Mul(big.NewInt(baseQuota), big.NewInt(multiplierPPM))
	product.Add(product, big.NewInt(ResellerDefaultMultiplierPPM/2))
	product.Quo(product, big.NewInt(ResellerDefaultMultiplierPPM))
	if !product.IsInt64() || product.Sign() < 0 {
		return 0, ErrResellerQuotaOverflow
	}
	return product.Int64(), nil
}

func (rule ResellerPriceRule) Record() ResellerPriceRuleRecord {
	var customerId *int
	if rule.CustomerId > 0 {
		value := rule.CustomerId
		customerId = &value
	}
	return ResellerPriceRuleRecord{
		Id: rule.Id, Kind: rule.Kind, Model: rule.ModelName,
		Multiplier: FormatResellerMultiplier(rule.MultiplierPPM), CustomerId: customerId,
		Version: rule.Version, Enabled: rule.Enabled, EffectiveAt: rule.EffectiveAt,
		CreatedBy: rule.CreatedBy, CreatedAt: rule.CreatedAt,
	}
}

func CreateResellerPriceRule(params CreateResellerPriceRuleParams) (*ResellerPriceRule, error) {
	params.ModelName = strings.TrimSpace(params.ModelName)
	params.CreatedBy = strings.TrimSpace(params.CreatedBy)
	if params.ResellerId < 1 || len(params.ModelName) == 0 || len(params.ModelName) > 191 ||
		params.MultiplierPPM <= 0 || len(params.CreatedBy) == 0 || len(params.CreatedBy) > 255 ||
		(params.Kind != ResellerPriceRuleKindWholesale && params.Kind != ResellerPriceRuleKindRetail) ||
		params.CustomerId < 0 || params.Kind == ResellerPriceRuleKindWholesale && params.CustomerId != 0 {
		return nil, ErrInvalidResellerPriceRule
	}
	if params.ExpectedVersion != nil && *params.ExpectedVersion < 0 {
		return nil, ErrInvalidResellerPriceRule
	}
	if params.EffectiveAt <= 0 {
		params.EffectiveAt = common.GetTimestamp()
	}

	var created ResellerPriceRule
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := lockForUpdate(tx).Select("id").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		if params.CustomerId > 0 {
			var count int64
			if err := tx.Model(&ResellerCustomer{}).
				Where("id = ? AND reseller_id = ?", params.CustomerId, params.ResellerId).
				Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrResellerCustomerNotFound
			}
		}

		var latest ResellerPriceRule
		err := tx.Where("reseller_id = ? AND kind = ? AND model_name = ? AND customer_id = ?",
			params.ResellerId, params.Kind, params.ModelName, params.CustomerId).
			Order("version DESC").Order("id DESC").Take(&latest).Error
		currentVersion := 0
		if err == nil {
			currentVersion = latest.Version
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if params.ExpectedVersion != nil && *params.ExpectedVersion != currentVersion {
			return ErrResellerPriceRuleVersionConflict
		}
		if currentVersion == int(^uint(0)>>1) {
			return ErrResellerPriceRuleVersionConflict
		}
		if err := validateResellerPriceMargin(tx, params); err != nil {
			return err
		}
		created = ResellerPriceRule{
			ResellerId: params.ResellerId, Kind: params.Kind, ModelName: params.ModelName,
			CustomerId: params.CustomerId, Version: currentVersion + 1,
			MultiplierPPM: params.MultiplierPPM, Enabled: params.Enabled,
			EffectiveAt: params.EffectiveAt, CreatedBy: params.CreatedBy,
		}
		if err := tx.Create(&created).Error; err != nil {
			if isResellerUniqueConstraintError(err) {
				return ErrResellerPriceRuleVersionConflict
			}
			return err
		}

		// Keep default retail price plan item synchronized when reseller-level retail rule is written.
		if params.Kind == ResellerPriceRuleKindRetail && params.CustomerId == 0 && tx.Migrator().HasTable(&ResellerPricePlan{}) && tx.Migrator().HasTable(&ResellerPricePlanItem{}) {
			var defaultPlan ResellerPricePlan
			if pErr := tx.Where("reseller_id = ? AND is_default = ?", params.ResellerId, true).First(&defaultPlan).Error; pErr == nil {
				if params.Enabled {
					var existingItem ResellerPricePlanItem
					iErr := tx.Where("price_plan_id = ? AND model_name = ?", defaultPlan.Id, params.ModelName).Take(&existingItem).Error
					if errors.Is(iErr, gorm.ErrRecordNotFound) {
						item := ResellerPricePlanItem{
							PricePlanId: defaultPlan.Id,
							ResellerId:  params.ResellerId,
							ModelName:   params.ModelName,
							Mode:        ResellerPriceModeOfficialDiscount,
							FactorPPM:   params.MultiplierPPM,
							Currency:    "CNY",
						}
						if err := tx.Create(&item).Error; err != nil {
							return err
						}
					} else if iErr == nil {
						if err := tx.Model(&existingItem).Updates(map[string]any{
							"mode":        ResellerPriceModeOfficialDiscount,
							"factor_ppm":  params.MultiplierPPM,
							"custom_expr": "",
						}).Error; err != nil {
							return err
						}
					}
				} else {
					if err := tx.Where("price_plan_id = ? AND model_name = ?", defaultPlan.Id, params.ModelName).Delete(&ResellerPricePlanItem{}).Error; err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	return &created, nil
}

func ListResellerPriceRules(resellerId int, customerId *int) ([]ResellerPriceRuleRecord, error) {
	return listResellerPriceRules(resellerId, customerId, nil)
}

// ListEffectiveResellerPriceRules keeps the latest version that has taken effect
// in each scope, including disabled versions so callers can apply inheritance.
func ListEffectiveResellerPriceRules(resellerId int, customerId *int, at int64) ([]ResellerPriceRuleRecord, error) {
	return listResellerPriceRules(resellerId, customerId, &at)
}

func listResellerPriceRules(resellerId int, customerId *int, at *int64) ([]ResellerPriceRuleRecord, error) {
	if resellerId < 1 || customerId != nil && *customerId < 1 {
		return nil, ErrInvalidResellerPriceRule
	}
	if customerId != nil {
		var count int64
		if err := DB.Model(&ResellerCustomer{}).
			Where("id = ? AND reseller_id = ?", *customerId, resellerId).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, ErrResellerCustomerNotFound
		}
	}

	var rules []ResellerPriceRule
	query := DB.Where("reseller_id = ?", resellerId)
	if at != nil {
		query = query.Where("effective_at <= ?", *at)
	}
	if customerId != nil {
		query = query.Where("kind = ? OR (kind = ? AND customer_id IN ?)",
			ResellerPriceRuleKindWholesale, ResellerPriceRuleKindRetail, []int{0, *customerId})
	}
	if err := query.Order("kind ASC").Order("model_name ASC").Order("customer_id ASC").
		Order("version DESC").Order("id DESC").Find(&rules).Error; err != nil {
		return nil, err
	}

	return latestResellerPriceRuleRecords(rules), nil
}

func latestResellerPriceRuleRecords(rules []ResellerPriceRule) []ResellerPriceRuleRecord {
	records := make([]ResellerPriceRuleRecord, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		key := fmt.Sprintf("%s\x00%s\x00%d", rule.Kind, rule.ModelName, rule.CustomerId)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		records = append(records, rule.Record())
	}
	return records
}

func ResolveResellerBillingCustomer(userId int) (*ResellerBillingCustomer, error) {
	if userId < 1 {
		return nil, nil
	}
	snap, err := GetResellerRuntimeSnapshot()
	if err != nil {
		return nil, err
	}
	if snap != nil {
		allMatches := snap.CustomersByUser[userId]
		activeMatches := make([]resellerCachedCustomer, 0, len(allMatches))
		for _, m := range allMatches {
			if m.CustomerStatus == ResellerCustomerStatusActive && m.ResellerStatus == ResellerStatusActive {
				activeMatches = append(activeMatches, m)
			}
		}
		if len(activeMatches) > 1 {
			return nil, ErrResellerBillingIdentityConflict
		}
		if len(activeMatches) == 1 {
			m := activeMatches[0]
			return &ResellerBillingCustomer{
				ResellerId:  m.ResellerId,
				CustomerId:  m.CustomerId,
				UserId:      userId,
				PricePlanId: m.PricePlanId,
			}, nil
		}
		if !snap.hasUnlinkedCustomers {
			return nil, nil
		}
	}

	var matches []ResellerBillingCustomer
	err = DB.Table("reseller_customers AS customers").
		Select("customers.reseller_id, customers.id AS customer_id, ? AS user_id, customers.price_plan_id", userId).
		Joins("JOIN resellers ON resellers.id = customers.reseller_id AND resellers.status = ?", ResellerStatusActive).
		Where("customers.status = ? AND (customers.user_id = ? OR (customers.user_id = 0 AND customers.subject IN (SELECT sso_sub FROM user_ssos WHERE user_id = ? AND reseller_id IN (0, customers.reseller_id))) OR (customers.user_id = 0 AND customers.subject IN (SELECT oidc_id FROM users WHERE id = ? AND oidc_id <> '')))",
			ResellerCustomerStatusActive, userId, userId, userId).
		Order("customers.id ASC").Limit(2).Scan(&matches).Error
	if err != nil {
		if sqlDB, dbErr := DB.DB(); dbErr == nil && sqlDB.Ping() == nil &&
			(!DB.Migrator().HasTable(&ResellerCustomer{}) || !DB.Migrator().HasTable(&Reseller{})) {
			return nil, nil
		}
		return nil, err
	}
	if len(matches) == 0 {
		return nil, nil
	}
	if len(matches) > 1 {
		return nil, ErrResellerBillingIdentityConflict
	}
	matches[0].UserId = userId
	return &matches[0], nil
}

func effectiveResellerPriceRuleOn(db *gorm.DB, resellerId int, kind string, modelName string, customerId int, now int64) (*ResellerPriceRule, error) {
	var rule ResellerPriceRule
	err := db.Where("reseller_id = ? AND kind = ? AND model_name = ? AND customer_id = ? AND effective_at <= ?",
		resellerId, kind, modelName, customerId, now).
		Order("version DESC").Order("id DESC").Take(&rule).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !rule.Enabled {
		return nil, nil
	}
	return &rule, nil
}

func effectiveResellerMultiplierOn(db *gorm.DB, resellerId int, kind string, modelName string, customerId int, now int64) (int64, error) {
	if kind == ResellerPriceRuleKindWholesale {
		return resolveEffectiveWholesaleMultiplierTx(db, resellerId, modelName, now)
	}
	rule, err := effectiveResellerPriceRuleOn(db, resellerId, kind, modelName, customerId, now)
	if err != nil {
		return 0, err
	}
	if rule == nil {
		return ResellerDefaultMultiplierPPM, nil
	}
	return rule.MultiplierPPM, nil
}

func validateResellerPriceMargin(tx *gorm.DB, params CreateResellerPriceRuleParams) error {
	if params.Kind == ResellerPriceRuleKindRetail {
		wholesale, err := effectiveResellerMultiplierOn(tx, params.ResellerId, ResellerPriceRuleKindWholesale, params.ModelName, 0, params.EffectiveAt)
		if err != nil {
			return err
		}
		if params.MultiplierPPM < wholesale {
			return ErrResellerPriceMarginConflict
		}
		return nil
	}

	defaultRetail, err := effectiveResellerMultiplierOn(tx, params.ResellerId, ResellerPriceRuleKindRetail, params.ModelName, 0, params.EffectiveAt)
	if err != nil {
		return err
	}
	if tx.Migrator().HasTable(&ResellerPricePlan{}) {
		var defaultPlan ResellerPricePlan
		if pErr := tx.Where("reseller_id = ? AND is_default = ? AND enabled = ?", params.ResellerId, true, true).First(&defaultPlan).Error; pErr == nil {
			var planItem ResellerPricePlanItem
			if tx.Migrator().HasTable(&ResellerPricePlanItem{}) &&
				tx.Where("price_plan_id = ? AND model_name = ?", defaultPlan.Id, params.ModelName).First(&planItem).Error == nil {
				switch planItem.Mode {
				case ResellerPriceModeOfficialDiscount:
					defaultRetail = planItem.FactorPPM
				case ResellerPriceModeWholesaleMarkup, ResellerPriceModeCustomExpr:
					defaultRetail = params.MultiplierPPM
				}
			} else if defaultPlan.DefaultMode == ResellerPriceModeWholesaleMarkup {
				defaultRetail = params.MultiplierPPM
			} else if defaultPlan.DefaultMode == ResellerPriceModeOfficialDiscount && defaultRetail == ResellerDefaultMultiplierPPM {
				defaultRetail = defaultPlan.DefaultFactorPPM
			}
		}
		if tx.Migrator().HasTable(&ResellerPricePlanItem{}) {
			var planItems []ResellerPricePlanItem
			if err := tx.Where("reseller_id = ? AND model_name = ? AND mode = ?", params.ResellerId, params.ModelName, ResellerPriceModeOfficialDiscount).Find(&planItems).Error; err != nil {
				return err
			}
			for _, item := range planItems {
				if params.MultiplierPPM > item.FactorPPM {
					return ErrResellerPriceMarginConflict
				}
			}
		}
	}
	if params.MultiplierPPM > defaultRetail {
		return ErrResellerPriceMarginConflict
	}

	var customerIds []int
	if err := tx.Model(&ResellerPriceRule{}).
		Select("reseller_price_rules.customer_id").
		Joins("JOIN reseller_customers ON reseller_customers.id = reseller_price_rules.customer_id AND reseller_customers.reseller_id = ?", params.ResellerId).
		Where("reseller_price_rules.reseller_id = ? AND reseller_price_rules.kind = ? AND reseller_price_rules.model_name = ? AND reseller_price_rules.customer_id > 0 AND reseller_price_rules.effective_at <= ?",
			params.ResellerId, ResellerPriceRuleKindRetail, params.ModelName, params.EffectiveAt).
		Distinct().Pluck("reseller_price_rules.customer_id", &customerIds).Error; err != nil {
		return err
	}
	for _, customerId := range customerIds {
		retail, err := effectiveResellerMultiplierOn(tx, params.ResellerId, ResellerPriceRuleKindRetail, params.ModelName, customerId, params.EffectiveAt)
		if err != nil {
			return err
		}
		if params.MultiplierPPM > retail {
			return ErrResellerPriceMarginConflict
		}
	}
	return nil
}

func ResolveResellerWholesalePrice(resellerId int, modelName string, now int64) (ResellerEffectivePrice, error) {
	modelName = strings.TrimSpace(modelName)
	if now >= common.GetTimestamp()-2 {
		if snap, err := GetResellerRuntimeSnapshot(); err == nil && snap != nil {
			if tenant := snap.TenantsByID[resellerId]; tenant != nil {
				if rule, ok := tenant.WholesaleRulesByModel[modelName]; ok && rule.EffectiveAt <= now {
					return ResellerEffectivePrice{
						RuleId:        rule.Id,
						RuleVersion:   rule.Version,
						Mode:          ResellerPriceModeOfficialDiscount,
						MultiplierPPM: rule.MultiplierPPM,
						Source:        "rule",
					}, nil
				}
				return ResellerEffectivePrice{
					Mode:          ResellerPriceModeOfficialDiscount,
					MultiplierPPM: tenant.DefaultWholesaleDiscountPPM,
					Source:        "default",
				}, nil
			}
		}
	}

	rule, err := effectiveResellerPriceRuleOn(DB, resellerId, ResellerPriceRuleKindWholesale, modelName, 0, now)
	if err != nil {
		return ResellerEffectivePrice{}, err
	}
	if rule != nil {
		return ResellerEffectivePrice{
			RuleId:        rule.Id,
			RuleVersion:   rule.Version,
			Mode:          ResellerPriceModeOfficialDiscount,
			MultiplierPPM: rule.MultiplierPPM,
			Source:        "rule",
		}, nil
	}
	defaultPPM, err := resolveEffectiveWholesaleMultiplierTx(DB, resellerId, modelName, now)
	if err != nil {
		return ResellerEffectivePrice{}, err
	}
	return ResellerEffectivePrice{
		Mode:          ResellerPriceModeOfficialDiscount,
		MultiplierPPM: defaultPPM,
		Source:        "default",
	}, nil
}

func ResolveResellerRetailPrice(resellerId int, customerId int, modelName string, now int64) (ResellerEffectivePrice, error) {
	return ResolveResellerRetailPriceWithPlan(resellerId, customerId, 0, modelName, now)
}

func ResolveResellerRetailPriceWithPlan(resellerId int, customerId int, pricePlanId int64, modelName string, now int64) (ResellerEffectivePrice, error) {
	modelName = strings.TrimSpace(modelName)
	wholesale, err := ResolveResellerWholesalePrice(resellerId, modelName, now)
	if err != nil {
		return ResellerEffectivePrice{}, err
	}

	if now >= common.GetTimestamp()-2 {
		if snap, sErr := GetResellerRuntimeSnapshot(); sErr == nil && snap != nil {
			if tenant := snap.TenantsByID[resellerId]; tenant != nil {
				return resolveRetailFromCachedTenant(tenant, snap, customerId, pricePlanId, modelName, now, wholesale.MultiplierPPM)
			}
		}
	}

	// Fallback DB lookup for historical timestamp queries.
	if customerId > 0 {
		rule, rErr := effectiveResellerPriceRuleOn(DB, resellerId, ResellerPriceRuleKindRetail, modelName, customerId, now)
		if rErr != nil {
			return ResellerEffectivePrice{}, rErr
		}
		if rule != nil {
			return ResellerEffectivePrice{
				RuleId:        rule.Id,
				RuleVersion:   rule.Version,
				Mode:          ResellerPriceModeOfficialDiscount,
				MultiplierPPM: rule.MultiplierPPM,
				Source:        "customer",
			}, nil
		}
		if pricePlanId == 0 && DB.Migrator().HasTable(&ResellerCustomer{}) {
			var cust ResellerCustomer
			if cErr := DB.Select("price_plan_id").Where("id = ? AND reseller_id = ?", customerId, resellerId).Take(&cust).Error; cErr == nil {
				pricePlanId = cust.PricePlanId
			}
		}
	}

	if pricePlanId > 0 && DB.Migrator().HasTable(&ResellerPricePlan{}) {
		var plan ResellerPricePlan
		if pErr := DB.Where("id = ? AND reseller_id = ? AND enabled = ?", pricePlanId, resellerId, true).Take(&plan).Error; pErr == nil {
			return resolveRetailFromPlanDB(plan, modelName, wholesale.MultiplierPPM)
		}
	}

	rule, err := effectiveResellerPriceRuleOn(DB, resellerId, ResellerPriceRuleKindRetail, modelName, 0, now)
	if err != nil {
		return ResellerEffectivePrice{}, err
	}
	if rule != nil {
		return ResellerEffectivePrice{
			RuleId:        rule.Id,
			RuleVersion:   rule.Version,
			Mode:          ResellerPriceModeOfficialDiscount,
			MultiplierPPM: rule.MultiplierPPM,
			Source:        "reseller",
		}, nil
	}

	if DB.Migrator().HasTable(&ResellerPricePlan{}) {
		var defaultPlan ResellerPricePlan
		if pErr := DB.Where("reseller_id = ? AND is_default = ? AND enabled = ?", resellerId, true, true).First(&defaultPlan).Error; pErr == nil {
			resolved, rErr := resolveRetailFromPlanDB(defaultPlan, modelName, wholesale.MultiplierPPM)
			if rErr != nil {
				return ResellerEffectivePrice{}, rErr
			}
			if resolved.Mode == ResellerPriceModeCustomExpr || resolved.MultiplierPPM != ResellerDefaultMultiplierPPM {
				if resolved.Source == "plan_default" {
					resolved.Source = "reseller"
				}
				return resolved, nil
			}
		}
	}

	return ResellerEffectivePrice{
		Mode:          ResellerPriceModeOfficialDiscount,
		MultiplierPPM: ResellerDefaultMultiplierPPM,
		Source:        "default",
	}, nil
}

func resolveRetailFromCachedTenant(tenant *resellerCachedTenant, snap *ResellerRuntimeSnapshot, customerId int, pricePlanId int64, modelName string, now int64, wholesalePPM int64) (ResellerEffectivePrice, error) {
	if customerId > 0 {
		if byModel := tenant.CustomerRetailRulesByCustMod[customerId]; len(byModel) > 0 {
			if rule, ok := byModel[modelName]; ok && rule.EffectiveAt <= now {
				return ResellerEffectivePrice{
					RuleId:        rule.Id,
					RuleVersion:   rule.Version,
					Mode:          ResellerPriceModeOfficialDiscount,
					MultiplierPPM: rule.MultiplierPPM,
					Source:        "customer",
				}, nil
			}
		}
		if pricePlanId == 0 {
			for _, rows := range snap.CustomersByUser {
				for _, c := range rows {
					if c.CustomerId == customerId && c.ResellerId == tenant.Reseller.Id {
						pricePlanId = c.PricePlanId
						break
					}
				}
				if pricePlanId > 0 {
					break
				}
			}
			if pricePlanId == 0 && DB != nil && DB.Migrator().HasTable(&ResellerCustomer{}) {
				var cust ResellerCustomer
				if err := DB.Select("price_plan_id").Where("id = ? AND reseller_id = ?", customerId, tenant.Reseller.Id).Take(&cust).Error; err == nil {
					pricePlanId = cust.PricePlanId
				}
			}
		}
	}

	if pricePlanId > 0 {
		if planEntry := tenant.PlansByID[pricePlanId]; planEntry != nil {
			return resolveRetailFromCachedPlan(planEntry, modelName, wholesalePPM, false)
		}
	}

	// Check explicit reseller-level retail rule (customer_id = 0) before implicit default plan fallback so RuleId/RuleVersion stay populated.
	if rule, ok := tenant.DefaultRetailRulesByModel[modelName]; ok && rule.EffectiveAt <= now {
		if tenant.DefaultRetailPlan != nil {
			if item, hasItem := tenant.DefaultRetailPlan.ItemsByModel[modelName]; hasItem && item.Mode != ResellerPriceModeOfficialDiscount {
				return resolveRetailFromCachedPlan(tenant.DefaultRetailPlan, modelName, wholesalePPM, true)
			}
		}
		return ResellerEffectivePrice{
			RuleId:        rule.Id,
			RuleVersion:   rule.Version,
			Mode:          ResellerPriceModeOfficialDiscount,
			MultiplierPPM: rule.MultiplierPPM,
			Source:        "reseller",
		}, nil
	}

	if tenant.DefaultRetailPlan != nil {
		resolved, err := resolveRetailFromCachedPlan(tenant.DefaultRetailPlan, modelName, wholesalePPM, true)
		if err != nil {
			return ResellerEffectivePrice{}, err
		}
		if resolved.Mode == ResellerPriceModeCustomExpr || resolved.MultiplierPPM != ResellerDefaultMultiplierPPM || resolved.Source == "plan_item" {
			return resolved, nil
		}
	}

	return ResellerEffectivePrice{
		Mode:          ResellerPriceModeOfficialDiscount,
		MultiplierPPM: ResellerDefaultMultiplierPPM,
		Source:        "default",
	}, nil
}

func resolveRetailFromCachedPlan(planEntry *resellerCachedPlan, modelName string, wholesalePPM int64, isImplicitDefault bool) (ResellerEffectivePrice, error) {
	if item, ok := planEntry.ItemsByModel[modelName]; ok {
		return evaluatePlanItemEffectivePrice(planEntry.Plan.Id, item, wholesalePPM)
	}
	return evaluatePlanDefaultEffectivePrice(planEntry.Plan, wholesalePPM, isImplicitDefault)
}

func resolveRetailFromPlanDB(plan ResellerPricePlan, modelName string, wholesalePPM int64) (ResellerEffectivePrice, error) {
	if DB.Migrator().HasTable(&ResellerPricePlanItem{}) {
		var item ResellerPricePlanItem
		if err := DB.Where("price_plan_id = ? AND model_name = ?", plan.Id, modelName).Take(&item).Error; err == nil {
			return evaluatePlanItemEffectivePrice(plan.Id, item, wholesalePPM)
		}
	}
	return evaluatePlanDefaultEffectivePrice(plan, wholesalePPM, plan.IsDefault)
}

func evaluatePlanItemEffectivePrice(planId int64, item ResellerPricePlanItem, wholesalePPM int64) (ResellerEffectivePrice, error) {
	switch item.Mode {
	case ResellerPriceModeCustomExpr:
		return ResellerEffectivePrice{
			PricePlanId:   planId,
			Mode:          ResellerPriceModeCustomExpr,
			MultiplierPPM: ResellerDefaultMultiplierPPM,
			CustomExpr:    item.CustomExpr,
			Currency:      item.Currency,
			Source:        "plan_item",
		}, nil
	case ResellerPriceModeWholesaleMarkup:
		effPPM, err := ApplyResellerMultiplier(wholesalePPM, item.FactorPPM)
		if err != nil {
			return ResellerEffectivePrice{}, err
		}
		return ResellerEffectivePrice{
			PricePlanId:   planId,
			Mode:          ResellerPriceModeWholesaleMarkup,
			MultiplierPPM: effPPM,
			Source:        "plan_item",
		}, nil
	default:
		return ResellerEffectivePrice{
			PricePlanId:   planId,
			Mode:          ResellerPriceModeOfficialDiscount,
			MultiplierPPM: item.FactorPPM,
			Source:        "plan_item",
		}, nil
	}
}

func evaluatePlanDefaultEffectivePrice(plan ResellerPricePlan, wholesalePPM int64, isImplicitDefault bool) (ResellerEffectivePrice, error) {
	source := "plan_default"
	if isImplicitDefault {
		source = "reseller"
	}
	if plan.DefaultMode == ResellerPriceModeWholesaleMarkup {
		effPPM, err := ApplyResellerMultiplier(wholesalePPM, plan.DefaultFactorPPM)
		if err != nil {
			return ResellerEffectivePrice{}, err
		}
		return ResellerEffectivePrice{
			PricePlanId:   plan.Id,
			Mode:          ResellerPriceModeWholesaleMarkup,
			MultiplierPPM: effPPM,
			Source:        source,
		}, nil
	}
	return ResellerEffectivePrice{
		PricePlanId:   plan.Id,
		Mode:          ResellerPriceModeOfficialDiscount,
		MultiplierPPM: plan.DefaultFactorPPM,
		Source:        source,
	}, nil
}

// ProjectResellerCustomerPricing returns a customer-price projection without
// mutating the globally cached pricing slice. No reseller identifiers, rule
// metadata, or multipliers are added to the customer-facing model.
func ProjectResellerCustomerPricing(userId int, pricing []Pricing) ([]Pricing, bool, error) {
	customer, err := ResolveResellerBillingCustomer(userId)
	if err != nil || customer == nil {
		return pricing, false, err
	}
	if len(pricing) == 0 {
		return []Pricing{}, true, nil
	}

	now := common.GetTimestamp()
	projected := make([]Pricing, len(pricing))
	copy(projected, pricing)
	for i := range projected {
		retail, rErr := ResolveResellerRetailPriceWithPlan(customer.ResellerId, customer.CustomerId, customer.PricePlanId, projected[i].ModelName, now)
		if rErr != nil {
			return nil, false, rErr
		}
		if retail.Mode == ResellerPriceModeCustomExpr && retail.CustomExpr != "" {
			projected[i].customerPriceMultiplier = 1
			projected[i].BillingMode = "tiered_expr"
			projected[i].BillingExpr = retail.CustomExpr
			projected[i].customExprCurrency = retail.Currency
			continue
		}
		multiplierPPM := retail.MultiplierPPM
		multiplier := float64(multiplierPPM) / float64(ResellerDefaultMultiplierPPM)
		if projected[i].customerPriceMultiplier <= 0 {
			projected[i].customerPriceMultiplier = 1
		}
		projected[i].customerPriceMultiplier *= multiplier
		if multiplierPPM == ResellerDefaultMultiplierPPM {
			continue
		}
		if projected[i].QuotaType == 1 {
			projected[i].ModelPrice *= multiplier
		} else {
			projected[i].ModelRatio *= multiplier
		}
		if projected[i].BillingMode == "tiered_expr" && projected[i].BillingExpr != "" {
			projected[i].unprojectedExpr = projected[i].BillingExpr
			projected[i].BillingExpr = projectResellerBillingExpression(projected[i].BillingExpr, multiplierPPM)
		}
	}
	return projected, true, nil
}

func projectResellerBillingExpression(expression string, multiplierPPM int64) string {
	if expression == "" || multiplierPPM == ResellerDefaultMultiplierPPM {
		return expression
	}
	versionPrefix := ""
	bodyAndRules := expression
	if rest, ok := strings.CutPrefix(bodyAndRules, "v1:"); ok {
		versionPrefix = "v1:"
		bodyAndRules = rest
	}
	mainPart, rulesPart, hasRules := strings.Cut(bodyAndRules, "|||")
	projected := versionPrefix + "(" + mainPart + ") * " + FormatResellerMultiplier(multiplierPPM)
	if hasRules {
		projected += "|||" + rulesPart
	}
	mainExpression, _, _ := strings.Cut(projected, "|||")
	if _, err := billingexpr.CompileFromCache(mainExpression); err != nil {
		return ""
	}
	return projected
}

func PrepareResellerRequestSettlement(settlement *ResellerRequestSettlement) (*ResellerRequestSettlement, bool, error) {
	if settlement == nil || settlement.RequestId == "" || len(settlement.RequestId) > 64 ||
		settlement.ResellerId < 1 || settlement.CustomerId < 1 || settlement.UserId < 1 ||
		strings.TrimSpace(settlement.ModelName) == "" || len(settlement.ModelName) > 191 ||
		settlement.WholesaleMultiplierPPM <= 0 || settlement.RetailMultiplierPPM <= 0 ||
		(settlement.PricePlanId == 0 && settlement.RetailMultiplierPPM < settlement.WholesaleMultiplierPPM) ||
		settlement.EstimatedBaseQuota < 0 || settlement.EstimatedCustomerQuota < 0 || settlement.EstimatedWholesaleQuota < 0 ||
		settlement.EstimatedCustomerQuota < settlement.EstimatedWholesaleQuota {
		return nil, false, ErrResellerSettlementConflict
	}

	settlement.Status = ResellerSettlementStatusReserved
	err := DB.Transaction(func(tx *gorm.DB) error {
		if _, rErr := reserveResellerWholesaleQuotaTx(tx, settlement.ResellerId, settlement.EstimatedWholesaleQuota); rErr != nil {
			return rErr
		}
		return tx.Create(settlement).Error
	})
	if err == nil {
		return settlement, true, nil
	}
	if errors.Is(err, ErrResellerWholesaleBalanceInsufficient) {
		return nil, false, err
	}

	existing, getErr := GetResellerRequestSettlement(settlement.RequestId)
	if getErr != nil {
		return nil, false, err
	}
	if existing.ResellerId != settlement.ResellerId || existing.CustomerId != settlement.CustomerId ||
		existing.UserId != settlement.UserId || existing.ModelName != settlement.ModelName ||
		existing.WholesaleRuleId != settlement.WholesaleRuleId || existing.WholesaleRuleVersion != settlement.WholesaleRuleVersion ||
		existing.WholesaleMultiplierPPM != settlement.WholesaleMultiplierPPM ||
		existing.RetailRuleId != settlement.RetailRuleId || existing.RetailRuleVersion != settlement.RetailRuleVersion ||
		existing.RetailMultiplierPPM != settlement.RetailMultiplierPPM ||
		existing.EstimatedBaseQuota != settlement.EstimatedBaseQuota ||
		existing.EstimatedCustomerQuota != settlement.EstimatedCustomerQuota ||
		existing.EstimatedWholesaleQuota != settlement.EstimatedWholesaleQuota ||
		existing.Status == ResellerSettlementStatusFailed || existing.Status == ResellerSettlementStatusRefunded {
		return nil, false, ErrResellerSettlementConflict
	}
	return existing, false, nil
}

func GetResellerRequestSettlement(requestId string) (*ResellerRequestSettlement, error) {
	var settlement ResellerRequestSettlement
	if err := DB.Where("request_id = ?", requestId).Take(&settlement).Error; err != nil {
		return nil, err
	}
	return &settlement, nil
}

func MarkResellerSettlementFailed(requestId string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ResellerRequestSettlement
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).Take(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if existing.Status != ResellerSettlementStatusReserved {
			return nil
		}
		res := tx.Model(&ResellerRequestSettlement{}).
			Where("id = ? AND status = ?", existing.Id, ResellerSettlementStatusReserved).
			Update("status", ResellerSettlementStatusFailed)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			return releaseResellerWholesaleReservationTx(tx, existing.ResellerId, existing.EstimatedWholesaleQuota)
		}
		return nil
	})
}

type ResellerSettlementDetails struct {
	PromptTokens     int64
	CompletionTokens int64
	CachedTokens     int64
	TotalTokens      int64
	FundingSource    string
}

func BeginResellerSettlement(requestId string, actualBaseQuota int64, actualCustomerQuota int64, actualWholesaleQuota int64, usageJSON string) error {
	promptTokens, completionTokens, cachedTokens, totalTokens := parseResellerUsageTokenDetails(usageJSON)
	return BeginResellerSettlementWithDetails(requestId, actualBaseQuota, actualCustomerQuota, actualWholesaleQuota, usageJSON, ResellerSettlementDetails{
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		CachedTokens:     cachedTokens,
		TotalTokens:      totalTokens,
	})
}

func BeginResellerSettlementWithDetails(requestId string, actualBaseQuota int64, actualCustomerQuota int64, actualWholesaleQuota int64, usageJSON string, details ResellerSettlementDetails) error {
	if actualBaseQuota < 0 || actualCustomerQuota < 0 || actualWholesaleQuota < 0 || actualCustomerQuota < actualWholesaleQuota {
		return ErrResellerSettlementConflict
	}
	if details.PromptTokens == 0 && details.CompletionTokens == 0 && details.TotalTokens == 0 && usageJSON != "" {
		details.PromptTokens, details.CompletionTokens, details.CachedTokens, details.TotalTokens = parseResellerUsageTokenDetails(usageJSON)
	}
	updates := map[string]any{
		"actual_base_quota":      actualBaseQuota,
		"actual_customer_quota":  actualCustomerQuota,
		"actual_wholesale_quota": actualWholesaleQuota,
		"prompt_tokens":          details.PromptTokens,
		"completion_tokens":      details.CompletionTokens,
		"cached_tokens":          details.CachedTokens,
		"total_tokens":           details.TotalTokens,
		"funding_source":         strings.TrimSpace(details.FundingSource),
		"usage_json":             usageJSON,
		"status":                 ResellerSettlementStatusSettling,
	}
	result := DB.Model(&ResellerRequestSettlement{}).
		Where("request_id = ? AND status = ?", requestId, ResellerSettlementStatusReserved).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	existing, err := GetResellerRequestSettlement(requestId)
	if err != nil {
		return err
	}
	if (existing.Status == ResellerSettlementStatusSettling || existing.Status == ResellerSettlementStatusSettled) &&
		existing.ActualBaseQuota == actualBaseQuota && existing.ActualCustomerQuota == actualCustomerQuota &&
		existing.ActualWholesaleQuota == actualWholesaleQuota {
		return nil
	}
	return ErrResellerSettlementConflict
}

func CompleteResellerSettlement(requestId string) error {
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ResellerRequestSettlement
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).Take(&existing).Error; err != nil {
			return err
		}
		if existing.Status == ResellerSettlementStatusSettled {
			return nil
		}
		if existing.Status != ResellerSettlementStatusSettling {
			return ErrResellerSettlementConflict
		}
		res := tx.Model(&ResellerRequestSettlement{}).
			Where("id = ? AND status = ?", existing.Id, ResellerSettlementStatusSettling).
			Updates(map[string]any{"status": ResellerSettlementStatusSettled, "settled_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if err := settleResellerWholesaleQuotaTx(tx, existing.ResellerId, existing.EstimatedWholesaleQuota, existing.ActualWholesaleQuota, existing.RequestId); err != nil {
			return err
		}
		return adjustResellerUsageDailyTx(tx, resellerUsageDailyDelta{
			ResellerId:        existing.ResellerId,
			CustomerId:        existing.CustomerId,
			ModelName:         existing.ModelName,
			Timestamp:         existing.CreatedAt,
			RequestCountDelta: 1,
			PromptTokensDelta: existing.PromptTokens,
			CompletionDelta:   existing.CompletionTokens,
			CachedTokensDelta: existing.CachedTokens,
			TotalTokensDelta:  existing.TotalTokens,
			CustomerDelta:     existing.ActualCustomerQuota,
			WholesaleDelta:    existing.ActualWholesaleQuota,
			UpstreamCostDelta: existing.UpstreamCostQuota,
		})
	})
}

// UpdateSettledResellerSettlementActual applies an asynchronous task's later
// actual usage using the multipliers frozen on the original request snapshot,
// atomically reconciling the reseller wholesale pool and daily aggregate.
func UpdateSettledResellerSettlementActual(requestId string, actualBaseQuota int64, actualCustomerQuota int64, actualWholesaleQuota int64, usageJSON string) error {
	if actualBaseQuota < 0 || actualCustomerQuota < 0 || actualWholesaleQuota < 0 || actualCustomerQuota < actualWholesaleQuota {
		return ErrResellerSettlementConflict
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ResellerRequestSettlement
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).Take(&existing).Error; err != nil {
			return err
		}
		if existing.Status != ResellerSettlementStatusSettled {
			return ErrResellerSettlementConflict
		}
		if existing.ActualBaseQuota == actualBaseQuota &&
			existing.ActualCustomerQuota == actualCustomerQuota &&
			existing.ActualWholesaleQuota == actualWholesaleQuota &&
			(usageJSON == "" || existing.UsageJSON == usageJSON) {
			return nil
		}

		newPrompt := existing.PromptTokens
		newCompletion := existing.CompletionTokens
		newCached := existing.CachedTokens
		newTotal := existing.TotalTokens
		updates := map[string]any{
			"actual_base_quota":      actualBaseQuota,
			"actual_customer_quota":  actualCustomerQuota,
			"actual_wholesale_quota": actualWholesaleQuota,
		}
		if usageJSON != "" {
			updates["usage_json"] = usageJSON
			newPrompt, newCompletion, newCached, newTotal = parseResellerUsageTokenDetails(usageJSON)
			updates["prompt_tokens"] = newPrompt
			updates["completion_tokens"] = newCompletion
			updates["cached_tokens"] = newCached
			updates["total_tokens"] = newTotal
		}

		res := tx.Model(&ResellerRequestSettlement{}).
			Where("id = ? AND status = ?", existing.Id, ResellerSettlementStatusSettled).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrResellerSettlementConflict
		}

		wholesaleDelta := actualWholesaleQuota - existing.ActualWholesaleQuota
		if err := adjustSettledResellerWholesaleQuotaTx(tx, existing.ResellerId, wholesaleDelta, ResellerAccountLedgerTypeTaskSettleDelta, "async_task", existing.RequestId); err != nil {
			return err
		}
		return adjustResellerUsageDailyTx(tx, resellerUsageDailyDelta{
			ResellerId:        existing.ResellerId,
			CustomerId:        existing.CustomerId,
			ModelName:         existing.ModelName,
			Timestamp:         existing.CreatedAt,
			RequestCountDelta: 0,
			PromptTokensDelta: newPrompt - existing.PromptTokens,
			CompletionDelta:   newCompletion - existing.CompletionTokens,
			CachedTokensDelta: newCached - existing.CachedTokens,
			TotalTokensDelta:  newTotal - existing.TotalTokens,
			CustomerDelta:     actualCustomerQuota - existing.ActualCustomerQuota,
			WholesaleDelta:    wholesaleDelta,
		})
	})
}

func RefundResellerSettlement(requestId string) error {
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ResellerRequestSettlement
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).Take(&existing).Error; err != nil {
			return err
		}
		if existing.Status == ResellerSettlementStatusRefunded {
			return nil
		}
		if existing.Status != ResellerSettlementStatusReserved &&
			existing.Status != ResellerSettlementStatusSettling &&
			existing.Status != ResellerSettlementStatusSettled {
			return ErrResellerSettlementConflict
		}

		priorStatus := existing.Status
		res := tx.Model(&ResellerRequestSettlement{}).
			Where("id = ? AND status = ?", existing.Id, priorStatus).
			Updates(map[string]any{"status": ResellerSettlementStatusRefunded, "refunded_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}

		if priorStatus == ResellerSettlementStatusSettled {
			if err := adjustSettledResellerWholesaleQuotaTx(tx, existing.ResellerId, -existing.ActualWholesaleQuota, ResellerAccountLedgerTypeRefund, "async_task_refund", existing.RequestId); err != nil {
				return err
			}
			return adjustResellerUsageDailyTx(tx, resellerUsageDailyDelta{
				ResellerId:        existing.ResellerId,
				CustomerId:        existing.CustomerId,
				ModelName:         existing.ModelName,
				Timestamp:         existing.CreatedAt,
				RequestCountDelta: -1,
				PromptTokensDelta: -existing.PromptTokens,
				CompletionDelta:   -existing.CompletionTokens,
				CachedTokensDelta: -existing.CachedTokens,
				TotalTokensDelta:  -existing.TotalTokens,
				CustomerDelta:     -existing.ActualCustomerQuota,
				WholesaleDelta:    -existing.ActualWholesaleQuota,
				UpstreamCostDelta: -existing.UpstreamCostQuota,
			})
		}
		return releaseResellerWholesaleReservationTx(tx, existing.ResellerId, existing.EstimatedWholesaleQuota)
	})
}

func RestoreResellerSettlementAfterRefundFailure(requestId string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ResellerRequestSettlement
		if err := lockForUpdate(tx).Where("request_id = ?", requestId).Take(&existing).Error; err != nil {
			return err
		}
		if existing.Status != ResellerSettlementStatusRefunded {
			return nil
		}
		res := tx.Model(&ResellerRequestSettlement{}).
			Where("id = ? AND status = ?", existing.Id, ResellerSettlementStatusRefunded).
			Updates(map[string]any{"status": ResellerSettlementStatusSettled, "refunded_at": int64(0)})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if err := adjustSettledResellerWholesaleQuotaTx(tx, existing.ResellerId, existing.ActualWholesaleQuota, ResellerAccountLedgerTypeTaskSettleDelta, "refund_rollback", existing.RequestId); err != nil {
			return err
		}
		return adjustResellerUsageDailyTx(tx, resellerUsageDailyDelta{
			ResellerId:        existing.ResellerId,
			CustomerId:        existing.CustomerId,
			ModelName:         existing.ModelName,
			Timestamp:         existing.CreatedAt,
			RequestCountDelta: 1,
			PromptTokensDelta: existing.PromptTokens,
			CompletionDelta:   existing.CompletionTokens,
			CachedTokensDelta: existing.CachedTokens,
			TotalTokensDelta:  existing.TotalTokens,
			CustomerDelta:     existing.ActualCustomerQuota,
			WholesaleDelta:    existing.ActualWholesaleQuota,
			UpstreamCostDelta: existing.UpstreamCostQuota,
		})
	})
}
