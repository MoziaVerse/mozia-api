package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// ErrTokenCreateIdempotencyConflict means a caller reused an idempotency key
// with a different token request. The original request remains authoritative.
var ErrTokenCreateIdempotencyConflict = common.NewMessage("This Idempotency-Key was already used for a different token request.")

// TokenCreateIdempotency records the durable result of a token creation request.
// The composite key is scoped by user so two tenants can independently use the
// same client-generated idempotency key.
type TokenCreateIdempotency struct {
	Id          int    `json:"id"`
	UserId      int    `json:"user_id" gorm:"not null;uniqueIndex:uq_token_create_idempotency_user_key,priority:1"`
	KeyHash     string `json:"-" gorm:"type:char(64);not null;uniqueIndex:uq_token_create_idempotency_user_key,priority:2"`
	RequestHash string `json:"request_hash" gorm:"type:char(64);not null"`
	TokenId     int    `json:"token_id" gorm:"not null;index"`
	CreatedAt   int64  `json:"created_at" gorm:"bigint;not null"`
}

// FindTokenCreateIdempotency checks a previously completed request before the
// caller performs quota-limit checks. This lets a safe retry replay even when
// the user's current token count has since reached its limit.
func FindTokenCreateIdempotency(userID int, keyHash, requestHash string) (*Token, error) {
	var record TokenCreateIdempotency
	result := DB.Where("user_id = ? AND key_hash = ?", userID, keyHash).Limit(1).Find(&record)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	if record.RequestHash != requestHash {
		return nil, ErrTokenCreateIdempotencyConflict
	}
	// A deleted key must never be recreated by replaying its original request.
	return GetTokenByIds(record.TokenId, userID)
}

// CreateTokenWithIdempotency commits the token and its replay record together.
// The unique (user_id, key_hash) index arbitrates concurrent first requests.
func CreateTokenWithIdempotency(token *Token, keyHash, requestHash string) error {
	if token == nil {
		return errors.New("token is nil")
	}
	if keyHash == "" {
		return token.Insert()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		return tx.Create(&TokenCreateIdempotency{
			UserId:      token.UserId,
			KeyHash:     keyHash,
			RequestHash: requestHash,
			TokenId:     token.Id,
			CreatedAt:   token.CreatedTime,
		}).Error
	})
	if err == nil {
		return nil
	}

	// Another request may have committed between the preflight and the insert.
	// Read into a fresh value: the rolled-back insert may have assigned an ID.
	original, lookupErr := FindTokenCreateIdempotency(token.UserId, keyHash, requestHash)
	if lookupErr != nil {
		return lookupErr
	}
	if original == nil {
		return err
	}
	*token = *original
	return nil
}
