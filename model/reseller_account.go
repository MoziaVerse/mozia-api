package model

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ResellerCommercialModeWholesale = "wholesale"

	ResellerAccountLedgerTypeTopUp             = "topup"
	ResellerAccountLedgerTypeDeduct            = "deduct"
	ResellerAccountLedgerTypeCreditLimitAdjust = "credit_limit_adjust"
	ResellerAccountLedgerTypeConsume           = "consume"
	ResellerAccountLedgerTypeRefund            = "refund"
	ResellerAccountLedgerTypeTaskSettleDelta   = "task_settle_delta"
	ResellerAccountLedgerTypeMigrationInit     = "migration_init"

	ResellerPriceModeOfficialDiscount = "official_discount"
	ResellerPriceModeWholesaleMarkup  = "wholesale_markup"
	ResellerPriceModeCustomExpr       = "custom_expr"

	ResellerDefaultPricePlanCode = "default"
	ResellerDefaultPricePlanName = "默认零售价目表"

	ResellerMaxOfficialDiscountPPM                     int64 = 2_000_000  // 2.0x ceiling for official_discount multiplier (1 = 100%, 0.95 = 95%)
	ResellerMaxFactorPPM                               int64 = 10_000_000 // 10.0x ceiling for wholesale_markup
	MoziaResellerV2MigratedOptionKey                         = "mozia.reseller_v2_migrated"
	MoziaResellerDiscountMultiplierV2MigratedOptionKey       = "mozia.reseller_discount_multiplier_v2_migrated"
)

var (
	ErrInvalidResellerAccount               = errors.New("invalid reseller account parameters")
	ErrResellerWholesaleBalanceInsufficient = errors.New("reseller wholesale balance insufficient")
	ErrInvalidResellerPricePlan             = errors.New("invalid reseller price plan")
	ErrResellerPricePlanNotFound            = errors.New("reseller price plan not found")
	ErrResellerPricePlanCodeConflict        = errors.New("reseller price plan code already exists")
	ErrResellerDefaultPricePlanLocked       = errors.New("default reseller price plan cannot be deleted or disabled")
	ErrResellerPricePlanInUse               = errors.New("reseller price plan is assigned to customers")
	ErrInvalidResellerCustomerGrant         = errors.New("invalid reseller customer quota grant")
	ErrInvalidResellerRedemption            = errors.New("invalid reseller redemption request")
	ErrResellerRedemptionNotFound           = errors.New("reseller redemption code not found")

	resellerPricePlanCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,62}$`)
)

// ResellerAccount holds the wholesale prepaid pool and credit line for a WHOLESALE
// reseller. Customer retail consumption atomically reserves and settles wholesale
// cost against this account in real time.
type ResellerAccount struct {
	Id                                  int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId                          int    `json:"reseller_id" gorm:"not null;uniqueIndex:uq_reseller_accounts_reseller_id"`
	CommercialMode                      string `json:"commercial_mode" gorm:"type:varchar(24);not null;default:'wholesale'"`
	DefaultWholesaleOfficialDiscountPPM int64  `json:"default_wholesale_official_discount_ppm" gorm:"type:bigint;not null;default:1000000"`
	WholesaleBalanceQuota               int64  `json:"wholesale_balance_quota" gorm:"type:bigint;not null;default:0"`
	ReservedWholesaleQuota              int64  `json:"reserved_wholesale_quota" gorm:"type:bigint;not null;default:0"`
	CreditLimitQuota                    int64  `json:"credit_limit_quota" gorm:"type:bigint;not null;default:0"`
	WarningThresholdQuota               int64  `json:"warning_threshold_quota" gorm:"type:bigint;not null;default:0"`
	TotalRechargedQuota                 int64  `json:"total_recharged_quota" gorm:"type:bigint;not null;default:0"`
	TotalConsumedQuota                  int64  `json:"total_consumed_quota" gorm:"type:bigint;not null;default:0"`
	CreatedAt                           int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt                           int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

func (a ResellerAccount) AvailableWholesaleQuota() int64 {
	return a.WholesaleBalanceQuota + a.CreditLimitQuota - a.ReservedWholesaleQuota
}

type ResellerAccountView struct {
	ResellerId                       int     `json:"reseller_id"`
	CommercialMode                   string  `json:"commercial_mode"`
	DefaultWholesaleOfficialDiscount string  `json:"default_wholesale_official_discount"`
	WholesaleBalanceQuota            int64   `json:"wholesale_balance_quota"`
	WholesaleBalance                 float64 `json:"wholesale_balance"`
	ReservedWholesaleQuota           int64   `json:"reserved_wholesale_quota"`
	ReservedWholesaleBalance         float64 `json:"reserved_wholesale_balance"`
	CreditLimitQuota                 int64   `json:"credit_limit_quota"`
	CreditLimit                      float64 `json:"credit_limit"`
	AvailableWholesaleQuota          int64   `json:"available_wholesale_quota"`
	AvailableWholesaleBalance        float64 `json:"available_wholesale_balance"`
	WarningThresholdQuota            int64   `json:"warning_threshold_quota"`
	WarningThreshold                 float64 `json:"warning_threshold"`
	TotalRechargedQuota              int64   `json:"total_recharged_quota"`
	TotalRecharged                   float64 `json:"total_recharged"`
	TotalConsumedQuota               int64   `json:"total_consumed_quota"`
	TotalConsumed                    float64 `json:"total_consumed"`
	LowBalanceWarning                bool    `json:"low_balance_warning"`
	BalanceDisplayType               string  `json:"balance_display_type"`
	BalanceCurrencySymbol            string  `json:"balance_currency_symbol"`
	UpdatedAt                        int64   `json:"updated_at"`
}

// ResellerAccountLedger records every mutation to a ResellerAccount's wholesale
// balance or credit limit for B2B financial reconciliation.
type ResellerAccountLedger struct {
	Id                     int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId             int    `json:"reseller_id" gorm:"not null;index:idx_reseller_account_ledgers_reseller_time,priority:1"`
	EntryType              string `json:"entry_type" gorm:"type:varchar(32);not null;index"`
	DeltaQuota             int64  `json:"delta_quota" gorm:"type:bigint;not null;default:0"`
	BalanceBeforeQuota     int64  `json:"balance_before_quota" gorm:"type:bigint;not null;default:0"`
	BalanceAfterQuota      int64  `json:"balance_after_quota" gorm:"type:bigint;not null;default:0"`
	CreditLimitBeforeQuota int64  `json:"credit_limit_before_quota" gorm:"type:bigint;not null;default:0"`
	CreditLimitAfterQuota  int64  `json:"credit_limit_after_quota" gorm:"type:bigint;not null;default:0"`
	IdempotencyKey         string `json:"idempotency_key,omitempty" gorm:"type:varchar(128);not null;default:'';index"`
	ReferenceType          string `json:"reference_type" gorm:"type:varchar(64);not null;default:''"`
	ReferenceId            string `json:"reference_id" gorm:"type:varchar(128);not null;default:'';index"`
	Operator               string `json:"operator" gorm:"type:varchar(255);not null;default:''"`
	Note                   string `json:"note" gorm:"type:varchar(512);not null;default:''"`
	CreatedAt              int64  `json:"created_at" gorm:"type:bigint;not null;default:0;index:idx_reseller_account_ledgers_reseller_time,priority:2"`
}

type ResellerAccountLedgerPage struct {
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Total    int64                   `json:"total"`
	Items    []ResellerAccountLedger `json:"items"`
}

// ResellerPricePlan defines a reusable retail pricing template owned by a reseller.
// DefaultMode supports "official_discount" (e.g. 0.95x official) or
// "wholesale_markup" (cost-plus, e.g. 1.20x wholesale).
type ResellerPricePlan struct {
	Id               int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId       int    `json:"reseller_id" gorm:"not null;index;uniqueIndex:uq_reseller_price_plans_reseller_code,priority:1"`
	Code             string `json:"code" gorm:"type:varchar(64);not null;uniqueIndex:uq_reseller_price_plans_reseller_code,priority:2"`
	Name             string `json:"name" gorm:"type:varchar(128);not null"`
	IsDefault        bool   `json:"is_default" gorm:"not null;index"`
	DefaultMode      string `json:"default_mode" gorm:"type:varchar(32);not null"`
	DefaultFactorPPM int64  `json:"-" gorm:"type:bigint;not null"`
	Description      string `json:"description" gorm:"type:varchar(512);not null;default:''"`
	Enabled          bool   `json:"enabled" gorm:"not null"`
	CreatedAt        int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt        int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

type ResellerPricePlanItem struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	PricePlanId int64  `json:"price_plan_id" gorm:"type:bigint;not null;uniqueIndex:uq_reseller_price_plan_item,priority:1;index"`
	ResellerId  int    `json:"reseller_id" gorm:"not null;index"`
	ModelName   string `json:"model_name" gorm:"type:varchar(191);not null;uniqueIndex:uq_reseller_price_plan_item,priority:2;index"`
	Mode        string `json:"mode" gorm:"type:varchar(32);not null"`
	FactorPPM   int64  `json:"-" gorm:"type:bigint;not null;default:1000000"`
	Currency    string `json:"currency" gorm:"type:varchar(8);not null;default:'CNY'"`
	CustomExpr  string `json:"custom_expr" gorm:"type:text;not null"`
	Note        string `json:"note" gorm:"type:varchar(512);not null;default:''"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

type ResellerPricePlanItemView struct {
	Id          int64  `json:"id"`
	PricePlanId int64  `json:"price_plan_id"`
	Model       string `json:"model"`
	Mode        string `json:"mode"`
	Factor      string `json:"factor,omitempty"`
	Currency    string `json:"currency,omitempty"`
	CustomExpr  string `json:"custom_expr,omitempty"`
	Note        string `json:"note"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

type ResellerPricePlanView struct {
	Id                 int64                       `json:"id"`
	ResellerId         int                         `json:"reseller_id"`
	Code               string                      `json:"code"`
	Name               string                      `json:"name"`
	IsDefault          bool                        `json:"is_default"`
	DefaultMode        string                      `json:"default_mode"`
	DefaultFactor      string                      `json:"default_factor"`
	Description        string                      `json:"description"`
	Enabled            bool                        `json:"enabled"`
	BoundCustomerCount int                         `json:"bound_customer_count"`
	Items              []ResellerPricePlanItemView `json:"items"`
	CreatedAt          int64                       `json:"created_at"`
	UpdatedAt          int64                       `json:"updated_at"`
}

// ResellerUsageDaily pre-aggregates settled reseller consumption by UTC date,
// customer, and model so dashboard and reconciliation queries run in O(days * models)
// without loading or deserializing per-request rows in Go memory.
type ResellerUsageDaily struct {
	Id                int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId        int    `json:"reseller_id" gorm:"not null;index:idx_reseller_usage_daily_range,priority:1;uniqueIndex:uq_reseller_usage_daily_key,priority:1"`
	UsageDate         string `json:"usage_date" gorm:"type:varchar(10);not null;index:idx_reseller_usage_daily_range,priority:2;uniqueIndex:uq_reseller_usage_daily_key,priority:2"`
	CustomerId        int    `json:"customer_id" gorm:"not null;index;uniqueIndex:uq_reseller_usage_daily_key,priority:3"`
	ModelName         string `json:"model_name" gorm:"type:varchar(191);not null;index;uniqueIndex:uq_reseller_usage_daily_key,priority:4"`
	RequestCount      int64  `json:"request_count" gorm:"type:bigint;not null;default:0"`
	PromptTokens      int64  `json:"prompt_tokens" gorm:"type:bigint;not null;default:0"`
	CompletionTokens  int64  `json:"completion_tokens" gorm:"type:bigint;not null;default:0"`
	CachedTokens      int64  `json:"cached_tokens" gorm:"type:bigint;not null;default:0"`
	TotalTokens       int64  `json:"total_tokens" gorm:"type:bigint;not null;default:0"`
	CustomerQuota     int64  `json:"customer_quota" gorm:"type:bigint;not null;default:0"`
	WholesaleQuota    int64  `json:"wholesale_quota" gorm:"type:bigint;not null;default:0"`
	UpstreamCostQuota int64  `json:"upstream_cost_quota" gorm:"type:bigint;not null;default:0"`
	UpdatedAt         int64  `json:"updated_at" gorm:"type:bigint;not null;default:0"`
}

// ---------------------------------------------------------------------------
// Lock-free in-memory runtime snapshot for O(1) hot-path resolution
// ---------------------------------------------------------------------------

type resellerCachedPlan struct {
	Plan         ResellerPricePlan
	ItemsByModel map[string]ResellerPricePlanItem
}

type resellerCachedTenant struct {
	Reseller                     Reseller
	DefaultWholesaleDiscountPPM  int64
	HasAccount                   bool
	DefaultRetailPlan            *resellerCachedPlan
	PlansByID                    map[int64]*resellerCachedPlan
	WholesaleRulesByModel        map[string]ResellerPriceRule
	DefaultRetailRulesByModel    map[string]ResellerPriceRule
	CustomerRetailRulesByCustMod map[int]map[string]ResellerPriceRule
}

type resellerCachedCustomer struct {
	ResellerId     int
	CustomerId     int
	UserId         int
	PricePlanId    int64
	CustomerStatus string
	ResellerStatus string
}

type ResellerRuntimeSnapshot struct {
	sqlDB                *sql.DB
	hasUnlinkedCustomers bool
	TenantsByID          map[int]*resellerCachedTenant
	CustomersByUser      map[int][]resellerCachedCustomer
}

var resellerRuntimeCache atomic.Pointer[ResellerRuntimeSnapshot]

func InvalidateResellerRuntimeCache() {
	resellerRuntimeCache.Store(nil)
}

func TriggerResellerRuntimeSync() {
	if err := LoadResellerRuntimeCache(); err != nil {
		InvalidateResellerRuntimeCache()
		common.SysError("failed to reload reseller runtime cache: " + err.Error())
	}
	if DB != nil && DB.Migrator().HasTable(&SystemTask{}) {
		BumpSyncTopic(SyncTopicResellers)
	}
}

func (Reseller) AfterSave(*gorm.DB) error              { InvalidateResellerRuntimeCache(); return nil }
func (Reseller) AfterDelete(*gorm.DB) error            { InvalidateResellerRuntimeCache(); return nil }
func (ResellerCustomer) AfterSave(*gorm.DB) error      { InvalidateResellerRuntimeCache(); return nil }
func (ResellerCustomer) AfterDelete(*gorm.DB) error    { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPriceRule) AfterSave(*gorm.DB) error     { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPriceRule) AfterDelete(*gorm.DB) error   { InvalidateResellerRuntimeCache(); return nil }
func (ResellerAccount) AfterSave(*gorm.DB) error       { InvalidateResellerRuntimeCache(); return nil }
func (ResellerAccount) AfterDelete(*gorm.DB) error     { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPricePlan) AfterSave(*gorm.DB) error     { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPricePlan) AfterDelete(*gorm.DB) error   { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPricePlanItem) AfterSave(*gorm.DB) error { InvalidateResellerRuntimeCache(); return nil }
func (ResellerPricePlanItem) AfterDelete(*gorm.DB) error {
	InvalidateResellerRuntimeCache()
	return nil
}

func currentMainSQLDB() *sql.DB {
	if DB == nil {
		return nil
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return nil
	}
	return sqlDB
}

func GetResellerRuntimeSnapshot() (*ResellerRuntimeSnapshot, error) {
	sqlDB := currentMainSQLDB()
	if sqlDB == nil {
		return nil, nil
	}
	if snap := resellerRuntimeCache.Load(); snap != nil && snap.sqlDB == sqlDB {
		return snap, nil
	}
	if err := LoadResellerRuntimeCache(); err != nil {
		return nil, err
	}
	return resellerRuntimeCache.Load(), nil
}

func LoadResellerRuntimeCache() error {
	sqlDB := currentMainSQLDB()
	if sqlDB == nil || sqlDB.Ping() != nil {
		return nil
	}
	if !DB.Migrator().HasTable(&Reseller{}) || !DB.Migrator().HasTable(&ResellerCustomer{}) {
		resellerRuntimeCache.Store(&ResellerRuntimeSnapshot{
			sqlDB:           sqlDB,
			TenantsByID:     make(map[int]*resellerCachedTenant),
			CustomersByUser: make(map[int][]resellerCachedCustomer),
		})
		return nil
	}

	var resellers []Reseller
	if err := DB.Select("id", "name", "status", "model_access").Find(&resellers).Error; err != nil {
		return err
	}
	snap := &ResellerRuntimeSnapshot{
		sqlDB:           sqlDB,
		TenantsByID:     make(map[int]*resellerCachedTenant, len(resellers)),
		CustomersByUser: make(map[int][]resellerCachedCustomer),
	}
	for i := range resellers {
		snap.TenantsByID[resellers[i].Id] = &resellerCachedTenant{
			Reseller:                     resellers[i],
			DefaultWholesaleDiscountPPM:  ResellerDefaultMultiplierPPM,
			PlansByID:                    make(map[int64]*resellerCachedPlan),
			WholesaleRulesByModel:        make(map[string]ResellerPriceRule),
			DefaultRetailRulesByModel:    make(map[string]ResellerPriceRule),
			CustomerRetailRulesByCustMod: make(map[int]map[string]ResellerPriceRule),
		}
	}

	if DB.Migrator().HasTable(&ResellerAccount{}) {
		var accounts []ResellerAccount
		if err := DB.Select("reseller_id", "default_wholesale_official_discount_ppm").Find(&accounts).Error; err != nil {
			return err
		}
		for _, acc := range accounts {
			if tenant := snap.TenantsByID[acc.ResellerId]; tenant != nil {
				tenant.HasAccount = true
				if acc.DefaultWholesaleOfficialDiscountPPM > 0 {
					tenant.DefaultWholesaleDiscountPPM = acc.DefaultWholesaleOfficialDiscountPPM
				}
			}
		}
	}

	if DB.Migrator().HasTable(&ResellerPricePlan{}) {
		var plans []ResellerPricePlan
		if err := DB.Where("enabled = ?", true).Order("id ASC").Find(&plans).Error; err != nil {
			return err
		}
		allPlansByID := make(map[int64]*resellerCachedPlan, len(plans))
		for i := range plans {
			tenant := snap.TenantsByID[plans[i].ResellerId]
			if tenant == nil {
				continue
			}
			entry := &resellerCachedPlan{
				Plan:         plans[i],
				ItemsByModel: make(map[string]ResellerPricePlanItem),
			}
			tenant.PlansByID[plans[i].Id] = entry
			allPlansByID[plans[i].Id] = entry
			if plans[i].IsDefault || tenant.DefaultRetailPlan == nil {
				tenant.DefaultRetailPlan = entry
			}
		}
		if len(allPlansByID) > 0 && DB.Migrator().HasTable(&ResellerPricePlanItem{}) {
			var items []ResellerPricePlanItem
			if err := DB.Find(&items).Error; err != nil {
				return err
			}
			for _, item := range items {
				if planEntry := allPlansByID[item.PricePlanId]; planEntry != nil {
					planEntry.ItemsByModel[item.ModelName] = item
				}
			}
		}
	}

	if DB.Migrator().HasTable(&ResellerPriceRule{}) {
		now := common.GetTimestamp()
		var rules []ResellerPriceRule
		if err := DB.Where("effective_at <= ?", now).
			Order("reseller_id ASC, kind ASC, model_name ASC, customer_id ASC, version DESC, id DESC").
			Find(&rules).Error; err != nil {
			return err
		}
		type ruleKey struct {
			resellerId int
			kind       string
			modelName  string
			customerId int
		}
		seen := make(map[ruleKey]struct{}, len(rules))
		for _, rule := range rules {
			key := ruleKey{resellerId: rule.ResellerId, kind: rule.Kind, modelName: rule.ModelName, customerId: rule.CustomerId}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if !rule.Enabled {
				continue
			}
			tenant := snap.TenantsByID[rule.ResellerId]
			if tenant == nil {
				continue
			}
			if rule.Kind == ResellerPriceRuleKindWholesale {
				tenant.WholesaleRulesByModel[rule.ModelName] = rule
			} else if rule.Kind == ResellerPriceRuleKindRetail {
				if rule.CustomerId == 0 {
					tenant.DefaultRetailRulesByModel[rule.ModelName] = rule
				} else {
					byModel := tenant.CustomerRetailRulesByCustMod[rule.CustomerId]
					if byModel == nil {
						byModel = make(map[string]ResellerPriceRule)
						tenant.CustomerRetailRulesByCustMod[rule.CustomerId] = byModel
					}
					byModel[rule.ModelName] = rule
				}
			}
		}
	}

	// Build userId -> ResellerCustomer mapping across direct user_id, user_ssos, and users.oidc_id.
	var customers []ResellerCustomer
	if err := DB.Select("id", "reseller_id", "subject", "user_id", "price_plan_id", "status").Order("id ASC").Find(&customers).Error; err != nil {
		return err
	}
	ssoUsersByTenantSub := make(map[string][]int)
	ssoUsersBySub := make(map[string][]int)
	if DB.Migrator().HasTable(&UserSSO{}) {
		var ssos []UserSSO
		if err := DB.Select("reseller_id", "sso_sub", "user_id").Find(&ssos).Error; err != nil {
			return err
		}
		for _, sso := range ssos {
			if sso.UserId <= 0 || sso.SSOSub == "" {
				continue
			}
			tenantKey := strconv.Itoa(sso.ResellerId) + "\x00" + sso.SSOSub
			ssoUsersByTenantSub[tenantKey] = appendUniqueInt(ssoUsersByTenantSub[tenantKey], sso.UserId)
			if sso.ResellerId == 0 {
				ssoUsersBySub[sso.SSOSub] = appendUniqueInt(ssoUsersBySub[sso.SSOSub], sso.UserId)
			}
		}
	}
	oidcUsersBySub := make(map[string][]int)
	if DB.Migrator().HasTable(&User{}) {
		var oidcRows []struct {
			Id     int
			OidcId string
		}
		if err := DB.Model(&User{}).Select("id", "oidc_id").Where("oidc_id <> '' AND deleted_at IS NULL").Scan(&oidcRows).Error; err != nil {
			return err
		}
		for _, row := range oidcRows {
			oidcUsersBySub[row.OidcId] = appendUniqueInt(oidcUsersBySub[row.OidcId], row.Id)
		}
	}

	for _, cust := range customers {
		tenant := snap.TenantsByID[cust.ResellerId]
		resellerStatus := ResellerStatusSuspended
		if tenant != nil {
			resellerStatus = tenant.Reseller.Status
		}
		userIDs := make([]int, 0, 2)
		if cust.UserId > 0 {
			userIDs = appendUniqueInt(userIDs, cust.UserId)
		}
		tenantKey := strconv.Itoa(cust.ResellerId) + "\x00" + cust.Subject
		if tenantMatches := ssoUsersByTenantSub[tenantKey]; len(tenantMatches) > 0 {
			for _, uid := range tenantMatches {
				userIDs = appendUniqueInt(userIDs, uid)
			}
		} else if cust.UserId == 0 {
			// Legacy pre-migration rows without user_id or tenant-scoped UserSSO fall back to subject match.
			for _, uid := range ssoUsersBySub[cust.Subject] {
				userIDs = appendUniqueInt(userIDs, uid)
			}
			for _, uid := range oidcUsersBySub[cust.Subject] {
				userIDs = appendUniqueInt(userIDs, uid)
			}
		}
		if len(userIDs) == 0 {
			snap.hasUnlinkedCustomers = true
		}
		for _, uid := range userIDs {
			entry := resellerCachedCustomer{
				ResellerId:     cust.ResellerId,
				CustomerId:     cust.Id,
				UserId:         uid,
				PricePlanId:    cust.PricePlanId,
				CustomerStatus: cust.Status,
				ResellerStatus: resellerStatus,
			}
			existing := snap.CustomersByUser[uid]
			alreadyAdded := slices.ContainsFunc(existing, func(c resellerCachedCustomer) bool {
				return c.CustomerId == entry.CustomerId
			})
			if !alreadyAdded {
				snap.CustomersByUser[uid] = append(existing, entry)
			}
		}
	}

	resellerRuntimeCache.Store(snap)
	return nil
}

func appendUniqueInt(list []int, value int) []int {
	if slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}

func resolveUserTenantResellerIdTx(tx *gorm.DB, userId int) (int, error) {
	if userId <= 0 {
		return 0, errors.New("invalid user id")
	}
	var user User
	if err := tx.Select("id", "reseller_id").Where("id = ? AND deleted_at IS NULL", userId).Take(&user).Error; err != nil {
		return 0, err
	}
	if user.ResellerId > 0 {
		return user.ResellerId, nil
	}
	if !tx.Migrator().HasTable(&ResellerCustomer{}) {
		return 0, nil
	}
	var cust ResellerCustomer
	if err := tx.Select("reseller_id").Where("user_id = ? AND status = ?", userId, ResellerCustomerStatusActive).Order("id ASC").First(&cust).Error; err == nil {
		return cust.ResellerId, nil
	}
	if tx.Migrator().HasTable(&UserSSO{}) {
		err := tx.Table("reseller_customers AS rc").
			Select("rc.reseller_id").
			Joins("JOIN user_ssos AS us ON us.sso_sub = rc.subject AND us.user_id = ?", userId).
			Where("rc.status = ? AND rc.user_id = 0 AND us.reseller_id IN (0, rc.reseller_id)", ResellerCustomerStatusActive).
			Order("rc.id ASC").
			Limit(1).
			Scan(&cust).Error
		if err == nil && cust.ResellerId > 0 {
			return cust.ResellerId, nil
		}
	}
	return 0, nil
}

// ---------------------------------------------------------------------------
// ResellerAccount Financial Operations & Dual-Ledger Helpers
// ---------------------------------------------------------------------------

func formatResellerAccountView(account ResellerAccount) ResellerAccountView {
	available := account.AvailableWholesaleQuota()
	lowWarning := available <= 0 || (account.WarningThresholdQuota > 0 && available <= account.WarningThresholdQuota)
	discountPPM := account.DefaultWholesaleOfficialDiscountPPM
	if discountPPM <= 0 {
		discountPPM = ResellerDefaultMultiplierPPM
	}
	return ResellerAccountView{
		ResellerId:                       account.ResellerId,
		CommercialMode:                   ResellerCommercialModeWholesale,
		DefaultWholesaleOfficialDiscount: FormatResellerMultiplier(discountPPM),
		WholesaleBalanceQuota:            account.WholesaleBalanceQuota,
		WholesaleBalance:                 resellerBalanceAmount64(account.WholesaleBalanceQuota),
		ReservedWholesaleQuota:           account.ReservedWholesaleQuota,
		ReservedWholesaleBalance:         resellerBalanceAmount64(account.ReservedWholesaleQuota),
		CreditLimitQuota:                 account.CreditLimitQuota,
		CreditLimit:                      resellerBalanceAmount64(account.CreditLimitQuota),
		AvailableWholesaleQuota:          available,
		AvailableWholesaleBalance:        resellerBalanceAmount64(available),
		WarningThresholdQuota:            account.WarningThresholdQuota,
		WarningThreshold:                 resellerBalanceAmount64(account.WarningThresholdQuota),
		TotalRechargedQuota:              account.TotalRechargedQuota,
		TotalRecharged:                   resellerBalanceAmount64(account.TotalRechargedQuota),
		TotalConsumedQuota:               account.TotalConsumedQuota,
		TotalConsumed:                    resellerBalanceAmount64(account.TotalConsumedQuota),
		LowBalanceWarning:                lowWarning,
		BalanceDisplayType:               resellerDisplayType(),
		BalanceCurrencySymbol:            resellerCurrencySymbol(),
		UpdatedAt:                        account.UpdatedAt,
	}
}

func ensureResellerAccountTx(tx *gorm.DB, resellerId int, defaultWholesaleDiscountPPM int64) (*ResellerAccount, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerAccount
	}
	if defaultWholesaleDiscountPPM <= 0 {
		defaultWholesaleDiscountPPM = ResellerDefaultMultiplierPPM
	}
	var account ResellerAccount
	err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error
	if err == nil {
		return &account, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	createRow := ResellerAccount{
		ResellerId:                          resellerId,
		CommercialMode:                      ResellerCommercialModeWholesale,
		DefaultWholesaleOfficialDiscountPPM: defaultWholesaleDiscountPPM,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "reseller_id"}},
		DoNothing: true,
	}).Create(&createRow).Error; err != nil {
		return nil, err
	}
	if err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

func GetResellerAccountView(resellerId int) (*ResellerAccountView, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerAccount
	}
	var reseller Reseller
	if err := DB.Select("id").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrResellerNotFound
		}
		return nil, err
	}
	var account *ResellerAccount
	err := DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		account, txErr = ensureResellerAccountTx(tx, resellerId, ResellerDefaultMultiplierPPM)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	view := formatResellerAccountView(*account)
	return &view, nil
}

type ResellerAccountAdjustParams struct {
	ResellerId     int
	DeltaQuota     int64 // positive for topup, negative for deduction
	IdempotencyKey string
	ReferenceType  string
	ReferenceId    string
	Operator       string
	Note           string
}

func AdjustResellerWholesaleBalance(params ResellerAccountAdjustParams) (*ResellerAccountView, *ResellerAccountLedger, bool, error) {
	params.IdempotencyKey = strings.TrimSpace(params.IdempotencyKey)
	params.ReferenceType = strings.TrimSpace(params.ReferenceType)
	params.ReferenceId = strings.TrimSpace(params.ReferenceId)
	params.Operator = strings.TrimSpace(params.Operator)
	params.Note = strings.TrimSpace(params.Note)

	if params.ResellerId < 1 || params.DeltaQuota == 0 ||
		len(params.IdempotencyKey) > 128 || len(params.ReferenceType) > 64 || len(params.ReferenceId) > 128 ||
		params.Operator == "" || len(params.Operator) > 255 || utf8.RuneCountInString(params.Note) > 512 {
		return nil, nil, false, ErrInvalidResellerAccount
	}
	absDelta := params.DeltaQuota
	if absDelta < 0 {
		if absDelta == math.MinInt64 {
			return nil, nil, false, ErrInvalidResellerAccount
		}
		absDelta = -absDelta
	}
	if absDelta > common.MaxWalletQuota {
		return nil, nil, false, ErrInvalidResellerAccount
	}

	entryType := ResellerAccountLedgerTypeTopUp
	if params.DeltaQuota < 0 {
		entryType = ResellerAccountLedgerTypeDeduct
	}

	var account *ResellerAccount
	var ledger *ResellerAccountLedger
	applied := false

	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := tx.Select("id").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		var txErr error
		account, txErr = ensureResellerAccountTx(tx, params.ResellerId, ResellerDefaultMultiplierPPM)
		if txErr != nil {
			return txErr
		}
		if params.IdempotencyKey != "" {
			var existing ResellerAccountLedger
			err := tx.Where("reseller_id = ? AND idempotency_key = ?", params.ResellerId, params.IdempotencyKey).
				Order("id DESC").
				First(&existing).Error
			if err == nil {
				if existing.DeltaQuota != params.DeltaQuota {
					return ErrResellerConflict
				}
				ledger = &existing
				applied = false
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}

		if params.DeltaQuota > 0 && account.WholesaleBalanceQuota > math.MaxInt64-params.DeltaQuota {
			return ErrResellerQuotaOverflow
		}
		newBalance := account.WholesaleBalanceQuota + params.DeltaQuota
		if params.DeltaQuota < 0 && newBalance+account.CreditLimitQuota-account.ReservedWholesaleQuota < 0 {
			return ErrResellerWholesaleBalanceInsufficient
		}

		now := common.GetTimestamp()
		updates := map[string]any{
			"wholesale_balance_quota": newBalance,
			"updated_at":              now,
		}
		if params.DeltaQuota > 0 {
			updates["total_recharged_quota"] = account.TotalRechargedQuota + params.DeltaQuota
		} else {
			updates["total_recharged_quota"] = max(account.TotalRechargedQuota+params.DeltaQuota, 0)
		}
		if err := tx.Model(&ResellerAccount{}).Where("id = ?", account.Id).Updates(updates).Error; err != nil {
			return err
		}

		newLedger := ResellerAccountLedger{
			ResellerId:             params.ResellerId,
			EntryType:              entryType,
			DeltaQuota:             params.DeltaQuota,
			BalanceBeforeQuota:     account.WholesaleBalanceQuota,
			BalanceAfterQuota:      newBalance,
			CreditLimitBeforeQuota: account.CreditLimitQuota,
			CreditLimitAfterQuota:  account.CreditLimitQuota,
			IdempotencyKey:         params.IdempotencyKey,
			ReferenceType:          params.ReferenceType,
			ReferenceId:            params.ReferenceId,
			Operator:               params.Operator,
			Note:                   params.Note,
			CreatedAt:              now,
		}
		if err := tx.Create(&newLedger).Error; err != nil {
			return err
		}

		account.WholesaleBalanceQuota = newBalance
		if params.DeltaQuota > 0 {
			account.TotalRechargedQuota += params.DeltaQuota
		} else {
			account.TotalRechargedQuota = max(account.TotalRechargedQuota+params.DeltaQuota, 0)
		}
		account.UpdatedAt = now
		ledger = &newLedger
		applied = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	view := formatResellerAccountView(*account)
	return &view, ledger, applied, nil
}

type UpdateResellerAccountPolicyParams struct {
	ResellerId                          int
	CreditLimitQuota                    *int64
	WarningThresholdQuota               *int64
	DefaultWholesaleOfficialDiscountPPM *int64
	Operator                            string
	Note                                string
}

func UpdateResellerAccountPolicy(params UpdateResellerAccountPolicyParams) (*ResellerAccountView, error) {
	params.Operator = strings.TrimSpace(params.Operator)
	params.Note = strings.TrimSpace(params.Note)
	if params.ResellerId < 1 || params.Operator == "" || len(params.Operator) > 255 || utf8.RuneCountInString(params.Note) > 512 {
		return nil, ErrInvalidResellerAccount
	}
	if params.CreditLimitQuota == nil && params.WarningThresholdQuota == nil && params.DefaultWholesaleOfficialDiscountPPM == nil {
		return nil, ErrInvalidResellerAccount
	}
	if params.CreditLimitQuota != nil && (*params.CreditLimitQuota < 0 || *params.CreditLimitQuota > common.MaxWalletQuota) {
		return nil, ErrInvalidResellerAccount
	}
	if params.WarningThresholdQuota != nil && (*params.WarningThresholdQuota < 0 || *params.WarningThresholdQuota > common.MaxWalletQuota) {
		return nil, ErrInvalidResellerAccount
	}
	if params.DefaultWholesaleOfficialDiscountPPM != nil && (*params.DefaultWholesaleOfficialDiscountPPM <= 0 || *params.DefaultWholesaleOfficialDiscountPPM > ResellerMaxOfficialDiscountPPM) {
		return nil, ErrInvalidResellerPriceRule
	}

	var account *ResellerAccount
	discountChanged := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := lockForUpdate(tx).Select("id").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		var txErr error
		account, txErr = ensureResellerAccountTx(tx, params.ResellerId, ResellerDefaultMultiplierPPM)
		if txErr != nil {
			return txErr
		}
		if params.DefaultWholesaleOfficialDiscountPPM != nil {
			if err := validateDefaultWholesaleDiscountAgainstRetailTx(tx, params.ResellerId, *params.DefaultWholesaleOfficialDiscountPPM); err != nil {
				return err
			}
			discountChanged = account.DefaultWholesaleOfficialDiscountPPM != *params.DefaultWholesaleOfficialDiscountPPM
		}

		now := common.GetTimestamp()
		updates := map[string]any{"updated_at": now}
		creditBefore := account.CreditLimitQuota
		creditAfter := creditBefore
		if params.CreditLimitQuota != nil {
			creditAfter = *params.CreditLimitQuota
			updates["credit_limit_quota"] = creditAfter
			account.CreditLimitQuota = creditAfter
		}
		if params.WarningThresholdQuota != nil {
			updates["warning_threshold_quota"] = *params.WarningThresholdQuota
			account.WarningThresholdQuota = *params.WarningThresholdQuota
		}
		if params.DefaultWholesaleOfficialDiscountPPM != nil {
			updates["default_wholesale_official_discount_ppm"] = *params.DefaultWholesaleOfficialDiscountPPM
			account.DefaultWholesaleOfficialDiscountPPM = *params.DefaultWholesaleOfficialDiscountPPM
		}
		if err := tx.Model(&ResellerAccount{}).Where("id = ?", account.Id).Updates(updates).Error; err != nil {
			return err
		}
		if creditAfter != creditBefore {
			ledger := ResellerAccountLedger{
				ResellerId:             params.ResellerId,
				EntryType:              ResellerAccountLedgerTypeCreditLimitAdjust,
				DeltaQuota:             0,
				BalanceBeforeQuota:     account.WholesaleBalanceQuota,
				BalanceAfterQuota:      account.WholesaleBalanceQuota,
				CreditLimitBeforeQuota: creditBefore,
				CreditLimitAfterQuota:  creditAfter,
				ReferenceType:          "credit_policy",
				Operator:               params.Operator,
				Note:                   params.Note,
				CreatedAt:              now,
			}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
		}
		account.UpdatedAt = now
		return nil
	})
	if err != nil {
		return nil, err
	}
	if discountChanged {
		TriggerResellerRuntimeSync()
	}
	view := formatResellerAccountView(*account)
	return &view, nil
}

func ListResellerAccountLedgers(resellerId int, page int, pageSize int, entryType string) (*ResellerAccountLedgerPage, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerAccount
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	var reseller Reseller
	if err := DB.Select("id").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrResellerNotFound
		}
		return nil, err
	}
	query := DB.Model(&ResellerAccountLedger{}).Where("reseller_id = ?", resellerId)
	entryType = strings.TrimSpace(entryType)
	if entryType != "" {
		query = query.Where("entry_type = ?", entryType)
	}
	result := &ResellerAccountLedgerPage{
		Page:     page,
		PageSize: pageSize,
		Items:    make([]ResellerAccountLedger, 0),
	}
	if err := query.Count(&result.Total).Error; err != nil {
		return nil, err
	}
	if err := query.Order("created_at DESC, id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&result.Items).Error; err != nil {
		return nil, err
	}
	return result, nil
}

func reserveResellerWholesaleQuotaTx(tx *gorm.DB, resellerId int, estimatedWholesaleQuota int64) (bool, error) {
	if estimatedWholesaleQuota < 0 {
		return false, ErrInvalidResellerPriceRule
	}
	if !tx.Migrator().HasTable(&ResellerAccount{}) {
		return false, nil
	}
	var account ResellerAccount
	err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if estimatedWholesaleQuota == 0 {
		if account.AvailableWholesaleQuota() < 0 {
			return true, ErrResellerWholesaleBalanceInsufficient
		}
		return true, nil
	}
	res := tx.Model(&ResellerAccount{}).
		Where("id = ? AND (wholesale_balance_quota + credit_limit_quota - reserved_wholesale_quota) >= ?", account.Id, estimatedWholesaleQuota).
		Updates(map[string]any{
			"reserved_wholesale_quota": gorm.Expr("reserved_wholesale_quota + ?", estimatedWholesaleQuota),
			"updated_at":               common.GetTimestamp(),
		})
	if res.Error != nil {
		return true, res.Error
	}
	if res.RowsAffected == 0 {
		return true, ErrResellerWholesaleBalanceInsufficient
	}
	return true, nil
}

func releaseResellerWholesaleReservationTx(tx *gorm.DB, resellerId int, estimatedWholesaleQuota int64) error {
	if estimatedWholesaleQuota <= 0 || !tx.Migrator().HasTable(&ResellerAccount{}) {
		return nil
	}
	var account ResellerAccount
	err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	newReserved := max(account.ReservedWholesaleQuota-estimatedWholesaleQuota, 0)
	return tx.Model(&ResellerAccount{}).
		Where("id = ?", account.Id).
		Updates(map[string]any{
			"reserved_wholesale_quota": newReserved,
			"updated_at":               common.GetTimestamp(),
		}).Error
}

func settleResellerWholesaleQuotaTx(tx *gorm.DB, resellerId int, estimatedWholesaleQuota int64, actualWholesaleQuota int64, requestId string) error {
	if !tx.Migrator().HasTable(&ResellerAccount{}) {
		return nil
	}
	var account ResellerAccount
	err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	newReserved := max(account.ReservedWholesaleQuota-estimatedWholesaleQuota, 0)
	newBalance := account.WholesaleBalanceQuota - actualWholesaleQuota
	newConsumed := max(account.TotalConsumedQuota+actualWholesaleQuota, 0)
	if err := tx.Model(&ResellerAccount{}).
		Where("id = ?", account.Id).
		Updates(map[string]any{
			"wholesale_balance_quota":  newBalance,
			"reserved_wholesale_quota": newReserved,
			"total_consumed_quota":     newConsumed,
			"updated_at":               now,
		}).Error; err != nil {
		return err
	}
	if actualWholesaleQuota != 0 && tx.Migrator().HasTable(&ResellerAccountLedger{}) {
		ledger := ResellerAccountLedger{
			ResellerId:             resellerId,
			EntryType:              ResellerAccountLedgerTypeConsume,
			DeltaQuota:             -actualWholesaleQuota,
			BalanceBeforeQuota:     account.WholesaleBalanceQuota,
			BalanceAfterQuota:      newBalance,
			CreditLimitBeforeQuota: account.CreditLimitQuota,
			CreditLimitAfterQuota:  account.CreditLimitQuota,
			ReferenceType:          "relay_request",
			ReferenceId:            requestId,
			Operator:               "system",
			CreatedAt:              now,
		}
		if err := tx.Create(&ledger).Error; err != nil {
			return err
		}
	}
	return nil
}

func adjustSettledResellerWholesaleQuotaTx(tx *gorm.DB, resellerId int, wholesaleDelta int64, entryType string, referenceType string, referenceId string) error {
	if wholesaleDelta == 0 || !tx.Migrator().HasTable(&ResellerAccount{}) {
		return nil
	}
	var account ResellerAccount
	err := lockForUpdate(tx).Where("reseller_id = ?", resellerId).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	newBalance := account.WholesaleBalanceQuota - wholesaleDelta
	newConsumed := max(account.TotalConsumedQuota+wholesaleDelta, 0)
	if err := tx.Model(&ResellerAccount{}).
		Where("id = ?", account.Id).
		Updates(map[string]any{
			"wholesale_balance_quota": newBalance,
			"total_consumed_quota":    newConsumed,
			"updated_at":              now,
		}).Error; err != nil {
		return err
	}
	if tx.Migrator().HasTable(&ResellerAccountLedger{}) {
		ledger := ResellerAccountLedger{
			ResellerId:             resellerId,
			EntryType:              entryType,
			DeltaQuota:             -wholesaleDelta,
			BalanceBeforeQuota:     account.WholesaleBalanceQuota,
			BalanceAfterQuota:      newBalance,
			CreditLimitBeforeQuota: account.CreditLimitQuota,
			CreditLimitAfterQuota:  account.CreditLimitQuota,
			ReferenceType:          referenceType,
			ReferenceId:            referenceId,
			Operator:               "system",
			CreatedAt:              now,
		}
		if err := tx.Create(&ledger).Error; err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// ResellerPricePlan & ResellerPricePlanItem CRUD
// ---------------------------------------------------------------------------

func ensureResellerDefaultPricePlanTx(tx *gorm.DB, resellerId int) (*ResellerPricePlan, error) {
	var plan ResellerPricePlan
	err := tx.Where("reseller_id = ? AND is_default = ?", resellerId, true).Order("id ASC").First(&plan).Error
	if err == nil {
		return &plan, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	created := ResellerPricePlan{
		ResellerId:       resellerId,
		Code:             ResellerDefaultPricePlanCode,
		Name:             ResellerDefaultPricePlanName,
		IsDefault:        true,
		DefaultMode:      ResellerPriceModeOfficialDiscount,
		DefaultFactorPPM: ResellerDefaultMultiplierPPM,
		Enabled:          true,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "reseller_id"}, {Name: "code"}},
		DoNothing: true,
	}).Create(&created).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("reseller_id = ? AND code = ?", resellerId, ResellerDefaultPricePlanCode).First(&plan).Error; err != nil {
		return nil, err
	}
	return &plan, nil
}

func (item ResellerPricePlanItem) View() ResellerPricePlanItemView {
	view := ResellerPricePlanItemView{
		Id:          item.Id,
		PricePlanId: item.PricePlanId,
		Model:       item.ModelName,
		Mode:        item.Mode,
		Note:        item.Note,
		CreatedAt:   item.CreatedAt,
		UpdatedAt:   item.UpdatedAt,
	}
	if item.Mode == ResellerPriceModeCustomExpr {
		view.Currency = item.Currency
		view.CustomExpr = item.CustomExpr
	} else {
		view.Factor = FormatResellerMultiplier(item.FactorPPM)
	}
	return view
}

func formatResellerPricePlanView(plan ResellerPricePlan, items []ResellerPricePlanItem, boundCount int) ResellerPricePlanView {
	itemViews := make([]ResellerPricePlanItemView, 0, len(items))
	for _, item := range items {
		itemViews = append(itemViews, item.View())
	}
	return ResellerPricePlanView{
		Id:                 plan.Id,
		ResellerId:         plan.ResellerId,
		Code:               plan.Code,
		Name:               plan.Name,
		IsDefault:          plan.IsDefault,
		DefaultMode:        plan.DefaultMode,
		DefaultFactor:      FormatResellerMultiplier(plan.DefaultFactorPPM),
		Description:        plan.Description,
		Enabled:            plan.Enabled,
		BoundCustomerCount: boundCount,
		Items:              itemViews,
		CreatedAt:          plan.CreatedAt,
		UpdatedAt:          plan.UpdatedAt,
	}
}

func ListResellerPricePlans(resellerId int) ([]ResellerPricePlanView, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerPricePlan
	}
	var reseller Reseller
	if err := DB.Select("id").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrResellerNotFound
		}
		return nil, err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		_, err := ensureResellerDefaultPricePlanTx(tx, resellerId)
		return err
	}); err != nil {
		return nil, err
	}

	var plans []ResellerPricePlan
	if err := DB.Where("reseller_id = ?", resellerId).Order("is_default DESC, id ASC").Find(&plans).Error; err != nil {
		return nil, err
	}
	var items []ResellerPricePlanItem
	if err := DB.Where("reseller_id = ?", resellerId).Order("model_name ASC, id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	itemsByPlan := make(map[int64][]ResellerPricePlanItem, len(plans))
	for _, item := range items {
		itemsByPlan[item.PricePlanId] = append(itemsByPlan[item.PricePlanId], item)
	}

	var customerCounts []struct {
		PricePlanId int64
		Count       int
	}
	if err := DB.Model(&ResellerCustomer{}).
		Select("price_plan_id, COUNT(*) AS count").
		Where("reseller_id = ?", resellerId).
		Group("price_plan_id").
		Scan(&customerCounts).Error; err != nil {
		return nil, err
	}
	countMap := make(map[int64]int, len(customerCounts))
	defaultImplicitCount := 0
	for _, row := range customerCounts {
		if row.PricePlanId == 0 {
			defaultImplicitCount = row.Count
		} else {
			countMap[row.PricePlanId] = row.Count
		}
	}

	views := make([]ResellerPricePlanView, 0, len(plans))
	for _, plan := range plans {
		bound := countMap[plan.Id]
		if plan.IsDefault {
			bound += defaultImplicitCount
		}
		views = append(views, formatResellerPricePlanView(plan, itemsByPlan[plan.Id], bound))
	}
	return views, nil
}

type SaveResellerPricePlanParams struct {
	ResellerId    int
	Code          string
	Name          string
	DefaultMode   string
	DefaultFactor string
	Description   string
	Enabled       *bool
	IsDefault     *bool
}

func validateResellerPlanDefaultRule(tx *gorm.DB, resellerId int, mode string, factorStr string) (string, int64, error) {
	mode = strings.TrimSpace(mode)
	factorPPM, err := ParseResellerMultiplier(factorStr)
	if err != nil || factorPPM <= 0 || factorPPM > ResellerMaxFactorPPM {
		return "", 0, ErrInvalidResellerPricePlan
	}
	switch mode {
	case ResellerPriceModeWholesaleMarkup:
		if factorPPM < ResellerDefaultMultiplierPPM {
			return "", 0, ErrResellerPriceMarginConflict
		}
		return mode, factorPPM, nil
	case ResellerPriceModeOfficialDiscount:
		if factorPPM > ResellerMaxOfficialDiscountPPM {
			return "", 0, ErrInvalidResellerPricePlan
		}
		account, err := ensureResellerAccountTx(tx, resellerId, ResellerDefaultMultiplierPPM)
		if err != nil {
			return "", 0, err
		}
		if factorPPM < account.DefaultWholesaleOfficialDiscountPPM {
			return "", 0, ErrResellerPriceMarginConflict
		}
		return mode, factorPPM, nil
	default:
		return "", 0, ErrInvalidResellerPricePlan
	}
}

func CreateResellerPricePlan(params SaveResellerPricePlanParams) (*ResellerPricePlanView, error) {
	code := strings.ToLower(strings.TrimSpace(params.Code))
	name := strings.TrimSpace(params.Name)
	desc := strings.TrimSpace(params.Description)
	if params.ResellerId < 1 || !resellerPricePlanCodePattern.MatchString(code) ||
		!validResellerName(name) || utf8.RuneCountInString(desc) > 512 {
		return nil, ErrInvalidResellerPricePlan
	}
	enabled := true
	if params.Enabled != nil {
		enabled = *params.Enabled
	}
	makeDefault := params.IsDefault != nil && *params.IsDefault
	if makeDefault && !enabled {
		return nil, ErrResellerDefaultPricePlanLocked
	}

	var created ResellerPricePlan
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := lockForUpdate(tx).Select("id").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		if _, err := ensureResellerDefaultPricePlanTx(tx, params.ResellerId); err != nil {
			return err
		}
		mode, factorPPM, err := validateResellerPlanDefaultRule(tx, params.ResellerId, params.DefaultMode, params.DefaultFactor)
		if err != nil {
			return err
		}
		if makeDefault {
			if err := tx.Model(&ResellerPricePlan{}).Where("reseller_id = ? AND is_default = ?", params.ResellerId, true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		created = ResellerPricePlan{
			ResellerId:       params.ResellerId,
			Code:             code,
			Name:             name,
			IsDefault:        makeDefault,
			DefaultMode:      mode,
			DefaultFactorPPM: factorPPM,
			Description:      desc,
			Enabled:          enabled,
		}
		if err := tx.Create(&created).Error; err != nil {
			if isResellerUniqueConstraintError(err) {
				return ErrResellerPricePlanCodeConflict
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	view := formatResellerPricePlanView(created, nil, 0)
	return &view, nil
}

func UpdateResellerPricePlan(resellerId int, planId int64, params SaveResellerPricePlanParams) (*ResellerPricePlanView, error) {
	name := strings.TrimSpace(params.Name)
	desc := strings.TrimSpace(params.Description)
	if resellerId < 1 || planId < 1 || !validResellerName(name) || utf8.RuneCountInString(desc) > 512 {
		return nil, ErrInvalidResellerPricePlan
	}

	var updated ResellerPricePlan
	var items []ResellerPricePlanItem
	var boundCount int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := lockForUpdate(tx).Select("id").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		if err := lockForUpdate(tx).Where("id = ? AND reseller_id = ?", planId, resellerId).Take(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerPricePlanNotFound
			}
			return err
		}
		mode, factorPPM, err := validateResellerPlanDefaultRule(tx, resellerId, params.DefaultMode, params.DefaultFactor)
		if err != nil {
			return err
		}
		enabled := updated.Enabled
		if params.Enabled != nil {
			enabled = *params.Enabled
		}
		makeDefault := updated.IsDefault
		if params.IsDefault != nil {
			makeDefault = *params.IsDefault
		}
		if updated.IsDefault && (!enabled || !makeDefault) {
			return ErrResellerDefaultPricePlanLocked
		}
		if makeDefault && !enabled {
			return ErrResellerDefaultPricePlanLocked
		}
		if makeDefault && !updated.IsDefault {
			if err := tx.Model(&ResellerPricePlan{}).Where("reseller_id = ? AND is_default = ?", resellerId, true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&updated).Updates(map[string]any{
			"name":               name,
			"is_default":         makeDefault,
			"default_mode":       mode,
			"default_factor_ppm": factorPPM,
			"description":        desc,
			"enabled":            enabled,
		}).Error; err != nil {
			return err
		}
		updated.Name = name
		updated.IsDefault = makeDefault
		updated.DefaultMode = mode
		updated.DefaultFactorPPM = factorPPM
		updated.Description = desc
		updated.Enabled = enabled
		if err := tx.Where("price_plan_id = ?", updated.Id).Order("model_name ASC").Find(&items).Error; err != nil {
			return err
		}
		if updated.IsDefault {
			return tx.Model(&ResellerCustomer{}).Where("reseller_id = ? AND price_plan_id IN ?", resellerId, []int64{0, updated.Id}).Count(&boundCount).Error
		}
		return tx.Model(&ResellerCustomer{}).Where("reseller_id = ? AND price_plan_id = ?", resellerId, updated.Id).Count(&boundCount).Error
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	view := formatResellerPricePlanView(updated, items, int(boundCount))
	return &view, nil
}

func DeleteResellerPricePlan(resellerId int, planId int64) error {
	if resellerId < 1 || planId < 1 {
		return ErrInvalidResellerPricePlan
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var plan ResellerPricePlan
		if err := lockForUpdate(tx).Where("id = ? AND reseller_id = ?", planId, resellerId).Take(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerPricePlanNotFound
			}
			return err
		}
		if plan.IsDefault {
			return ErrResellerDefaultPricePlanLocked
		}
		var bound int64
		if err := tx.Model(&ResellerCustomer{}).Where("reseller_id = ? AND price_plan_id = ?", resellerId, planId).Count(&bound).Error; err != nil {
			return err
		}
		if bound > 0 {
			return ErrResellerPricePlanInUse
		}
		if err := tx.Where("price_plan_id = ?", planId).Delete(&ResellerPricePlanItem{}).Error; err != nil {
			return err
		}
		return tx.Delete(&plan).Error
	})
	if err != nil {
		return err
	}
	TriggerResellerRuntimeSync()
	return nil
}

type UpsertResellerPricePlanItemParams struct {
	ResellerId  int
	PricePlanId int64
	ModelName   string
	Mode        string
	Factor      string
	Currency    string
	CustomExpr  string
	Note        string
}

func validateResellerCustomExpr(modelName string, rawExpr string, rawCurrency string) (string, string, error) {
	expr := strings.TrimSpace(rawExpr)
	if expr == "" || len(expr) > 20000 {
		return "", "", ErrInvalidResellerPricePlan
	}
	currency := strings.ToUpper(strings.TrimSpace(rawCurrency))
	if currency == "" {
		currency = "CNY"
	}
	if currency != "CNY" && currency != "USD" {
		return "", "", ErrInvalidResellerPricePlan
	}
	if err := billing_setting.SmokeTestAnyBillingExpr(modelName, expr); err != nil {
		return "", "", ErrInvalidResellerPricePlan
	}
	return expr, currency, nil
}

func UpsertResellerPricePlanItem(params UpsertResellerPricePlanItemParams) (*ResellerPricePlanItemView, error) {
	modelName := strings.TrimSpace(params.ModelName)
	mode := strings.TrimSpace(params.Mode)
	note := strings.TrimSpace(params.Note)
	if params.ResellerId < 1 || params.PricePlanId < 1 || modelName == "" || len(modelName) > 191 || utf8.RuneCountInString(note) > 512 {
		return nil, ErrInvalidResellerPricePlan
	}

	var factorPPM int64 = ResellerDefaultMultiplierPPM
	currency := "CNY"
	customExpr := ""
	switch mode {
	case ResellerPriceModeOfficialDiscount, ResellerPriceModeWholesaleMarkup:
		parsed, err := ParseResellerMultiplier(params.Factor)
		if err != nil || parsed <= 0 || parsed > ResellerMaxFactorPPM {
			return nil, ErrInvalidResellerPricePlan
		}
		if mode == ResellerPriceModeOfficialDiscount && parsed > ResellerMaxOfficialDiscountPPM {
			return nil, ErrInvalidResellerPricePlan
		}
		if mode == ResellerPriceModeWholesaleMarkup && parsed < ResellerDefaultMultiplierPPM {
			return nil, ErrResellerPriceMarginConflict
		}
		factorPPM = parsed
	case ResellerPriceModeCustomExpr:
		validatedExpr, validatedCurrency, err := validateResellerCustomExpr(modelName, params.CustomExpr, params.Currency)
		if err != nil {
			return nil, err
		}
		customExpr = validatedExpr
		currency = validatedCurrency
	default:
		return nil, ErrInvalidResellerPricePlan
	}

	var saved ResellerPricePlanItem
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := lockForUpdate(tx).Select("id").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		var plan ResellerPricePlan
		if err := tx.Where("id = ? AND reseller_id = ?", params.PricePlanId, params.ResellerId).Take(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerPricePlanNotFound
			}
			return err
		}
		if mode == ResellerPriceModeOfficialDiscount {
			wholesalePPM, err := resolveEffectiveWholesaleMultiplierTx(tx, params.ResellerId, modelName, common.GetTimestamp())
			if err != nil {
				return err
			}
			if factorPPM < wholesalePPM {
				return ErrResellerPriceMarginConflict
			}
		}

		err := tx.Where("price_plan_id = ? AND model_name = ?", plan.Id, modelName).Take(&saved).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			saved = ResellerPricePlanItem{
				PricePlanId: plan.Id,
				ResellerId:  params.ResellerId,
				ModelName:   modelName,
				Mode:        mode,
				FactorPPM:   factorPPM,
				Currency:    currency,
				CustomExpr:  customExpr,
				Note:        note,
			}
			return tx.Create(&saved).Error
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&saved).Updates(map[string]any{
			"mode":        mode,
			"factor_ppm":  factorPPM,
			"currency":    currency,
			"custom_expr": customExpr,
			"note":        note,
		}).Error; err != nil {
			return err
		}
		saved.Mode = mode
		saved.FactorPPM = factorPPM
		saved.Currency = currency
		saved.CustomExpr = customExpr
		saved.Note = note
		return nil
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	view := saved.View()
	return &view, nil
}

func DeleteResellerPricePlanItem(resellerId int, planId int64, modelName string) error {
	modelName = strings.TrimSpace(modelName)
	if resellerId < 1 || planId < 1 || modelName == "" {
		return ErrInvalidResellerPricePlan
	}
	var plan ResellerPricePlan
	if err := DB.Select("id").Where("id = ? AND reseller_id = ?", planId, resellerId).Take(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrResellerPricePlanNotFound
		}
		return err
	}
	result := DB.Where("price_plan_id = ? AND reseller_id = ? AND model_name = ?", planId, resellerId, modelName).Delete(&ResellerPricePlanItem{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrResellerPricePlanNotFound
	}
	TriggerResellerRuntimeSync()
	return nil
}

func AssignResellerCustomerPricePlan(resellerId int, customerId int, pricePlanId int64, includeRemark bool) (*ResellerCustomerRecord, error) {
	if resellerId < 1 || customerId < 1 || pricePlanId < 0 {
		return nil, ErrInvalidResellerPricePlan
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if pricePlanId > 0 {
			var plan ResellerPricePlan
			if err := tx.Select("id", "enabled").Where("id = ? AND reseller_id = ?", pricePlanId, resellerId).Take(&plan).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrResellerPricePlanNotFound
				}
				return err
			}
			if !plan.Enabled {
				return ErrInvalidResellerPricePlan
			}
		}
		res := tx.Model(&ResellerCustomer{}).
			Where("id = ? AND reseller_id = ?", customerId, resellerId).
			Update("price_plan_id", pricePlanId)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrResellerCustomerNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	return GetResellerCustomerRecord(resellerId, customerId, includeRemark)
}

func resolveEffectiveWholesaleMultiplierTx(tx *gorm.DB, resellerId int, modelName string, now int64) (int64, error) {
	rule, err := effectiveResellerPriceRuleOn(tx, resellerId, ResellerPriceRuleKindWholesale, modelName, 0, now)
	if err != nil {
		return 0, err
	}
	if rule != nil {
		return rule.MultiplierPPM, nil
	}
	if tx.Migrator().HasTable(&ResellerAccount{}) {
		var account ResellerAccount
		if err := tx.Select("default_wholesale_official_discount_ppm").Where("reseller_id = ?", resellerId).Take(&account).Error; err == nil && account.DefaultWholesaleOfficialDiscountPPM > 0 {
			return account.DefaultWholesaleOfficialDiscountPPM, nil
		}
	}
	return ResellerDefaultMultiplierPPM, nil
}

func validateDefaultWholesaleDiscountAgainstRetailTx(tx *gorm.DB, resellerId int, newDefaultWholesalePPM int64) error {
	if tx.Migrator().HasTable(&ResellerPricePlan{}) {
		var plans []ResellerPricePlan
		if err := tx.Where("reseller_id = ? AND enabled = ?", resellerId, true).Find(&plans).Error; err != nil {
			return err
		}
		for _, plan := range plans {
			if plan.DefaultMode == ResellerPriceModeOfficialDiscount && plan.DefaultFactorPPM < newDefaultWholesalePPM {
				return ErrResellerPriceMarginConflict
			}
		}
		if tx.Migrator().HasTable(&ResellerPricePlanItem{}) {
			var items []ResellerPricePlanItem
			if err := tx.Where("reseller_id = ? AND mode = ?", resellerId, ResellerPriceModeOfficialDiscount).Find(&items).Error; err != nil {
				return err
			}
			now := common.GetTimestamp()
			for _, item := range items {
				rule, err := effectiveResellerPriceRuleOn(tx, resellerId, ResellerPriceRuleKindWholesale, item.ModelName, 0, now)
				if err != nil {
					return err
				}
				effectiveWholesale := newDefaultWholesalePPM
				if rule != nil {
					effectiveWholesale = rule.MultiplierPPM
				}
				if item.FactorPPM < effectiveWholesale {
					return ErrResellerPriceMarginConflict
				}
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Customer Quota Grant / Deduction & Reseller-Scoped Redemption Codes
// ---------------------------------------------------------------------------

type ResellerCustomerQuotaGrantParams struct {
	ResellerId     int
	CustomerId     int
	DeltaQuota     int    // positive to grant, negative to deduct
	Source         string // "paid" (formal) or "gift" (trial)
	IdempotencyKey string
	Operator       string
	Note           string
}

type ResellerCustomerQuotaGrantResult struct {
	Customer *ResellerCustomerRecord `json:"customer"`
	Applied  bool                    `json:"applied"`
	Source   string                  `json:"source"`
	Delta    int                     `json:"delta_quota"`
}

func GrantOrAdjustResellerCustomerQuota(params ResellerCustomerQuotaGrantParams, includeRemark bool) (*ResellerCustomerQuotaGrantResult, error) {
	params.IdempotencyKey = strings.TrimSpace(params.IdempotencyKey)
	params.Operator = strings.TrimSpace(params.Operator)
	params.Note = strings.TrimSpace(params.Note)
	source := strings.TrimSpace(params.Source)
	if source == "" {
		source = MoziaWalletSourcePaid
	}
	if source != MoziaWalletSourcePaid && source != MoziaWalletSourceGift {
		return nil, ErrInvalidResellerCustomerGrant
	}
	if params.ResellerId < 1 || params.CustomerId < 1 || params.DeltaQuota == 0 ||
		len(params.IdempotencyKey) > 128 || params.Operator == "" || len(params.Operator) > 255 ||
		utf8.RuneCountInString(params.Note) > 500 {
		return nil, ErrInvalidResellerCustomerGrant
	}
	absAmount := params.DeltaQuota
	if absAmount < 0 {
		if absAmount == math.MinInt {
			return nil, ErrInvalidResellerCustomerGrant
		}
		absAmount = -absAmount
	}
	if err := common.ValidateWalletQuota(absAmount); err != nil {
		return nil, ErrInvalidResellerCustomerGrant
	}

	customerRecord, err := ensureResellerCustomerUserBound(params.ResellerId, params.CustomerId, includeRemark)
	if err != nil {
		return nil, err
	}

	applied := true
	if params.DeltaQuota > 0 {
		applied, err = GrantMoziaWalletQuotaIdempotent(MoziaWalletGrantInput{
			UserId:         customerRecord.UserId,
			Source:         source,
			Amount:         params.DeltaQuota,
			EventType:      MoziaWalletEventTopUp,
			IdempotencyKey: params.IdempotencyKey,
			ReferenceType:  "reseller_grant",
			ReferenceId:    fmt.Sprintf("reseller:%d:customer:%d", params.ResellerId, params.CustomerId),
			Metadata: map[string]any{
				"reseller_id": params.ResellerId,
				"customer_id": params.CustomerId,
				"operator":    params.Operator,
				"public_note": params.Note,
			},
		})
		if err != nil {
			return nil, err
		}
	} else {
		delta := params.DeltaQuota
		_, err = AdjustMoziaWalletBalance(MoziaWalletAdjustInput{
			UserId:     customerRecord.UserId,
			Source:     source,
			Delta:      &delta,
			Reason:     fmt.Sprintf("reseller:%d:operator:%s", params.ResellerId, params.Operator),
			PublicNote: params.Note,
		})
		if err != nil {
			return nil, err
		}
	}

	refreshed, err := GetResellerCustomerRecord(params.ResellerId, params.CustomerId, includeRemark)
	if err != nil {
		return nil, err
	}
	return &ResellerCustomerQuotaGrantResult{
		Customer: refreshed,
		Applied:  applied,
		Source:   source,
		Delta:    params.DeltaQuota,
	}, nil
}

func ensureResellerCustomerUserBound(resellerId int, customerId int, includeRemark bool) (*ResellerCustomerRecord, error) {
	record, err := GetResellerCustomerRecord(resellerId, customerId, includeRemark)
	if err != nil {
		return nil, err
	}
	if record.UserId > 0 {
		return record, nil
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var cust ResellerCustomer
		if err := lockForUpdate(tx).Where("id = ? AND reseller_id = ?", customerId, resellerId).Take(&cust).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerCustomerNotFound
			}
			return err
		}
		if cust.UserId > 0 {
			return nil
		}
		_, user, _, err := ensureTenantSSOUserTx(tx, resellerId, cust.Subject)
		if err != nil {
			return err
		}
		return tx.Model(&cust).Update("user_id", user.Id).Error
	})
	if err != nil {
		return nil, err
	}
	TriggerResellerRuntimeSync()
	return GetResellerCustomerRecord(resellerId, customerId, includeRemark)
}

type CreateResellerRedemptionParams struct {
	ResellerId   int
	Name         string
	Quota        int
	Count        int
	WalletSource string
	ExpiredTime  int64
}

type ResellerRedemptionBatchResult struct {
	Codes []string     `json:"codes"`
	Items []Redemption `json:"items"`
}

func CreateResellerRedemptionCodes(params CreateResellerRedemptionParams) (*ResellerRedemptionBatchResult, error) {
	name := strings.TrimSpace(params.Name)
	source := strings.TrimSpace(params.WalletSource)
	if source == "" {
		source = MoziaWalletSourcePaid
	}
	if params.ResellerId < 1 || !validResellerCustomerText(name, 64) || name == "" ||
		params.Count < 1 || params.Count > 100 || params.Quota <= 0 ||
		(source != MoziaWalletSourcePaid && source != MoziaWalletSourceGift) {
		return nil, ErrInvalidResellerRedemption
	}
	if err := common.ValidateWalletQuota(params.Quota); err != nil {
		return nil, ErrInvalidResellerRedemption
	}
	now := common.GetTimestamp()
	if params.ExpiredTime != 0 && params.ExpiredTime <= now {
		return nil, ErrInvalidResellerRedemption
	}

	items := make([]Redemption, 0, params.Count)
	codes := make([]string, 0, params.Count)
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reseller Reseller
		if err := tx.Select("id", "status").Where("id = ?", params.ResellerId).Take(&reseller).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerNotFound
			}
			return err
		}
		if reseller.Status != ResellerStatusActive {
			return ErrResellerForbidden
		}
		for range params.Count {
			key := common.GetUUID()
			row := Redemption{
				ResellerId:   params.ResellerId,
				WalletSource: source,
				Name:         name,
				Key:          key,
				Status:       common.RedemptionCodeStatusEnabled,
				Quota:        params.Quota,
				CreatedTime:  now,
				ExpiredTime:  params.ExpiredTime,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			items = append(items, row)
			codes = append(codes, key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ResellerRedemptionBatchResult{Codes: codes, Items: items}, nil
}

type ResellerRedemptionPage struct {
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int64        `json:"total"`
	Items    []Redemption `json:"items"`
}

func ListResellerRedemptionCodes(resellerId int, page int, pageSize int) (*ResellerRedemptionPage, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerRedemption
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	out := &ResellerRedemptionPage{
		Page:     page,
		PageSize: pageSize,
		Items:    make([]Redemption, 0),
	}
	query := DB.Model(&Redemption{}).Where("reseller_id = ?", resellerId)
	if err := query.Count(&out.Total).Error; err != nil {
		return nil, err
	}
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&out.Items).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func DeleteResellerRedemptionCode(resellerId int, id int) error {
	if resellerId < 1 || id < 1 {
		return ErrInvalidResellerRedemption
	}
	res := DB.Where("id = ? AND reseller_id = ?", id, resellerId).Delete(&Redemption{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrResellerRedemptionNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// Daily Usage Pre-Aggregation & Startup V2 Migration
// ---------------------------------------------------------------------------

type resellerUsageDailyDelta struct {
	ResellerId        int
	CustomerId        int
	ModelName         string
	Timestamp         int64
	RequestCountDelta int64
	PromptTokensDelta int64
	CompletionDelta   int64
	CachedTokensDelta int64
	TotalTokensDelta  int64
	CustomerDelta     int64
	WholesaleDelta    int64
	UpstreamCostDelta int64
}

func adjustResellerUsageDailyTx(tx *gorm.DB, d resellerUsageDailyDelta) error {
	if d.ResellerId < 1 || d.CustomerId < 1 || !tx.Migrator().HasTable(&ResellerUsageDaily{}) {
		return nil
	}
	modelName := strings.TrimSpace(d.ModelName)
	if modelName == "" {
		return nil
	}
	if d.RequestCountDelta == 0 && d.PromptTokensDelta == 0 && d.CompletionDelta == 0 &&
		d.CachedTokensDelta == 0 && d.TotalTokensDelta == 0 && d.CustomerDelta == 0 &&
		d.WholesaleDelta == 0 && d.UpstreamCostDelta == 0 {
		return nil
	}
	ts := d.Timestamp
	if ts <= 0 {
		ts = common.GetTimestamp()
	}
	usageDate := time.Unix(ts, 0).UTC().Format("2006-01-02")
	now := common.GetTimestamp()

	updates := map[string]any{
		"request_count":       gorm.Expr("request_count + ?", d.RequestCountDelta),
		"prompt_tokens":       gorm.Expr("prompt_tokens + ?", d.PromptTokensDelta),
		"completion_tokens":   gorm.Expr("completion_tokens + ?", d.CompletionDelta),
		"cached_tokens":       gorm.Expr("cached_tokens + ?", d.CachedTokensDelta),
		"total_tokens":        gorm.Expr("total_tokens + ?", d.TotalTokensDelta),
		"customer_quota":      gorm.Expr("customer_quota + ?", d.CustomerDelta),
		"wholesale_quota":     gorm.Expr("wholesale_quota + ?", d.WholesaleDelta),
		"upstream_cost_quota": gorm.Expr("upstream_cost_quota + ?", d.UpstreamCostDelta),
		"updated_at":          now,
	}
	res := tx.Model(&ResellerUsageDaily{}).
		Where("reseller_id = ? AND usage_date = ? AND customer_id = ? AND model_name = ?",
			d.ResellerId, usageDate, d.CustomerId, modelName).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}

	seed := ResellerUsageDaily{
		ResellerId: d.ResellerId,
		UsageDate:  usageDate,
		CustomerId: d.CustomerId,
		ModelName:  modelName,
		UpdatedAt:  now,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "reseller_id"}, {Name: "usage_date"}, {Name: "customer_id"}, {Name: "model_name"}},
		DoNothing: true,
	}).Create(&seed).Error; err != nil {
		return err
	}
	return tx.Model(&ResellerUsageDaily{}).
		Where("reseller_id = ? AND usage_date = ? AND customer_id = ? AND model_name = ?",
			d.ResellerId, usageDate, d.CustomerId, modelName).
		Updates(updates).Error
}

// MigrateMoziaResellerV2 idempotently upgrades existing resellers, customers,
// price rules, and settled usage rows to the V2 dual-ledger & multi-tenant foundation.
func MigrateMoziaResellerV2() error {
	if DB == nil {
		return nil
	}
	var marker Option
	if err := DB.Where(commonKeyCol+" = ?", MoziaResellerV2MigratedOptionKey).First(&marker).Error; err == nil && marker.Value == "true" {
		if err := migrateLegacyTenFoldResellerDiscounts(); err != nil {
			return err
		}
		return LoadResellerRuntimeCache()
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked Option
		if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", MoziaResellerV2MigratedOptionKey).First(&locked).Error; err == nil && locked.Value == "true" {
			return nil
		}

		// 1. Retire any legacy subagent members and customer subagent bindings.
		if tx.Migrator().HasTable(&ResellerMember{}) {
			if err := tx.Model(&ResellerMember{}).
				Where("role = ?", ResellerRoleSubagent).
				Update("status", "disabled").Error; err != nil {
				return err
			}
		}
		if tx.Migrator().HasTable(&ResellerCustomer{}) {
			if err := tx.Model(&ResellerCustomer{}).
				Where("subagent_member_id IS NOT NULL").
				Updates(map[string]any{"subagent_member_id": nil, "subagent_assigned_at": int64(0)}).Error; err != nil {
				return err
			}
		}

		// 2. Link existing ResellerCustomers to tenant user accounts and sum existing funded customer wallets per reseller.
		existingCustomerQuotaByReseller := make(map[int]int64)
		var customers []ResellerCustomer
		if err := tx.Order("id ASC").Find(&customers).Error; err != nil {
			return err
		}
		for i := range customers {
			cust := &customers[i]
			linkedUserId := cust.UserId
			if linkedUserId <= 0 {
				var sso UserSSO
				if err := tx.Where("sso_sub = ? AND reseller_id IN ?", cust.Subject, []int{cust.ResellerId, 0}).
					Order("reseller_id DESC, id ASC").
					First(&sso).Error; err == nil && sso.UserId > 0 {
					var existingUser User
					if uErr := tx.Where("id = ? AND deleted_at IS NULL", sso.UserId).First(&existingUser).Error; uErr == nil {
						if existingUser.ResellerId == 0 || existingUser.ResellerId == cust.ResellerId {
							linkedUserId = existingUser.Id
							if existingUser.ResellerId != cust.ResellerId {
								if err := tx.Model(&User{}).Where("id = ?", existingUser.Id).Update("reseller_id", cust.ResellerId).Error; err != nil {
									return err
								}
							}
							if sso.ResellerId != cust.ResellerId {
								if err := tx.Model(&UserSSO{}).Where("id = ?", sso.Id).Update("reseller_id", cust.ResellerId).Error; err != nil {
									return err
								}
							}
						}
					}
				}
			}
			if linkedUserId <= 0 {
				var oidcUser User
				if err := tx.Where("oidc_id = ? AND deleted_at IS NULL", cust.Subject).Order("id ASC").First(&oidcUser).Error; err == nil {
					if oidcUser.ResellerId == 0 || oidcUser.ResellerId == cust.ResellerId {
						linkedUserId = oidcUser.Id
						if oidcUser.ResellerId != cust.ResellerId {
							if err := tx.Model(&User{}).Where("id = ?", oidcUser.Id).Update("reseller_id", cust.ResellerId).Error; err != nil {
								return err
							}
						}
					}
				}
			}
			if linkedUserId > 0 && cust.UserId != linkedUserId {
				if err := tx.Model(&ResellerCustomer{}).Where("id = ?", cust.Id).Update("user_id", linkedUserId).Error; err != nil {
					return err
				}
				cust.UserId = linkedUserId
			}
			if linkedUserId > 0 && cust.Status == ResellerCustomerStatusActive {
				var u User
				if err := tx.Select("quota").Where("id = ? AND deleted_at IS NULL", linkedUserId).Take(&u).Error; err == nil && u.Quota > 0 {
					existingCustomerQuotaByReseller[cust.ResellerId] += int64(u.Quota)
				}
			}
		}

		// 3. Ensure every Reseller has a ResellerAccount (with transitional credit limit covering already-funded customer wallets so live /v1 traffic never stalls on upgrade) and a default ResellerPricePlan.
		var resellers []Reseller
		if err := tx.Order("id ASC").Find(&resellers).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		for _, r := range resellers {
			account, err := ensureResellerAccountTx(tx, r.Id, ResellerDefaultMultiplierPPM)
			if err != nil {
				return err
			}
			transitionalCredit := existingCustomerQuotaByReseller[r.Id]
			if transitionalCredit > account.CreditLimitQuota && account.WholesaleBalanceQuota == 0 && account.TotalRechargedQuota == 0 {
				if err := tx.Model(&ResellerAccount{}).
					Where("id = ?", account.Id).
					Updates(map[string]any{
						"credit_limit_quota": transitionalCredit,
						"updated_at":         now,
					}).Error; err != nil {
					return err
				}
				ledger := ResellerAccountLedger{
					ResellerId:             r.Id,
					EntryType:              ResellerAccountLedgerTypeMigrationInit,
					DeltaQuota:             0,
					BalanceBeforeQuota:     account.WholesaleBalanceQuota,
					BalanceAfterQuota:      account.WholesaleBalanceQuota,
					CreditLimitBeforeQuota: account.CreditLimitQuota,
					CreditLimitAfterQuota:  transitionalCredit,
					ReferenceType:          "migration_v2",
					Operator:               "system",
					Note:                   "Transitional credit limit matching existing active customer wallet balances",
					CreatedAt:              now,
				}
				if err := tx.Create(&ledger).Error; err != nil {
					return err
				}
			}

			defaultPlan, err := ensureResellerDefaultPricePlanTx(tx, r.Id)
			if err != nil {
				return err
			}

			// Seed default retail price plan items from any existing reseller-level (customer_id = 0) retail rules.
			var rules []ResellerPriceRule
			if err := tx.Where("reseller_id = ? AND kind = ? AND customer_id = 0 AND effective_at <= ?",
				r.Id, ResellerPriceRuleKindRetail, now).
				Order("model_name ASC, version DESC, id DESC").
				Find(&rules).Error; err != nil {
				return err
			}
			seenModel := make(map[string]struct{}, len(rules))
			for _, rule := range rules {
				if _, seen := seenModel[rule.ModelName]; seen {
					continue
				}
				seenModel[rule.ModelName] = struct{}{}
				if !rule.Enabled {
					continue
				}
				item := ResellerPricePlanItem{
					PricePlanId: defaultPlan.Id,
					ResellerId:  r.Id,
					ModelName:   rule.ModelName,
					Mode:        ResellerPriceModeOfficialDiscount,
					FactorPPM:   rule.MultiplierPPM,
					Currency:    "CNY",
					Note:        "Migrated from reseller retail price rule",
				}
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "price_plan_id"}, {Name: "model_name"}},
					DoNothing: true,
				}).Create(&item).Error; err != nil {
					return err
				}
			}
		}

		// 4. Backfill structured token columns and ResellerUsageDaily from existing settled ResellerRequestSettlements.
		if tx.Migrator().HasTable(&ResellerRequestSettlement{}) && tx.Migrator().HasTable(&ResellerUsageDaily{}) {
			var dailyCount int64
			if err := tx.Model(&ResellerUsageDaily{}).Count(&dailyCount).Error; err != nil {
				return err
			}
			if dailyCount == 0 {
				if err := backfillResellerSettlementsAndDailyRollupsTx(tx, now); err != nil {
					return err
				}
			}
		}

		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&Option{
			Key:   MoziaResellerV2MigratedOptionKey,
			Value: "true",
		}).Error
	})
	if err != nil {
		return err
	}
	if err := migrateLegacyTenFoldResellerDiscounts(); err != nil {
		return err
	}
	return LoadResellerRuntimeCache()
}

// migrateLegacyTenFoldResellerDiscounts converts any legacy 10-fold discount
// entries (e.g. 9.5 stored as 9,500,000 PPM for 95% instead of 0.95 / 950,000 PPM)
// into unified multiplier PPM across reseller accounts, price plans, plan items,
// and model rules. Idempotent and cross-DB safe via GORM + Option marker.
func migrateLegacyTenFoldResellerDiscounts() error {
	if DB == nil || !DB.Migrator().HasTable(&Option{}) {
		return nil
	}
	var marker Option
	if err := DB.Where(commonKeyCol+" = ?", MoziaResellerDiscountMultiplierV2MigratedOptionKey).First(&marker).Error; err == nil && marker.Value == "true" {
		return nil
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		var locked Option
		if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", MoziaResellerDiscountMultiplierV2MigratedOptionKey).First(&locked).Error; err == nil && locked.Value == "true" {
			return nil
		}

		if tx.Migrator().HasTable(&ResellerAccount{}) {
			var accounts []ResellerAccount
			if err := tx.Where("default_wholesale_official_discount_ppm > ? AND default_wholesale_official_discount_ppm <= ?", ResellerMaxOfficialDiscountPPM, ResellerMaxFactorPPM).Find(&accounts).Error; err != nil {
				return err
			}
			for i := range accounts {
				corrected := accounts[i].DefaultWholesaleOfficialDiscountPPM / 10
				if corrected > 0 {
					if err := tx.Model(&ResellerAccount{}).Where("id = ?", accounts[i].Id).Update("default_wholesale_official_discount_ppm", corrected).Error; err != nil {
						return err
					}
				}
			}
		}

		if tx.Migrator().HasTable(&ResellerPricePlan{}) {
			var plans []ResellerPricePlan
			if err := tx.Where("default_mode = ? AND default_factor_ppm > ? AND default_factor_ppm <= ?", ResellerPriceModeOfficialDiscount, ResellerMaxOfficialDiscountPPM, ResellerMaxFactorPPM).Find(&plans).Error; err != nil {
				return err
			}
			for i := range plans {
				corrected := plans[i].DefaultFactorPPM / 10
				if corrected > 0 {
					if err := tx.Model(&ResellerPricePlan{}).Where("id = ?", plans[i].Id).Update("default_factor_ppm", corrected).Error; err != nil {
						return err
					}
				}
			}
		}

		if tx.Migrator().HasTable(&ResellerPricePlanItem{}) {
			var items []ResellerPricePlanItem
			if err := tx.Where("mode = ? AND factor_ppm > ? AND factor_ppm <= ?", ResellerPriceModeOfficialDiscount, ResellerMaxOfficialDiscountPPM, ResellerMaxFactorPPM).Find(&items).Error; err != nil {
				return err
			}
			for i := range items {
				corrected := items[i].FactorPPM / 10
				if corrected > 0 {
					if err := tx.Model(&ResellerPricePlanItem{}).Where("id = ?", items[i].Id).Update("factor_ppm", corrected).Error; err != nil {
						return err
					}
				}
			}
		}

		if tx.Migrator().HasTable(&ResellerPriceRule{}) {
			var rules []ResellerPriceRule
			if err := tx.Where("multiplier_ppm > ? AND multiplier_ppm <= ?", ResellerMaxOfficialDiscountPPM, ResellerMaxFactorPPM).Find(&rules).Error; err != nil {
				return err
			}
			for i := range rules {
				corrected := rules[i].MultiplierPPM / 10
				if corrected > 0 {
					if err := tx.Model(&ResellerPriceRule{}).Where("id = ?", rules[i].Id).Update("multiplier_ppm", corrected).Error; err != nil {
						return err
					}
				}
			}
		}

		return saveOptionTx(tx, MoziaResellerDiscountMultiplierV2MigratedOptionKey, "true")
	})
}

func backfillResellerSettlementsAndDailyRollupsTx(tx *gorm.DB, now int64) error {
	if tx.Dialector.Name() == "postgres" {
		if spErr := tx.SavePoint("pg_reseller_daily_backfill").Error; spErr == nil {
			insertSQL := `
INSERT INTO reseller_usage_dailies (
	reseller_id, usage_date, customer_id, model_name,
	request_count, prompt_tokens, completion_tokens, cached_tokens, total_tokens,
	customer_quota, wholesale_quota, upstream_cost_quota, updated_at
)
SELECT
	s.reseller_id,
	to_char(to_timestamp(CASE WHEN s.created_at > 0 THEN s.created_at ELSE ? END) AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS usage_date,
	s.customer_id,
	BTRIM(s.model_name) AS model_name,
	COUNT(*) AS request_count,
	COALESCE(SUM(t.pt), 0) AS prompt_tokens,
	COALESCE(SUM(t.ct), 0) AS completion_tokens,
	COALESCE(SUM(t.cacht), 0) AS cached_tokens,
	COALESCE(SUM(CASE WHEN t.raw_tt > 0 THEN t.raw_tt ELSE t.pt + t.ct END), 0) AS total_tokens,
	COALESCE(SUM(s.actual_customer_quota), 0) AS customer_quota,
	COALESCE(SUM(s.actual_wholesale_quota), 0) AS wholesale_quota,
	COALESCE(SUM(s.upstream_cost_quota), 0) AS upstream_cost_quota,
	? AS updated_at
FROM reseller_request_settlements AS s
LEFT JOIN LATERAL (
	SELECT CASE
		WHEN s.prompt_tokens = 0 AND s.completion_tokens = 0 AND s.total_tokens = 0 AND s.usage_json <> ''
		THEN s.usage_json::jsonb
	END AS j
) AS parsed ON TRUE
CROSS JOIN LATERAL (
	SELECT
		CASE WHEN parsed.j IS NULL THEN GREATEST(s.prompt_tokens, 0)
		     ELSE GREATEST(COALESCE((parsed.j ->> 'prompt_tokens')::bigint, (parsed.j ->> 'input_tokens')::bigint, 0), 0)
		END AS pt,
		CASE WHEN parsed.j IS NULL THEN GREATEST(s.completion_tokens, 0)
		     ELSE GREATEST(COALESCE((parsed.j ->> 'completion_tokens')::bigint, (parsed.j ->> 'output_tokens')::bigint, 0), 0)
		END AS ct,
		CASE WHEN parsed.j IS NULL THEN GREATEST(s.cached_tokens, 0)
		     ELSE GREATEST(COALESCE(
		         (parsed.j ->> 'cached_tokens')::bigint,
		         (parsed.j ->> 'cache_tokens')::bigint,
		         (parsed.j #>> '{prompt_tokens_details,cached_tokens}')::bigint,
		         (parsed.j ->> 'prompt_cache_hit_tokens')::bigint,
		         (parsed.j ->> 'cache_read_input_tokens')::bigint,
		         0
		     ), 0)
		END AS cacht,
		CASE WHEN parsed.j IS NULL THEN GREATEST(s.total_tokens, 0)
		     ELSE GREATEST(COALESCE((parsed.j ->> 'total_tokens')::bigint, 0), 0)
		END AS raw_tt
) AS t
WHERE s.status = ? AND s.reseller_id > 0 AND s.customer_id > 0 AND BTRIM(s.model_name) <> ''
GROUP BY
	s.reseller_id,
	to_char(to_timestamp(CASE WHEN s.created_at > 0 THEN s.created_at ELSE ? END) AT TIME ZONE 'UTC', 'YYYY-MM-DD'),
	s.customer_id,
	BTRIM(s.model_name)`

			if err := tx.Exec(insertSQL, now, now, ResellerSettlementStatusSettled, now).Error; err == nil {
				return nil
			}
			_ = tx.RollbackTo("pg_reseller_daily_backfill").Error
		}
	}

	type dailyKey struct {
		resellerId int
		usageDate  string
		customerId int
		modelName  string
	}
	rollups := make(map[dailyKey]*ResellerUsageDaily)

	const batchSize = 5000
	var lastID int64
	for {
		var batch []ResellerRequestSettlement
		if err := tx.Select(
			"id, reseller_id, customer_id, model_name, created_at, prompt_tokens, completion_tokens, cached_tokens, total_tokens, actual_customer_quota, actual_wholesale_quota, upstream_cost_quota, usage_json",
		).Where("id > ? AND status = ?", lastID, ResellerSettlementStatusSettled).
			Order("id ASC").
			Limit(batchSize).
			Find(&batch).Error; err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for i := range batch {
			row := &batch[i]
			lastID = row.Id
			promptTokens := row.PromptTokens
			completionTokens := row.CompletionTokens
			cachedTokens := row.CachedTokens
			totalTokens := row.TotalTokens
			if promptTokens == 0 && completionTokens == 0 && totalTokens == 0 && row.UsageJSON != "" {
				promptTokens, completionTokens, cachedTokens, totalTokens = parseResellerUsageTokenDetails(row.UsageJSON)
			}
			modelName := strings.TrimSpace(row.ModelName)
			if row.ResellerId < 1 || row.CustomerId < 1 || modelName == "" {
				continue
			}
			ts := row.CreatedAt
			if ts <= 0 {
				ts = now
			}
			usageDate := time.Unix(ts, 0).UTC().Format("2006-01-02")
			key := dailyKey{
				resellerId: row.ResellerId,
				usageDate:  usageDate,
				customerId: row.CustomerId,
				modelName:  modelName,
			}
			entry := rollups[key]
			if entry == nil {
				entry = &ResellerUsageDaily{
					ResellerId: row.ResellerId,
					UsageDate:  usageDate,
					CustomerId: row.CustomerId,
					ModelName:  modelName,
					UpdatedAt:  now,
				}
				rollups[key] = entry
			}
			entry.RequestCount++
			entry.PromptTokens += promptTokens
			entry.CompletionTokens += completionTokens
			entry.CachedTokens += cachedTokens
			entry.TotalTokens += totalTokens
			entry.CustomerQuota += row.ActualCustomerQuota
			entry.WholesaleQuota += row.ActualWholesaleQuota
			entry.UpstreamCostQuota += row.UpstreamCostQuota
		}
	}
	if len(rollups) == 0 {
		return nil
	}
	rows := make([]ResellerUsageDaily, 0, len(rollups))
	for _, entry := range rollups {
		rows = append(rows, *entry)
	}
	return tx.CreateInBatches(&rows, 200).Error
}

// migrateLegacyResellerTenantUniqueness drops legacy single-column unique
// constraints or indexes on user_ssos(sso_sub) and reseller_customers(subject)
// before GORM AutoMigrate builds composite (reseller_id, sso_sub) and
// (reseller_id, subject) unique indexes. Read-only inspection ensures zero DDL
// statements are emitted on second boot across SQLite, MySQL, and PostgreSQL.
func migrateLegacyResellerTenantUniqueness(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("migrate legacy reseller tenant uniqueness: database is nil")
	}
	type target struct {
		model     any
		tableName string
		colName   string
	}
	targets := []target{
		{model: &UserSSO{}, tableName: "user_ssos", colName: "sso_sub"},
		{model: &ResellerCustomer{}, tableName: "reseller_customers", colName: "subject"},
	}

	migrator := db.Migrator()
	isPostgres := db.Dialector.Name() == "postgres"
	isSQLite := db.Dialector.Name() == "sqlite"

	for _, tgt := range targets {
		if !migrator.HasTable(tgt.model) {
			continue
		}
		if isPostgres {
			var constraints []string
			if err := db.Raw(`
SELECT constraint_meta.conname
FROM pg_catalog.pg_constraint AS constraint_meta
WHERE constraint_meta.conrelid = to_regclass(?)
  AND constraint_meta.contype = 'u'
  AND cardinality(constraint_meta.conkey) = 1
  AND EXISTS (
      SELECT 1
      FROM pg_catalog.pg_attribute AS attribute_meta
      WHERE attribute_meta.attrelid = constraint_meta.conrelid
        AND attribute_meta.attnum = constraint_meta.conkey[1]
        AND attribute_meta.attname = ?
  )
ORDER BY constraint_meta.conname`, tgt.tableName, tgt.colName).Scan(&constraints).Error; err != nil {
				return fmt.Errorf("inspect %s.%s unique constraints: %w", tgt.tableName, tgt.colName, err)
			}
			for _, conName := range constraints {
				if err := migrator.DropConstraint(tgt.model, conName); err != nil {
					return fmt.Errorf("drop legacy unique constraint %s on %s: %w", conName, tgt.tableName, err)
				}
			}

			var indexes []string
			if err := db.Raw(`
SELECT index_class.relname
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS index_class
  ON index_class.oid = index_meta.indexrelid
JOIN pg_catalog.pg_attribute AS attribute_meta
  ON attribute_meta.attrelid = index_meta.indrelid
 AND attribute_meta.attnum = index_meta.indkey[0]
WHERE index_meta.indrelid = to_regclass(?)
  AND index_meta.indisunique
  AND NOT index_meta.indisprimary
  AND index_meta.indpred IS NULL
  AND index_meta.indexprs IS NULL
  AND index_meta.indnatts = 1
  AND attribute_meta.attname = ?
  AND NOT EXISTS (
      SELECT 1
      FROM pg_catalog.pg_constraint AS constraint_meta
      WHERE constraint_meta.conindid = index_meta.indexrelid
  )
ORDER BY index_class.relname`, tgt.tableName, tgt.colName).Scan(&indexes).Error; err != nil {
				return fmt.Errorf("inspect %s.%s unique indexes: %w", tgt.tableName, tgt.colName, err)
			}
			for _, idxName := range indexes {
				if err := migrator.DropIndex(tgt.model, idxName); err != nil {
					return fmt.Errorf("drop legacy unique index %s on %s: %w", idxName, tgt.tableName, err)
				}
			}
			continue
		}

		indexes, err := migrator.GetIndexes(tgt.model)
		if err != nil {
			return fmt.Errorf("inspect indexes on %s: %w", tgt.tableName, err)
		}
		for _, idx := range indexes {
			unique, ok := idx.Unique()
			primary, _ := idx.PrimaryKey()
			cols := idx.Columns()
			if !ok || !unique || primary || len(cols) != 1 || !strings.EqualFold(cols[0], tgt.colName) {
				continue
			}
			if isSQLite && strings.HasPrefix(strings.ToLower(idx.Name()), "sqlite_autoindex_") {
				continue
			}
			if err := migrator.DropIndex(tgt.model, idx.Name()); err != nil {
				return fmt.Errorf("drop legacy unique index %s on %s: %w", idx.Name(), tgt.tableName, err)
			}
		}
	}
	return nil
}
