package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ResellerIdentityProviderHduCAS = "hdu_cas"

	ResellerIdentityRouteStatusActive = "active"

	ResellerVerifiedIdentityClaimAssigned        = "assigned"
	ResellerVerifiedIdentityClaimAlreadyInTarget = "already_in_target"
	ResellerVerifiedIdentityClaimOwnedByOther    = "owned_by_other_reseller"
	ResellerVerifiedIdentityClaimRouteInactive   = "route_inactive"

	ResellerAssignmentConflictPending     = "pending"
	ResellerAssignmentConflictKeptCurrent = "kept_current"
	ResellerAssignmentConflictTransferred = "transferred"

	ResellerAssignmentConflictActionKeepCurrent = "keep_current"
	ResellerAssignmentConflictActionTransfer    = "transfer"
)

var (
	ErrInvalidResellerIdentityRoute       = errors.New("invalid reseller identity route")
	ErrResellerAssignmentConflictNotFound = errors.New("reseller assignment conflict not found")
)

type ResellerIdentityRoute struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ProviderKey string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	ResellerId  int    `json:"reseller_id" gorm:"not null;index"`
	Status      string `json:"-" gorm:"type:varchar(16);not null;index"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime;column:updated_at"`
}

type ResellerAssignmentConflict struct {
	Id                int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ProviderKey       string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:uq_reseller_assignment_conflicts_provider_subject,priority:1"`
	Subject           string `json:"subject" gorm:"type:varchar(255);not null;uniqueIndex:uq_reseller_assignment_conflicts_provider_subject,priority:2;index"`
	TargetResellerId  int    `json:"target_reseller_id" gorm:"not null;index"`
	CurrentResellerId int    `json:"current_reseller_id" gorm:"not null;index"`
	Status            string `json:"status" gorm:"type:varchar(24);not null;index"`
	FirstSeenAt       int64  `json:"first_seen_at" gorm:"not null"`
	LastSeenAt        int64  `json:"last_seen_at" gorm:"not null"`
	ResolvedAt        int64  `json:"resolved_at" gorm:"not null;default:0"`
	ResolvedBySubject string `json:"resolved_by_subject" gorm:"type:varchar(255);not null;default:''"`
}

type ResellerVerifiedIdentityClaimRecord struct {
	Status     string `json:"status"`
	ResellerId *int   `json:"reseller_id,omitempty"`
	CustomerId *int   `json:"customer_id,omitempty"`
	ConflictId *int   `json:"conflict_id,omitempty"`
}

func UpsertHduResellerIdentityRoute(resellerId int) (*ResellerIdentityRoute, error) {
	if resellerId < 1 {
		return nil, ErrInvalidResellerIdentityRoute
	}
	var reseller Reseller
	if err := DB.Select("id", "status").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrResellerNotFound
		}
		return nil, err
	}
	if reseller.Status != ResellerStatusActive {
		return nil, ErrResellerNotFound
	}
	route := ResellerIdentityRoute{ProviderKey: ResellerIdentityProviderHduCAS, ResellerId: resellerId, Status: ResellerIdentityRouteStatusActive}
	if err := DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "provider_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"reseller_id", "status", "updated_at"}),
	}).Create(&route).Error; err != nil {
		return nil, err
	}
	if err := DB.Where("provider_key = ?", ResellerIdentityProviderHduCAS).Take(&route).Error; err != nil {
		return nil, err
	}
	return &route, nil
}

func GetHduResellerIdentityRoute() (*ResellerIdentityRoute, error) {
	var route ResellerIdentityRoute
	if err := DB.Where("provider_key = ?", ResellerIdentityProviderHduCAS).Take(&route).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &route, nil
}

func ClaimHduResellerIdentity(subject string, matrixName string, phone string) (*ResellerVerifiedIdentityClaimRecord, error) {
	matrixName = strings.TrimSpace(matrixName)
	phone = strings.TrimSpace(phone)
	if !ValidResellerSubject(subject) || !validResellerCustomerText(matrixName, 255) || !validResellerCustomerText(phone, 50) {
		return nil, ErrInvalidResellerCustomerIdentity
	}

	var record *ResellerVerifiedIdentityClaimRecord
	var mutated bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var route ResellerIdentityRoute
		if err := tx.Where("provider_key = ? AND status = ?", ResellerIdentityProviderHduCAS, ResellerIdentityRouteStatusActive).Take(&route).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				record = &ResellerVerifiedIdentityClaimRecord{Status: ResellerVerifiedIdentityClaimRouteInactive}
				return nil
			}
			return err
		}
		var reseller Reseller
		if err := tx.Select("id", "status").Where("id = ?", route.ResellerId).Take(&reseller).Error; err != nil || reseller.Status != ResellerStatusActive {
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			record = &ResellerVerifiedIdentityClaimRecord{Status: ResellerVerifiedIdentityClaimRouteInactive}
			return nil
		}

		now := common.GetTimestamp()
		var existing ResellerCustomer
		err := tx.Select("id", "reseller_id").Where("subject = ?", subject).Order("id ASC").First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			customer := ResellerCustomer{
				ResellerId:      route.ResellerId,
				Subject:         subject,
				MatrixName:      matrixName,
				Phone:           phone,
				ProfileSyncedAt: now,
				Status:          ResellerCustomerStatusActive,
			}
			if cErr := tx.Create(&customer).Error; cErr != nil {
				if !isResellerUniqueConstraintError(cErr) {
					return cErr
				}
				if fErr := tx.Select("id", "reseller_id").Where("subject = ?", subject).Order("id ASC").First(&existing).Error; fErr != nil {
					return fErr
				}
			} else {
				mutated = true
				record = &ResellerVerifiedIdentityClaimRecord{Status: ResellerVerifiedIdentityClaimAssigned, ResellerId: &route.ResellerId, CustomerId: &customer.Id}
				return nil
			}
		} else if err != nil {
			return err
		}
		if existing.ResellerId == route.ResellerId {
			record = &ResellerVerifiedIdentityClaimRecord{Status: ResellerVerifiedIdentityClaimAlreadyInTarget, ResellerId: &route.ResellerId, CustomerId: &existing.Id}
			return nil
		}

		conflict := ResellerAssignmentConflict{
			ProviderKey: ResellerIdentityProviderHduCAS, Subject: subject, TargetResellerId: route.ResellerId,
			CurrentResellerId: existing.ResellerId, Status: ResellerAssignmentConflictPending,
			FirstSeenAt: now, LastSeenAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "provider_key"}, {Name: "subject"}},
			DoUpdates: clause.Assignments(map[string]any{
				"target_reseller_id":  route.ResellerId,
				"current_reseller_id": existing.ResellerId,
				"last_seen_at":        now,
			}),
		}).Create(&conflict).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_key = ? AND subject = ?", ResellerIdentityProviderHduCAS, subject).Take(&conflict).Error; err != nil {
			return err
		}
		record = &ResellerVerifiedIdentityClaimRecord{Status: ResellerVerifiedIdentityClaimOwnedByOther, ResellerId: &route.ResellerId, CustomerId: &existing.Id, ConflictId: &conflict.Id}
		return nil
	})
	if err == nil && mutated {
		TriggerResellerRuntimeSync()
	}
	return record, err
}

func ListPendingResellerAssignmentConflicts() ([]ResellerAssignmentConflict, error) {
	records := make([]ResellerAssignmentConflict, 0)
	return records, DB.Where("status = ?", ResellerAssignmentConflictPending).Order("last_seen_at DESC, id DESC").Find(&records).Error
}

func ResolveResellerAssignmentConflict(id int, action string, actorSubject string) (*ResellerAssignmentConflict, error) {
	if id < 1 || !ValidResellerSubject(actorSubject) || (action != ResellerAssignmentConflictActionKeepCurrent && action != ResellerAssignmentConflictActionTransfer) {
		return nil, ErrInvalidResellerIdentityRoute
	}
	var result ResellerAssignmentConflict
	err := DB.Transaction(func(tx *gorm.DB) error {
		var conflict ResellerAssignmentConflict
		if err := tx.Where("id = ? AND status = ?", id, ResellerAssignmentConflictPending).Take(&conflict).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrResellerAssignmentConflictNotFound
			}
			return err
		}
		now := common.GetTimestamp()
		status := ResellerAssignmentConflictKeptCurrent
		if action == ResellerAssignmentConflictActionTransfer {
			var target Reseller
			if err := tx.Select("id", "status").Where("id = ?", conflict.TargetResellerId).Take(&target).Error; err != nil || target.Status != ResellerStatusActive {
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				return ErrResellerNotFound
			}
			update := tx.Model(&ResellerCustomer{}).
				Where("subject = ? AND reseller_id = ?", conflict.Subject, conflict.CurrentResellerId).
				Update("reseller_id", conflict.TargetResellerId)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected == 0 {
				return ErrResellerCustomerConflict
			}
			status = ResellerAssignmentConflictTransferred
		}
		if err := tx.Model(&conflict).Updates(map[string]any{
			"status": status, "resolved_at": now, "resolved_by_subject": actorSubject,
		}).Error; err != nil {
			return err
		}
		conflict.Status = status
		conflict.ResolvedAt = now
		conflict.ResolvedBySubject = actorSubject
		result = conflict
		return nil
	})
	if err == nil {
		TriggerResellerRuntimeSync()
	}
	return &result, err
}
