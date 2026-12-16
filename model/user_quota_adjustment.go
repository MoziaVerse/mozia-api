package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrInvalidUserQuotaAdjustment = errors.New("invalid user quota adjustment")
	ErrUserQuotaPermission        = errors.New("cannot adjust quota for this user role")
)

// UserQuotaAdjustment is the immutable database snapshot of a committed manual
// adjustment. Pending relay deductions in the quota cache are not part of it.
type UserQuotaAdjustment struct {
	UserID   int
	Username string
	Before   int
	After    int
}

func AdjustUserQuota(userID, operatorRole int, mode string, value int) (*UserQuotaAdjustment, error) {
	if userID <= 0 || (mode != "add" && mode != "subtract" && mode != "override") {
		return nil, ErrInvalidUserQuotaAdjustment
	}
	if mode != "override" && value <= 0 {
		return nil, ErrInvalidUserQuotaAdjustment
	}
	if value > common.MaxWalletQuota || value < -common.MaxWalletQuota {
		return nil, ErrWalletQuotaLimitExceeded
	}
	if mode == "override" && value < 0 {
		return nil, ErrInvalidUserQuotaAdjustment
	}

	var adjustment UserQuotaAdjustment
	var oldUserQuota int
	var newUserQuota int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
			return err
		}
		if operatorRole != common.RoleRootUser && operatorRole <= user.Role {
			return ErrUserQuotaPermission
		}
		if user.Quota > common.MaxWalletQuota || user.Quota < -common.MaxWalletQuota {
			return ErrWalletQuotaLimitExceeded
		}
		oldUserQuota = user.Quota
		unpaidTotal, err := getMoziaUserUnpaidQuotaTx(tx, userID)
		if err != nil {
			return err
		}
		var balances []MoziaWalletBalance
		if err := tx.Where("user_id = ?", userID).Find(&balances).Error; err != nil {
			return err
		}
		initialTracked := 0
		for _, balance := range balances {
			initialTracked += balance.Balance
		}
		if netTracked := initialTracked - unpaidTotal; oldUserQuota > netTracked {
			if _, err := grantMoziaWalletQuotaUnlockedUserTx(tx, MoziaWalletGrantInput{
				UserId:        userID,
				Source:        MoziaWalletSourceGift,
				Amount:        oldUserQuota - netTracked,
				EventType:     MoziaWalletEventLegacySync,
				ReferenceType: "users.quota",
				ReferenceId:   fmt.Sprintf("%d", userID),
			}, false); err != nil {
				return err
			}
			balances = nil
			if err := tx.Where("user_id = ?", userID).Find(&balances).Error; err != nil {
				return err
			}
		}
		sources := make(map[string]int, len(balances))
		sourcesBefore := 0
		for _, balance := range balances {
			sourcesBefore += balance.Balance
			sources[balance.Source] = balance.Balance
		}

		var sourcesAfter int
		switch mode {
		case "override":
			sourcesAfter = value
		case "add":
			quotaDec := decimal.NewFromInt(int64(sourcesBefore)).Add(decimal.NewFromInt(int64(value)))
			sourcesAfter, err = common.WalletQuotaFromDecimalStrict(quotaDec)
			if err != nil {
				return ErrWalletQuotaLimitExceeded
			}
		case "subtract":
			if _, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(int64(oldUserQuota)).Sub(decimal.NewFromInt(int64(value)))); err != nil {
				return ErrWalletQuotaLimitExceeded
			}
			sourcesAfter = sourcesBefore - value
			if sourcesAfter < 0 {
				return ErrMoziaWalletInsufficient
			}
		}

		netBefore := sourcesBefore - unpaidTotal
		netAfter := sourcesAfter - unpaidTotal
		if netAfter > common.MaxWalletQuota || netAfter < -common.MaxWalletQuota {
			return ErrWalletQuotaLimitExceeded
		}

		// Repair an old aggregate-only decrease in this explicit admin transaction
		// before applying the source-ledger delta.
		if oldUserQuota != netBefore {
			if err := tx.Model(&User{}).Where("id = ?", userID).Update("quota", netBefore).Error; err != nil {
				return err
			}
		}

		delta := sourcesAfter - sourcesBefore
		input := MoziaWalletAdjustInput{UserId: userID, Reason: "user.quota_" + mode}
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

		newUserQuota = netAfter
		adjustment = UserQuotaAdjustment{
			UserID:   user.Id,
			Username: user.Username,
			Before:   netBefore,
			After:    netAfter,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	delta := int64(newUserQuota) - int64(oldUserQuota)
	if delta != 0 {
		if err := cacheIncrUserQuota(userID, delta); err != nil {
			common.SysError(common.LogText("failed to sync manual quota adjustment for user %d: %s", userID, err))
		}
		if delta > 0 {
			rearmWalletQuotaReminderIfRecovered(userID)
		}
	}
	return &adjustment, nil
}
