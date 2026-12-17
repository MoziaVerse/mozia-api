package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

const (
	MoziaPlatformDefaultPriceBookCode       = "platform_default"
	MoziaPlatformDefaultPriceBookName       = "平台默认直客价目表"
	MoziaPriceBookKindPlatformDirect        = "platform_direct"
	MoziaPriceBookItemModeOfficialDiscount  = "official_discount"
	MoziaPriceBookItemModeCustomExpr        = "custom_expr"
	MoziaPriceBookWildcardModel             = "*"
	MoziaPricingFoundationMigratedOptionKey = "mozia.pricing_foundation_v1_migrated"
	MoziaMaxOfficialDiscountFactor          = 10.0
	moziaExpiredOverrideRetentionSeconds    = 7 * 24 * 3600
)

var (
	ErrMoziaPriceBookNotFound      = errors.New("price book not found")
	ErrMoziaPriceBookCodeConflict  = errors.New("price book code already exists")
	ErrMoziaDefaultPriceBookLocked = errors.New("platform default price book cannot be deleted or disabled")
	ErrMoziaPriceOverrideNotFound  = errors.New("user price override not found")
	ErrMoziaPriceBindingNotFound   = errors.New("user price book binding not found")
	moziaPriceBookCodePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,126}$`)
)

// MoziaPriceBook defines a reusable schedule of model prices anchored to 100%
// vendor official pricing (1.0x). Every price book carries a mandatory default
// official discount factor so newly onboarded models are safely priced immediately.
type MoziaPriceBook struct {
	Id                      int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	Code                    string  `json:"code" gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_price_book_code"`
	Name                    string  `json:"name" gorm:"type:varchar(191);not null"`
	Kind                    string  `json:"kind" gorm:"type:varchar(32);not null;index"`
	ResellerId              int     `json:"reseller_id" gorm:"not null;index"`
	IsDefault               bool    `json:"is_default" gorm:"not null;index"`
	DefaultOfficialDiscount float64 `json:"default_official_discount" gorm:"not null"`
	Description             string  `json:"description" gorm:"type:text;not null"`
	Enabled                 bool    `json:"enabled" gorm:"not null"`
	CreatedAt               int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt               int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaPriceBookItem overrides one model (or all models in a group via "*")
// inside a MoziaPriceBook using either an official discount factor (e.g. 0.85 =
// 85% of official) or a custom billingexpr contract expression.
// An empty GroupName matches all groups; a non-empty GroupName scopes the rule
// to that exact group.
type MoziaPriceBookItem struct {
	Id               int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	PriceBookId      int64   `json:"price_book_id" gorm:"type:bigint;not null;uniqueIndex:uq_mozia_price_book_item_group,priority:1"`
	GroupName        string  `json:"group_name" gorm:"type:varchar(64);not null;default:'';index;uniqueIndex:uq_mozia_price_book_item_group,priority:2"`
	ModelName        string  `json:"model_name" gorm:"type:varchar(191);not null;uniqueIndex:uq_mozia_price_book_item_group,priority:3"`
	Mode             string  `json:"mode" gorm:"type:varchar(32);not null"`
	OfficialDiscount float64 `json:"official_discount" gorm:"not null"`
	Currency         string  `json:"currency" gorm:"type:varchar(8);not null"`
	CustomExpr       string  `json:"custom_expr" gorm:"type:text;not null"`
	Note             string  `json:"note" gorm:"type:text;not null"`
	CreatedAt        int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaUserPriceBookBinding assigns a direct customer (such as a KA enterprise
// account) to a dedicated MoziaPriceBook. Unbound direct customers use the
// platform_default price book.
type MoziaUserPriceBookBinding struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId      int    `json:"user_id" gorm:"not null;uniqueIndex:uq_mozia_user_price_book_user"`
	PriceBookId int64  `json:"price_book_id" gorm:"type:bigint;not null;index"`
	Note        string `json:"note" gorm:"type:varchar(512);not null"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaUserPriceOverride represents a per-user, optional per-group, per-model
// (or "*" wildcard) promotional or scenario-pack price entitlement anchored to
// 1.0x official pricing. When a user has both a PriceBook and active overrides,
// billing takes MIN (best price) rather than multiplying discounts together.
type MoziaUserPriceOverride struct {
	Id               int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId           int     `json:"user_id" gorm:"not null;index;uniqueIndex:uq_mozia_user_price_override_group,priority:1"`
	GroupName        string  `json:"group_name" gorm:"type:varchar(64);not null;default:'';index;uniqueIndex:uq_mozia_user_price_override_group,priority:2"`
	ModelName        string  `json:"model_name" gorm:"type:varchar(191);not null;index;uniqueIndex:uq_mozia_user_price_override_group,priority:3"`
	Source           string  `json:"source" gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_user_price_override_group,priority:4"`
	OfficialDiscount float64 `json:"official_discount" gorm:"not null"`
	ExpiresAt        int64   `json:"expires_at" gorm:"type:bigint;not null;index"`
	Note             string  `json:"note" gorm:"type:varchar(512);not null"`
	CreatedAt        int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

func (o MoziaUserPriceOverride) Expired(now int64) bool {
	return o.ExpiresAt > 0 && o.ExpiresAt <= now
}

type MoziaPriceBookWithItems struct {
	MoziaPriceBook
	Items      []MoziaPriceBookItem `json:"items"`
	BoundUsers int                  `json:"bound_users"`
}

type MoziaUserPriceBookBindingView struct {
	MoziaUserPriceBookBinding
	Username      string `json:"username"`
	PriceBookCode string `json:"price_book_code"`
	PriceBookName string `json:"price_book_name"`
}

type MoziaUserPriceOverrideView struct {
	MoziaUserPriceOverride
	Username string `json:"username"`
}

type MoziaPriceBookItemKey struct {
	GroupName string
	ModelName string
}

type MoziaPriceBookCacheEntry struct {
	Book       MoziaPriceBook
	ItemsByKey map[MoziaPriceBookItemKey]MoziaPriceBookItem
}

type MoziaPriceBookSnapshot struct {
	DefaultBook   *MoziaPriceBookCacheEntry
	BooksByID     map[int64]*MoziaPriceBookCacheEntry
	UserBindings  map[int]int64
	UserOverrides map[int]map[string][]MoziaUserPriceOverride
}

type MoziaResolvedCustomerPricing struct {
	Applied            bool
	PriceBookId        int64
	PriceBookCode      string
	IsDefaultPriceBook bool
	Mode               string
	OfficialFactor     float64
	CustomExpr         string
	CustomCurrency     string
	HasOverride        bool
	OverrideDiscount   float64
	OverrideSource     string
}

var priceBookReloadMu sync.Mutex
var moziaPriceBookCache atomic.Pointer[MoziaPriceBookSnapshot]

func emptyMoziaPriceBookSnapshot() *MoziaPriceBookSnapshot {
	return &MoziaPriceBookSnapshot{
		BooksByID:     make(map[int64]*MoziaPriceBookCacheEntry),
		UserBindings:  make(map[int]int64),
		UserOverrides: make(map[int]map[string][]MoziaUserPriceOverride),
	}
}

func GetMoziaPriceBookSnapshot() *MoziaPriceBookSnapshot {
	if snap := moziaPriceBookCache.Load(); snap != nil {
		return snap
	}
	return emptyMoziaPriceBookSnapshot()
}

// SetMoziaPriceBookSnapshotForTest replaces the in-memory PriceBook snapshot in
// unit tests and returns the previous snapshot for t.Cleanup restoration.
func SetMoziaPriceBookSnapshotForTest(next *MoziaPriceBookSnapshot) *MoziaPriceBookSnapshot {
	prev := moziaPriceBookCache.Load()
	moziaPriceBookCache.Store(next)
	return prev
}

func (s *MoziaPriceBookSnapshot) defaultBookChangesPrice(groupName, billingModelName, originModelName string) bool {
	if s == nil || s.DefaultBook == nil || !s.DefaultBook.Book.Enabled {
		return false
	}
	if item, ok := lookupPriceBookItem(s.DefaultBook.ItemsByKey, groupName, originModelName, billingModelName); ok {
		if item.Mode == MoziaPriceBookItemModeCustomExpr {
			return true
		}
		return math.Abs(item.OfficialDiscount-1.0) > 1e-12
	}
	return math.Abs(s.DefaultBook.Book.DefaultOfficialDiscount-1.0) > 1e-12
}

// lookupPriceBookItem resolves the single winning item inside a price book
// using strict 4-level precedence (caller falls back to book default on miss):
//  1. (groupName, exact model)
//  2. (groupName, "*")
//  3. ("", exact model)
//  4. book DefaultOfficialDiscount (miss)
func lookupPriceBookItem(items map[MoziaPriceBookItemKey]MoziaPriceBookItem, groupName, originModelName, billingModelName string) (MoziaPriceBookItem, bool) {
	if len(items) == 0 {
		return MoziaPriceBookItem{}, false
	}
	if groupName != "" {
		if originModelName != "" {
			if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: originModelName}]; ok {
				return item, true
			}
		}
		if billingModelName != "" && billingModelName != originModelName {
			if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: billingModelName}]; ok {
				return item, true
			}
		}
		if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: MoziaPriceBookWildcardModel}]; ok {
			return item, true
		}
	}
	if originModelName != "" && originModelName != MoziaPriceBookWildcardModel {
		if item, ok := items[MoziaPriceBookItemKey{GroupName: "", ModelName: originModelName}]; ok {
			return item, true
		}
	}
	if billingModelName != "" && billingModelName != originModelName && billingModelName != MoziaPriceBookWildcardModel {
		if item, ok := items[MoziaPriceBookItemKey{GroupName: "", ModelName: billingModelName}]; ok {
			return item, true
		}
	}
	return MoziaPriceBookItem{}, false
}

// ResolveMoziaCustomerPricing resolves a user's effective group-agnostic model
// pricing from the in-memory PriceBook snapshot and active UserPriceOverrides.
func ResolveMoziaCustomerPricing(userId int, billingModelName string, originModelName string, isResellerCustomerOpt ...bool) MoziaResolvedCustomerPricing {
	return ResolveMoziaCustomerPricingForGroup(userId, "", billingModelName, originModelName, isResellerCustomerOpt...)
}

// ResolveMoziaCustomerPricingForGroup resolves a user's effective model pricing
// for a specific request group from the in-memory PriceBook snapshot and active
// UserPriceOverrides.
//
// Invariants:
//   - Never depends on channel_id: upstream retries within a group never alter
//     customer retail price.
//   - Within the active price book, precedence is:
//     (group, model) > (group, "*") > ("", model) > book default.
//   - PriceBook and matching UserPriceOverrides combine via MIN (best price),
//     never multiplication.
//   - Active reseller customers without an explicit direct PriceBook binding stay at
//     1.0x official base pricing so reseller retail/wholesale settlement applies cleanly.
func ResolveMoziaCustomerPricingForGroup(userId int, groupName string, billingModelName string, originModelName string, isResellerCustomerOpt ...bool) MoziaResolvedCustomerPricing {
	groupName = strings.TrimSpace(groupName)
	billingModelName = strings.TrimSpace(billingModelName)
	originModelName = strings.TrimSpace(originModelName)
	if billingModelName == "" {
		billingModelName = originModelName
	}
	if originModelName == "" {
		originModelName = billingModelName
	}

	snap := GetMoziaPriceBookSnapshot()
	now := time.Now().Unix()

	hasOverride := false
	overrideDiscount := 0.0
	overrideSource := ""
	if userId > 0 {
		if byModel := snap.UserOverrides[userId]; len(byModel) > 0 {
			candidates := make([]string, 0, 3)
			if originModelName != "" {
				candidates = append(candidates, originModelName)
			}
			if billingModelName != "" && billingModelName != originModelName {
				candidates = append(candidates, billingModelName)
			}
			if !slices.Contains(candidates, MoziaPriceBookWildcardModel) {
				candidates = append(candidates, MoziaPriceBookWildcardModel)
			}
			for _, candidate := range candidates {
				for _, ov := range byModel[candidate] {
					if ov.Expired(now) || ov.OfficialDiscount <= 0 {
						continue
					}
					if ov.GroupName != "" && ov.GroupName != groupName {
						continue
					}
					if !hasOverride || ov.OfficialDiscount < overrideDiscount {
						hasOverride = true
						overrideDiscount = ov.OfficialDiscount
						overrideSource = ov.Source
					}
				}
			}
		}
	}

	var bookEntry *MoziaPriceBookCacheEntry
	if userId > 0 {
		if bookID, bound := snap.UserBindings[userId]; bound {
			if candidate := snap.BooksByID[bookID]; candidate != nil && candidate.Book.Enabled {
				bookEntry = candidate
			}
		}
	}
	if bookEntry == nil && snap.DefaultBook != nil && snap.DefaultBook.Book.Enabled {
		isResellerCustomer := false
		if len(isResellerCustomerOpt) > 0 {
			isResellerCustomer = isResellerCustomerOpt[0]
		} else if userId > 0 && DB != nil && snap.defaultBookChangesPrice(groupName, billingModelName, originModelName) {
			if customer, err := ResolveResellerBillingCustomer(userId); err == nil && customer != nil {
				isResellerCustomer = true
			}
		}
		if !isResellerCustomer {
			bookEntry = snap.DefaultBook
		}
	}

	if bookEntry == nil {
		if hasOverride {
			return MoziaResolvedCustomerPricing{
				Applied:          true,
				Mode:             MoziaPriceBookItemModeOfficialDiscount,
				OfficialFactor:   overrideDiscount,
				HasOverride:      true,
				OverrideDiscount: overrideDiscount,
				OverrideSource:   overrideSource,
			}
		}
		return MoziaResolvedCustomerPricing{
			Applied:        false,
			Mode:           MoziaPriceBookItemModeOfficialDiscount,
			OfficialFactor: 1.0,
		}
	}

	if item, found := lookupPriceBookItem(bookEntry.ItemsByKey, groupName, originModelName, billingModelName); found {
		if item.Mode == MoziaPriceBookItemModeCustomExpr && strings.TrimSpace(item.CustomExpr) != "" {
			return MoziaResolvedCustomerPricing{
				Applied:            true,
				PriceBookId:        bookEntry.Book.Id,
				PriceBookCode:      bookEntry.Book.Code,
				IsDefaultPriceBook: bookEntry.Book.IsDefault,
				Mode:               MoziaPriceBookItemModeCustomExpr,
				OfficialFactor:     1.0,
				CustomExpr:         strings.TrimSpace(item.CustomExpr),
				CustomCurrency:     item.Currency,
				HasOverride:        hasOverride,
				OverrideDiscount:   overrideDiscount,
				OverrideSource:     overrideSource,
			}
		}
		factor := item.OfficialDiscount
		if hasOverride && overrideDiscount < factor {
			factor = overrideDiscount
		}
		return MoziaResolvedCustomerPricing{
			Applied:            hasOverride || !bookEntry.Book.IsDefault || math.Abs(factor-1.0) > 1e-12,
			PriceBookId:        bookEntry.Book.Id,
			PriceBookCode:      bookEntry.Book.Code,
			IsDefaultPriceBook: bookEntry.Book.IsDefault,
			Mode:               MoziaPriceBookItemModeOfficialDiscount,
			OfficialFactor:     factor,
			HasOverride:        hasOverride,
			OverrideDiscount:   overrideDiscount,
			OverrideSource:     overrideSource,
		}
	}

	factor := bookEntry.Book.DefaultOfficialDiscount
	if hasOverride && overrideDiscount < factor {
		factor = overrideDiscount
	}
	return MoziaResolvedCustomerPricing{
		Applied:            hasOverride || !bookEntry.Book.IsDefault || math.Abs(factor-1.0) > 1e-12,
		PriceBookId:        bookEntry.Book.Id,
		PriceBookCode:      bookEntry.Book.Code,
		IsDefaultPriceBook: bookEntry.Book.IsDefault,
		Mode:               MoziaPriceBookItemModeOfficialDiscount,
		OfficialFactor:     factor,
		HasOverride:        hasOverride,
		OverrideDiscount:   overrideDiscount,
		OverrideSource:     overrideSource,
	}
}

// ResolveMoziaGroupDisplayDiscounts returns the viewer's group-level wildcard
// discount factor for each usable group whose effective factor differs from 1.0x.
func ResolveMoziaGroupDisplayDiscounts(userId int, usableGroups map[string]string, isResellerCustomerOpt ...bool) map[string]float64 {
	if len(usableGroups) == 0 {
		return nil
	}
	if len(isResellerCustomerOpt) > 0 && isResellerCustomerOpt[0] {
		return nil
	}
	discounts := make(map[string]float64)
	for groupName := range usableGroups {
		if groupName == "" || groupName == "auto" {
			continue
		}
		resolved := ResolveMoziaCustomerPricingForGroup(userId, groupName, MoziaPriceBookWildcardModel, MoziaPriceBookWildcardModel, isResellerCustomerOpt...)
		if resolved.Mode == MoziaPriceBookItemModeCustomExpr {
			continue
		}
		if resolved.OfficialFactor > 0 && math.Abs(resolved.OfficialFactor-1.0) > 1e-9 {
			discounts[groupName] = resolved.OfficialFactor
		}
	}
	if len(discounts) == 0 {
		return nil
	}
	return discounts
}

// ValidateOfficialDiscountFactor validates a positive official price multiplier.
func ValidateOfficialDiscountFactor(value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > MoziaMaxOfficialDiscountFactor {
		return fmt.Errorf("official_discount must be a finite number in (0, %g]", MoziaMaxOfficialDiscountFactor)
	}
	return nil
}

func NormalizeMoziaPriceBook(book MoziaPriceBook) MoziaPriceBook {
	book.Code = strings.ToLower(strings.TrimSpace(book.Code))
	book.Name = strings.TrimSpace(book.Name)
	book.Kind = strings.ToLower(strings.TrimSpace(book.Kind))
	if book.Kind == "" {
		book.Kind = MoziaPriceBookKindPlatformDirect
	}
	book.Description = strings.TrimSpace(book.Description)
	if book.IsDefault || book.Code == MoziaPlatformDefaultPriceBookCode {
		book.Code = MoziaPlatformDefaultPriceBookCode
		book.Kind = MoziaPriceBookKindPlatformDirect
		book.ResellerId = 0
		book.IsDefault = true
		book.Enabled = true
	}
	return book
}

func ValidateMoziaPriceBook(book MoziaPriceBook) error {
	book = NormalizeMoziaPriceBook(book)
	if !moziaPriceBookCodePattern.MatchString(book.Code) {
		return fmt.Errorf("code must match %s", moziaPriceBookCodePattern.String())
	}
	if book.Name == "" || len(book.Name) > 191 {
		return fmt.Errorf("name is required and must be at most 191 characters")
	}
	if book.Kind != MoziaPriceBookKindPlatformDirect {
		return fmt.Errorf("unsupported price book kind %q", book.Kind)
	}
	if err := ValidateOfficialDiscountFactor(book.DefaultOfficialDiscount); err != nil {
		return fmt.Errorf("default_official_discount: %w", err)
	}
	if len(book.Description) > 10000 {
		return fmt.Errorf("description is too long")
	}
	return nil
}

func NormalizeMoziaPriceBookItem(item MoziaPriceBookItem) MoziaPriceBookItem {
	item.GroupName = strings.TrimSpace(item.GroupName)
	item.ModelName = strings.TrimSpace(item.ModelName)
	item.Mode = strings.ToLower(strings.TrimSpace(item.Mode))
	if item.Mode == "" {
		item.Mode = MoziaPriceBookItemModeOfficialDiscount
	}
	item.Currency = strings.ToUpper(strings.TrimSpace(item.Currency))
	item.CustomExpr = strings.TrimSpace(item.CustomExpr)
	item.Note = strings.TrimSpace(item.Note)
	if item.Mode == MoziaPriceBookItemModeOfficialDiscount {
		item.Currency = ""
		item.CustomExpr = ""
	} else if item.Mode == MoziaPriceBookItemModeCustomExpr {
		if item.Currency == "" {
			item.Currency = "CNY"
		}
		item.OfficialDiscount = 1.0
	}
	return item
}

func ValidateMoziaPriceBookItem(item MoziaPriceBookItem) error {
	item = NormalizeMoziaPriceBookItem(item)
	if len(item.GroupName) > 64 {
		return fmt.Errorf("group_name must be at most 64 characters")
	}
	if item.GroupName == MoziaPriceBookWildcardModel {
		return fmt.Errorf("group_name cannot be '*'; leave empty to match all groups")
	}
	if item.ModelName == "" || len(item.ModelName) > 191 {
		return fmt.Errorf("model_name is required and must be at most 191 characters")
	}
	if item.ModelName == MoziaPriceBookWildcardModel {
		if item.GroupName == "" {
			return fmt.Errorf("wildcard model '*' requires a specific group_name; use default_official_discount for the book fallback")
		}
		if item.Mode != MoziaPriceBookItemModeOfficialDiscount {
			return fmt.Errorf("wildcard model '*' only supports official_discount mode")
		}
	}
	if len(item.Note) > 10000 {
		return fmt.Errorf("note is too long")
	}
	switch item.Mode {
	case MoziaPriceBookItemModeOfficialDiscount:
		return ValidateOfficialDiscountFactor(item.OfficialDiscount)
	case MoziaPriceBookItemModeCustomExpr:
		if item.Currency != "CNY" && item.Currency != "USD" {
			return fmt.Errorf("currency must be CNY or USD")
		}
		if item.CustomExpr == "" || len(item.CustomExpr) > 20000 {
			return fmt.Errorf("custom_expr is required and must be at most 20000 characters")
		}
		if err := billing_setting.SmokeTestAnyBillingExpr(item.ModelName, item.CustomExpr); err != nil {
			return fmt.Errorf("custom_expr invalid: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("mode must be %q or %q", MoziaPriceBookItemModeOfficialDiscount, MoziaPriceBookItemModeCustomExpr)
	}
}

func NormalizeMoziaUserPriceOverride(override MoziaUserPriceOverride) MoziaUserPriceOverride {
	override.GroupName = strings.TrimSpace(override.GroupName)
	override.ModelName = strings.TrimSpace(override.ModelName)
	override.Source = strings.ToLower(strings.TrimSpace(override.Source))
	override.Note = strings.TrimSpace(override.Note)
	if override.ExpiresAt < 0 {
		override.ExpiresAt = 0
	}
	return override
}

func ValidateMoziaUserPriceOverride(override MoziaUserPriceOverride) error {
	override = NormalizeMoziaUserPriceOverride(override)
	if override.UserId <= 0 {
		return fmt.Errorf("user_id must be greater than 0")
	}
	if len(override.GroupName) > 64 {
		return fmt.Errorf("group_name must be at most 64 characters")
	}
	if override.GroupName == MoziaPriceBookWildcardModel {
		return fmt.Errorf("group_name cannot be '*'; leave empty to match all groups")
	}
	if override.ModelName == "" || len(override.ModelName) > 191 {
		return fmt.Errorf("model_name must not be empty")
	}
	if len(override.Source) > 128 || strings.ContainsAny(override.Source, "# \t\n\r") {
		return fmt.Errorf("source must be at most 128 characters without '#' or whitespace")
	}
	if len(override.Note) > 512 {
		return fmt.Errorf("note is too long")
	}
	return ValidateOfficialDiscountFactor(override.OfficialDiscount)
}

func LoadMoziaPriceBookCache() error {
	if DB == nil {
		return nil
	}
	priceBookReloadMu.Lock()
	defer priceBookReloadMu.Unlock()
	var books []MoziaPriceBook
	if err := DB.Order("is_default DESC").Order("id ASC").Find(&books).Error; err != nil {
		return err
	}
	var items []MoziaPriceBookItem
	if err := DB.Order("id ASC").Find(&items).Error; err != nil {
		return err
	}
	var bindings []MoziaUserPriceBookBinding
	if err := DB.Order("id ASC").Find(&bindings).Error; err != nil {
		return err
	}
	now := time.Now().Unix()
	var overrides []MoziaUserPriceOverride
	if err := DB.Where("expires_at = 0 OR expires_at > ?", now).Order("id ASC").Find(&overrides).Error; err != nil {
		return err
	}

	next := emptyMoziaPriceBookSnapshot()
	for i := range books {
		entry := &MoziaPriceBookCacheEntry{
			Book:       books[i],
			ItemsByKey: make(map[MoziaPriceBookItemKey]MoziaPriceBookItem),
		}
		next.BooksByID[books[i].Id] = entry
		if books[i].IsDefault || books[i].Code == MoziaPlatformDefaultPriceBookCode {
			next.DefaultBook = entry
		}
	}
	for _, item := range items {
		if entry := next.BooksByID[item.PriceBookId]; entry != nil {
			key := MoziaPriceBookItemKey{
				GroupName: strings.TrimSpace(item.GroupName),
				ModelName: strings.TrimSpace(item.ModelName),
			}
			item.GroupName = key.GroupName
			item.ModelName = key.ModelName
			entry.ItemsByKey[key] = item
		}
	}
	for _, binding := range bindings {
		if entry := next.BooksByID[binding.PriceBookId]; entry != nil && entry.Book.Enabled {
			next.UserBindings[binding.UserId] = binding.PriceBookId
		}
	}
	for _, ov := range overrides {
		if ov.Expired(now) {
			continue
		}
		byModel := next.UserOverrides[ov.UserId]
		if byModel == nil {
			byModel = make(map[string][]MoziaUserPriceOverride)
			next.UserOverrides[ov.UserId] = byModel
		}
		byModel[ov.ModelName] = append(byModel[ov.ModelName], ov)
	}
	moziaPriceBookCache.Store(next)
	return nil
}

func bumpPriceBooksTx(tx *gorm.DB) {
	if tx == nil || !tx.Migrator().HasTable(&SystemTask{}) {
		return
	}
	if err := bumpSyncTopic(tx, SyncTopicPriceBooks); err != nil {
		common.SysError(common.LogText("failed to bump price_books sync topic: %v", err))
	}
}

func EnsurePlatformDefaultPriceBook(db *gorm.DB) (*MoziaPriceBook, error) {
	if db == nil {
		return nil, fmt.Errorf("database is not initialized")
	}
	var existing MoziaPriceBook
	err := db.Where("code = ?", MoziaPlatformDefaultPriceBookCode).First(&existing).Error
	if err == nil {
		if !existing.IsDefault || !existing.Enabled {
			existing.IsDefault = true
			existing.Enabled = true
			if saveErr := db.Save(&existing).Error; saveErr != nil {
				return nil, saveErr
			}
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	created := MoziaPriceBook{
		Code:                    MoziaPlatformDefaultPriceBookCode,
		Name:                    MoziaPlatformDefaultPriceBookName,
		Kind:                    MoziaPriceBookKindPlatformDirect,
		ResellerId:              0,
		IsDefault:               true,
		DefaultOfficialDiscount: 1.0,
		Description:             "面向未绑定专属价目表的平台直客默认零售折扣（基于 100% 官方原价）",
		Enabled:                 true,
	}
	if createErr := db.Create(&created).Error; createErr != nil {
		if retryErr := db.Where("code = ?", MoziaPlatformDefaultPriceBookCode).First(&existing).Error; retryErr == nil {
			return &existing, nil
		}
		return nil, createErr
	}
	return &created, nil
}

// ---------------------------------------------------------------------------
// CRUD operations for PriceBooks, Items, User Bindings, and User Overrides
// ---------------------------------------------------------------------------

func ListMoziaPriceBooks() ([]MoziaPriceBookWithItems, error) {
	var books []MoziaPriceBook
	if err := DB.Order("is_default DESC").Order("id ASC").Find(&books).Error; err != nil {
		return nil, err
	}
	var items []MoziaPriceBookItem
	if err := DB.Order("group_name ASC").Order("model_name ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		PriceBookId int64
		Total       int
	}
	if err := DB.Model(&MoziaUserPriceBookBinding{}).
		Select("price_book_id, COUNT(*) AS total").
		Group("price_book_id").
		Scan(&counts).Error; err != nil {
		return nil, err
	}

	itemsByBook := make(map[int64][]MoziaPriceBookItem, len(books))
	for _, item := range items {
		itemsByBook[item.PriceBookId] = append(itemsByBook[item.PriceBookId], item)
	}
	countByBook := make(map[int64]int, len(counts))
	for _, row := range counts {
		countByBook[row.PriceBookId] = row.Total
	}

	result := make([]MoziaPriceBookWithItems, 0, len(books))
	for _, book := range books {
		bookItems := itemsByBook[book.Id]
		if bookItems == nil {
			bookItems = []MoziaPriceBookItem{}
		}
		result = append(result, MoziaPriceBookWithItems{
			MoziaPriceBook: book,
			Items:          bookItems,
			BoundUsers:     countByBook[book.Id],
		})
	}
	return result, nil
}

func CloneMoziaPriceBook(sourceId int64, book MoziaPriceBook) (*MoziaPriceBookWithItems, error) {
	if sourceId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	book = NormalizeMoziaPriceBook(book)
	if book.Code == MoziaPlatformDefaultPriceBookCode {
		return nil, ErrMoziaPriceBookCodeConflict
	}
	book.IsDefault = false
	if err := ValidateMoziaPriceBook(book); err != nil {
		return nil, err
	}
	var clonedItems []MoziaPriceBookItem
	err := DB.Transaction(func(tx *gorm.DB) error {
		var source MoziaPriceBook
		if err := tx.First(&source, sourceId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var count int64
		if err := tx.Model(&MoziaPriceBook{}).Where("code = ?", book.Code).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := tx.Create(&book).Error; err != nil {
			return err
		}
		var sourceItems []MoziaPriceBookItem
		if err := tx.Where("price_book_id = ?", source.Id).Order("group_name ASC").Order("model_name ASC").Find(&sourceItems).Error; err != nil {
			return err
		}
		clonedItems = make([]MoziaPriceBookItem, 0, len(sourceItems))
		for _, src := range sourceItems {
			copied := MoziaPriceBookItem{
				PriceBookId:      book.Id,
				GroupName:        src.GroupName,
				ModelName:        src.ModelName,
				Mode:             src.Mode,
				OfficialDiscount: src.OfficialDiscount,
				Currency:         src.Currency,
				CustomExpr:       src.CustomExpr,
				Note:             src.Note,
			}
			if err := tx.Create(&copied).Error; err != nil {
				return err
			}
			clonedItems = append(clonedItems, copied)
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &MoziaPriceBookWithItems{
		MoziaPriceBook: book,
		Items:          clonedItems,
		BoundUsers:     0,
	}, nil
}

func CreateMoziaPriceBook(book MoziaPriceBook) (*MoziaPriceBook, error) {
	book = NormalizeMoziaPriceBook(book)
	if book.Code == MoziaPlatformDefaultPriceBookCode {
		return nil, ErrMoziaPriceBookCodeConflict
	}
	book.IsDefault = false
	if err := ValidateMoziaPriceBook(book); err != nil {
		return nil, err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&MoziaPriceBook{}).Where("code = ?", book.Code).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := tx.Create(&book).Error; err != nil {
			return err
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &book, nil
}

func UpdateMoziaPriceBook(id int64, patch MoziaPriceBook) (*MoziaPriceBook, error) {
	if id <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	var updated MoziaPriceBook
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing MoziaPriceBook
		if err := lockForUpdate(tx).First(&existing, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		if existing.IsDefault || existing.Code == MoziaPlatformDefaultPriceBookCode {
			if !patch.Enabled {
				return ErrMoziaDefaultPriceBookLocked
			}
			patch.Code = MoziaPlatformDefaultPriceBookCode
			patch.IsDefault = true
			patch.Enabled = true
		} else {
			patch.IsDefault = false
			if strings.TrimSpace(patch.Code) == "" {
				patch.Code = existing.Code
			}
		}
		patch = NormalizeMoziaPriceBook(patch)
		if !existing.IsDefault && patch.Code == MoziaPlatformDefaultPriceBookCode {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := ValidateMoziaPriceBook(patch); err != nil {
			return err
		}
		if patch.Code != existing.Code {
			var count int64
			if err := tx.Model(&MoziaPriceBook{}).Where("code = ? AND id <> ?", patch.Code, existing.Id).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrMoziaPriceBookCodeConflict
			}
		}
		existing.Code = patch.Code
		existing.Name = patch.Name
		existing.DefaultOfficialDiscount = patch.DefaultOfficialDiscount
		existing.Description = patch.Description
		existing.Enabled = patch.Enabled
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		updated = existing
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &updated, nil
}

func DeleteMoziaPriceBook(id int64) error {
	if id <= 0 {
		return ErrMoziaPriceBookNotFound
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing MoziaPriceBook
		if err := lockForUpdate(tx).First(&existing, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		if existing.IsDefault || existing.Code == MoziaPlatformDefaultPriceBookCode {
			return ErrMoziaDefaultPriceBookLocked
		}
		if err := tx.Where("price_book_id = ?", existing.Id).Delete(&MoziaUserPriceBookBinding{}).Error; err != nil {
			return err
		}
		if err := tx.Where("price_book_id = ?", existing.Id).Delete(&MoziaPriceBookItem{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&existing).Error; err != nil {
			return err
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return nil
}

func UpsertMoziaPriceBookItem(priceBookId int64, item MoziaPriceBookItem) (*MoziaPriceBookItem, error) {
	if priceBookId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	item.PriceBookId = priceBookId
	item = NormalizeMoziaPriceBookItem(item)
	if err := ValidateMoziaPriceBookItem(item); err != nil {
		return nil, err
	}
	var saved MoziaPriceBookItem
	err := DB.Transaction(func(tx *gorm.DB) error {
		var book MoziaPriceBook
		if err := lockForUpdate(tx).First(&book, priceBookId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var existing MoziaPriceBookItem
		findErr := lockForUpdate(tx).
			Where("price_book_id = ? AND group_name = ? AND model_name = ?", priceBookId, item.GroupName, item.ModelName).
			First(&existing).Error
		if findErr == nil {
			existing.Mode = item.Mode
			existing.OfficialDiscount = item.OfficialDiscount
			existing.Currency = item.Currency
			existing.CustomExpr = item.CustomExpr
			existing.Note = item.Note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
			saved = item
		} else {
			return findErr
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &saved, nil
}

func DeleteMoziaPriceBookItem(priceBookId int64, groupName string, modelName string) (bool, error) {
	groupName = strings.TrimSpace(groupName)
	modelName = strings.TrimSpace(modelName)
	if priceBookId <= 0 || modelName == "" {
		return false, nil
	}
	deleted := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("price_book_id = ? AND group_name = ? AND model_name = ?", priceBookId, groupName, modelName).Delete(&MoziaPriceBookItem{})
		if result.Error != nil {
			return result.Error
		}
		deleted = result.RowsAffected > 0
		if deleted {
			bumpPriceBooksTx(tx)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if deleted {
		_ = LoadMoziaPriceBookCache()
		InvalidatePricingCache()
	}
	return deleted, nil
}

type MoziaBindingOption struct {
	Id        int64  `json:"id"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	IsDefault bool   `json:"is_default"`
}

func ListMoziaBindingOptions() ([]MoziaBindingOption, error) {
	var options []MoziaBindingOption
	err := DB.Model(&MoziaPriceBook{}).Select("id", "code", "name", "is_default").
		Where("enabled = ? AND kind = ? AND reseller_id = ?", true, MoziaPriceBookKindPlatformDirect, 0).
		Order("is_default DESC").Order("id ASC").Find(&options).Error
	return options, err
}

func ListMoziaUserPriceBookBindings() ([]MoziaUserPriceBookBindingView, error) {
	var bindings []MoziaUserPriceBookBinding
	if err := DB.Order("user_id ASC").Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return []MoziaUserPriceBookBindingView{}, nil
	}
	userIds := make([]int, 0, len(bindings))
	bookIds := make([]int64, 0, len(bindings))
	seenBooks := make(map[int64]struct{}, len(bindings))
	for _, b := range bindings {
		userIds = append(userIds, b.UserId)
		if _, ok := seenBooks[b.PriceBookId]; !ok {
			seenBooks[b.PriceBookId] = struct{}{}
			bookIds = append(bookIds, b.PriceBookId)
		}
	}
	usernames, err := GetUsernamesByIds(userIds)
	if err != nil {
		return nil, err
	}
	var books []MoziaPriceBook
	if err := DB.Where("id IN ?", bookIds).Find(&books).Error; err != nil {
		return nil, err
	}
	bookMap := make(map[int64]MoziaPriceBook, len(books))
	for _, book := range books {
		bookMap[book.Id] = book
	}
	views := make([]MoziaUserPriceBookBindingView, 0, len(bindings))
	for _, b := range bindings {
		book := bookMap[b.PriceBookId]
		views = append(views, MoziaUserPriceBookBindingView{
			MoziaUserPriceBookBinding: b,
			Username:                  usernames[b.UserId],
			PriceBookCode:             book.Code,
			PriceBookName:             book.Name,
		})
	}
	return views, nil
}

func UpsertMoziaUserPriceBookBinding(userId int, priceBookId int64, note string) (*MoziaUserPriceBookBinding, error) {
	if userId <= 0 {
		return nil, fmt.Errorf("user_id must be greater than 0")
	}
	if priceBookId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	note = strings.TrimSpace(note)
	if len(note) > 512 {
		return nil, fmt.Errorf("note is too long")
	}
	var saved MoziaUserPriceBookBinding
	err := DB.Transaction(func(tx *gorm.DB) error {
		var book MoziaPriceBook
		if err := tx.First(&book, priceBookId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var existing MoziaUserPriceBookBinding
		findErr := lockForUpdate(tx).Where("user_id = ?", userId).First(&existing).Error
		if findErr == nil {
			existing.PriceBookId = priceBookId
			existing.Note = note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			created := MoziaUserPriceBookBinding{
				UserId:      userId,
				PriceBookId: priceBookId,
				Note:        note,
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			saved = created
		} else {
			return findErr
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	return &saved, nil
}

func DeleteMoziaUserPriceBookBinding(userId int) error {
	if userId <= 0 {
		return ErrMoziaPriceBindingNotFound
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("user_id = ?", userId).Delete(&MoziaUserPriceBookBinding{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrMoziaPriceBindingNotFound
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	return nil
}

func ListActiveMoziaUserPriceOverrides(userIdFilter int) ([]MoziaUserPriceOverrideView, error) {
	now := time.Now().Unix()
	query := DB.Where("expires_at = 0 OR expires_at > ?", now)
	if userIdFilter > 0 {
		query = query.Where("user_id = ?", userIdFilter)
	}
	var rows []MoziaUserPriceOverride
	if err := query.Order("user_id ASC").Order("group_name ASC").Order("model_name ASC").Order("source ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []MoziaUserPriceOverrideView{}, nil
	}
	userIds := make([]int, 0, len(rows))
	seen := make(map[int]struct{}, len(rows))
	for _, r := range rows {
		if _, ok := seen[r.UserId]; !ok {
			seen[r.UserId] = struct{}{}
			userIds = append(userIds, r.UserId)
		}
	}
	usernames, err := GetUsernamesByIds(userIds)
	if err != nil {
		return nil, err
	}
	views := make([]MoziaUserPriceOverrideView, 0, len(rows))
	for _, r := range rows {
		views = append(views, MoziaUserPriceOverrideView{
			MoziaUserPriceOverride: r,
			Username:               usernames[r.UserId],
		})
	}
	return views, nil
}

func UpsertMoziaUserPriceOverride(override MoziaUserPriceOverride) (*MoziaUserPriceOverride, error) {
	override = NormalizeMoziaUserPriceOverride(override)
	if err := ValidateMoziaUserPriceOverride(override); err != nil {
		return nil, err
	}
	cutoff := time.Now().Unix() - moziaExpiredOverrideRetentionSeconds
	var saved MoziaUserPriceOverride
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at > 0 AND expires_at <= ?", cutoff).Delete(&MoziaUserPriceOverride{}).Error; err != nil {
			return err
		}
		var existing MoziaUserPriceOverride
		findErr := lockForUpdate(tx).
			Where("user_id = ? AND group_name = ? AND model_name = ? AND source = ?", override.UserId, override.GroupName, override.ModelName, override.Source).
			First(&existing).Error
		if findErr == nil {
			existing.OfficialDiscount = override.OfficialDiscount
			existing.ExpiresAt = override.ExpiresAt
			existing.Note = override.Note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Create(&override).Error; err != nil {
				return err
			}
			saved = override
		} else {
			return findErr
		}
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	return &saved, nil
}

func DeleteMoziaUserPriceOverride(userId int, groupName string, modelName string, source string) error {
	groupName = strings.TrimSpace(groupName)
	modelName = strings.TrimSpace(modelName)
	source = strings.ToLower(strings.TrimSpace(source))
	if userId <= 0 || modelName == "" {
		return ErrMoziaPriceOverrideNotFound
	}
	cutoff := time.Now().Unix() - moziaExpiredOverrideRetentionSeconds
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("user_id = ? AND group_name = ? AND model_name = ? AND source = ?", userId, groupName, modelName, source).
			Delete(&MoziaUserPriceOverride{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrMoziaPriceOverrideNotFound
		}
		_ = tx.Where("expires_at > 0 AND expires_at <= ?", cutoff).Delete(&MoziaUserPriceOverride{}).Error
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	return nil
}

// ---------------------------------------------------------------------------
// One-time Legacy Data Migration: Dual-Track Pricing, GroupRatio & UserRatios
// ---------------------------------------------------------------------------

type legacyUserModelRatioRecord struct {
	UserId    int     `json:"user_id"`
	Scope     string  `json:"scope"`
	Model     string  `json:"model"`
	ChannelId int     `json:"channel_id"`
	Ratio     float64 `json:"ratio"`
	Source    string  `json:"source"`
	ExpiresAt int64   `json:"expires_at"`
}

func clampMigratedOfficialDiscount(factor float64) float64 {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return 1.0
	}
	if factor > MoziaMaxOfficialDiscountFactor {
		return MoziaMaxOfficialDiscountFactor
	}
	rounded := math.Round(factor*1e6) / 1e6
	if rounded <= 0 {
		return factor
	}
	return rounded
}

func sanitizeMigratedPriceBookCode(group string) string {
	lower := strings.ToLower(strings.TrimSpace(group))
	var builder strings.Builder
	builder.WriteString("migrated_group_")
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			builder.WriteRune(r)
		} else {
			builder.WriteByte('_')
		}
	}
	code := strings.Trim(builder.String(), "_-")
	if len(code) > 120 {
		code = code[:120]
	}
	if !moziaPriceBookCodePattern.MatchString(code) {
		return "migrated_group_legacy"
	}
	return code
}

func baseLedgerExprCurrency() string {
	if math.Abs(operation_setting.USDExchangeRate-1.0) < 1e-12 {
		return "CNY"
	}
	return "USD"
}

// EnsureMoziaPriceBookGroupIndexes drops superseded pre-group unique indexes
// when upgrading an existing database so the (price_book_id, group_name, model_name)
// and (user_id, group_name, model_name, source) unique indexes govern writes.
func EnsureMoziaPriceBookGroupIndexes() error {
	if DB == nil {
		return nil
	}
	if DB.Migrator().HasTable(&MoziaPriceBookItem{}) && DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item") {
		if err := DB.Migrator().DropIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item"); err != nil {
			return err
		}
	}
	if DB.Migrator().HasTable(&MoziaUserPriceOverride{}) && DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override") {
		if err := DB.Migrator().DropIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override"); err != nil {
			return err
		}
	}
	return nil
}

// MigrateMoziaPricingFoundation runs on master startup after InitOptionMap().
// It ensures the singleton platform_default PriceBook exists, performs a
// one-time lossless migration of legacy dual-track model prices, GroupRatio
// discounts, reseller multipliers, and mozia_setting.user_model_ratios, deletes
// the retired user_model_ratios option, and populates the in-memory cache.
func MigrateMoziaPricingFoundation() error {
	if DB == nil {
		return nil
	}
	if err := EnsureMoziaPriceBookGroupIndexes(); err != nil {
		return err
	}
	defaultBook, err := EnsurePlatformDefaultPriceBook(DB)
	if err != nil {
		return err
	}

	var marker Option
	if err := DB.Where(optionKeyColumn()+" = ?", MoziaPricingFoundationMigratedOptionKey).First(&marker).Error; err == nil && strings.TrimSpace(marker.Value) == "true" {
		return LoadMoziaPriceBookCache()
	}

	updatedOptions := make(map[string]string)
	deletedOptionKeys := make([]string, 0, 1)
	now := time.Now().Unix()

	err = DB.Transaction(func(tx *gorm.DB) error {
		var lockedMarker Option
		if err := lockForUpdate(tx).Where(optionKeyColumn()+" = ?", MoziaPricingFoundationMigratedOptionKey).First(&lockedMarker).Error; err == nil && strings.TrimSpace(lockedMarker.Value) == "true" {
			return nil
		}

		// 1. Read raw persisted pricing & group options from DB.
		keysToInspect := append([]string{
			billing_setting.OfficialPricingOptionKey,
			"GroupRatio",
			"GroupGroupRatio",
			"group_ratio_setting.group_ratio",
			"group_ratio_setting.group_group_ratio",
			retiredUserModelRatioOptionKey,
		}, legacySingleTrackPurgeOptionKeys...)

		var optionRows []Option
		if err := lockForUpdate(tx).Where(optionKeyColumn()+" IN ?", keysToInspect).Find(&optionRows).Error; err != nil {
			return err
		}
		rawOptions := make(map[string]string, len(optionRows))
		for _, row := range optionRows {
			rawOptions[row.Key] = row.Value
		}

		parseFloatMap := func(key string) map[string]float64 {
			out := make(map[string]float64)
			if raw := strings.TrimSpace(rawOptions[key]); raw != "" {
				_ = common.UnmarshalJsonStr(raw, &out)
			}
			return out
		}
		parseStringMap := func(key string) map[string]string {
			out := make(map[string]string)
			if raw := strings.TrimSpace(rawOptions[key]); raw != "" {
				_ = common.UnmarshalJsonStr(raw, &out)
			}
			return out
		}
		parseRawJSONMap := func(key string) map[string]json.RawMessage {
			out := make(map[string]json.RawMessage)
			if raw := strings.TrimSpace(rawOptions[key]); raw != "" {
				_ = common.UnmarshalJsonStr(raw, &out)
			}
			return out
		}

		rawModelPrice := parseFloatMap("ModelPrice")
		rawModelRatio := parseFloatMap("ModelRatio")
		rawCompletionRatio := parseFloatMap("CompletionRatio")
		rawCacheRatio := parseFloatMap("CacheRatio")
		rawCreateCacheRatio := parseFloatMap("CreateCacheRatio")
		rawImageRatio := parseFloatMap("ImageRatio")
		rawAudioRatio := parseFloatMap("AudioRatio")
		rawAudioCompletionRatio := parseFloatMap("AudioCompletionRatio")
		rawBillingMode := parseStringMap(billing_setting.BillingModeOptionKey)
		rawBillingExpr := parseStringMap(billing_setting.BillingExprOptionKey)

		officialMap := make(map[string]billing_setting.OfficialPricing)
		if raw := strings.TrimSpace(rawOptions[billing_setting.OfficialPricingOptionKey]); raw != "" {
			_ = common.UnmarshalJsonStr(raw, &officialMap)
			if upgradedRaw, upgradedMap, upgraded := upgradeLegacyOfficialPricingItemsJSON(raw, rawBillingExpr); upgraded {
				if err := saveOptionTx(tx, billing_setting.OfficialPricingOptionKey, upgradedRaw); err != nil {
					return err
				}
				updatedOptions[billing_setting.OfficialPricingOptionKey] = upgradedRaw
				officialMap = upgradedMap
			}
		} else {
			maps.Copy(officialMap, billing_setting.GetOfficialPricingCopy())
		}

		// Track each model's pre-migration platform base factor relative to 1.0x OfficialPricing.
		baseFactorVsOfficial := make(map[string]float64, len(officialMap))
		migratedDefaultItems := make(map[string]MoziaPriceBookItem)

		upsertBookItemTx := func(bookID int64, item MoziaPriceBookItem) error {
			item.PriceBookId = bookID
			item = NormalizeMoziaPriceBookItem(item)
			if err := ValidateMoziaPriceBookItem(item); err != nil {
				return nil
			}
			var existing MoziaPriceBookItem
			findErr := tx.Where("price_book_id = ? AND group_name = ? AND model_name = ?", bookID, item.GroupName, item.ModelName).First(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return tx.Create(&item).Error
			}
			return findErr
		}

		for modelName, rawOfficial := range officialMap {
			official := billing_setting.NormalizeOfficialPricing(rawOfficial)
			if official.BillingExpr == "" {
				continue
			}
			baseFactorVsOfficial[modelName] = 1.0

			_, hasOldExpr := rawBillingExpr[modelName]
			oldPrice, hasOldPrice := rawModelPrice[modelName]
			oldRatio, hasOldRatio := rawModelRatio[modelName]
			if !hasOldExpr && !hasOldPrice && !hasOldRatio {
				continue
			}

			var legacyPricing Pricing
			legacyPricing.ModelName = modelName
			if hasOldExpr && (rawBillingMode[modelName] == "" || rawBillingMode[modelName] == billing_setting.BillingModeTieredExpr) {
				legacyPricing.BillingMode = billing_setting.BillingModeTieredExpr
				legacyPricing.BillingExpr = strings.TrimSpace(rawBillingExpr[modelName])
			} else if hasOldPrice {
				legacyPricing.QuotaType = 1
				legacyPricing.ModelPrice = oldPrice
			} else if hasOldRatio {
				legacyPricing.QuotaType = 0
				legacyPricing.ModelRatio = oldRatio
				if comp, ok := rawCompletionRatio[modelName]; ok {
					legacyPricing.CompletionRatio = comp
				} else {
					legacyPricing.CompletionRatio = ratio_setting.ResolveCompletionRatio(modelName, nil).Ratio
				}
				if v, ok := rawCacheRatio[modelName]; ok {
					val := v
					legacyPricing.CacheRatio = &val
				}
				if v, ok := rawCreateCacheRatio[modelName]; ok {
					val := v
					legacyPricing.CreateCacheRatio = &val
				}
				if v, ok := rawImageRatio[modelName]; ok {
					val := v
					legacyPricing.ImageRatio = &val
				}
				if v, ok := rawAudioRatio[modelName]; ok {
					val := v
					legacyPricing.AudioRatio = &val
				}
				if v, ok := rawAudioCompletionRatio[modelName]; ok {
					val := v
					legacyPricing.AudioCompletionRatio = &val
				}
			}

			officialScale, scaleOk := billing_setting.CurrencyToBaseUnitScale(official.Currency)
			if !scaleOk || officialScale <= 0 {
				continue
			}

			ref, minFactor := compareLegacyPricingAgainstOfficial(legacyPricing, official.BillingExpr, officialScale)
			if ref != nil && ref.Editable && minFactor > 0 {
				factor := clampMigratedOfficialDiscount(minFactor)
				baseFactorVsOfficial[modelName] = factor
				if math.Abs(factor-1.0) > 1e-6 {
					item := MoziaPriceBookItem{
						PriceBookId:      defaultBook.Id,
						ModelName:        modelName,
						Mode:             MoziaPriceBookItemModeOfficialDiscount,
						OfficialDiscount: factor,
						Note:             "从旧网关基础定价自动迁移",
					}
					if err := upsertBookItemTx(defaultBook.Id, item); err != nil {
						return err
					}
					migratedDefaultItems[modelName] = item
				}
			} else {
				oldExpr := platformEffectiveExpr(legacyPricing)
				if oldExpr != "" && oldExpr != official.BillingExpr {
					item := MoziaPriceBookItem{
						PriceBookId: defaultBook.Id,
						ModelName:   modelName,
						Mode:        MoziaPriceBookItemModeCustomExpr,
						Currency:    baseLedgerExprCurrency(),
						CustomExpr:  oldExpr,
						Note:        "从旧网关非对称定价自动迁移",
					}
					if err := upsertBookItemTx(defaultBook.Id, item); err != nil {
						return err
					}
					migratedDefaultItems[modelName] = item
				}
			}
		}

		// Purge shadow legacy per-model options for all models managed by OfficialPricing.
		for _, optKey := range legacySingleTrackPurgeOptionKeys {
			if _, exists := rawOptions[optKey]; !exists {
				continue
			}
			entries := parseRawJSONMap(optKey)
			changed := false
			for modelName, official := range officialMap {
				if strings.TrimSpace(official.BillingExpr) == "" {
					continue
				}
				if _, ok := entries[modelName]; ok {
					delete(entries, modelName)
					changed = true
				}
			}
			if changed {
				encoded, err := common.Marshal(entries)
				if err != nil {
					return err
				}
				if err := saveOptionTx(tx, optKey, string(encoded)); err != nil {
					return err
				}
				updatedOptions[optKey] = string(encoded)
			}
		}

		// 2. Rescale existing ResellerPriceRule multipliers for models whose old
		// base price differed from 1.0x OfficialPricing so reseller wholesale &
		// retail prices remain invariant.
		if tx.Migrator().HasTable(&ResellerPriceRule{}) {
			for modelName, baseFactor := range baseFactorVsOfficial {
				if baseFactor <= 0 || math.Abs(baseFactor-1.0) <= 1e-6 {
					continue
				}
				var rules []ResellerPriceRule
				if err := tx.Where("model_name = ?", modelName).Find(&rules).Error; err != nil {
					return err
				}
				for i := range rules {
					scaled := max(int64(1), int64(math.Round(float64(rules[i].MultiplierPPM)*baseFactor)))
					if scaled != rules[i].MultiplierPPM {
						if err := tx.Model(&ResellerPriceRule{}).Where("id = ?", rules[i].Id).Update("multiplier_ppm", scaled).Error; err != nil {
							return err
						}
					}
				}
			}
		}

		// 3. Migrate positive non-1.0 GroupRatio / GroupGroupRatio discounts to PriceBooks,
		// then lock positive GroupRatio entries to 1.0 (routing-only groups).
		oldGroupRatios := ratio_setting.GetGroupRatioCopy()
		for _, key := range []string{"GroupRatio", "group_ratio_setting.group_ratio"} {
			for g, r := range parseFloatMap(key) {
				oldGroupRatios[g] = r
			}
		}
		oldGroupGroupRatios := make(map[string]map[string]float64)
		for _, key := range []string{"GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
			if raw := strings.TrimSpace(rawOptions[key]); raw != "" {
				parsed := make(map[string]map[string]float64)
				if common.UnmarshalJsonStr(raw, &parsed) == nil {
					maps.Copy(oldGroupGroupRatios, parsed)
				}
			}
		}
		resolveOldUserGroupFactor := func(group string) float64 {
			if group == "" {
				group = "default"
			}
			if sub, ok := oldGroupGroupRatios[group]; ok {
				if r, ok := sub["default"]; ok && r > 0 {
					return r
				}
			}
			if r, ok := oldGroupRatios[group]; ok && r > 0 {
				return r
			}
			return 1.0
		}

		candidateGroups := make(map[string]float64)
		for g, r := range oldGroupRatios {
			if r > 0 && math.Abs(r-1.0) > 1e-6 {
				candidateGroups[g] = r
			}
		}
		for g := range oldGroupGroupRatios {
			r := resolveOldUserGroupFactor(g)
			if r > 0 && math.Abs(r-1.0) > 1e-6 {
				candidateGroups[g] = r
			}
		}

		if len(candidateGroups) > 0 && tx.Migrator().HasTable(&User{}) {
			groupNames := make([]string, 0, len(candidateGroups))
			for g := range candidateGroups {
				groupNames = append(groupNames, g)
			}
			slices.Sort(groupNames)
			for _, g := range groupNames {
				groupFactor := candidateGroups[g]
				var groupUserIds []int
				groupCol := commonGroupCol
				if groupCol == "" {
					groupCol = "`group`"
				}
				if err := tx.Model(&User{}).Where(groupCol+" = ?", g).Pluck("id", &groupUserIds).Error; err != nil {
					return err
				}
				if len(groupUserIds) == 0 {
					continue
				}
				code := sanitizeMigratedPriceBookCode(g)
				var groupBook MoziaPriceBook
				findErr := tx.Where("code = ?", code).First(&groupBook).Error
				if errors.Is(findErr, gorm.ErrRecordNotFound) {
					groupBook = MoziaPriceBook{
						Code:                    code,
						Name:                    "迁移分组价目表 (" + g + ")",
						Kind:                    MoziaPriceBookKindPlatformDirect,
						IsDefault:               false,
						DefaultOfficialDiscount: clampMigratedOfficialDiscount(groupFactor),
						Description:             "从历史分组倍率自动迁移生成的直客价目表",
						Enabled:                 true,
					}
					if err := tx.Create(&groupBook).Error; err != nil {
						return err
					}
				} else if findErr != nil {
					return findErr
				}
				for modelName, item := range migratedDefaultItems {
					if item.Mode == MoziaPriceBookItemModeOfficialDiscount {
						_ = upsertBookItemTx(groupBook.Id, MoziaPriceBookItem{
							ModelName:        modelName,
							Mode:             MoziaPriceBookItemModeOfficialDiscount,
							OfficialDiscount: clampMigratedOfficialDiscount(item.OfficialDiscount * groupFactor),
							Note:             "从旧网关基础定价与分组倍率联合迁移",
						})
					}
				}
				for _, uid := range groupUserIds {
					var binding MoziaUserPriceBookBinding
					bErr := tx.Where("user_id = ?", uid).First(&binding).Error
					if errors.Is(bErr, gorm.ErrRecordNotFound) {
						if err := tx.Create(&MoziaUserPriceBookBinding{
							UserId:      uid,
							PriceBookId: groupBook.Id,
							Note:        "从历史用户分组 " + g + " 自动迁移",
						}).Error; err != nil {
							return err
						}
					}
				}
			}
		}

		// Normalize persisted GroupRatio positive values to 1.0 and clear GroupGroupRatio.
		for _, key := range []string{"GroupRatio", "group_ratio_setting.group_ratio"} {
			if _, exists := rawOptions[key]; !exists {
				continue
			}
			gr := parseFloatMap(key)
			changed := false
			for g, r := range gr {
				if r > 0 && math.Abs(r-1.0) > 1e-6 {
					gr[g] = 1.0
					changed = true
				}
			}
			if changed {
				encoded, err := common.Marshal(gr)
				if err != nil {
					return err
				}
				if err := saveOptionTx(tx, key, string(encoded)); err != nil {
					return err
				}
				updatedOptions[key] = string(encoded)
			}
		}
		for _, key := range []string{"GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
			raw, exists := rawOptions[key]
			trimmed := strings.TrimSpace(raw)
			if !exists || trimmed == "" || trimmed == "{}" {
				continue
			}
			parsed := make(map[string]map[string]float64)
			if common.UnmarshalJsonStr(trimmed, &parsed) != nil {
				if err := saveOptionTx(tx, key, `{}`); err != nil {
					return err
				}
				updatedOptions[key] = `{}`
				continue
			}
			// Preserve explicit <= 0 free-trial group-to-channel overrides while
			// removing positive non-free discount multipliers.
			retained := make(map[string]map[string]float64)
			changed := false
			for outerGroup, innerMap := range parsed {
				keptInner := make(map[string]float64)
				for innerGroup, ratio := range innerMap {
					if ratio <= 0 {
						keptInner[innerGroup] = ratio
					} else {
						changed = true
					}
				}
				if len(keptInner) > 0 {
					retained[outerGroup] = keptInner
				} else if len(innerMap) > 0 {
					changed = true
				}
			}
			if changed {
				encoded, err := common.Marshal(retained)
				if err != nil {
					return err
				}
				if err := saveOptionTx(tx, key, string(encoded)); err != nil {
					return err
				}
				updatedOptions[key] = string(encoded)
			} else if len(retained) > 0 {
				// Ensure the post-transaction in-memory reset keeps preserved free-trial rules.
				updatedOptions[key] = trimmed
			}
		}

		// 4. Migrate legacy mozia_setting.user_model_ratios into mozia_user_price_overrides
		// and DELETE the legacy option row permanently.
		if rawRatios := strings.TrimSpace(rawOptions[retiredUserModelRatioOptionKey]); rawRatios != "" {
			legacyRules := make(map[string]legacyUserModelRatioRecord)
			if common.UnmarshalJsonStr(rawRatios, &legacyRules) == nil && len(legacyRules) > 0 {
				userGroupByID := make(map[int]string)
				if tx.Migrator().HasTable(&User{}) {
					uids := make([]int, 0, len(legacyRules))
					seenUID := make(map[int]struct{})
					for _, rule := range legacyRules {
						if rule.UserId > 0 {
							if _, ok := seenUID[rule.UserId]; !ok {
								seenUID[rule.UserId] = struct{}{}
								uids = append(uids, rule.UserId)
							}
						}
					}
					if len(uids) > 0 {
						var users []User
						groupCol := commonGroupCol
						if groupCol == "" {
							groupCol = "`group`"
						}
						_ = tx.Select("id", groupCol).Where("id IN ?", uids).Find(&users).Error
						for _, u := range users {
							userGroupByID[u.Id] = u.Group
						}
					}
				}

				upsertOverrideTx := func(ov MoziaUserPriceOverride) error {
					ov = NormalizeMoziaUserPriceOverride(ov)
					if err := ValidateMoziaUserPriceOverride(ov); err != nil {
						return nil
					}
					var existing MoziaUserPriceOverride
					fErr := tx.Where("user_id = ? AND group_name = ? AND model_name = ? AND source = ?", ov.UserId, ov.GroupName, ov.ModelName, ov.Source).First(&existing).Error
					if errors.Is(fErr, gorm.ErrRecordNotFound) {
						return tx.Create(&ov).Error
					}
					if fErr == nil && ov.OfficialDiscount < existing.OfficialDiscount {
						existing.OfficialDiscount = ov.OfficialDiscount
						existing.ExpiresAt = ov.ExpiresAt
						return tx.Save(&existing).Error
					}
					return fErr
				}

				keys := make([]string, 0, len(legacyRules))
				for k := range legacyRules {
					keys = append(keys, k)
				}
				slices.Sort(keys)

				for _, k := range keys {
					rule := legacyRules[k]
					if rule.UserId <= 0 || rule.Ratio <= 0 || math.IsNaN(rule.Ratio) || math.IsInf(rule.Ratio, 0) {
						continue
					}
					if rule.ExpiresAt > 0 && rule.ExpiresAt <= now {
						continue
					}
					userGroupFactor := resolveOldUserGroupFactor(userGroupByID[rule.UserId])
					scope := strings.ToLower(strings.TrimSpace(rule.Scope))
					source := strings.ToLower(strings.TrimSpace(rule.Source))

					if scope == "channel" && rule.ChannelId > 0 {
						if !tx.Migrator().HasTable(&Channel{}) {
							continue
						}
						var ch Channel
						if err := tx.Select("id", "models").First(&ch, rule.ChannelId).Error; err != nil {
							continue
						}
						chanSource := "migrated_channel_" + strconv.Itoa(rule.ChannelId)
						if source != "" {
							chanSource += "_" + source
						}
						for _, m := range ch.GetModels() {
							m = strings.TrimSpace(m)
							if m == "" {
								continue
							}
							baseFactor := 1.0
							if bf, ok := baseFactorVsOfficial[m]; ok && bf > 0 {
								baseFactor = bf
							}
							if err := upsertOverrideTx(MoziaUserPriceOverride{
								UserId:           rule.UserId,
								ModelName:        m,
								Source:           chanSource,
								OfficialDiscount: clampMigratedOfficialDiscount(rule.Ratio * userGroupFactor * baseFactor),
								ExpiresAt:        rule.ExpiresAt,
								Note:             "从旧渠道级用户倍率自动迁移",
							}); err != nil {
								return err
							}
						}
						continue
					}

					modelName := strings.TrimSpace(rule.Model)
					if modelName == "" {
						continue
					}
					baseFactor := 1.0
					if bf, ok := baseFactorVsOfficial[modelName]; ok && bf > 0 {
						baseFactor = bf
					}
					if err := upsertOverrideTx(MoziaUserPriceOverride{
						UserId:           rule.UserId,
						ModelName:        modelName,
						Source:           source,
						OfficialDiscount: clampMigratedOfficialDiscount(rule.Ratio * userGroupFactor * baseFactor),
						ExpiresAt:        rule.ExpiresAt,
						Note:             "从旧用户模型倍率自动迁移",
					}); err != nil {
						return err
					}
				}
			}

			if err := tx.Where(optionKeyColumn()+" = ?", retiredUserModelRatioOptionKey).Delete(&Option{}).Error; err != nil {
				return err
			}
			deletedOptionKeys = append(deletedOptionKeys, retiredUserModelRatioOptionKey)
		}

		if err := saveOptionTx(tx, MoziaPricingFoundationMigratedOptionKey, "true"); err != nil {
			return err
		}
		updatedOptions[MoziaPricingFoundationMigratedOptionKey] = "true"
		bumpPriceBooksTx(tx)
		return nil
	})
	if err != nil {
		return err
	}

	// Also reset in-memory default groupGroupRatio ("vip" -> {"edit_this": 0.9}) to empty.
	_ = ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`)
	for key, val := range updatedOptions {
		_ = updateOptionMap(key, val)
	}
	for _, key := range deletedOptionKeys {
		_ = updateOptionMap(key, "")
	}
	if len(updatedOptions) > 0 || len(deletedOptionKeys) > 0 {
		BumpSyncTopic(SyncTopicOptions)
		InvalidatePricingCache()
	}
	return LoadMoziaPriceBookCache()
}

func saveOptionTx(tx *gorm.DB, key, value string) error {
	var opt Option
	err := tx.Where(optionKeyColumn()+" = ?", key).First(&opt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&Option{Key: key, Value: value}).Error
	}
	if err != nil {
		return err
	}
	opt.Value = value
	return tx.Save(&opt).Error
}

func compareLegacyPricingAgainstOfficial(legacy Pricing, officialExpr string, officialScale float64) (*PricingOfficialDiscount, float64) {
	items := buildLegacyDisplayItems(legacy, 1.0)
	attachOfficialItemsFromExpr(items, officialExpr, officialScale, legacy.BillingUsageSchema)
	minRate := math.Inf(1)
	maxRate := 0.0
	complete := len(items) > 0
	for _, item := range items {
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
	if !math.IsInf(minRate, 1) && complete {
		return &PricingOfficialDiscount{
			Editable: maxRate-minRate < 0.000001,
			BaseMin:  formatOfficialDiscount(minRate),
			BaseMax:  formatOfficialDiscount(maxRate),
		}, minRate
	}
	if probeRef, probeMin := compareExpressionsByProbes(platformEffectiveExpr(legacy), 1.0, officialExpr, officialScale); probeRef != nil {
		return probeRef, probeMin
	}
	if !math.IsInf(minRate, 1) {
		return &PricingOfficialDiscount{
			Editable: false,
			BaseMin:  formatOfficialDiscount(minRate),
			BaseMax:  formatOfficialDiscount(maxRate),
		}, minRate
	}
	return nil, 0
}

func buildLegacyDisplayItems(pricing Pricing, scale float64) []PricingDisplayItem {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		items := extractExprPricingItems(pricing.BillingExpr, scale, pricing.BillingUsageSchema)
		if len(items) > 0 {
			return items
		}
		return nil
	}
	if pricing.QuotaType == 1 {
		return buildFixedPricingItems(pricing, scale)
	}
	return buildTokenPricingItems(pricing, scale)
}

type legacyOfficialPricingRecord struct {
	Currency     string             `json:"currency"`
	BillingExpr  string             `json:"billing_expr"`
	SourceURL    string             `json:"source_url"`
	VerifiedAt   string             `json:"verified_at"`
	NoteMarkdown string             `json:"note_markdown,omitempty"`
	Items        map[string]float64 `json:"items,omitempty"`
}

func formatLegacyOfficialDecimal(val float64) string {
	return strconv.FormatFloat(val, 'f', -1, 64)
}

// upgradeLegacyOfficialPricingItemsJSON upgrades pre-billingexpr OfficialPricing
// records that stored structured `items` maps without `billing_expr` so existing
// production official pricing definitions remain active and single-track ready.
func upgradeLegacyOfficialPricingItemsJSON(
	rawJSON string,
	existingModelExprs map[string]string,
) (string, map[string]billing_setting.OfficialPricing, bool) {
	records := make(map[string]legacyOfficialPricingRecord)
	if err := common.UnmarshalJsonStr(rawJSON, &records); err != nil || len(records) == 0 {
		return "", nil, false
	}

	upgradedAny := false
	result := make(map[string]billing_setting.OfficialPricing, len(records))
	for modelName, rec := range records {
		entry := billing_setting.NormalizeOfficialPricing(billing_setting.OfficialPricing{
			Currency:     rec.Currency,
			BillingExpr:  rec.BillingExpr,
			SourceURL:    rec.SourceURL,
			VerifiedAt:   rec.VerifiedAt,
			NoteMarkdown: rec.NoteMarkdown,
		})
		if entry.BillingExpr == "" && len(rec.Items) > 0 {
			candidateExpr := convertLegacyOfficialPricingItemsToExpr(rec.Items, existingModelExprs[modelName])
			if candidateExpr != "" {
				candidate := entry
				candidate.BillingExpr = candidateExpr
				if err := billing_setting.ValidateOfficialPricingEntry(modelName, candidate); err == nil {
					entry = candidate
					upgradedAny = true
				}
			}
		}
		result[modelName] = entry
	}
	if !upgradedAny {
		return "", nil, false
	}
	encoded, err := common.Marshal(result)
	if err != nil {
		return "", nil, false
	}
	return string(encoded), result, true
}

func convertLegacyOfficialPricingItemsToExpr(items map[string]float64, existingExpr string) string {
	if len(items) == 0 {
		return ""
	}
	if reqPrice, ok := items["task:request"]; ok && len(items) == 1 && reqPrice >= 0 {
		return fmt.Sprintf(`tier("request", fixed(%s))`, formatLegacyOfficialDecimal(reqPrice))
	}

	// 1. Task per-second items (`task:second` or `task:second:resolution=<res>`).
	secTerm := `u("seconds")`
	if strings.Contains(existingExpr, `ceil(u("seconds"))`) {
		secTerm = `ceil(u("seconds"))`
	}
	if secPrice, ok := items["task:second"]; ok && len(items) == 1 && secPrice >= 0 {
		return fmt.Sprintf(`tier("base", %s * %s)`, secTerm, formatLegacyOfficialDecimal(secPrice))
	}
	resSeconds := make(map[string]float64)
	allResSeconds := true
	for k, v := range items {
		res, ok := strings.CutPrefix(k, "task:second:resolution=")
		if !ok || strings.TrimSpace(res) == "" || v < 0 {
			allResSeconds = false
			break
		}
		resSeconds[strings.ToLower(strings.TrimSpace(res))] = v
	}
	if allResSeconds && len(resSeconds) > 0 {
		defaultRes := "720p"
		if _, has720 := resSeconds[defaultRes]; !has720 {
			keys := make([]string, 0, len(resSeconds))
			for k := range resSeconds {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			defaultRes = keys[0]
		}
		expr := fmt.Sprintf(`tier(%q, %s * %s)`, defaultRes, secTerm, formatLegacyOfficialDecimal(resSeconds[defaultRes]))
		for _, res := range []string{"480p", "720p", "768p", "1080p", "4k"} {
			if res == defaultRes {
				continue
			}
			price, exists := resSeconds[res]
			if !exists {
				continue
			}
			expr = fmt.Sprintf(`u("resolution") == %q ? tier(%q, %s * %s) : (%s)`,
				res, res, secTerm, formatLegacyOfficialDecimal(price), expr)
		}
		return expr
	}

	// 2. Task video token items (`task:tokens:...` or symmetric `token:input/output:reference_video=...`).
	type videoPair struct {
		std    float64
		hasStd bool
		ref    float64
		hasRef bool
	}
	videoByRes := make(map[string]videoPair)
	hasVideoTokens := false
	validVideoTokens := true
	for k, v := range items {
		if v < 0 {
			validVideoTokens = false
			break
		}
		if rest, ok := strings.CutPrefix(k, "task:tokens:"); ok {
			hasVideoTokens = true
			res := "default"
			isRef := false
			for part := range strings.SplitSeq(rest, ":") {
				if val, matched := strings.CutPrefix(part, "resolution="); matched {
					res = strings.ToLower(strings.TrimSpace(val))
				} else if val, matched := strings.CutPrefix(part, "reference_video="); matched {
					isRef = strings.EqualFold(strings.TrimSpace(val), "true")
				}
			}
			p := videoByRes[res]
			if isRef {
				p.ref, p.hasRef = v, true
			} else {
				p.std, p.hasStd = v, true
			}
			videoByRes[res] = p
			continue
		}
		if rest, ok := strings.CutPrefix(k, "token:input:reference_video="); ok {
			hasVideoTokens = true
			isRef := strings.EqualFold(strings.TrimSpace(rest), "true")
			p := videoByRes["default"]
			if isRef {
				p.ref, p.hasRef = v, true
			} else {
				p.std, p.hasStd = v, true
			}
			videoByRes["default"] = p
			continue
		}
		if rest, ok := strings.CutPrefix(k, "token:output:reference_video="); ok {
			hasVideoTokens = true
			isRef := strings.EqualFold(strings.TrimSpace(rest), "true")
			p := videoByRes["default"]
			if isRef && p.hasRef && math.Abs(p.ref-v) > 1e-9 {
				validVideoTokens = false
				break
			}
			if !isRef && p.hasStd && math.Abs(p.std-v) > 1e-9 {
				validVideoTokens = false
				break
			}
			if isRef {
				p.ref, p.hasRef = v, true
			} else {
				p.std, p.hasStd = v, true
			}
			videoByRes["default"] = p
			continue
		}
		if hasVideoTokens {
			validVideoTokens = false
			break
		}
	}
	if hasVideoTokens && validVideoTokens && len(videoByRes) > 0 {
		tokVar := "tokens"
		switch {
		case strings.Contains(existingExpr, `u("completion_tokens")`):
			tokVar = "completion_tokens"
		case strings.Contains(existingExpr, `u("total_tokens")`):
			tokVar = "total_tokens"
		}
		buildPairExpr := func(prefix string, pair videoPair) string {
			stdTier := "standard"
			refTier := "ref_video"
			if prefix != "" && prefix != "default" {
				stdTier = prefix
				refTier = prefix + "_ref"
			}
			if pair.hasStd && pair.hasRef {
				return fmt.Sprintf(`u("video_input") == "video" ? tier(%q, u(%q) * %s / 1000000) : tier(%q, u(%q) * %s / 1000000)`,
					refTier, tokVar, formatLegacyOfficialDecimal(pair.ref),
					stdTier, tokVar, formatLegacyOfficialDecimal(pair.std))
			}
			if pair.hasStd {
				return fmt.Sprintf(`tier(%q, u(%q) * %s / 1000000)`, stdTier, tokVar, formatLegacyOfficialDecimal(pair.std))
			}
			return ""
		}

		// Collapse identical resolution pairs (e.g. 480p == 720p) into a single clean expression.
		var firstPair videoPair
		hasFirst := false
		allSame := true
		for _, pair := range videoByRes {
			if !pair.hasStd {
				allSame = false
				break
			}
			if !hasFirst {
				firstPair = pair
				hasFirst = true
				continue
			}
			if pair.hasRef != firstPair.hasRef || math.Abs(pair.std-firstPair.std) > 1e-9 || math.Abs(pair.ref-firstPair.ref) > 1e-9 {
				allSame = false
			}
		}
		if hasFirst && allSame {
			return buildPairExpr("", firstPair)
		}
		defaultRes := "720p"
		if _, ok := videoByRes[defaultRes]; !ok {
			for k := range videoByRes {
				defaultRes = k
				break
			}
		}
		defaultPair := videoByRes[defaultRes]
		expr := buildPairExpr(defaultRes, defaultPair)
		if expr == "" {
			return ""
		}
		for _, res := range []string{"480p", "768p", "1080p", "4k"} {
			if res == defaultRes {
				continue
			}
			pair, exists := videoByRes[res]
			if !exists {
				continue
			}
			if pair.hasRef == defaultPair.hasRef && math.Abs(pair.std-defaultPair.std) < 1e-9 && math.Abs(pair.ref-defaultPair.ref) < 1e-9 {
				continue
			}
			branch := buildPairExpr(res, pair)
			if branch == "" {
				return ""
			}
			expr = fmt.Sprintf(`u("resolution") == %q ? (%s) : (%s)`, res, branch, expr)
		}
		return expr
	}

	// 3. Time-tiered token items (`token:<dim>:time_tier=0` peak / `time_tier=1` off_peak).
	tier0 := make(map[string]float64)
	tier1 := make(map[string]float64)
	flatTokens := make(map[string]float64)
	for k, v := range items {
		if v < 0 {
			return ""
		}
		rest, ok := strings.CutPrefix(k, "token:")
		if !ok {
			return ""
		}
		if dim, isT0 := strings.CutSuffix(rest, ":time_tier=0"); isT0 {
			tier0[dim] = v
		} else if dim, isT1 := strings.CutSuffix(rest, ":time_tier=1"); isT1 {
			tier1[dim] = v
		} else if !strings.Contains(rest, ":") {
			flatTokens[rest] = v
		} else {
			return ""
		}
	}
	if len(tier0) > 0 && len(tier1) > 0 {
		body0 := buildLegacyTokenSumBody(tier0)
		body1 := buildLegacyTokenSumBody(tier1)
		if body0 == "" || body1 == "" {
			return ""
		}
		const beijingWeekdayPeakCond = `(weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18)))`
		return fmt.Sprintf(`%s ? tier("peak", %s) : tier("off_peak", %s)`, beijingWeekdayPeakCond, body0, body1)
	}
	if len(flatTokens) > 0 {
		body := buildLegacyTokenSumBody(flatTokens)
		if body == "" {
			return ""
		}
		return fmt.Sprintf(`tier("base", %s)`, body)
	}
	return ""
}

func buildLegacyTokenSumBody(dimPrices map[string]float64) string {
	var parts []string
	for _, meta := range tokenDimensions {
		price, ok := dimPrices[meta.key]
		if !ok {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s * %s", meta.variable, formatLegacyOfficialDecimal(price)))
	}
	if len(parts) == 0 || len(parts) != len(dimPrices) {
		return ""
	}
	return strings.Join(parts, " + ")
}
