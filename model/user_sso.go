package model

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type UserSSO struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ResellerId int    `json:"reseller_id" gorm:"not null;default:0;uniqueIndex:uq_user_ssos_tenant_sub,priority:1;index"`
	SSOSub     string `json:"sso_sub" gorm:"type:varchar(255);not null;uniqueIndex:uq_user_ssos_tenant_sub,priority:2;index:idx_user_ssos_sub"`
	UserId     int    `json:"user_id" gorm:"index;not null"`
}

func (UserSSO) AfterSave(*gorm.DB) error   { InvalidateResellerRuntimeCache(); return nil }
func (UserSSO) AfterDelete(*gorm.DB) error { InvalidateResellerRuntimeCache(); return nil }

func GetUserSSOByTenantSub(resellerId int, ssoSub string) (*UserSSO, error) {
	ssoSub = strings.TrimSpace(ssoSub)
	if ssoSub == "" {
		return nil, errors.New("sso_sub is empty")
	}
	if resellerId < 0 {
		return nil, errors.New("invalid reseller_id")
	}
	var userSSO UserSSO
	if err := DB.Where("reseller_id = ? AND sso_sub = ?", resellerId, ssoSub).First(&userSSO).Error; err != nil {
		return nil, err
	}
	return &userSSO, nil
}

// GetUserSSOBySub resolves an SSO binding when no explicit tenant header is provided.
// It prefers the official tenant (reseller_id = 0) and falls back to an unambiguous
// single tenant row so legacy pre-multi-tenant callers keep resolving existing accounts.
func GetUserSSOBySub(ssoSub string) (*UserSSO, error) {
	ssoSub = strings.TrimSpace(ssoSub)
	if ssoSub == "" {
		return nil, errors.New("sso_sub is empty")
	}
	var rows []UserSSO
	if err := DB.Where("sso_sub = ?", ssoSub).Order("reseller_id ASC, id ASC").Limit(2).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	if rows[0].ResellerId == 0 {
		return &rows[0], nil
	}
	if len(rows) == 1 {
		return &rows[0], nil
	}
	return nil, ErrResellerBillingIdentityConflict
}

func CreateUserSSO(ssoSub string, userId int) error {
	return CreateTenantUserSSO(0, ssoSub, userId)
}

func CreateTenantUserSSO(resellerId int, ssoSub string, userId int) error {
	userSSO := UserSSO{
		ResellerId: resellerId,
		SSOSub:     strings.TrimSpace(ssoSub),
		UserId:     userId,
	}
	return DB.Create(&userSSO).Error
}

func buildSSOUsernameCandidate(resellerId int, ssoSub string, attempt int) string {
	if resellerId == 0 && attempt == 0 {
		candidate := "mozia_" + ssoSub
		if len(candidate) > UserNameMaxLength {
			candidate = candidate[:UserNameMaxLength]
		}
		return candidate
	}
	prefix := "mz" + strconv.Itoa(resellerId) + "_"
	if len(prefix) >= UserNameMaxLength-4 {
		prefix = "mzr_"
	}
	seed := fmt.Sprintf("%d:%s:%d", resellerId, ssoSub, attempt)
	if attempt > 0 {
		seed += ":" + common.GetRandomString(8)
	}
	digest := hex.EncodeToString(common.Sha256Raw([]byte(seed)))
	remaining := UserNameMaxLength - len(prefix)
	return prefix + digest[:remaining]
}

func createTenantSSOUserTx(tx *gorm.DB, resellerId int, ssoSub string) (*User, error) {
	initialQuota := common.QuotaForNewUser
	if resellerId > 0 {
		// White-label wholesale tenants do not grant platform-subsidized registration quota.
		initialQuota = 0
	}

	for attempt := range 5 {
		username := buildSSOUsernameCandidate(resellerId, ssoSub, attempt)
		var existingCount int64
		if err := tx.Unscoped().Model(&User{}).Where("username = ?", username).Count(&existingCount).Error; err != nil {
			return nil, err
		}
		if existingCount > 0 {
			continue
		}

		password := common.GetRandomString(16)
		hashedPassword, err := common.HashAccountPassword(password)
		if err != nil {
			return nil, err
		}
		affCode := common.GetRandomString(4)
		for range 5 {
			var affCount int64
			if err := tx.Unscoped().Model(&User{}).Where("aff_code = ?", affCode).Count(&affCount).Error; err != nil {
				return nil, err
			}
			if affCount == 0 {
				break
			}
			affCode = common.GetRandomString(6)
		}

		user := &User{
			Username:    username,
			Password:    hashedPassword,
			DisplayName: username,
			Role:        common.RoleCommonUser,
			Status:      common.UserStatusEnabled,
			Quota:       initialQuota,
			ResellerId:  resellerId,
			AffCode:     affCode,
		}
		if err := tx.Create(user).Error; err != nil {
			if isResellerUniqueConstraintError(err) {
				continue
			}
			return nil, err
		}
		if resellerId == 0 && initialQuota > 0 && HasMoziaWalletTables() {
			if _, err := grantMoziaWalletQuotaTx(tx, MoziaWalletGrantInput{
				UserId:        user.Id,
				Source:        MoziaWalletSourceGift,
				Amount:        initialQuota,
				EventType:     MoziaWalletEventRegisterGift,
				ReferenceType: "register",
				ReferenceId:   strconv.Itoa(user.Id),
			}, false); err != nil {
				return nil, err
			}
		}
		return user, nil
	}
	return nil, errors.New("failed to allocate unique SSO username")
}

func createDefaultTokenForUserTx(tx *gorm.DB, userId int) error {
	key, err := common.GenerateKey()
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	token := &Token{
		UserId:         userId,
		Name:           "default",
		Key:            key,
		Status:         common.TokenStatusEnabled,
		CreatedTime:    now,
		AccessedTime:   now,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          "auto",
	}
	return tx.Create(token).Error
}

func ensureTenantSSOUserTx(tx *gorm.DB, resellerId int, ssoSub string) (*UserSSO, *User, bool, error) {
	ssoSub = strings.TrimSpace(ssoSub)
	if ssoSub == "" {
		return nil, nil, false, errors.New("sso_sub is empty")
	}
	if resellerId < 0 {
		return nil, nil, false, errors.New("invalid reseller_id")
	}

	var existing UserSSO
	if err := tx.Where("reseller_id = ? AND sso_sub = ?", resellerId, ssoSub).First(&existing).Error; err == nil {
		var user User
		if err := tx.Where("id = ? AND deleted_at IS NULL", existing.UserId).First(&user).Error; err != nil {
			return nil, nil, false, err
		}
		if user.ResellerId != resellerId {
			if err := tx.Model(&User{}).Where("id = ?", user.Id).Update("reseller_id", resellerId).Error; err != nil {
				return nil, nil, false, err
			}
			user.ResellerId = resellerId
		}
		return &existing, &user, false, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, false, err
	}

	user, err := createTenantSSOUserTx(tx, resellerId, ssoSub)
	if err != nil {
		return nil, nil, false, err
	}
	if tx.Migrator().HasTable(&Token{}) {
		if tokenErr := createDefaultTokenForUserTx(tx, user.Id); tokenErr != nil {
			common.SysError("failed to create default token for SSO user: " + tokenErr.Error())
		}
	}
	binding := &UserSSO{
		ResellerId: resellerId,
		SSOSub:     ssoSub,
		UserId:     user.Id,
	}
	if err := tx.Create(binding).Error; err != nil {
		return nil, nil, false, err
	}
	return binding, user, true, nil
}

// GetOrCreateSSOUserForTenant resolves or provisions an isolated user account for
// (resellerId, ssoSub). For resellerId > 0, it also ensures an active ResellerCustomer
// record exists (and rejects provisioning if the reseller is not active).
func GetOrCreateSSOUserForTenant(resellerId int, ssoSub string) (*UserSSO, error) {
	ssoSub = strings.TrimSpace(ssoSub)
	if ssoSub == "" {
		return nil, errors.New("sso_sub is empty")
	}
	if resellerId < 0 {
		return nil, errors.New("invalid reseller_id")
	}
	if existing, err := GetUserSSOByTenantSub(resellerId, ssoSub); err == nil {
		if resellerId > 0 {
			if err := verifyActiveResellerTenantAccess(DB, resellerId, ssoSub, existing.UserId); err != nil {
				return nil, err
			}
		}
		return existing, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	var binding *UserSSO
	var customerChanged bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		if resellerId > 0 {
			var reseller Reseller
			if err := tx.Select("id", "status").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrResellerNotFound
				}
				return err
			}
			if reseller.Status != ResellerStatusActive {
				return ErrResellerForbidden
			}
		}
		createdBinding, user, _, err := ensureTenantSSOUserTx(tx, resellerId, ssoSub)
		if err != nil {
			return err
		}
		if resellerId > 0 {
			var customer ResellerCustomer
			err := tx.Where("reseller_id = ? AND subject = ?", resellerId, ssoSub).Take(&customer).Error
			switch {
			case err == nil:
				if customer.Status != ResellerCustomerStatusActive {
					return ErrResellerForbidden
				}
				if customer.UserId != user.Id {
					if err := tx.Model(&customer).Update("user_id", user.Id).Error; err != nil {
						return err
					}
					customerChanged = true
				}
			case errors.Is(err, gorm.ErrRecordNotFound):
				usePayment := false
				customer = ResellerCustomer{
					ResellerId:         resellerId,
					Subject:            ssoSub,
					UserId:             user.Id,
					Status:             ResellerCustomerStatusActive,
					UseResellerPayment: &usePayment,
				}
				if err := tx.Create(&customer).Error; err != nil {
					return err
				}
				customerChanged = true
			default:
				return err
			}
		}
		binding = createdBinding
		return nil
	})
	if err != nil {
		if isResellerUniqueConstraintError(err) {
			return GetUserSSOByTenantSub(resellerId, ssoSub)
		}
		return nil, err
	}
	if customerChanged {
		TriggerResellerRuntimeSync()
	}
	return binding, nil
}

func verifyActiveResellerTenantAccess(db *gorm.DB, resellerId int, ssoSub string, userId int) error {
	var reseller Reseller
	if err := db.Select("id", "status").Where("id = ?", resellerId).Take(&reseller).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrResellerNotFound
		}
		return err
	}
	if reseller.Status != ResellerStatusActive {
		return ErrResellerForbidden
	}
	var customer ResellerCustomer
	err := db.Where("reseller_id = ? AND subject = ?", resellerId, ssoSub).Take(&customer).Error
	if err == nil {
		if customer.Status != ResellerCustomerStatusActive {
			return ErrResellerForbidden
		}
		if customer.UserId != userId && userId > 0 {
			_ = db.Model(&customer).Update("user_id", userId).Error
			TriggerResellerRuntimeSync()
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	usePayment := false
	newCustomer := ResellerCustomer{
		ResellerId:         resellerId,
		Subject:            ssoSub,
		UserId:             userId,
		Status:             ResellerCustomerStatusActive,
		UseResellerPayment: &usePayment,
	}
	if createErr := db.Create(&newCustomer).Error; createErr != nil && !isResellerUniqueConstraintError(createErr) {
		return createErr
	}
	TriggerResellerRuntimeSync()
	return nil
}

func GetOrCreateSSOUser(ssoSub string) (*UserSSO, error) {
	userSSO, err := GetUserSSOBySub(ssoSub)
	if err == nil {
		return userSSO, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return GetOrCreateSSOUserForTenant(0, ssoSub)
}
