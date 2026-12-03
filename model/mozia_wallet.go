package model

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	MoziaWalletSourceGift = "gift"
	MoziaWalletSourcePaid = "paid"
	mozLegacyWalletSource = "legacy"

	MoziaWalletEventRegisterGift         = "register_gift"
	MoziaWalletEventInviteGift           = "invite_gift"
	MoziaWalletEventTopUp                = "topup"
	MoziaWalletEventRedeem               = "redeem"
	MoziaWalletEventConsume              = "consume"
	MoziaWalletEventRefund               = "refund"
	MoziaWalletEventSettle               = "settle"
	MoziaWalletEventLegacySync           = "legacy_sync"
	MoziaWalletEventLegacyToGift         = "legacy_to_gift"
	MoziaWalletEventAdjust               = "adjust"
	MoziaWalletEventSubscriptionPurchase = "subscription_purchase"

	MoziaWalletReservationReserved = "reserved"
	MoziaWalletReservationSettled  = "settled"
	MoziaWalletReservationRefunded = "refunded"

	MoziaQuotaPolicyMatchExact    = "exact"
	MoziaQuotaPolicyMatchPrefix   = "prefix"
	MoziaQuotaPolicyMatchWildcard = "wildcard"

	MoziaQuotaPolicyConsumeGiftFirst = "gift_first"
	MoziaQuotaPolicyConsumePaidFirst = "paid_first"

	MoziaPricingAccessReasonRequiresPaidQuota    = "requires_paid_quota"
	MoziaPricingAccessReasonRequiresAllowedQuota = "requires_allowed_quota"

	moziaWalletReservationUnpaidIndex = "idx_mozia_wallet_res_user_unpaid"
	moziaQuotaPolicyCacheTTL          = 10 * time.Second
)

var (
	ErrMoziaWalletInsufficient     = errors.New("mozia wallet quota insufficient")
	ErrMoziaWalletSourceForbidden  = errors.New("mozia wallet source forbidden")
	ErrMoziaWalletReservationFinal = errors.New("mozia wallet reservation already refunded")

	moziaWalletTablesCache struct {
		mu    sync.RWMutex
		sqlDB *sql.DB
		ready bool
	}

	moziaQuotaPolicyCache struct {
		mu       sync.RWMutex
		sqlDB    *sql.DB
		policies []MoziaModelQuotaPolicy
		loadedAt time.Time
		loaded   bool
	}
)

// InvalidateMoziaQuotaPolicyCache clears the in-memory model quota policy cache.
func InvalidateMoziaQuotaPolicyCache() {
	moziaQuotaPolicyCache.mu.Lock()
	moziaQuotaPolicyCache.sqlDB = nil
	moziaQuotaPolicyCache.policies = nil
	moziaQuotaPolicyCache.loadedAt = time.Time{}
	moziaQuotaPolicyCache.loaded = false
	moziaQuotaPolicyCache.mu.Unlock()
}

// EnsureMoziaWalletIndexes creates the unpaid-arrears lookup index on
// mozia_wallet_reservations across SQLite, MySQL, and PostgreSQL so unpaid
// quota queries stay bounded by active arrears instead of scanning historical
// settled reservations.
func EnsureMoziaWalletIndexes() error {
	if DB == nil {
		return nil
	}
	if !DB.Migrator().HasTable(&MoziaWalletReservation{}) {
		return nil
	}
	if DB.Migrator().HasIndex(&MoziaWalletReservation{}, moziaWalletReservationUnpaidIndex) {
		return nil
	}
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		return DB.Exec(
			"CREATE INDEX " + moziaWalletReservationUnpaidIndex +
				" ON mozia_wallet_reservations (user_id, unpaid_quota, status, created_time, id)",
		).Error
	default:
		// PostgreSQL >= 9.6 and SQLite >= 3.8.0 both support partial indexes.
		return DB.Exec(
			"CREATE INDEX IF NOT EXISTS " + moziaWalletReservationUnpaidIndex +
				" ON mozia_wallet_reservations (user_id, status, created_time, id, unpaid_quota) WHERE unpaid_quota > 0",
		).Error
	}
}

type MoziaWalletBalance struct {
	Id          int    `json:"id"`
	UserId      int    `json:"user_id" gorm:"not null;uniqueIndex:uk_mozia_wallet_user_source,priority:1"`
	Source      string `json:"source" gorm:"type:varchar(32);not null;uniqueIndex:uk_mozia_wallet_user_source,priority:2"`
	Balance     int    `json:"balance" gorm:"type:int;not null"`
	CreatedTime int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime int64  `json:"updated_time" gorm:"bigint"`
}

// MoziaWalletTransaction is a sidecar ledger for Mozia quota source accounting.
// It does not replace usage logs. Customer history exposes only a safe projection.
type MoziaWalletTransaction struct {
	Id             int    `json:"id"`
	UserId         int    `json:"user_id" gorm:"index;not null"`
	Source         string `json:"source" gorm:"type:varchar(32);index;not null"`
	Delta          int    `json:"delta" gorm:"type:int;not null"`
	BalanceAfter   int    `json:"balance_after" gorm:"type:int;not null"`
	EventType      string `json:"event_type" gorm:"type:varchar(64);index;not null"`
	IdempotencyKey string `json:"idempotency_key,omitempty" gorm:"type:varchar(128);index"`
	ReferenceType  string `json:"reference_type" gorm:"type:varchar(64);index"`
	ReferenceId    string `json:"reference_id" gorm:"type:varchar(128);index"`
	RequestId      string `json:"request_id" gorm:"type:varchar(64);index"`
	ModelName      string `json:"model_name" gorm:"type:varchar(255);index"`
	Metadata       string `json:"metadata" gorm:"type:text"`
	CreatedTime    int64  `json:"created_time" gorm:"bigint;index"`
}

type MoziaWalletReservation struct {
	Id                  int    `json:"id"`
	RequestId           string `json:"request_id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserId              int    `json:"user_id" gorm:"index;not null"`
	ModelName           string `json:"model_name" gorm:"type:varchar(255);index"`
	Status              string `json:"status" gorm:"type:varchar(32);index;not null"`
	PreConsumedQuota    int    `json:"pre_consumed_quota" gorm:"type:int;not null"`
	ActualQuota         int    `json:"actual_quota" gorm:"type:int;not null"`
	GiftQuota           int    `json:"gift_quota" gorm:"type:int;not null"`
	PaidQuota           int    `json:"paid_quota" gorm:"type:int;not null"`
	LegacyQuota         int    `json:"legacy_quota" gorm:"type:int;not null"`
	UnpaidQuota         int    `json:"unpaid_quota" gorm:"type:int;not null;default:0"`
	ConsumeOrder        string `json:"consume_order" gorm:"type:varchar(32);not null"`
	PolicyAllowedSource string `json:"policy_allowed_source" gorm:"type:varchar(128)"`
	CreatedTime         int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime         int64  `json:"updated_time" gorm:"bigint"`
}

type MoziaModelQuotaPolicy struct {
	Id             int    `json:"id"`
	ModelPattern   string `json:"model_pattern" gorm:"type:varchar(255);not null;index:idx_mozia_quota_policy_match"`
	MatchType      string `json:"match_type" gorm:"type:varchar(32);not null;index:idx_mozia_quota_policy_match"`
	AllowedSources string `json:"allowed_sources" gorm:"type:varchar(128);not null"`
	ConsumeOrder   string `json:"consume_order" gorm:"type:varchar(32);not null"`
	Enabled        bool   `json:"enabled" gorm:"index"`
	Priority       int    `json:"priority" gorm:"type:int;index"`
	CreatedTime    int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime    int64  `json:"updated_time" gorm:"bigint"`
}

type MoziaWalletGrantInput struct {
	UserId         int
	Source         string
	Amount         int
	EventType      string
	IdempotencyKey string
	ReferenceType  string
	ReferenceId    string
	RequestId      string
	ModelName      string
	Metadata       map[string]interface{}
}

type MoziaWalletAdjustInput struct {
	UserId        int
	Source        string
	Delta         *int
	TargetBalance *int
	Reason        string
	PublicNote    string
}

type MoziaWalletView struct {
	UserId  int            `json:"user_id"`
	Total   int            `json:"total"`
	Arrears int            `json:"arrears,omitempty"`
	Sources map[string]int `json:"sources"`
}

type moziaQuotaPolicyDecision struct {
	AllowedSources []string
	ConsumeOrder   string
	Policy         *MoziaModelQuotaPolicy
}

func normalizeMoziaWalletSource(source string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case MoziaWalletSourceGift:
		return MoziaWalletSourceGift, nil
	case MoziaWalletSourcePaid:
		return MoziaWalletSourcePaid, nil
	default:
		return "", fmt.Errorf("invalid mozia wallet source: %s", source)
	}
}

func normalizeMoziaConsumeOrder(order string) string {
	switch strings.ToLower(strings.TrimSpace(order)) {
	case MoziaQuotaPolicyConsumePaidFirst:
		return MoziaQuotaPolicyConsumePaidFirst
	default:
		return MoziaQuotaPolicyConsumeGiftFirst
	}
}

func normalizeMoziaMatchType(matchType string) string {
	switch strings.ToLower(strings.TrimSpace(matchType)) {
	case MoziaQuotaPolicyMatchPrefix:
		return MoziaQuotaPolicyMatchPrefix
	case MoziaQuotaPolicyMatchWildcard:
		return MoziaQuotaPolicyMatchWildcard
	default:
		return MoziaQuotaPolicyMatchExact
	}
}

func parseMoziaSources(value string) []string {
	seen := map[string]bool{}
	var result []string
	for _, part := range strings.Split(value, ",") {
		source, err := normalizeMoziaWalletSource(part)
		if err != nil || seen[source] {
			continue
		}
		seen[source] = true
		result = append(result, source)
	}
	return result
}

func formatMoziaSources(sources []string) string {
	cleaned := make([]string, 0, len(sources))
	seen := map[string]bool{}
	for _, source := range sources {
		normalized, err := normalizeMoziaWalletSource(source)
		if err != nil || seen[normalized] {
			continue
		}
		seen[normalized] = true
		cleaned = append(cleaned, normalized)
	}
	return strings.Join(cleaned, ",")
}

func moziaDefaultPolicyDecision() moziaQuotaPolicyDecision {
	return moziaQuotaPolicyDecision{
		AllowedSources: []string{MoziaWalletSourceGift, MoziaWalletSourcePaid},
		ConsumeOrder:   MoziaQuotaPolicyConsumeGiftFirst,
	}
}

func moziaMetadataString(metadata map[string]interface{}) (string, error) {
	if len(metadata) == 0 {
		return "", nil
	}
	b, err := common.Marshal(metadata)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func updateMoziaUserQuotaCache(userId int, delta int) {
	if delta == 0 {
		return
	}
	gopool.Go(func() {
		var err error
		if delta > 0 {
			err = cacheIncrUserQuota(userId, int64(delta))
		} else {
			err = cacheDecrUserQuota(userId, int64(-delta))
		}
		if err != nil {
			common.SysLog("failed to update mozia wallet user quota cache: " + err.Error())
		}
	})
}

// lockMoziaWalletUserTx gives every wallet mutation the same lock order:
// user -> reservation -> source balances. Exact per-user balance accounting is
// necessarily serialized, but keeping the critical section deterministic avoids
// deadlocks and stale balance decisions across multiple API instances.
func lockMoziaWalletUserTx(tx *gorm.DB, userId int) error {
	var user User
	return lockForUpdate(tx).
		Select("id").
		Where("id = ?", userId).
		Take(&user).Error
}

func lockMoziaWalletUserQuotaTx(tx *gorm.DB, userId int) (int, bool, error) {
	var user User
	err := lockForUpdate(tx).
		Select("id", "quota").
		Where("id = ?", userId).
		Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	return user.Quota, err == nil, err
}

func loadMoziaWalletBalancesForUpdateTx(tx *gorm.DB, userId int) ([]MoziaWalletBalance, error) {
	var balances []MoziaWalletBalance
	err := lockForUpdate(tx).
		Where("user_id = ?", userId).
		Order("id ASC").
		Find(&balances).Error
	return balances, err
}

func ensureMoziaWalletBalanceTx(tx *gorm.DB, userId int, source string) error {
	now := common.GetTimestamp()
	balance := MoziaWalletBalance{
		UserId:      userId,
		Source:      source,
		Balance:     0,
		CreatedTime: now,
		UpdatedTime: now,
	}
	return tx.FirstOrCreate(&balance, MoziaWalletBalance{UserId: userId, Source: source}).Error
}

func getMoziaWalletBalanceTx(tx *gorm.DB, userId int, source string) (int, error) {
	var balance MoziaWalletBalance
	err := lockForUpdate(tx).
		Where("user_id = ? AND source = ?", userId, source).
		Select("balance").
		Take(&balance).Error
	return balance.Balance, err
}

func getMoziaUserUnpaidQuotaTx(tx *gorm.DB, userId int) (int, error) {
	var unpaidTotal int
	err := tx.Model(&MoziaWalletReservation{}).
		Where("user_id = ? AND status IN ? AND unpaid_quota > 0", userId, []string{MoziaWalletReservationReserved, MoziaWalletReservationSettled}).
		Select("COALESCE(SUM(unpaid_quota), 0)").
		Scan(&unpaidTotal).Error
	return unpaidTotal, err
}

func createMoziaWalletTransactionTx(tx *gorm.DB, input MoziaWalletGrantInput, delta int, balanceAfter int) error {
	metadata, err := moziaMetadataString(input.Metadata)
	if err != nil {
		return err
	}
	eventType := strings.TrimSpace(input.EventType)
	if eventType == "" {
		eventType = MoziaWalletEventAdjust
	}
	return tx.Create(&MoziaWalletTransaction{
		UserId:         input.UserId,
		Source:         input.Source,
		Delta:          delta,
		BalanceAfter:   balanceAfter,
		EventType:      eventType,
		IdempotencyKey: strings.TrimSpace(input.IdempotencyKey),
		ReferenceType:  strings.TrimSpace(input.ReferenceType),
		ReferenceId:    strings.TrimSpace(input.ReferenceId),
		RequestId:      strings.TrimSpace(input.RequestId),
		ModelName:      strings.TrimSpace(input.ModelName),
		Metadata:       metadata,
		CreatedTime:    common.GetTimestamp(),
	}).Error
}

func grantMoziaWalletQuotaTx(tx *gorm.DB, input MoziaWalletGrantInput, mirrorUserQuota bool) (int, error) {
	balanceAfter, _, err := grantMoziaWalletQuotaWithStatusTx(tx, input, mirrorUserQuota)
	return balanceAfter, err
}

func grantMoziaWalletQuotaUnlockedUserTx(tx *gorm.DB, input MoziaWalletGrantInput, mirrorUserQuota bool) (int, error) {
	balanceAfter, _, err := grantMoziaWalletQuotaWithStatusAndLockTx(tx, input, mirrorUserQuota, false)
	return balanceAfter, err
}

func grantMoziaWalletQuotaWithStatusTx(tx *gorm.DB, input MoziaWalletGrantInput, mirrorUserQuota bool) (int, bool, error) {
	return grantMoziaWalletQuotaWithStatusAndLockTx(tx, input, mirrorUserQuota, true)
}

func grantMoziaWalletQuotaWithStatusAndLockTx(tx *gorm.DB, input MoziaWalletGrantInput, mirrorUserQuota bool, lockUser bool) (int, bool, error) {
	if input.UserId == 0 {
		return 0, false, errors.New("user id is empty")
	}
	if input.Amount <= 0 {
		return 0, false, errors.New("quota must be positive")
	}
	if err := common.ValidateWalletQuota(input.Amount); err != nil {
		return 0, false, err
	}
	source, err := normalizeMoziaWalletSource(input.Source)
	if err != nil {
		return 0, false, err
	}
	input.Source = source
	eventType := strings.TrimSpace(input.EventType)
	if eventType == "" {
		eventType = MoziaWalletEventAdjust
	}
	input.EventType = eventType
	idempotencyKey := strings.TrimSpace(input.IdempotencyKey)
	input.IdempotencyKey = idempotencyKey

	if lockUser {
		if err := lockMoziaWalletUserTx(tx, input.UserId); err != nil {
			return 0, false, err
		}
	}

	if idempotencyKey != "" {
		var existingTx MoziaWalletTransaction
		err := tx.Where("user_id = ? AND source = ? AND event_type = ? AND idempotency_key = ?",
			input.UserId, source, eventType, idempotencyKey).
			Order("id DESC").
			First(&existingTx).Error
		if err == nil {
			return existingTx.BalanceAfter, false, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, err
		}
	}

	if mirrorUserQuota {
		var currentUserQuota int
		if err := tx.Model(&User{}).Where("id = ?", input.UserId).Select("quota").Scan(&currentUserQuota).Error; err != nil {
			return 0, false, err
		}
		if currentUserQuota > common.MaxWalletQuota-input.Amount {
			return 0, false, fmt.Errorf("wallet quota exceeds %d", common.MaxWalletQuota)
		}
	}

	if err := ensureMoziaWalletBalanceTx(tx, input.UserId, source); err != nil {
		return 0, false, err
	}
	balanceBefore, err := getMoziaWalletBalanceTx(tx, input.UserId, source)
	if err != nil {
		return 0, false, err
	}

	now := common.GetTimestamp()
	remainingToOffset := input.Amount
	totalOffset := 0
	var unpaidReservations []MoziaWalletReservation
	if err := lockForUpdate(tx).
		Where("user_id = ? AND status = ? AND unpaid_quota > 0", input.UserId, MoziaWalletReservationSettled).
		Order("created_time ASC, id ASC").
		Find(&unpaidReservations).Error; err != nil {
		return 0, false, err
	}
	for i := range unpaidReservations {
		if remainingToOffset <= 0 {
			break
		}
		row := &unpaidReservations[i]
		allowed := parseMoziaSources(row.PolicyAllowedSource)
		if len(allowed) == 0 {
			decision, policyErr := getMoziaQuotaPolicyDecisionTx(tx, row.ModelName)
			if policyErr != nil {
				return 0, false, policyErr
			}
			allowed = decision.AllowedSources
		}
		if !sourceAllowedByMoziaPolicy(source, allowed) {
			continue
		}
		offset := min(remainingToOffset, row.UnpaidQuota)
		if offset <= 0 {
			continue
		}
		row.UnpaidQuota -= offset
		addMoziaReservedSource(row, source, offset)
		row.UpdatedTime = now
		if err := tx.Save(row).Error; err != nil {
			return 0, false, err
		}
		totalOffset += offset
		remainingToOffset -= offset
	}

	netAvailable := input.Amount - totalOffset
	if netAvailable > 0 {
		if err := tx.Model(&MoziaWalletBalance{}).
			Where("user_id = ? AND source = ?", input.UserId, source).
			Updates(map[string]interface{}{
				"balance":      gorm.Expr("balance + ?", netAvailable),
				"updated_time": now,
			}).Error; err != nil {
			return 0, false, err
		}
	}

	balanceAfter := balanceBefore + netAvailable
	txInput := input
	if totalOffset > 0 {
		metaCopy := make(map[string]interface{}, len(input.Metadata)+1)
		for k, v := range input.Metadata {
			metaCopy[k] = v
		}
		metaCopy["arrears_offset"] = totalOffset
		txInput.Metadata = metaCopy
	}
	if err := createMoziaWalletTransactionTx(tx, txInput, input.Amount, balanceAfter); err != nil {
		return 0, false, err
	}
	if mirrorUserQuota {
		if err := tx.Model(&User{}).
			Where("id = ?", input.UserId).
			Update("quota", gorm.Expr("quota + ?", input.Amount)).Error; err != nil {
			return 0, false, err
		}
	}
	return balanceAfter, true, nil
}

func GrantMoziaWalletQuota(input MoziaWalletGrantInput) error {
	_, err := GrantMoziaWalletQuotaIdempotent(input)
	return err
}

func GrantMoziaWalletQuotaIdempotent(input MoziaWalletGrantInput) (bool, error) {
	var applied bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		_, applied, txErr = grantMoziaWalletQuotaWithStatusTx(tx, input, true)
		return txErr
	})
	if err == nil && applied {
		updateMoziaUserQuotaCache(input.UserId, input.Amount)
	}
	return applied, err
}

func RecordMoziaInitialGiftQuota(userId int, amount int, referenceType string, referenceId string) error {
	if amount <= 0 {
		return nil
	}
	input := MoziaWalletGrantInput{
		UserId:        userId,
		Source:        MoziaWalletSourceGift,
		Amount:        amount,
		EventType:     MoziaWalletEventRegisterGift,
		ReferenceType: referenceType,
		ReferenceId:   referenceId,
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		_, err := grantMoziaWalletQuotaTx(tx, input, false)
		return err
	})
}

// MigrateMoziaLegacyWalletToGift idempotently retires the legacy wallet bucket
// by folding any remaining legacy balances and in-flight reserved legacy shares
// into gift quota, and stripping legacy from model quota policies.
func MigrateMoziaLegacyWalletToGift() error {
	if DB == nil {
		return nil
	}
	var legacyRows []MoziaWalletBalance
	if err := DB.Where("source = ?", mozLegacyWalletSource).Order("id ASC").Find(&legacyRows).Error; err != nil {
		return err
	}
	for _, row := range legacyRows {
		userId := row.UserId
		if err := DB.Transaction(func(tx *gorm.DB) error {
			return migrateMoziaLegacyBalanceForUserTx(tx, userId)
		}); err != nil {
			return err
		}
	}

	var reservedCount int64
	if err := DB.Model(&MoziaWalletReservation{}).
		Where("status = ? AND legacy_quota > 0", MoziaWalletReservationReserved).
		Count(&reservedCount).Error; err != nil {
		return err
	}
	if reservedCount > 0 {
		if err := DB.Model(&MoziaWalletReservation{}).
			Where("status = ? AND legacy_quota > 0", MoziaWalletReservationReserved).
			Updates(map[string]any{
				"gift_quota":   gorm.Expr("gift_quota + legacy_quota"),
				"legacy_quota": 0,
				"updated_time": common.GetTimestamp(),
			}).Error; err != nil {
			return err
		}
	}

	var policies []MoziaModelQuotaPolicy
	if err := DB.Where("allowed_sources LIKE ?", "%legacy%").Find(&policies).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	for _, policy := range policies {
		mapped := make([]string, 0, 2)
		for part := range strings.SplitSeq(policy.AllowedSources, ",") {
			trimmed := strings.ToLower(strings.TrimSpace(part))
			if trimmed == mozLegacyWalletSource {
				trimmed = MoziaWalletSourceGift
			}
			mapped = append(mapped, trimmed)
		}
		normalized := formatMoziaSources(mapped)
		if normalized == "" {
			normalized = MoziaWalletSourceGift + "," + MoziaWalletSourcePaid
		}
		if err := DB.Model(&MoziaModelQuotaPolicy{}).
			Where("id = ?", policy.Id).
			Updates(map[string]any{
				"allowed_sources": normalized,
				"updated_time":    now,
			}).Error; err != nil {
			return err
		}
	}
	if len(policies) > 0 {
		InvalidateMoziaQuotaPolicyCache()
	}
	return nil
}

func foldMoziaLegacyBalanceRowTx(tx *gorm.DB, userId int, legacyRow MoziaWalletBalance) error {
	if legacyRow.Balance > 0 {
		if err := ensureMoziaWalletBalanceTx(tx, userId, MoziaWalletSourceGift); err != nil {
			return err
		}
		giftBefore, err := getMoziaWalletBalanceTx(tx, userId, MoziaWalletSourceGift)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(&MoziaWalletBalance{}).
			Where("user_id = ? AND source = ?", userId, MoziaWalletSourceGift).
			Updates(map[string]any{
				"balance":      gorm.Expr("balance + ?", legacyRow.Balance),
				"updated_time": now,
			}).Error; err != nil {
			return err
		}
		if err := createMoziaWalletTransactionTx(tx, MoziaWalletGrantInput{
			UserId:         userId,
			Source:         MoziaWalletSourceGift,
			EventType:      MoziaWalletEventLegacyToGift,
			IdempotencyKey: fmt.Sprintf("legacy-to-gift:%d", legacyRow.Id),
			ReferenceType:  "legacy_retirement",
			ReferenceId:    fmt.Sprintf("%d", legacyRow.Id),
		}, legacyRow.Balance, giftBefore+legacyRow.Balance); err != nil {
			return err
		}
	}
	return tx.Where("id = ?", legacyRow.Id).Delete(&MoziaWalletBalance{}).Error
}

func migrateMoziaLegacyBalanceForUserTx(tx *gorm.DB, userId int) error {
	if userId <= 0 {
		return tx.Where("user_id <= 0 AND source = ?", mozLegacyWalletSource).Delete(&MoziaWalletBalance{}).Error
	}
	if err := lockMoziaWalletUserTx(tx, userId); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Where("user_id = ? AND source = ?", userId, mozLegacyWalletSource).Delete(&MoziaWalletBalance{}).Error
		}
		return err
	}
	var legacyRows []MoziaWalletBalance
	if err := lockForUpdate(tx).
		Where("user_id = ? AND source = ?", userId, mozLegacyWalletSource).
		Limit(1).
		Find(&legacyRows).Error; err != nil {
		return err
	}
	if len(legacyRows) == 0 {
		return nil
	}
	return foldMoziaLegacyBalanceRowTx(tx, userId, legacyRows[0])
}

func syncMoziaGiftBalanceForUserTx(tx *gorm.DB, userId int) error {
	_, err := syncMoziaGiftBalanceAndLoadTx(tx, userId, true)
	return err
}

// syncMoziaGiftBalanceAndLoadTx locks the user row (when lockUser is true),
// loads all source balances in one FOR UPDATE query, lazily folds any remaining
// legacy bucket or positive untracked users.quota delta into gift, and returns
// the synchronized per-source balances for immediate reuse in the same tx.
func syncMoziaGiftBalanceAndLoadTx(tx *gorm.DB, userId int, lockUser bool) (map[string]int, error) {
	if userId == 0 {
		return nil, errors.New("user id is empty")
	}
	var (
		userQuota int
		exists    bool
		err       error
	)
	if lockUser {
		userQuota, exists, err = lockMoziaWalletUserQuotaTx(tx, userId)
		if err != nil {
			return nil, err
		}
		if !exists {
			if err := tx.Where("user_id = ? AND source = ?", userId, mozLegacyWalletSource).Delete(&MoziaWalletBalance{}).Error; err != nil {
				return nil, err
			}
			return map[string]int{}, nil
		}
	} else {
		if err := tx.Model(&User{}).Where("id = ?", userId).Select("quota").Scan(&userQuota).Error; err != nil {
			return nil, err
		}
	}

	balances, err := loadMoziaWalletBalancesForUpdateTx(tx, userId)
	if err != nil {
		return nil, err
	}

	balanceBySource := make(map[string]int, len(balances))
	total := 0
	var legacyRow *MoziaWalletBalance
	for i := range balances {
		row := &balances[i]
		if row.Source == mozLegacyWalletSource {
			legacyRow = row
			continue
		}
		balanceBySource[row.Source] = row.Balance
		total += row.Balance
	}
	if legacyRow != nil {
		if err := foldMoziaLegacyBalanceRowTx(tx, userId, *legacyRow); err != nil {
			return nil, err
		}
		balanceBySource[MoziaWalletSourceGift] += legacyRow.Balance
		total += legacyRow.Balance
	}

	unpaidTotal, err := getMoziaUserUnpaidQuotaTx(tx, userId)
	if err != nil {
		return nil, err
	}
	netTracked := total - unpaidTotal
	if userQuota <= netTracked {
		return balanceBySource, nil
	}

	delta := userQuota - netTracked
	balanceAfter, err := grantMoziaWalletQuotaUnlockedUserTx(tx, MoziaWalletGrantInput{
		UserId:        userId,
		Source:        MoziaWalletSourceGift,
		Amount:        delta,
		EventType:     MoziaWalletEventLegacySync,
		ReferenceType: "users.quota",
		ReferenceId:   fmt.Sprintf("%d", userId),
	}, false)
	if err != nil {
		return nil, err
	}
	balanceBySource[MoziaWalletSourceGift] = balanceAfter
	return balanceBySource, nil
}

type moziaWalletReadRow struct {
	UserQuota int
	Source    *string
	Balance   *int
}

func readMoziaWalletViewUnlocked(userId int) (*MoziaWalletView, int, int, bool, error) {
	var rows []moziaWalletReadRow
	if err := DB.Table("users").
		Select("users.quota AS user_quota, mozia_wallet_balances.source AS source, mozia_wallet_balances.balance AS balance").
		Joins("LEFT JOIN mozia_wallet_balances ON mozia_wallet_balances.user_id = users.id").
		Where("users.id = ?", userId).
		Scan(&rows).Error; err != nil {
		return nil, 0, 0, false, err
	}
	unpaidTotal, err := getMoziaUserUnpaidQuotaTx(DB, userId)
	if err != nil {
		return nil, 0, 0, false, err
	}
	view := &MoziaWalletView{
		UserId:  userId,
		Arrears: unpaidTotal,
		Sources: map[string]int{
			MoziaWalletSourceGift: 0,
			MoziaWalletSourcePaid: 0,
		},
	}
	userQuota := 0
	sourcesTotal := 0
	for i, row := range rows {
		if i == 0 {
			userQuota = row.UserQuota
		}
		if row.Source == nil || row.Balance == nil {
			continue
		}
		if *row.Source == mozLegacyWalletSource {
			view.Sources[MoziaWalletSourceGift] += *row.Balance
		} else {
			view.Sources[*row.Source] += *row.Balance
		}
		sourcesTotal += *row.Balance
	}
	view.Total = sourcesTotal - unpaidTotal
	return view, userQuota, sourcesTotal, len(rows) > 0, nil
}

func GetMoziaWalletView(userId int) (*MoziaWalletView, error) {
	if userId <= 0 {
		return &MoziaWalletView{
			UserId: userId,
			Sources: map[string]int{
				MoziaWalletSourceGift: 0,
				MoziaWalletSourcePaid: 0,
			},
		}, nil
	}
	view, userQuota, sourcesTotal, userExists, err := readMoziaWalletViewUnlocked(userId)
	if err != nil {
		return nil, err
	}
	if !userExists {
		return view, nil
	}
	netTracked := sourcesTotal - view.Arrears
	if userQuota <= netTracked {
		return view, nil
	}
	if view.Arrears > 0 {
		// Rare case: user has both active arrears and an untracked users.quota credit.
		// Materialize once so policy-scoped arrears offsetting is exact.
		if err := DB.Transaction(func(tx *gorm.DB) error {
			return syncMoziaGiftBalanceForUserTx(tx, userId)
		}); err != nil {
			return nil, err
		}
		syncedView, _, _, _, err := readMoziaWalletViewUnlocked(userId)
		return syncedView, err
	}
	untracked := userQuota - netTracked
	view.Sources[MoziaWalletSourceGift] += untracked
	view.Total = sourcesTotal + untracked
	return view, nil
}

// GetMoziaSpendableQuotaForModel returns the positive spendable balance across
// sources permitted for modelName, independent of unrelated source arrears.
func GetMoziaSpendableQuotaForModel(userId int, modelName string) (int, error) {
	if userId <= 0 {
		return 0, errors.New("user id is empty")
	}
	decision, err := getMoziaQuotaPolicyDecision(modelName)
	if err != nil {
		return 0, err
	}
	view, err := GetMoziaWalletView(userId)
	if err != nil {
		return 0, err
	}
	spendable := 0
	for _, source := range orderedMoziaSources(decision) {
		if bal := view.Sources[source]; bal > 0 {
			spendable += bal
		}
	}
	return spendable, nil
}

// MoziaWalletConsumptionView 是按钱包来源拆分的累计净消费。
//
// 余额接口只给当前余额,给不出"这个用户一共消费了多少"。开票按客户实际消费金额
// 计算,且赠送与付费要分开,所以需要这个视图。
type MoziaWalletConsumptionView struct {
	UserId int `json:"user_id"`
	// 累计净消费(quota,正数)
	Total int `json:"total"`
	// 尚未被后续入账抵扣的欠费消费额(quota,正数)
	Unpaid int `json:"unpaid,omitempty"`
	// 按来源拆分的累计净消费(quota,正数),恒含 gift / paid / legacy 三个键
	Sources map[string]int `json:"sources"`
	// 来源级账本最早一条记录的时间(秒)。账本晚于系统上线,这之前的消费无法按来源
	// 归属;调用方据此判断统计的覆盖范围。0 表示账本还没有任何记录。
	LedgerStartTime int64 `json:"ledger_start_time"`
}

// GetMoziaWalletConsumption 统计用户按来源拆分的累计净消费。
//
// 预约消费按 MoziaWalletReservation 的净额(created_time 窗口)统计,跨月抵扣欠费会更新
// 原预约的来源份额而不会在还款月重复计入消费;非预约类的独立 consume/refund 流水按账本净额合入。
func GetMoziaWalletConsumption(userId int, startTime int64, endTime int64) (*MoziaWalletConsumptionView, error) {
	if userId <= 0 {
		return nil, errors.New("user id is empty")
	}

	var resSum struct {
		GiftQuota   int
		PaidQuota   int
		LegacyQuota int
		UnpaidQuota int
	}
	resQuery := DB.Model(&MoziaWalletReservation{}).
		Select("COALESCE(SUM(gift_quota), 0) AS gift_quota, COALESCE(SUM(paid_quota), 0) AS paid_quota, COALESCE(SUM(legacy_quota), 0) AS legacy_quota, COALESCE(SUM(unpaid_quota), 0) AS unpaid_quota").
		Where("user_id = ? AND status IN ?", userId, []string{MoziaWalletReservationReserved, MoziaWalletReservationSettled})
	if startTime > 0 {
		resQuery = resQuery.Where("created_time >= ?", startTime)
	}
	if endTime > 0 {
		resQuery = resQuery.Where("created_time <= ?", endTime)
	}
	if err := resQuery.Scan(&resSum).Error; err != nil {
		return nil, err
	}

	var standaloneRows []struct {
		Source string
		Delta  int
	}
	txQuery := DB.Model(&MoziaWalletTransaction{}).
		Select("source, COALESCE(SUM(delta), 0) AS delta").
		Where("user_id = ?", userId).
		Where("event_type IN ?", []string{MoziaWalletEventConsume, MoziaWalletEventRefund}).
		Where("reference_type IS NULL OR reference_type <> ?", "reservation")
	if startTime > 0 {
		txQuery = txQuery.Where("created_time >= ?", startTime)
	}
	if endTime > 0 {
		txQuery = txQuery.Where("created_time <= ?", endTime)
	}
	if err := txQuery.Group("source").Scan(&standaloneRows).Error; err != nil {
		return nil, err
	}

	view := &MoziaWalletConsumptionView{
		UserId: userId,
		Unpaid: max(resSum.UnpaidQuota, 0),
		Sources: map[string]int{
			MoziaWalletSourceGift: max(resSum.GiftQuota, 0) + max(resSum.LegacyQuota, 0),
			MoziaWalletSourcePaid: max(resSum.PaidQuota, 0),
		},
	}
	if hasMoziaWalletRollupTable() {
		var rollupRows []struct {
			Source string
			Quota  int64
		}
		rollupQuery := DB.Model(&MoziaWalletHourlyRollup{}).
			Select("source, COALESCE(SUM(quota), 0) AS quota").
			Where("user_id = ? AND kind = ?", userId, moziaWalletRollupKindReservation)
		if startTime > 0 {
			rollupQuery = rollupQuery.Where("bucket_time >= ?", startTime)
		}
		if endTime > 0 {
			rollupQuery = rollupQuery.Where("bucket_time <= ?", endTime)
		}
		if err := rollupQuery.Group("source").Scan(&rollupRows).Error; err != nil {
			return nil, err
		}
		for _, row := range rollupRows {
			consumed := int(max(row.Quota, 0))
			source := row.Source
			if source == mozLegacyWalletSource {
				source = MoziaWalletSourceGift
			}
			view.Sources[source] += consumed
		}
	}
	for _, row := range standaloneRows {
		consumed := max(-row.Delta, 0)
		source := row.Source
		if source == mozLegacyWalletSource {
			source = MoziaWalletSourceGift
		}
		view.Sources[source] += consumed
	}
	view.Total = view.Sources[MoziaWalletSourceGift] +
		view.Sources[MoziaWalletSourcePaid] +
		view.Unpaid

	var ledgerStart int64
	if err := DB.Model(&MoziaWalletTransaction{}).
		Select("COALESCE(MIN(created_time), 0)").
		Scan(&ledgerStart).Error; err != nil {
		return nil, err
	}
	if hasMoziaWalletRollupTable() {
		var rollupStart int64
		if err := DB.Model(&MoziaWalletHourlyRollup{}).
			Select("COALESCE(MIN(min_created_time), 0)").
			Where("min_created_time > 0").
			Scan(&rollupStart).Error; err != nil {
			return nil, err
		}
		if rollupStart > 0 && (ledgerStart == 0 || rollupStart < ledgerStart) {
			ledgerStart = rollupStart
		}
	}
	if ledgerStart == 0 {
		if err := DB.Model(&MoziaWalletReservation{}).
			Select("COALESCE(MIN(created_time), 0)").
			Scan(&ledgerStart).Error; err != nil {
			return nil, err
		}
	}
	view.LedgerStartTime = ledgerStart

	return view, nil
}

func AdjustMoziaWalletBalance(input MoziaWalletAdjustInput) (*MoziaWalletView, error) {
	if input.UserId == 0 {
		return nil, errors.New("user id is empty")
	}
	input.PublicNote = strings.TrimSpace(input.PublicNote)
	if utf8.RuneCountInString(input.PublicNote) > 500 {
		return nil, errors.New("public_note must not exceed 500 characters")
	}
	source, err := normalizeMoziaWalletSource(input.Source)
	if err != nil {
		return nil, err
	}
	input.Source = source
	var delta int
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := syncMoziaGiftBalanceForUserTx(tx, input.UserId); err != nil {
			return err
		}
		delta, err = adjustMoziaWalletBalanceTx(tx, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	if delta != 0 {
		updateMoziaUserQuotaCache(input.UserId, delta)
	}
	return GetMoziaWalletView(input.UserId)
}

// adjustMoziaWalletBalanceTx requires the user's wallet lock and a synchronized quota mirror.
func adjustMoziaWalletBalanceTx(tx *gorm.DB, input MoziaWalletAdjustInput) (int, error) {
	if err := ensureMoziaWalletBalanceTx(tx, input.UserId, input.Source); err != nil {
		return 0, err
	}
	currentBalance, err := getMoziaWalletBalanceTx(tx, input.UserId, input.Source)
	if err != nil {
		return 0, err
	}
	var delta int
	if input.TargetBalance != nil {
		if *input.TargetBalance < 0 {
			return 0, errors.New("target balance must be non-negative")
		}
		delta = *input.TargetBalance - currentBalance
	} else if input.Delta != nil {
		delta = *input.Delta
	} else {
		return 0, errors.New("delta or target_balance is required")
	}
	if delta == 0 {
		return 0, nil
	}
	query := tx.Model(&MoziaWalletBalance{}).
		Where("user_id = ? AND source = ?", input.UserId, input.Source)
	if delta < 0 {
		query = query.Where("balance >= ?", -delta)
	}
	res := query.Updates(map[string]interface{}{
		"balance":      gorm.Expr("balance + ?", delta),
		"updated_time": common.GetTimestamp(),
	})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrMoziaWalletInsufficient
	}
	if err := tx.Model(&User{}).
		Where("id = ?", input.UserId).
		Update("quota", gorm.Expr("quota + ?", delta)).Error; err != nil {
		return 0, err
	}
	err = createMoziaWalletTransactionTx(tx, MoziaWalletGrantInput{
		UserId:        input.UserId,
		Source:        input.Source,
		EventType:     MoziaWalletEventAdjust,
		ReferenceType: "admin_adjust",
		ReferenceId:   strings.TrimSpace(input.Reason),
		Metadata: map[string]interface{}{
			"reason":      strings.TrimSpace(input.Reason),
			"public_note": input.PublicNote,
		},
	}, delta, currentBalance+delta)
	return delta, err
}

// AdjustMoziaUserQuota keeps the generic admin quota control on the source ledger.
// Unclassified credits retain legacy semantics; debits use the default gift-first order.
func AdjustMoziaUserQuota(userId int, mode string, value int) (before int, after int, err error) {
	if mode != "add" && mode != "subtract" && mode != "override" {
		return 0, 0, errors.New("invalid quota adjustment mode")
	}
	if value < 0 || (mode != "override" && value == 0) {
		return 0, 0, errors.New("quota adjustment must be positive or a non-negative override")
	}
	var oldUserQuota int
	var newUserQuota int
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := syncMoziaGiftBalanceForUserTx(tx, userId); err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", userId).Select("quota").Scan(&oldUserQuota).Error; err != nil {
			return err
		}
		unpaidTotal, err := getMoziaUserUnpaidQuotaTx(tx, userId)
		if err != nil {
			return err
		}
		var balances []MoziaWalletBalance
		if err := tx.Where("user_id = ?", userId).Find(&balances).Error; err != nil {
			return err
		}
		sources := make(map[string]int, len(balances))
		for _, balance := range balances {
			before += balance.Balance
			sources[balance.Source] = balance.Balance
		}
		after = value
		switch mode {
		case "add":
			after = before + value
			if after < before {
				return errors.New("quota adjustment overflow")
			}
		case "subtract":
			after = before - value
		}
		if after < 0 {
			return ErrMoziaWalletInsufficient
		}
		// Repair an old aggregate-only decrease in this explicit admin transaction.
		// Never reclassify existing source balances or silently repair them on reads.
		if err := tx.Model(&User{}).Where("id = ?", userId).Update("quota", before-unpaidTotal).Error; err != nil {
			return err
		}
		delta := after - before
		input := MoziaWalletAdjustInput{UserId: userId, Reason: "user.quota_" + mode}
		if delta > 0 {
			input.Source, input.Delta = MoziaWalletSourceGift, &delta
			if _, err := adjustMoziaWalletBalanceTx(tx, input); err != nil {
				return err
			}
		} else if delta < 0 {
			remaining := -delta
			for _, source := range orderedMoziaSources(moziaDefaultPolicyDecision()) {
				debit := min(remaining, sources[source])
				if debit <= 0 {
					continue
				}
				change := -debit
				input.Source, input.Delta = source, &change
				if _, err := adjustMoziaWalletBalanceTx(tx, input); err != nil {
					return err
				}
				remaining -= debit
			}
			if remaining != 0 {
				return ErrMoziaWalletInsufficient
			}
		}
		newUserQuota = after - unpaidTotal
		return nil
	})
	if err == nil {
		// Keep pending consumption/refund increments commutative; deleting the cache
		// could rebuild from the committed balance before those increments arrive.
		updateMoziaUserQuotaCache(userId, newUserQuota-oldUserQuota)
	}
	return before, after, err
}

func CreateMoziaModelQuotaPolicy(policy *MoziaModelQuotaPolicy) error {
	if policy == nil {
		return errors.New("policy is nil")
	}
	policy.ModelPattern = strings.TrimSpace(policy.ModelPattern)
	if policy.ModelPattern == "" {
		return errors.New("model_pattern is empty")
	}
	policy.MatchType = normalizeMoziaMatchType(policy.MatchType)
	policy.AllowedSources = formatMoziaSources(parseMoziaSources(policy.AllowedSources))
	if policy.AllowedSources == "" {
		return errors.New("allowed_sources is empty")
	}
	policy.ConsumeOrder = normalizeMoziaConsumeOrder(policy.ConsumeOrder)
	now := common.GetTimestamp()
	policy.CreatedTime = now
	policy.UpdatedTime = now
	if err := DB.Create(policy).Error; err != nil {
		return err
	}
	InvalidateMoziaQuotaPolicyCache()
	return nil
}

func UpdateMoziaModelQuotaPolicy(policy *MoziaModelQuotaPolicy) error {
	if policy == nil || policy.Id == 0 {
		return errors.New("policy id is empty")
	}
	policy.ModelPattern = strings.TrimSpace(policy.ModelPattern)
	if policy.ModelPattern == "" {
		return errors.New("model_pattern is empty")
	}
	policy.MatchType = normalizeMoziaMatchType(policy.MatchType)
	policy.AllowedSources = formatMoziaSources(parseMoziaSources(policy.AllowedSources))
	if policy.AllowedSources == "" {
		return errors.New("allowed_sources is empty")
	}
	policy.ConsumeOrder = normalizeMoziaConsumeOrder(policy.ConsumeOrder)
	policy.UpdatedTime = common.GetTimestamp()
	if err := DB.Model(&MoziaModelQuotaPolicy{}).Where("id = ?", policy.Id).Updates(map[string]any{
		"model_pattern":   policy.ModelPattern,
		"match_type":      policy.MatchType,
		"allowed_sources": policy.AllowedSources,
		"consume_order":   policy.ConsumeOrder,
		"enabled":         policy.Enabled,
		"priority":        policy.Priority,
		"updated_time":    policy.UpdatedTime,
	}).Error; err != nil {
		return err
	}
	InvalidateMoziaQuotaPolicyCache()
	return nil
}

func DeleteMoziaModelQuotaPolicy(id int) error {
	if id == 0 {
		return errors.New("policy id is empty")
	}
	if err := DB.Delete(&MoziaModelQuotaPolicy{}, id).Error; err != nil {
		return err
	}
	InvalidateMoziaQuotaPolicyCache()
	return nil
}

func GetMoziaModelQuotaPolicyByID(id int) (*MoziaModelQuotaPolicy, error) {
	var policy MoziaModelQuotaPolicy
	if err := DB.First(&policy, id).Error; err != nil {
		return nil, err
	}
	return &policy, nil
}

func GetAllMoziaModelQuotaPolicies() ([]MoziaModelQuotaPolicy, error) {
	var policies []MoziaModelQuotaPolicy
	err := DB.Order("priority DESC, id DESC").Find(&policies).Error
	return policies, err
}

func modelMatchesMoziaPolicy(policy MoziaModelQuotaPolicy, modelName string) bool {
	pattern := strings.TrimSpace(policy.ModelPattern)
	switch normalizeMoziaMatchType(policy.MatchType) {
	case MoziaQuotaPolicyMatchPrefix:
		return strings.HasPrefix(modelName, pattern)
	case MoziaQuotaPolicyMatchWildcard:
		return simpleMoziaWildcardMatch(pattern, modelName)
	default:
		return modelName == pattern
	}
}

func simpleMoziaWildcardMatch(pattern string, value string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == value
	}
	if parts[0] != "" && !strings.HasPrefix(value, parts[0]) {
		return false
	}
	if last := parts[len(parts)-1]; last != "" && !strings.HasSuffix(value, last) {
		return false
	}
	pos := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		idx := strings.Index(value[pos:], part)
		if idx < 0 {
			return false
		}
		pos += idx + len(part)
	}
	return true
}

func sortMoziaQuotaPolicies(policies []MoziaModelQuotaPolicy) {
	sort.SliceStable(policies, func(i, j int) bool {
		if policies[i].Priority != policies[j].Priority {
			return policies[i].Priority > policies[j].Priority
		}
		if policies[i].MatchType != policies[j].MatchType {
			rank := map[string]int{
				MoziaQuotaPolicyMatchExact:    3,
				MoziaQuotaPolicyMatchPrefix:   2,
				MoziaQuotaPolicyMatchWildcard: 1,
			}
			return rank[normalizeMoziaMatchType(policies[i].MatchType)] > rank[normalizeMoziaMatchType(policies[j].MatchType)]
		}
		return len(policies[i].ModelPattern) > len(policies[j].ModelPattern)
	})
}

func getMoziaQuotaPolicyDecisionFromPolicies(policies []MoziaModelQuotaPolicy, modelName string) moziaQuotaPolicyDecision {
	if len(policies) == 0 {
		return moziaDefaultPolicyDecision()
	}
	for i := range policies {
		if !modelMatchesMoziaPolicy(policies[i], modelName) {
			continue
		}
		allowed := parseMoziaSources(policies[i].AllowedSources)
		if len(allowed) == 0 {
			return moziaDefaultPolicyDecision()
		}
		policy := policies[i]
		return moziaQuotaPolicyDecision{
			AllowedSources: allowed,
			ConsumeOrder:   normalizeMoziaConsumeOrder(policy.ConsumeOrder),
			Policy:         &policy,
		}
	}
	return moziaDefaultPolicyDecision()
}

func getMoziaQuotaPolicyDecision(modelName string) (moziaQuotaPolicyDecision, error) {
	return getMoziaQuotaPolicyDecisionTx(DB, modelName)
}

func HasMoziaWalletTables() bool {
	if DB == nil {
		return true
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return true
	}
	moziaWalletTablesCache.mu.RLock()
	if moziaWalletTablesCache.ready && moziaWalletTablesCache.sqlDB == sqlDB {
		moziaWalletTablesCache.mu.RUnlock()
		return true
	}
	moziaWalletTablesCache.mu.RUnlock()

	if sqlDB.Ping() != nil {
		return true
	}
	ready := DB.Migrator().HasTable(&MoziaWalletBalance{}) && DB.Migrator().HasTable(&MoziaWalletReservation{})
	if ready {
		moziaWalletTablesCache.mu.Lock()
		moziaWalletTablesCache.sqlDB = sqlDB
		moziaWalletTablesCache.ready = true
		moziaWalletTablesCache.mu.Unlock()
	}
	return ready
}

func getEnabledMoziaQuotaPoliciesTx(tx *gorm.DB) ([]MoziaModelQuotaPolicy, error) {
	var sqlDB *sql.DB
	if common.MemoryCacheEnabled && tx != nil {
		if dbConn, err := tx.DB(); err == nil {
			sqlDB = dbConn
			moziaQuotaPolicyCache.mu.RLock()
			if moziaQuotaPolicyCache.loaded &&
				moziaQuotaPolicyCache.sqlDB == sqlDB &&
				time.Since(moziaQuotaPolicyCache.loadedAt) < moziaQuotaPolicyCacheTTL {
				cached := moziaQuotaPolicyCache.policies
				moziaQuotaPolicyCache.mu.RUnlock()
				return cached, nil
			}
			moziaQuotaPolicyCache.mu.RUnlock()
		}
	}

	var policies []MoziaModelQuotaPolicy
	if err := tx.Where("enabled = ?", true).Find(&policies).Error; err != nil {
		if dbConn, dbErr := tx.DB(); dbErr == nil && dbConn.Ping() == nil && !tx.Migrator().HasTable(&MoziaModelQuotaPolicy{}) {
			return nil, nil
		}
		return nil, err
	}
	sortMoziaQuotaPolicies(policies)

	if common.MemoryCacheEnabled && sqlDB != nil {
		moziaQuotaPolicyCache.mu.Lock()
		moziaQuotaPolicyCache.sqlDB = sqlDB
		moziaQuotaPolicyCache.policies = policies
		moziaQuotaPolicyCache.loadedAt = time.Now()
		moziaQuotaPolicyCache.loaded = true
		moziaQuotaPolicyCache.mu.Unlock()
	}
	return policies, nil
}

func getMoziaQuotaPolicyDecisionTx(tx *gorm.DB, modelName string) (moziaQuotaPolicyDecision, error) {
	policies, err := getEnabledMoziaQuotaPoliciesTx(tx)
	if err != nil {
		return moziaDefaultPolicyDecision(), err
	}
	if len(policies) == 0 {
		return moziaDefaultPolicyDecision(), nil
	}
	return getMoziaQuotaPolicyDecisionFromPolicies(policies, modelName), nil
}

func sourceAllowedByMoziaPolicy(source string, allowed []string) bool {
	for _, item := range allowed {
		if item == source {
			return true
		}
	}
	return false
}

func orderedMoziaSources(decision moziaQuotaPolicyDecision) []string {
	var base []string
	if decision.ConsumeOrder == MoziaQuotaPolicyConsumePaidFirst {
		base = []string{MoziaWalletSourcePaid, MoziaWalletSourceGift}
	} else {
		base = []string{MoziaWalletSourceGift, MoziaWalletSourcePaid}
	}
	out := make([]string, 0, len(base))
	for _, source := range base {
		if sourceAllowedByMoziaPolicy(source, decision.AllowedSources) {
			out = append(out, source)
		}
	}
	return out
}

func CheckMoziaQuotaPolicyAccess(userId int, modelName string) error {
	decision, err := getMoziaQuotaPolicyDecision(modelName)
	if err != nil {
		return err
	}
	if decision.Policy == nil {
		return nil
	}
	balances, err := GetMoziaWalletView(userId)
	if err != nil {
		return err
	}
	for _, source := range decision.AllowedSources {
		if balances.Sources[source] > 0 {
			return nil
		}
	}
	hasSub, subErr := HasActiveUserSubscription(userId)
	if subErr == nil && hasSub && sourceAllowedByMoziaPolicy(MoziaWalletSourcePaid, decision.AllowedSources) {
		return nil
	}
	return fmt.Errorf("%w: model %s requires quota source %s", ErrMoziaWalletSourceForbidden, modelName, strings.Join(decision.AllowedSources, ","))
}

func buildMoziaPricingAccess(decision moziaQuotaPolicyDecision, balances *MoziaWalletView, hasSub bool) PricingAccess {
	access := PricingAccess{Available: true}
	if decision.Policy == nil {
		return access
	}
	access.RequiredSources = append([]string(nil), decision.AllowedSources...)
	access.SubscriptionAllowed = sourceAllowedByMoziaPolicy(MoziaWalletSourcePaid, decision.AllowedSources)

	if balances != nil {
		for _, source := range decision.AllowedSources {
			if balances.Sources[source] > 0 {
				return access
			}
		}
	}
	if hasSub && access.SubscriptionAllowed {
		return access
	}

	access.Available = false
	if access.SubscriptionAllowed {
		access.Reason = MoziaPricingAccessReasonRequiresPaidQuota
	} else {
		access.Reason = MoziaPricingAccessReasonRequiresAllowedQuota
	}
	return access
}

func GetMoziaPricingAccess(userId int, modelName string) (PricingAccess, error) {
	decision, err := getMoziaQuotaPolicyDecision(modelName)
	if err != nil {
		return PricingAccess{Available: true}, err
	}
	if decision.Policy == nil {
		return buildMoziaPricingAccess(decision, nil, false), nil
	}
	balances, err := GetMoziaWalletView(userId)
	if err != nil {
		return PricingAccess{Available: true}, err
	}
	hasSub, subErr := HasActiveUserSubscription(userId)
	if subErr != nil {
		hasSub = false
	}
	return buildMoziaPricingAccess(decision, balances, hasSub), nil
}

func AnnotatePricingByMoziaWalletAccess(userId int, pricing []Pricing) []Pricing {
	if userId == 0 || len(pricing) == 0 {
		return pricing
	}
	policies, err := getEnabledMoziaQuotaPoliciesTx(DB)
	if err != nil {
		annotated := make([]Pricing, 0, len(pricing))
		for _, item := range pricing {
			item.Access = &PricingAccess{
				Available: false,
				Reason:    MoziaPricingAccessReasonRequiresAllowedQuota,
			}
			annotated = append(annotated, item)
		}
		return annotated
	}
	balances, balanceErr := GetMoziaWalletView(userId)
	if balanceErr != nil {
		balances = nil
	}
	hasSub, subErr := HasActiveUserSubscription(userId)
	if subErr != nil {
		hasSub = false
	}
	annotated := make([]Pricing, 0, len(pricing))
	for _, item := range pricing {
		decision := getMoziaQuotaPolicyDecisionFromPolicies(policies, item.ModelName)
		access := buildMoziaPricingAccess(decision, balances, hasSub)
		item.Access = &access
		annotated = append(annotated, item)
	}
	return annotated
}

func FilterPricingByMoziaWalletAccess(userId int, pricing []Pricing) []Pricing {
	if userId == 0 || len(pricing) == 0 {
		return pricing
	}
	policies, err := getEnabledMoziaQuotaPoliciesTx(DB)
	if err != nil {
		return nil
	}
	if len(policies) == 0 {
		return pricing
	}
	balances, err := GetMoziaWalletView(userId)
	if err != nil {
		return nil
	}
	hasSub, subErr := HasActiveUserSubscription(userId)
	if subErr != nil {
		hasSub = false
	}
	filtered := make([]Pricing, 0, len(pricing))
	for _, item := range pricing {
		decision := getMoziaQuotaPolicyDecisionFromPolicies(policies, item.ModelName)
		if buildMoziaPricingAccess(decision, balances, hasSub).Available {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func mozReservationTotalHeld(r *MoziaWalletReservation) int {
	return r.GiftQuota + r.PaidQuota + r.LegacyQuota + r.UnpaidQuota
}

func ReserveMoziaWalletQuota(requestId string, userId int, modelName string, amount int) error {
	if amount <= 0 {
		return nil
	}
	if strings.TrimSpace(requestId) == "" {
		requestId = common.NewRequestId()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		return increaseMoziaWalletReservationTx(tx, requestId, userId, modelName, amount, false)
	})
	if err == nil {
		updateMoziaUserQuotaCache(userId, -amount)
	}
	return err
}

// IncreaseMoziaWalletReservationWithArrears adds delta to an active request reservation
// during cross-group retry, recording any shortfall in UnpaidQuota without violating
// model source policies.
func IncreaseMoziaWalletReservationWithArrears(requestId string, userId int, modelName string, delta int) error {
	if delta <= 0 {
		return nil
	}
	if strings.TrimSpace(requestId) == "" {
		requestId = common.NewRequestId()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		return increaseMoziaWalletReservationTx(tx, requestId, userId, modelName, delta, true)
	})
	if err == nil {
		updateMoziaUserQuotaCache(userId, -delta)
	}
	return err
}

// ReleaseMoziaWalletReservation releases a partial reservation delta before final settlement,
// cancelling UnpaidQuota first and refunding remaining quota to original sources.
func ReleaseMoziaWalletReservation(requestId string, userId int, releaseAmount int) error {
	if releaseAmount <= 0 || strings.TrimSpace(requestId) == "" {
		return nil
	}
	var actualReleased int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockMoziaWalletUserTx(tx, userId); err != nil {
			return err
		}
		var existing MoziaWalletReservation
		if err := lockForUpdate(tx).
			Where("request_id = ? AND user_id = ?", requestId, userId).
			First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if existing.Status == MoziaWalletReservationRefunded {
			return ErrMoziaWalletReservationFinal
		}
		held := mozReservationTotalHeld(&existing)
		actualReleased = min(releaseAmount, held)
		if actualReleased <= 0 {
			return nil
		}
		if err := releaseMoziaWalletSourcesTx(tx, &existing, actualReleased); err != nil {
			return err
		}
		existing.PreConsumedQuota = max(existing.PreConsumedQuota-actualReleased, 0)
		existing.ActualQuota = max(existing.ActualQuota-actualReleased, 0)
		existing.UpdatedTime = common.GetTimestamp()
		return tx.Save(&existing).Error
	})
	if err == nil && actualReleased > 0 {
		updateMoziaUserQuotaCache(userId, actualReleased)
	}
	return err
}

func increaseMoziaWalletReservationTx(tx *gorm.DB, requestId string, userId int, modelName string, delta int, allowArrears bool) error {
	if delta <= 0 {
		return nil
	}
	balanceBySource, err := syncMoziaGiftBalanceAndLoadTx(tx, userId, true)
	if err != nil {
		return err
	}
	var existing MoziaWalletReservation
	err = lockForUpdate(tx).
		Where("request_id = ? AND user_id = ?", requestId, userId).
		First(&existing).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return createMoziaWalletReservationWithBalancesTx(tx, requestId, userId, modelName, delta, false, allowArrears, balanceBySource)
	}
	if existing.Status == MoziaWalletReservationRefunded {
		return ErrMoziaWalletReservationFinal
	}
	if strings.TrimSpace(existing.ModelName) == "" && strings.TrimSpace(modelName) != "" {
		existing.ModelName = modelName
	}
	if err := allocateMoziaWalletSourcesWithBalancesTx(tx, &existing, delta, allowArrears, balanceBySource); err != nil {
		return err
	}
	existing.PreConsumedQuota += delta
	existing.ActualQuota += delta
	existing.UpdatedTime = common.GetTimestamp()
	return tx.Save(&existing).Error
}

func SettleMoziaWalletReservation(requestId string, userId int, modelName string, actualQuota int) error {
	if actualQuota < 0 {
		return errors.New("actual quota cannot be negative")
	}
	var cacheDelta int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockMoziaWalletUserTx(tx, userId); err != nil {
			return err
		}
		before, after, err := settleMoziaWalletReservationWithDeltaTx(tx, requestId, userId, modelName, actualQuota, true)
		cacheDelta = after - before
		return err
	})
	if err == nil && cacheDelta != 0 {
		updateMoziaUserQuotaCache(userId, -cacheDelta)
	}
	return err
}

func RefundMoziaWalletReservation(requestId string, userId int) error {
	if strings.TrimSpace(requestId) == "" {
		return nil
	}
	var refundTotal int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockMoziaWalletUserTx(tx, userId); err != nil {
			return err
		}
		var reservation MoziaWalletReservation
		if err := lockForUpdate(tx).
			Where("request_id = ? AND user_id = ?", requestId, userId).
			First(&reservation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if reservation.Status == MoziaWalletReservationRefunded {
			return nil
		}
		refundTotal = mozReservationTotalHeld(&reservation)
		if refundTotal > 0 {
			if err := releaseMoziaWalletSourcesTx(tx, &reservation, refundTotal); err != nil {
				return err
			}
		}
		reservation.Status = MoziaWalletReservationRefunded
		reservation.ActualQuota = 0
		reservation.PreConsumedQuota = 0
		reservation.GiftQuota = 0
		reservation.PaidQuota = 0
		reservation.LegacyQuota = 0
		reservation.UnpaidQuota = 0
		reservation.UpdatedTime = common.GetTimestamp()
		return tx.Save(&reservation).Error
	})
	if err == nil && refundTotal > 0 {
		updateMoziaUserQuotaCache(userId, refundTotal)
	}
	return err
}

func settleMoziaWalletReservationWithDeltaTx(tx *gorm.DB, requestId string, userId int, modelName string, actualQuota int, allowExisting bool) (int, int, error) {
	if strings.TrimSpace(requestId) == "" {
		return 0, 0, errors.New("request id is empty")
	}
	var existing MoziaWalletReservation
	err := lockForUpdate(tx).
		Where("request_id = ? AND user_id = ?", requestId, userId).
		First(&existing).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if actualQuota <= 0 {
				return 0, 0, nil
			}
			balanceBySource, err := syncMoziaGiftBalanceAndLoadTx(tx, userId, false)
			if err != nil {
				return 0, 0, err
			}
			if err := createMoziaWalletReservationWithBalancesTx(tx, requestId, userId, modelName, actualQuota, true, true, balanceBySource); err != nil {
				return 0, 0, err
			}
			return 0, actualQuota, nil
		}
		return 0, 0, err
	}
	if !allowExisting && existing.Status != "" {
		held := mozReservationTotalHeld(&existing)
		return held, held, nil
	}
	if existing.Status == MoziaWalletReservationRefunded {
		return 0, 0, ErrMoziaWalletReservationFinal
	}
	before := mozReservationTotalHeld(&existing)
	delta := actualQuota - before
	if delta > 0 {
		if err := allocateMoziaWalletSourcesWithBalancesTx(tx, &existing, delta, true, nil); err != nil {
			return before, before, err
		}
	} else if delta < 0 {
		if err := releaseMoziaWalletSourcesTx(tx, &existing, -delta); err != nil {
			return before, before, err
		}
	}
	existing.ActualQuota = actualQuota
	existing.PreConsumedQuota = actualQuota
	existing.Status = MoziaWalletReservationSettled
	existing.UpdatedTime = common.GetTimestamp()
	if err := tx.Save(&existing).Error; err != nil {
		return before, before, err
	}
	return before, actualQuota, nil
}

func createMoziaWalletReservationWithBalancesTx(tx *gorm.DB, requestId string, userId int, modelName string, amount int, settled bool, allowArrears bool, balanceBySource map[string]int) error {
	if amount <= 0 {
		return nil
	}
	decision, err := getMoziaQuotaPolicyDecisionTx(tx, modelName)
	if err != nil {
		return err
	}
	if len(orderedMoziaSources(decision)) == 0 {
		return fmt.Errorf("%w: model %s has no allowed quota sources", ErrMoziaWalletSourceForbidden, modelName)
	}
	now := common.GetTimestamp()
	reservation := MoziaWalletReservation{
		RequestId:           requestId,
		UserId:              userId,
		ModelName:           modelName,
		Status:              MoziaWalletReservationReserved,
		PreConsumedQuota:    amount,
		ActualQuota:         amount,
		ConsumeOrder:        decision.ConsumeOrder,
		PolicyAllowedSource: strings.Join(decision.AllowedSources, ","),
		CreatedTime:         now,
		UpdatedTime:         now,
	}
	if settled {
		reservation.Status = MoziaWalletReservationSettled
	}
	if err := allocateMoziaWalletSourcesWithBalancesTx(tx, &reservation, amount, allowArrears, balanceBySource); err != nil {
		return err
	}
	return tx.Create(&reservation).Error
}

func allocateMoziaWalletSourcesWithBalancesTx(tx *gorm.DB, reservation *MoziaWalletReservation, amount int, allowArrears bool, balanceBySource map[string]int) error {
	if amount <= 0 {
		return nil
	}
	decision := moziaQuotaPolicyDecision{
		AllowedSources: parseMoziaSources(reservation.PolicyAllowedSource),
		ConsumeOrder:   normalizeMoziaConsumeOrder(reservation.ConsumeOrder),
	}
	if len(decision.AllowedSources) == 0 {
		decision, _ = getMoziaQuotaPolicyDecisionTx(tx, reservation.ModelName)
	}
	allowedOrdered := orderedMoziaSources(decision)
	if len(allowedOrdered) == 0 {
		return fmt.Errorf("%w: model %s has no allowed quota sources", ErrMoziaWalletSourceForbidden, reservation.ModelName)
	}
	if balanceBySource == nil {
		balances, err := loadMoziaWalletBalancesForUpdateTx(tx, reservation.UserId)
		if err != nil {
			return err
		}
		balanceBySource = make(map[string]int, len(balances))
		for _, row := range balances {
			balanceBySource[row.Source] = row.Balance
		}
	}
	now := common.GetTimestamp()
	remaining := amount
	for _, source := range allowedOrdered {
		if remaining <= 0 {
			break
		}
		balance := balanceBySource[source]
		use := min(balance, remaining)
		if use <= 0 {
			continue
		}
		res := tx.Model(&MoziaWalletBalance{}).
			Where("user_id = ? AND source = ? AND balance >= ?", reservation.UserId, source, use).
			Updates(map[string]any{
				"balance":      gorm.Expr("balance - ?", use),
				"updated_time": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: concurrent balance update", ErrMoziaWalletInsufficient)
		}
		balanceAfter := balance - use
		balanceBySource[source] = balanceAfter
		if err := createMoziaWalletTransactionTx(tx, MoziaWalletGrantInput{
			UserId:        reservation.UserId,
			Source:        source,
			EventType:     MoziaWalletEventConsume,
			ReferenceType: "reservation",
			ReferenceId:   reservation.RequestId,
			RequestId:     reservation.RequestId,
			ModelName:     reservation.ModelName,
		}, -use, balanceAfter); err != nil {
			return err
		}
		addMoziaReservedSource(reservation, source, use)
		remaining -= use
	}
	if remaining > 0 {
		if !allowArrears {
			return fmt.Errorf("%w: need %d more quota for model %s", ErrMoziaWalletInsufficient, remaining, reservation.ModelName)
		}
		reservation.UnpaidQuota += remaining
	}
	res := tx.Model(&User{}).
		Where("id = ?", reservation.UserId).
		Update("quota", gorm.Expr("quota - ?", amount))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: user not found", ErrMoziaWalletInsufficient)
	}
	return nil
}

// releaseMoziaWalletSourcesTx cancels UnpaidQuota first so uncollected debt is never
// minted into positive wallet balance, then refunds remaining quota to original sources.
func releaseMoziaWalletSourcesTx(tx *gorm.DB, reservation *MoziaWalletReservation, amount int) error {
	if amount <= 0 {
		return nil
	}
	if reservation.LegacyQuota > 0 {
		reservation.GiftQuota += reservation.LegacyQuota
		reservation.LegacyQuota = 0
	}
	unpaidCancelled := min(amount, reservation.UnpaidQuota)
	reservation.UnpaidQuota -= unpaidCancelled
	remaining := amount - unpaidCancelled

	if remaining > 0 {
		balances, err := loadMoziaWalletBalancesForUpdateTx(tx, reservation.UserId)
		if err != nil {
			return err
		}
		balanceBySource := make(map[string]int, len(balances))
		existingSources := make(map[string]bool, len(balances))
		for _, row := range balances {
			balanceBySource[row.Source] = row.Balance
			existingSources[row.Source] = true
		}
		now := common.GetTimestamp()
		for _, source := range reverseMoziaReservationSources(reservation) {
			if remaining <= 0 {
				break
			}
			available := getMoziaReservedSource(reservation, source)
			use := min(available, remaining)
			if use <= 0 {
				continue
			}
			if !existingSources[source] {
				if err := ensureMoziaWalletBalanceTx(tx, reservation.UserId, source); err != nil {
					return err
				}
				existingSources[source] = true
			}
			balance := balanceBySource[source]
			if err := tx.Model(&MoziaWalletBalance{}).
				Where("user_id = ? AND source = ?", reservation.UserId, source).
				Updates(map[string]any{
					"balance":      gorm.Expr("balance + ?", use),
					"updated_time": now,
				}).Error; err != nil {
				return err
			}
			balanceAfter := balance + use
			balanceBySource[source] = balanceAfter
			if err := createMoziaWalletTransactionTx(tx, MoziaWalletGrantInput{
				UserId:        reservation.UserId,
				Source:        source,
				EventType:     MoziaWalletEventRefund,
				ReferenceType: "reservation",
				ReferenceId:   reservation.RequestId,
				RequestId:     reservation.RequestId,
				ModelName:     reservation.ModelName,
			}, use, balanceAfter); err != nil {
				return err
			}
			addMoziaReservedSource(reservation, source, -use)
			remaining -= use
		}
	}
	if remaining > 0 {
		return fmt.Errorf("reservation source quota is inconsistent: missing %d", remaining)
	}
	return tx.Model(&User{}).
		Where("id = ?", reservation.UserId).
		Update("quota", gorm.Expr("quota + ?", amount)).Error
}

func addMoziaReservedSource(reservation *MoziaWalletReservation, source string, delta int) {
	switch source {
	case MoziaWalletSourceGift:
		reservation.GiftQuota += delta
	case MoziaWalletSourcePaid:
		reservation.PaidQuota += delta
	}
}

func getMoziaReservedSource(reservation *MoziaWalletReservation, source string) int {
	switch source {
	case MoziaWalletSourceGift:
		return reservation.GiftQuota
	case MoziaWalletSourcePaid:
		return reservation.PaidQuota
	default:
		return 0
	}
}

func reverseMoziaReservationSources(reservation *MoziaWalletReservation) []string {
	if normalizeMoziaConsumeOrder(reservation.ConsumeOrder) == MoziaQuotaPolicyConsumePaidFirst {
		return []string{MoziaWalletSourceGift, MoziaWalletSourcePaid}
	}
	return []string{MoziaWalletSourcePaid, MoziaWalletSourceGift}
}
