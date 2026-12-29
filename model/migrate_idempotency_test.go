package model

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type sqlDDLRecorder struct {
	mu         sync.Mutex
	statements []string
}

func (r *sqlDDLRecorder) LogMode(gormlogger.LogLevel) gormlogger.Interface {
	return r
}

func (r *sqlDDLRecorder) Info(context.Context, string, ...any)  {}
func (r *sqlDDLRecorder) Warn(context.Context, string, ...any)  {}
func (r *sqlDDLRecorder) Error(context.Context, string, ...any) {}

func (r *sqlDDLRecorder) Trace(_ context.Context, _ time.Time, fc func() (sql string, rowsAffected int64), _ error) {
	sqlText, _ := fc()
	upper := strings.ToUpper(strings.TrimSpace(sqlText))
	if strings.HasPrefix(upper, "ALTER TABLE") {
		r.mu.Lock()
		r.statements = append(r.statements, sqlText)
		r.mu.Unlock()
	}
}

func expectedMainMigrationModels() []any {
	return []any{
		// Upstream main core & security tables
		&Channel{},
		&Token{},
		&TokenCreateIdempotency{},
		&User{},
		&UserSession{},
		&AuthFlow{},
		&ExternalIdentityClaim{},
		&PasskeyCredential{},
		&Option{},
		&LoginEncryptionKey{},
		&Task{},
		&TaskPlugin{},
		&Model{},
		&Vendor{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&SubscriptionOrder{},
		&SubscriptionPreConsumeRecord{},
		&SystemInstance{},
		&SystemTask{},
		&SystemTaskLock{},
		&CasbinRule{},
		&AuthzRole{},
		&UserAccessToken{},
		// Mozia domain tables
		&VendorFiling{},
		&MoziaWalletBalance{},
		&MoziaWalletTransaction{},
		&MoziaWalletReservation{},
		&MoziaWalletHourlyRollup{},
		&MoziaModelQuotaPolicy{},
		&MoziaUserTaskLimitOverride{},
		&UserSSO{},
		&Reseller{},
		&ResellerDomain{},
		&ResellerMember{},
		&ResellerCustomer{},
		&ResellerInvitation{},
		&ResellerIdentityRoute{},
		&Material{},
		&ResellerAssignmentConflict{},
		&ResellerPriceRule{},
		&ResellerRequestSettlement{},
		&ResellerAccount{},
		&ResellerAccountLedger{},
		&ResellerPricePlan{},
		&ResellerPricePlanItem{},
		&ResellerUsageDaily{},
		&ChannelCostPricing{},
		&MoziaPriceBook{},
		&MoziaPriceBookItem{},
		&MoziaUserPriceBookBinding{},
		&MoziaUserPriceOverride{},
	}
}

func TestMigrateDBIdempotencyAndTableCoverage(t *testing.T) {
	prevDB := DB
	prevLogDB := LOG_DB
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevRedis := common.RedisEnabled
	t.Cleanup(func() {
		DB = prevDB
		LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMainType, prevLogType)
		common.RedisEnabled = prevRedis
	})

	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	dbPath := filepath.Join(t.TempDir(), "migrate-idempotency.db")
	firstDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlDB1, err := firstDB.DB()
	require.NoError(t, err)

	DB = firstDB
	LOG_DB = firstDB
	require.NoError(t, migrateDB())
	require.NoError(t, migrateLOGDB())

	expectedModels := append(expectedMainMigrationModels(), &AuditLog{}, &Log{})
	for _, m := range expectedModels {
		assert.Truef(t, firstDB.Migrator().HasTable(m), "missing table for %T after first migration", m)
	}
	assert.True(t, firstDB.Migrator().HasIndex(&MoziaWalletReservation{}, moziaWalletReservationUnpaidIndex))
	assert.False(t, firstDB.Migrator().HasTable("open_router_model_meta"))
	require.NoError(t, sqlDB1.Close())

	recorder := &sqlDDLRecorder{}
	secondDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: recorder,
	})
	require.NoError(t, err)
	sqlDB2, err := secondDB.DB()
	require.NoError(t, err)
	defer sqlDB2.Close()

	DB = secondDB
	LOG_DB = secondDB
	require.NoError(t, migrateDB())
	require.NoError(t, migrateLOGDB())

	recorder.mu.Lock()
	alterStatements := append([]string(nil), recorder.statements...)
	recorder.mu.Unlock()
	assert.Empty(t, alterStatements, "second-boot migration must not emit unexpected ALTER TABLE statements")

	// Verify SQLite in-place upgrade from legacy single-column unique indexes + MigrateMoziaResellerV2 idempotency.
	upgradePath := filepath.Join(t.TempDir(), "migrate-sqlite-upgrade.db")
	upDB, err := gorm.Open(sqlite.Open(upgradePath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlUp, err := upDB.DB()
	require.NoError(t, err)
	defer sqlUp.Close()

	require.NoError(t, upDB.Exec("CREATE TABLE `user_ssos` (`id` integer PRIMARY KEY AUTOINCREMENT, `sso_sub` varchar(255) NOT NULL, `user_id` integer NOT NULL)").Error)
	require.NoError(t, upDB.Exec("CREATE UNIQUE INDEX `idx_user_ssos_sso_sub` ON `user_ssos`(`sso_sub`)").Error)
	require.NoError(t, upDB.Exec("CREATE TABLE `reseller_customers` (`id` integer PRIMARY KEY AUTOINCREMENT, `reseller_id` integer NOT NULL, `subject` varchar(255) NOT NULL, `status` varchar(16) NOT NULL, `subagent_member_id` integer, `subagent_assigned_at` integer NOT NULL DEFAULT 0, `created_at` integer, `updated_at` integer)").Error)
	require.NoError(t, upDB.Exec("CREATE UNIQUE INDEX `idx_reseller_customers_subject` ON `reseller_customers`(`subject`)").Error)
	require.NoError(t, upDB.AutoMigrate(&User{}, &MoziaWalletBalance{}, &Reseller{}, &ResellerMember{}, &ResellerRequestSettlement{}, &Option{}))
	u1 := User{Username: "sq_up_u1", Password: "p", AffCode: "SQUP1", Status: common.UserStatusEnabled, Quota: 50000}
	require.NoError(t, upDB.Create(&u1).Error)
	require.NoError(t, upDB.Create(&MoziaWalletBalance{UserId: u1.Id, Source: MoziaWalletSourcePaid, Balance: 50000}).Error)
	r1 := Reseller{Name: "SQLite R1", Status: ResellerStatusActive}
	r2 := Reseller{Name: "SQLite R2", Status: ResellerStatusActive}
	require.NoError(t, upDB.Create(&r1).Error)
	require.NoError(t, upDB.Create(&r2).Error)
	require.NoError(t, upDB.Exec("INSERT INTO `user_ssos` (`sso_sub`, `user_id`) VALUES (?, ?)", "sq-shared-sub", u1.Id).Error)
	require.NoError(t, upDB.Exec("INSERT INTO `reseller_customers` (`reseller_id`, `subject`, `status`) VALUES (?, ?, ?)", r1.Id, "sq-shared-sub", ResellerCustomerStatusActive).Error)

	DB = upDB
	LOG_DB = upDB
	require.NoError(t, migrateDB())
	legacyPlan := ResellerPricePlan{
		ResellerId:       r1.Id,
		Code:             "legacy_fold_plan",
		Name:             "Legacy 9.5 Plan",
		DefaultMode:      ResellerPriceModeOfficialDiscount,
		DefaultFactorPPM: 9_500_000,
		Enabled:          true,
	}
	require.NoError(t, DB.Create(&legacyPlan).Error)
	legacyRule := ResellerPriceRule{
		ResellerId:    r1.Id,
		Kind:          ResellerPriceRuleKindRetail,
		ModelName:     "deepseek-v3",
		CustomerId:    1,
		MultiplierPPM: 7_000_000,
		Version:       1,
		Enabled:       true,
		EffectiveAt:   1700000000,
		CreatedBy:     "legacy-ui",
	}
	require.NoError(t, DB.Create(&legacyRule).Error)
	require.NoError(t, MigrateMoziaResellerV2())
	require.NoError(t, MigrateMoziaResellerV2())

	var migratedPlan ResellerPricePlan
	require.NoError(t, DB.First(&migratedPlan, legacyPlan.Id).Error)
	assert.Equal(t, int64(950_000), migratedPlan.DefaultFactorPPM)
	var migratedRule ResellerPriceRule
	require.NoError(t, DB.First(&migratedRule, legacyRule.Id).Error)
	assert.Equal(t, int64(700_000), migratedRule.MultiplierPPM)

	sso0, err := GetOrCreateSSOUserForTenant(0, "sq-shared-sub")
	require.NoError(t, err)
	sso2, err := GetOrCreateSSOUserForTenant(r2.Id, "sq-shared-sub")
	require.NoError(t, err)
	assert.NotEqual(t, u1.Id, sso0.UserId)
	assert.NotEqual(t, u1.Id, sso2.UserId)
	assert.NotEqual(t, sso0.UserId, sso2.UserId)
}

func TestExternalDatabaseMigrationAndUpgrade(t *testing.T) {
	freshDSN := strings.TrimSpace(os.Getenv("TEST_MIGRATE_FRESH_DSN"))
	if freshDSN == "" {
		t.Skip("TEST_MIGRATE_FRESH_DSN not set; skipping external PostgreSQL/MySQL migration verification")
	}
	logDSN := strings.TrimSpace(os.Getenv("TEST_MIGRATE_LOG_DSN"))
	upgradeDSN := strings.TrimSpace(os.Getenv("TEST_MIGRATE_UPGRADE_DSN"))
	legacy32BitDSN := strings.TrimSpace(os.Getenv("TEST_MIGRATE_32BIT_DSN"))

	prevDB := DB
	prevLogDB := LOG_DB
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevRedis := common.RedisEnabled
	prevMaster := common.IsMasterNode
	t.Cleanup(func() {
		DB = prevDB
		LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMainType, prevLogType)
		common.RedisEnabled = prevRedis
		common.IsMasterNode = prevMaster
	})

	common.RedisEnabled = false
	common.IsMasterNode = true

	t.Run("fresh_install_and_second_boot_idempotency", func(t *testing.T) {
		t.Setenv("SQL_DSN", freshDSN)
		t.Setenv("LOG_SQL_DSN", logDSN)

		require.NoError(t, InitDB())
		sqlMain, err := DB.DB()
		require.NoError(t, err)
		defer sqlMain.Close()

		require.NoError(t, InitLogDB())
		if LOG_DB != DB {
			sqlLog, err := LOG_DB.DB()
			require.NoError(t, err)
			defer sqlLog.Close()
		}

		for _, m := range expectedMainMigrationModels() {
			assert.Truef(t, DB.Migrator().HasTable(m), "missing table for %T in main DB", m)
		}
		assert.True(t, DB.Migrator().HasIndex(&MoziaWalletReservation{}, moziaWalletReservationUnpaidIndex))
		assert.False(t, DB.Migrator().HasTable("open_router_model_meta"))
		assert.True(t, LOG_DB.Migrator().HasTable(&AuditLog{}))
		assert.True(t, LOG_DB.Migrator().HasTable(&Log{}))

		var retireOpt Option
		require.NoError(t, DB.Where(commonKeyCol+" = ?", legacyAccessTokenRetireAtKey).First(&retireOpt).Error)
		require.NotEmpty(t, retireOpt.Value)

		recorder := &sqlDDLRecorder{}
		DB = DB.Session(&gorm.Session{Logger: recorder})
		LOG_DB = LOG_DB.Session(&gorm.Session{Logger: recorder})
		require.NoError(t, migrateDB())
		require.NoError(t, migrateLOGDB())

		var retireOptAfter Option
		require.NoError(t, DB.Where(commonKeyCol+" = ?", legacyAccessTokenRetireAtKey).First(&retireOptAfter).Error)
		assert.Equal(t, retireOpt.Value, retireOptAfter.Value)

		recorder.mu.Lock()
		alterStatements := append([]string(nil), recorder.statements...)
		recorder.mu.Unlock()
		assert.Empty(t, alterStatements, "second-boot migration emitted unexpected ALTER TABLE statements")

		// Verify wallet read/write hot path (LEFT JOIN view, unpaid_quota > 0 filter,
		// and FOR UPDATE batch balance locking) on the real database dialect.
		require.NoError(t, DB.Create(&User{
			Username: "wallet_3db_user",
			Password: "hashed",
			AffCode:  "W3DB01",
			Status:   common.UserStatusEnabled,
		}).Error)
		var walletUser User
		require.NoError(t, DB.Where("username = ?", "wallet_3db_user").First(&walletUser).Error)
		require.NoError(t, GrantMoziaWalletQuota(MoziaWalletGrantInput{
			UserId:        walletUser.Id,
			Source:        MoziaWalletSourcePaid,
			Amount:        500,
			EventType:     MoziaWalletEventTopUp,
			ReferenceType: "test",
			ReferenceId:   "3db-paid-500",
		}))
		view, err := GetMoziaWalletView(walletUser.Id)
		require.NoError(t, err)
		assert.Equal(t, 500, view.Sources[MoziaWalletSourcePaid])
		assert.Equal(t, 500, view.Total)
		require.NoError(t, ReserveMoziaWalletQuota("req-3db-hot-1", walletUser.Id, "gpt-4o-mini", 300))
		require.NoError(t, SettleMoziaWalletReservation("req-3db-hot-1", walletUser.Id, "gpt-4o-mini", 600))
		viewAfterArrears, err := GetMoziaWalletView(walletUser.Id)
		require.NoError(t, err)
		assert.Equal(t, 100, viewAfterArrears.Arrears)
		assert.Equal(t, -100, viewAfterArrears.Total)
		require.NoError(t, RefundMoziaWalletReservation("req-3db-hot-1", walletUser.Id))
		viewAfterRefund, err := GetMoziaWalletView(walletUser.Id)
		require.NoError(t, err)
		assert.Equal(t, 0, viewAfterRefund.Arrears)
		assert.Equal(t, 500, viewAfterRefund.Total)

		// Verify P3 wallet hourly rollup + atomic compaction (insert AND OnConflict update)
		// across real PostgreSQL/MySQL dialects.
		oldHour := int64(1700002800) // exact hour boundary
		require.NoError(t, ReserveMoziaWalletQuota("req-3db-compact-1", walletUser.Id, "gpt-4o-mini", 120))
		require.NoError(t, SettleMoziaWalletReservation("req-3db-compact-1", walletUser.Id, "gpt-4o-mini", 100))
		require.NoError(t, ReserveMoziaWalletQuota("req-3db-compact-2", walletUser.Id, "gpt-4o-mini", 60))
		require.NoError(t, SettleMoziaWalletReservation("req-3db-compact-2", walletUser.Id, "gpt-4o-mini", 60))
		require.NoError(t, DB.Model(&MoziaWalletReservation{}).
			Where("request_id IN ?", []string{"req-3db-compact-1", "req-3db-compact-2"}).
			Update("created_time", oldHour+10).Error)
		require.NoError(t, DB.Model(&MoziaWalletTransaction{}).
			Where("request_id IN ?", []string{"req-3db-compact-1", "req-3db-compact-2"}).
			Update("created_time", oldHour+10).Error)

		consBefore, err := GetMoziaWalletConsumption(walletUser.Id, oldHour, oldHour+3599)
		require.NoError(t, err)
		assert.Equal(t, 160, consBefore.Total)
		repBefore, err := GetMoziaConsumptionReport(oldHour, oldHour+3600)
		require.NoError(t, err)

		// BatchSize=1 forces the second row in the same hour to execute the OnConflict UPDATE branch.
		summary, err := CompactMoziaWalletHistory(context.Background(), MoziaWalletCompactionOptions{
			CutoffTime:    oldHour + 3600,
			BatchSize:     1,
			MaxRowsPerRun: 100,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(2), summary.ReservationsCompacted)
		assert.Equal(t, int64(3), summary.TransactionsCompacted) // 2 consumes + 1 settle refund

		consAfter, err := GetMoziaWalletConsumption(walletUser.Id, oldHour, oldHour+3599)
		require.NoError(t, err)
		assert.Equal(t, consBefore.Total, consAfter.Total)
		assert.Equal(t, consBefore.Sources, consAfter.Sources)
		repAfter, err := GetMoziaConsumptionReport(oldHour, oldHour+3600)
		require.NoError(t, err)
		assert.ElementsMatch(t, repBefore, repAfter)

		// Verify PriceBook & UserPriceOverride CRUD, unique indexes, and lockForUpdate on real DB dialect.
		defBook, err := EnsurePlatformDefaultPriceBook(DB)
		require.NoError(t, err)
		assert.Equal(t, MoziaPlatformDefaultPriceBookCode, defBook.Code)
		assert.True(t, defBook.IsDefault)

		kaBook, err := CreateMoziaPriceBook(MoziaPriceBook{
			Code:                    "ka_3db_test",
			Name:                    "KA 3DB Test",
			DefaultOfficialDiscount: 0.75,
			Enabled:                 true,
		})
		require.NoError(t, err)
		_, dupErr := CreateMoziaPriceBook(MoziaPriceBook{
			Code:                    "ka_3db_test",
			Name:                    "Duplicate",
			DefaultOfficialDiscount: 0.8,
			Enabled:                 true,
		})
		assert.ErrorIs(t, dupErr, ErrMoziaPriceBookCodeConflict)

		_, err = UpsertMoziaPriceBookItem(kaBook.Id, MoziaPriceBookItem{
			ModelName:        "deepseek-v3",
			Mode:             MoziaPriceBookItemModeOfficialDiscount,
			OfficialDiscount: 0.65,
		})
		require.NoError(t, err)
		_, err = UpsertMoziaPriceBookItem(kaBook.Id, MoziaPriceBookItem{
			GroupName:        "aws_bedrock",
			ModelName:        MoziaPriceBookWildcardModel,
			Mode:             MoziaPriceBookItemModeOfficialDiscount,
			OfficialDiscount: 0.64,
		})
		require.NoError(t, err)
		_, err = UpsertMoziaPriceBookItem(kaBook.Id, MoziaPriceBookItem{
			GroupName:        "aws_bedrock",
			ModelName:        "deepseek-v3",
			Mode:             MoziaPriceBookItemModeOfficialDiscount,
			OfficialDiscount: 0.70,
		})
		require.NoError(t, err)
		assert.True(t, DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item_group"))
		assert.True(t, DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override_group"))
		dupGroupItemErr := DB.Create(&MoziaPriceBookItem{
			PriceBookId:      kaBook.Id,
			GroupName:        "aws_bedrock",
			ModelName:        "deepseek-v3",
			Mode:             MoziaPriceBookItemModeOfficialDiscount,
			OfficialDiscount: 0.72,
		}).Error
		assert.Error(t, dupGroupItemErr, "duplicate (price_book_id, group_name, model_name) must fail unique constraint")

		clonedBook, err := CloneMoziaPriceBook(kaBook.Id, MoziaPriceBook{
			Code:                    "ka_3db_clone",
			Name:                    "KA 3DB Clone",
			DefaultOfficialDiscount: 0.80,
			Enabled:                 true,
		})
		require.NoError(t, err)
		assert.Len(t, clonedBook.Items, 3)

		_, err = UpsertMoziaUserPriceBookBinding(walletUser.Id, kaBook.Id, "3DB KA")
		require.NoError(t, err)
		// Verify 4-level precedence before user override:
		// P1 (aws_bedrock, deepseek-v3)=0.70 > P2 (aws_bedrock, *)=0.64 > P3 ("", deepseek-v3)=0.65 > P4 default=0.75
		assert.InDelta(t, 0.70, ResolveMoziaCustomerPricingForGroup(walletUser.Id, "aws_bedrock", "deepseek-v3", "deepseek-v3").OfficialFactor, 1e-9)
		assert.InDelta(t, 0.64, ResolveMoziaCustomerPricingForGroup(walletUser.Id, "aws_bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
		assert.InDelta(t, 0.65, ResolveMoziaCustomerPricingForGroup(walletUser.Id, "default", "deepseek-v3", "deepseek-v3").OfficialFactor, 1e-9)
		assert.InDelta(t, 0.75, ResolveMoziaCustomerPricingForGroup(walletUser.Id, "default", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)

		_, err = UpsertMoziaUserPriceOverride(MoziaUserPriceOverride{
			UserId:           walletUser.Id,
			ModelName:        "deepseek-v3",
			Source:           "scenario_pack",
			OfficialDiscount: 0.5,
		})
		require.NoError(t, err)
		_, err = UpsertMoziaUserPriceOverride(MoziaUserPriceOverride{
			UserId:           walletUser.Id,
			GroupName:        "aws_bedrock",
			ModelName:        "deepseek-v3",
			Source:           "scenario_pack",
			OfficialDiscount: 0.45,
		})
		require.NoError(t, err)
		resolved := ResolveMoziaCustomerPricing(walletUser.Id, "deepseek-v3", "deepseek-v3")
		assert.InDelta(t, 0.5, resolved.OfficialFactor, 1e-9)
		resolvedAws := ResolveMoziaCustomerPricingForGroup(walletUser.Id, "aws_bedrock", "deepseek-v3", "deepseek-v3")
		assert.InDelta(t, 0.45, resolvedAws.OfficialFactor, 1e-9)

		// Verify Phase 2.1 Dual-Ledger ResellerAccount, ResellerPricePlan, multi-tenant UserSSO,
		// and ResellerUsageDaily (both seed INSERT and OnConflict/UPDATE paths) on real DB dialect.
		r3db := Reseller{Name: "3DB Wholesale Agency", Status: ResellerStatusActive}
		require.NoError(t, DB.Create(&r3db).Error)
		discount75 := int64(750_000)
		credit500 := int64(500)
		_, err = UpdateResellerAccountPolicy(UpdateResellerAccountPolicyParams{
			ResellerId:                          r3db.Id,
			DefaultWholesaleOfficialDiscountPPM: &discount75,
			CreditLimitQuota:                    &credit500,
			Operator:                            "3db-test",
		})
		require.NoError(t, err)
		_, _, appliedTopup, err := AdjustResellerWholesaleBalance(ResellerAccountAdjustParams{
			ResellerId:     r3db.Id,
			DeltaQuota:     1000,
			IdempotencyKey: "3db-reseller-topup-1",
			Operator:       "3db-test",
		})
		require.NoError(t, err)
		assert.True(t, appliedTopup)

		officialSSO, err := GetOrCreateSSOUserForTenant(0, "3db-shared-oidc-sub")
		require.NoError(t, err)
		tenantSSO, err := GetOrCreateSSOUserForTenant(r3db.Id, "3db-shared-oidc-sub")
		require.NoError(t, err)
		assert.NotEqual(t, officialSSO.UserId, tenantSSO.UserId)

		var cust3db ResellerCustomer
		require.NoError(t, DB.Where("reseller_id = ? AND subject = ?", r3db.Id, "3db-shared-oidc-sub").First(&cust3db).Error)
		plan3db, err := CreateResellerPricePlan(SaveResellerPricePlanParams{
			ResellerId:    r3db.Id,
			Code:          "markup_3db",
			Name:          "3DB Cost Plus",
			DefaultMode:   ResellerPriceModeWholesaleMarkup,
			DefaultFactor: "1.2",
		})
		require.NoError(t, err)
		_, err = AssignResellerCustomerPricePlan(r3db.Id, cust3db.Id, plan3db.Id, false)
		require.NoError(t, err)

		for idx, reqID := range []string{"req-3db-reseller-1", "req-3db-reseller-2"} {
			_, _, prepErr := PrepareResellerRequestSettlement(&ResellerRequestSettlement{
				RequestId:               reqID,
				ResellerId:              r3db.Id,
				CustomerId:              cust3db.Id,
				UserId:                  tenantSSO.UserId,
				PricePlanId:             plan3db.Id,
				ModelName:               "deepseek-v3",
				WholesaleMultiplierPPM:  750_000,
				RetailMultiplierPPM:     900_000,
				EstimatedBaseQuota:      400,
				EstimatedWholesaleQuota: 300,
				EstimatedCustomerQuota:  360,
			})
			require.NoError(t, prepErr)
			require.NoError(t, BeginResellerSettlementWithDetails(reqID, 400, 360, 300, "", ResellerSettlementDetails{
				PromptTokens:     int64(100 * (idx + 1)),
				CompletionTokens: int64(50 * (idx + 1)),
				TotalTokens:      int64(150 * (idx + 1)),
				FundingSource:    "wallet",
			}))
			require.NoError(t, CompleteResellerSettlement(reqID))
		}
		acctAfter2, err := GetResellerAccountView(r3db.Id)
		require.NoError(t, err)
		assert.Equal(t, int64(400), acctAfter2.WholesaleBalanceQuota)
		assert.Equal(t, int64(0), acctAfter2.ReservedWholesaleQuota)
		assert.Equal(t, int64(600), acctAfter2.TotalConsumedQuota)

		usage3db, err := ListResellerUsage(r3db.Id, nil, nil, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, int64(2), usage3db.Summary.RequestCount)
		assert.Equal(t, int64(300), usage3db.Summary.PromptTokens)
		assert.Equal(t, int64(150), usage3db.Summary.CompletionTokens)
		assert.Equal(t, int64(450), usage3db.Summary.TotalTokens)
		assert.Equal(t, int64(720), usage3db.Summary.CustomerQuota)
		assert.Equal(t, int64(600), usage3db.Summary.WholesaleQuota)
	})

	if upgradeDSN != "" {
		t.Run("in_place_upgrade_from_pre_main_mozia_schema", func(t *testing.T) {
			t.Setenv("SQL_DSN", upgradeDSN)
			t.Setenv("LOG_SQL_DSN", "")

			seedDB, dbType, err := chooseDB("SQL_DSN", false)
			require.NoError(t, err)
			sqlSeed, err := seedDB.DB()
			require.NoError(t, err)
			defer sqlSeed.Close()

			common.SetDatabaseTypes(dbType, dbType)
			initCol()
			if dbType == common.DatabaseTypePostgreSQL {
				require.NoError(t, seedDB.Exec(`CREATE TABLE users (
					id BIGSERIAL PRIMARY KEY,
					username VARCHAR(20) NOT NULL UNIQUE,
					password VARCHAR(255) NOT NULL DEFAULT '',
					display_name VARCHAR(20) DEFAULT '',
					role BIGINT DEFAULT 1,
					status BIGINT DEFAULT 1,
					email VARCHAR(50) DEFAULT '',
					"group" VARCHAR(64) DEFAULT 'default',
					quota BIGINT DEFAULT 0,
					used_quota BIGINT DEFAULT 0,
					request_count BIGINT DEFAULT 0,
					aff_code VARCHAR(32) UNIQUE,
					aff_count BIGINT DEFAULT 0,
					aff_quota BIGINT DEFAULT 0,
					aff_history BIGINT DEFAULT 0
				)`).Error)
				require.NoError(t, seedDB.Exec(`CREATE TABLE tokens (
					id BIGSERIAL PRIMARY KEY,
					user_id BIGINT NOT NULL,
					key CHAR(48) NOT NULL UNIQUE,
					status BIGINT DEFAULT 1,
					name VARCHAR(255) DEFAULT '',
					created_time BIGINT DEFAULT 0,
					accessed_time BIGINT DEFAULT 0,
					expired_time BIGINT DEFAULT -1,
					remain_quota BIGINT DEFAULT 0,
					unlimited_quota BOOLEAN DEFAULT FALSE,
					model_limits_enabled BOOLEAN DEFAULT FALSE,
					model_limits VARCHAR(1024) DEFAULT '',
					used_quota BIGINT DEFAULT 0,
					self_funded BOOLEAN DEFAULT FALSE
				)`).Error)
				require.NoError(t, seedDB.Exec(`CREATE TABLE mozia_wallet_reservations (
					id BIGSERIAL PRIMARY KEY,
					request_id VARCHAR(64) NOT NULL UNIQUE,
					user_id BIGINT NOT NULL,
					model_name VARCHAR(255),
					status VARCHAR(32) NOT NULL,
					pre_consumed_quota INT NOT NULL,
					actual_quota INT NOT NULL,
					gift_quota INT NOT NULL,
					paid_quota INT NOT NULL,
					legacy_quota INT NOT NULL,
					consume_order VARCHAR(32) NOT NULL,
					policy_allowed_source VARCHAR(128),
					created_time BIGINT,
					updated_time BIGINT
				)`).Error)
			} else {
				require.NoError(t, seedDB.Exec("CREATE TABLE `users` ("+
					"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`username` VARCHAR(20) NOT NULL UNIQUE,"+
					"`password` VARCHAR(255) NOT NULL DEFAULT '',"+
					"`display_name` VARCHAR(20) DEFAULT '',"+
					"`role` BIGINT DEFAULT 1,"+
					"`status` BIGINT DEFAULT 1,"+
					"`email` VARCHAR(50) DEFAULT '',"+
					"`group` VARCHAR(64) DEFAULT 'default',"+
					"`quota` BIGINT DEFAULT 0,"+
					"`used_quota` BIGINT DEFAULT 0,"+
					"`request_count` BIGINT DEFAULT 0,"+
					"`aff_code` VARCHAR(32) UNIQUE,"+
					"`aff_count` BIGINT DEFAULT 0,"+
					"`aff_quota` BIGINT DEFAULT 0,"+
					"`aff_history` BIGINT DEFAULT 0"+
					")").Error)
				require.NoError(t, seedDB.Exec("CREATE TABLE `tokens` ("+
					"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`user_id` BIGINT NOT NULL,"+
					"`key` CHAR(48) NOT NULL UNIQUE,"+
					"`status` BIGINT DEFAULT 1,"+
					"`name` VARCHAR(255) DEFAULT '',"+
					"`created_time` BIGINT DEFAULT 0,"+
					"`accessed_time` BIGINT DEFAULT 0,"+
					"`expired_time` BIGINT DEFAULT -1,"+
					"`remain_quota` BIGINT DEFAULT 0,"+
					"`unlimited_quota` TINYINT(1) DEFAULT 0,"+
					"`model_limits_enabled` TINYINT(1) DEFAULT 0,"+
					"`model_limits` VARCHAR(1024) DEFAULT '',"+
					"`used_quota` BIGINT DEFAULT 0,"+
					"`self_funded` TINYINT(1) DEFAULT 0"+
					")").Error)
				require.NoError(t, seedDB.Exec("CREATE TABLE `mozia_wallet_reservations` ("+
					"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`request_id` VARCHAR(64) NOT NULL UNIQUE,"+
					"`user_id` BIGINT NOT NULL,"+
					"`model_name` VARCHAR(255),"+
					"`status` VARCHAR(32) NOT NULL,"+
					"`pre_consumed_quota` INT NOT NULL,"+
					"`actual_quota` INT NOT NULL,"+
					"`gift_quota` INT NOT NULL,"+
					"`paid_quota` INT NOT NULL,"+
					"`legacy_quota` INT NOT NULL,"+
					"`consume_order` VARCHAR(32) NOT NULL,"+
					"`policy_allowed_source` VARCHAR(128),"+
					"`created_time` BIGINT,"+
					"`updated_time` BIGINT"+
					")").Error)
			}

			// Seed pre-V2 user_ssos and reseller_customers with legacy single-column UNIQUE constraints
			// plus a legacy subagent member and JSON-only settled ResellerRequestSettlement.
			if dbType == common.DatabaseTypePostgreSQL {
				require.NoError(t, seedDB.Exec(`CREATE TABLE user_ssos (
					id BIGSERIAL PRIMARY KEY,
					sso_sub VARCHAR(255) NOT NULL UNIQUE,
					user_id BIGINT NOT NULL
				)`).Error)
				require.NoError(t, seedDB.Exec(`CREATE TABLE reseller_customers (
					id BIGSERIAL PRIMARY KEY,
					reseller_id BIGINT NOT NULL,
					subject VARCHAR(255) NOT NULL UNIQUE,
					matrix_name VARCHAR(255) NOT NULL DEFAULT '',
					phone VARCHAR(50) NOT NULL DEFAULT '',
					profile_synced_at BIGINT NOT NULL DEFAULT 0,
					remark VARCHAR(255) NOT NULL DEFAULT '',
					use_reseller_payment BOOLEAN,
					subagent_member_id BIGINT,
					subagent_assigned_at BIGINT NOT NULL DEFAULT 0,
					status VARCHAR(16) NOT NULL,
					created_at BIGINT,
					updated_at BIGINT
				)`).Error)
			} else {
				require.NoError(t, seedDB.Exec("CREATE TABLE `user_ssos` ("+
					"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`sso_sub` VARCHAR(255) NOT NULL UNIQUE,"+
					"`user_id` BIGINT NOT NULL"+
					")").Error)
				require.NoError(t, seedDB.Exec("CREATE TABLE `reseller_customers` ("+
					"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`reseller_id` BIGINT NOT NULL,"+
					"`subject` VARCHAR(255) NOT NULL UNIQUE,"+
					"`matrix_name` VARCHAR(255) NOT NULL DEFAULT '',"+
					"`phone` VARCHAR(50) NOT NULL DEFAULT '',"+
					"`profile_synced_at` BIGINT NOT NULL DEFAULT 0,"+
					"`remark` VARCHAR(255) NOT NULL DEFAULT '',"+
					"`use_reseller_payment` TINYINT(1),"+
					"`subagent_member_id` BIGINT,"+
					"`subagent_assigned_at` BIGINT NOT NULL DEFAULT 0,"+
					"`status` VARCHAR(16) NOT NULL,"+
					"`created_at` BIGINT,"+
					"`updated_at` BIGINT"+
					")").Error)
			}

			// Seed pre-group price book tables matching the previous release's GORM AutoMigrate schema
			// (no group_name column, legacy unique indexes) to verify in-place upgrade drops legacy
			// unique indexes, preserves existing rows, and emits zero ALTER TABLE on second boot.
			type legacyMoziaPriceBook struct {
				Id                      int64   `gorm:"primaryKey;autoIncrement"`
				Code                    string  `gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_price_book_code"`
				Name                    string  `gorm:"type:varchar(191);not null"`
				Kind                    string  `gorm:"type:varchar(32);not null;index"`
				ResellerId              int     `gorm:"not null;index"`
				IsDefault               bool    `gorm:"not null;index"`
				DefaultOfficialDiscount float64 `gorm:"not null"`
				Description             string  `gorm:"type:text;not null"`
				Enabled                 bool    `gorm:"not null"`
				CreatedAt               int64   `gorm:"autoCreateTime"`
				UpdatedAt               int64   `gorm:"autoUpdateTime"`
			}
			type legacyMoziaPriceBookItem struct {
				Id               int64   `gorm:"primaryKey;autoIncrement"`
				PriceBookId      int64   `gorm:"type:bigint;not null;uniqueIndex:uq_mozia_price_book_item,priority:1"`
				ModelName        string  `gorm:"type:varchar(191);not null;uniqueIndex:uq_mozia_price_book_item,priority:2"`
				Mode             string  `gorm:"type:varchar(32);not null"`
				OfficialDiscount float64 `gorm:"not null"`
				Currency         string  `gorm:"type:varchar(8);not null"`
				CustomExpr       string  `gorm:"type:text;not null"`
				Note             string  `gorm:"type:text;not null"`
				CreatedAt        int64   `gorm:"autoCreateTime"`
				UpdatedAt        int64   `gorm:"autoUpdateTime"`
			}
			type legacyMoziaUserPriceOverride struct {
				Id               int64   `gorm:"primaryKey;autoIncrement"`
				UserId           int     `gorm:"not null;index;uniqueIndex:uq_mozia_user_price_override,priority:1"`
				ModelName        string  `gorm:"type:varchar(191);not null;index;uniqueIndex:uq_mozia_user_price_override,priority:2"`
				Source           string  `gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_user_price_override,priority:3"`
				OfficialDiscount float64 `gorm:"not null"`
				ExpiresAt        int64   `gorm:"type:bigint;not null;index"`
				Note             string  `gorm:"type:varchar(512);not null"`
				CreatedAt        int64   `gorm:"autoCreateTime"`
				UpdatedAt        int64   `gorm:"autoUpdateTime"`
			}
			require.NoError(t, seedDB.Table("mozia_price_books").AutoMigrate(&legacyMoziaPriceBook{}))
			require.NoError(t, seedDB.Table("mozia_price_book_items").AutoMigrate(&legacyMoziaPriceBookItem{}))
			require.NoError(t, seedDB.Table("mozia_user_price_overrides").AutoMigrate(&legacyMoziaUserPriceOverride{}))
			require.NoError(t, seedDB.Exec(
				"INSERT INTO mozia_price_books (code, name, kind, reseller_id, is_default, default_official_discount, description, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				MoziaPlatformDefaultPriceBookCode, "Default", MoziaPriceBookKindPlatformDirect, 0, true, 1.0, "", true,
			).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO mozia_price_book_items (price_book_id, model_name, mode, official_discount, currency, custom_expr, note) VALUES (?, ?, ?, ?, ?, ?, ?)",
				1, "claude-opus-4-7", MoziaPriceBookItemModeOfficialDiscount, 0.8, "", "", "",
			).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO mozia_user_price_overrides (user_id, model_name, source, official_discount, expires_at, note) VALUES (?, ?, ?, ?, ?, ?)",
				42, "claude-opus-4-7", "promo", 0.6, 0, "",
			).Error)

			require.NoError(t, seedDB.AutoMigrate(&MoziaWalletBalance{}, &Task{}, &Reseller{}, &ResellerDomain{}, &ResellerMember{}, &ResellerPriceRule{}, &ResellerRequestSettlement{}, &Channel{}, &Option{}))
			require.NoError(t, seedDB.Create(&Option{
				Key: billing_setting.OfficialPricingOptionKey,
				Value: `{
					"kimi-k2.5": {
						"currency": "CNY",
						"billing_expr": "tier(\"base\", p * 4 + c * 16)",
						"source_url": "https://platform.moonshot.cn/docs/pricing",
						"verified_at": "2026-12-08"
					}
				}`,
			}).Error)
			require.NoError(t, seedDB.Create(&Option{
				Key:   billing_setting.BillingModeOptionKey,
				Value: `{"kimi-k2.5":"tiered_expr"}`,
			}).Error)
			require.NoError(t, seedDB.Create(&Option{
				Key:   billing_setting.BillingExprOptionKey,
				Value: `{"kimi-k2.5":"tier(\"base\", p * 3.2 + c * 12.8)"}`,
			}).Error)
			require.NoError(t, seedDB.Create(&Option{
				Key:   retiredUserModelRatioOptionKey,
				Value: `{"1:kimi-k2.5#ka":{"user_id":1,"scope":"model","model":"kimi-k2.5","ratio":0.75,"source":"ka"}}`,
			}).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO users (username, password, quota, used_quota, aff_code) VALUES (?, ?, ?, ?, ?)",
				"mozia_u1", "hashed", 145000, 20000, "AFF001",
			).Error)
			require.NoError(t, seedDB.Create(&MoziaWalletBalance{
				UserId: 1, Source: MoziaWalletSourcePaid, Balance: 100000,
			}).Error)
			require.NoError(t, seedDB.Create(&MoziaWalletBalance{
				UserId: 1, Source: MoziaWalletSourceGift, Balance: 30000,
			}).Error)
			require.NoError(t, seedDB.Create(&MoziaWalletBalance{
				UserId: 1, Source: "legacy", Balance: 15000,
			}).Error)
			require.NoError(t, seedDB.Create(&Channel{
				Name: "legacy-artsapi", Type: 206, Status: 1, Models: "doubao-seedance-1-5-pro", Group: "default",
			}).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO tokens (user_id, "+commonKeyCol+", status, name, remain_quota, self_funded, model_limits) VALUES (?, ?, ?, ?, ?, ?, ?)",
				1, "1234567890abcdef1234567890abcdef1234567890abcdef", 1, "pack-h3", 50000, true, "minimax/minimax-h3-t2va",
			).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO mozia_wallet_reservations (request_id, user_id, model_name, status, pre_consumed_quota, actual_quota, gift_quota, paid_quota, legacy_quota, consume_order) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				"req-legacy-1", 1, "minimax/minimax-h3-t2va", MoziaWalletReservationReserved, 14000, 0, 0, 10000, 4000, MoziaQuotaPolicyConsumePaidFirst,
			).Error)

			seededReseller := Reseller{Name: "Upgrade Agency", Status: ResellerStatusActive}
			require.NoError(t, seedDB.Create(&seededReseller).Error)
			seededReseller2 := Reseller{Name: "Upgrade Agency Two", Status: ResellerStatusActive}
			require.NoError(t, seedDB.Create(&seededReseller2).Error)
			seededSubagent := ResellerMember{
				ResellerId: seededReseller.Id,
				Subject:    "legacy-subagent-sub",
				Name:       "Legacy Subagent",
				Role:       ResellerRoleSubagent,
				Status:     ResellerMemberStatusActive,
			}
			require.NoError(t, seedDB.Create(&seededSubagent).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO user_ssos (sso_sub, user_id) VALUES (?, ?)",
				"legacy-shared-oidc-sub", 1,
			).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO reseller_customers (reseller_id, subject, subagent_member_id, subagent_assigned_at, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
				seededReseller.Id, "legacy-shared-oidc-sub", seededSubagent.Id, 1700000000, ResellerCustomerStatusActive, 1700000000, 1700000000,
			).Error)
			require.NoError(t, seedDB.Create(&ResellerPriceRule{
				ResellerId:    seededReseller.Id,
				Kind:          ResellerPriceRuleKindRetail,
				ModelName:     "kimi-k2.5",
				Version:       1,
				MultiplierPPM: 1_150_000,
				Enabled:       true,
				EffectiveAt:   1700000000,
				CreatedBy:     "legacy-owner",
			}).Error)
			require.NoError(t, seedDB.Exec(
				"INSERT INTO reseller_request_settlements (request_id, reseller_id, customer_id, user_id, model_name, wholesale_rule_id, wholesale_rule_version, wholesale_multiplier_ppm, retail_rule_id, retail_rule_version, retail_multiplier_ppm, estimated_base_quota, estimated_customer_quota, estimated_wholesale_quota, actual_base_quota, actual_customer_quota, actual_wholesale_quota, usage_json, status, created_at, updated_at, settled_at, refunded_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				"reseller-legacy-settled-1", seededReseller.Id, 1, 1, "kimi-k2.5", 0, 0, 800_000, 1, 1, 1_150_000, 1000, 1150, 800, 1000, 1150, 800, `{"prompt_tokens":120,"completion_tokens":80,"total_tokens":200}`, ResellerSettlementStatusSettled, 1700000100, 1700000105, 1700000105, 0,
			).Error)

			require.NoError(t, InitDB())
			sqlUpgraded, err := DB.DB()
			require.NoError(t, err)
			defer sqlUpgraded.Close()
			require.NoError(t, InitLogDB())

			// Verify pre-existing balances, legacy->gift migration, reservation unpaid_quota default, and self-funded token survived
			var upgradedRes MoziaWalletReservation
			require.NoError(t, DB.Where("request_id = ?", "req-legacy-1").First(&upgradedRes).Error)
			assert.Equal(t, 10000, upgradedRes.PaidQuota)
			assert.Equal(t, 4000, upgradedRes.GiftQuota)
			assert.Equal(t, 0, upgradedRes.LegacyQuota)
			assert.Equal(t, 0, upgradedRes.UnpaidQuota)
			assert.True(t, DB.Migrator().HasIndex(&MoziaWalletReservation{}, moziaWalletReservationUnpaidIndex))

			var giftBal MoziaWalletBalance
			require.NoError(t, DB.Where("user_id = ? AND source = ?", 1, MoziaWalletSourceGift).First(&giftBal).Error)
			assert.Equal(t, 45000, giftBal.Balance)

			// Verify gradual legacy task channel migration (206 -> 61 artsapi) and idempotency on real DB
			migRes1, err := MigrateLegacyMoziaTaskPluginChannels(nil, false)
			require.NoError(t, err)
			assert.Equal(t, 1, migRes1.MigratedCount)
			migRes2, err := MigrateLegacyMoziaTaskPluginChannels(nil, false)
			require.NoError(t, err)
			assert.Equal(t, 0, migRes2.MigratedCount)
			var migratedCh Channel
			require.NoError(t, DB.Where("name = ?", "legacy-artsapi").First(&migratedCh).Error)
			assert.Equal(t, 61, migratedCh.Type)
			assert.Equal(t, "artsapi", migratedCh.GetSetting().TaskPluginKey)
			assert.Equal(t, "https://ai.artsapi.com", migratedCh.GetBaseURL())

			var upgradedTok Token
			require.NoError(t, DB.Where("name = ?", "pack-h3").First(&upgradedTok).Error)
			assert.True(t, upgradedTok.SelfFunded)
			assert.EqualValues(t, 50000, upgradedTok.RemainQuota)

			// Verify D35: Task.UpdateWithStatus preserves Mozia settlement correlation fields on real DB
			seededTask := &Task{
				TaskID:   "task_upgrade_d35",
				Platform: "207",
				UserId:   1,
				Status:   TaskStatusInProgress,
				Progress: "10%",
				Data:     json.RawMessage(`{}`),
				PrivateData: TaskPrivateData{
					UpstreamTaskID:              "up-task-1",
					WalletReservationRequestId:  "req-legacy-1",
					ResellerSettlementRequestId: "reseller-req-1",
					BillingSettlementPending:    true,
				},
			}
			require.NoError(t, DB.Create(seededTask).Error)

			seededTask.Progress = "60%"
			seededTask.Status = TaskStatusSuccess
			won, err := seededTask.UpdateWithStatus(TaskStatusInProgress)
			require.NoError(t, err)
			require.True(t, won)

			var reloadedTask Task
			require.NoError(t, DB.First(&reloadedTask, seededTask.ID).Error)
			assert.Equal(t, "req-legacy-1", reloadedTask.PrivateData.WalletReservationRequestId)
			assert.Equal(t, "reseller-req-1", reloadedTask.PrivateData.ResellerSettlementRequestId)
			assert.True(t, reloadedTask.PrivateData.BillingSettlementPending)

			// Verify legacy dual-track model pricing + user_model_ratios migration and double-run idempotency
			savedConfig := map[string]string{}
			require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error {
				savedConfig[k] = v
				return nil
			}))
			origRate := operation_setting.USDExchangeRate
			operation_setting.USDExchangeRate = 1.0
			t.Cleanup(func() {
				operation_setting.USDExchangeRate = origRate
				_ = config.GlobalConfig.LoadFromDB(savedConfig)
			})

			InitOptionMap()
			require.NoError(t, MigrateMoziaPricingFoundation())
			require.NoError(t, MigrateMoziaPricingFoundation())

			var retiredCount int64
			require.NoError(t, DB.Model(&Option{}).Where(commonKeyCol+" = ?", retiredUserModelRatioOptionKey).Count(&retiredCount).Error)
			assert.Zero(t, retiredCount, "retired mozia_setting.user_model_ratios option must be deleted")

			// Old platform price was 0.8x official (3.2/4.0), so platform_default preserved 0.8x,
			// while user 1's old 0.75x ratio migrated to 0.8 * 0.75 = 0.60x official discount.
			unboundResolved := ResolveMoziaCustomerPricing(9999, "kimi-k2.5", "kimi-k2.5")
			assert.InDelta(t, 0.8, unboundResolved.OfficialFactor, 1e-6)
			user1Resolved := ResolveMoziaCustomerPricing(1, "kimi-k2.5", "kimi-k2.5")
			assert.InDelta(t, 0.6, user1Resolved.OfficialFactor, 1e-6)

			// Verify pre-group price book unique indexes were replaced by group-scoped composite indexes,
			// seeded legacy rows survived with empty group_name, and group-scoped rows coexist.
			assert.False(t, DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item"))
			assert.True(t, DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item_group"))
			assert.False(t, DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override"))
			assert.True(t, DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override_group"))

			_, err = UpsertMoziaPriceBookItem(1, MoziaPriceBookItem{
				GroupName:        "aws_bedrock",
				ModelName:        "claude-opus-4-7",
				Mode:             MoziaPriceBookItemModeOfficialDiscount,
				OfficialDiscount: 0.64,
			})
			require.NoError(t, err)
			var upgradedClaudeItemCount int64
			require.NoError(t, DB.Model(&MoziaPriceBookItem{}).Where("price_book_id = ? AND model_name = ?", 1, "claude-opus-4-7").Count(&upgradedClaudeItemCount).Error)
			assert.Equal(t, int64(2), upgradedClaudeItemCount)
			assert.InDelta(t, 0.64, ResolveMoziaCustomerPricingForGroup(9999, "aws_bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
			assert.InDelta(t, 0.80, ResolveMoziaCustomerPricingForGroup(9999, "default", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)

			_, err = UpsertMoziaUserPriceOverride(MoziaUserPriceOverride{
				UserId:           42,
				GroupName:        "aws_bedrock",
				ModelName:        "claude-opus-4-7",
				Source:           "promo",
				OfficialDiscount: 0.55,
			})
			require.NoError(t, err)
			var upgradedClaudeOvCount int64
			require.NoError(t, DB.Model(&MoziaUserPriceOverride{}).Where("user_id = ? AND model_name = ? AND source = ?", 42, "claude-opus-4-7", "promo").Count(&upgradedClaudeOvCount).Error)
			assert.Equal(t, int64(2), upgradedClaudeOvCount)
			assert.InDelta(t, 0.55, ResolveMoziaCustomerPricingForGroup(42, "aws_bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
			assert.InDelta(t, 0.60, ResolveMoziaCustomerPricingForGroup(42, "default", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)

			// Verify second-boot migrateDB() after in-place upgrade is idempotent.
			require.NoError(t, migrateDB())

			// Verify Phase 2.1 Reseller V2 migration, double-run idempotency, subagent retirement,
			// transitional wholesale credit seeding, daily rollup backfill, multi-tenant uniqueness,
			// and legacy 10-fold discount migration (9.5 -> 0.95).
			extLegacyPlan := ResellerPricePlan{
				ResellerId:       seededReseller.Id,
				Code:             "legacy_fold_plan",
				Name:             "Legacy 9.5 Plan",
				DefaultMode:      ResellerPriceModeOfficialDiscount,
				DefaultFactorPPM: 9_500_000,
				Enabled:          true,
			}
			require.NoError(t, DB.Create(&extLegacyPlan).Error)
			extLegacyRule := ResellerPriceRule{
				ResellerId:    seededReseller.Id,
				Kind:          ResellerPriceRuleKindRetail,
				ModelName:     "kimi-k2.5",
				CustomerId:    1,
				MultiplierPPM: 7_000_000,
				Version:       1,
				Enabled:       true,
				EffectiveAt:   1700000000,
				CreatedBy:     "legacy-ui",
			}
			require.NoError(t, DB.Create(&extLegacyRule).Error)
			require.NoError(t, MigrateMoziaResellerV2())
			require.NoError(t, MigrateMoziaResellerV2())

			var extMigratedPlan ResellerPricePlan
			require.NoError(t, DB.First(&extMigratedPlan, extLegacyPlan.Id).Error)
			assert.Equal(t, int64(950_000), extMigratedPlan.DefaultFactorPPM)
			var extMigratedRule ResellerPriceRule
			require.NoError(t, DB.First(&extMigratedRule, extLegacyRule.Id).Error)
			assert.Equal(t, int64(700_000), extMigratedRule.MultiplierPPM)

			var retiredSubagent ResellerMember
			require.NoError(t, DB.First(&retiredSubagent, seededSubagent.Id).Error)
			assert.Equal(t, "disabled", retiredSubagent.Status)

			var upgradedCustomer ResellerCustomer
			require.NoError(t, DB.Where("reseller_id = ? AND subject = ?", seededReseller.Id, "legacy-shared-oidc-sub").First(&upgradedCustomer).Error)
			assert.Equal(t, 1, upgradedCustomer.UserId)
			assert.Nil(t, upgradedCustomer.SubagentMemberId)

			acctView, err := GetResellerAccountView(seededReseller.Id)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, acctView.CreditLimitQuota, int64(145000), "transitional credit line must cover existing customer wallet balance")

			usageReport, err := ListResellerUsage(seededReseller.Id, nil, nil, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), usageReport.Summary.RequestCount)
			assert.Equal(t, int64(120), usageReport.Summary.PromptTokens)
			assert.Equal(t, int64(80), usageReport.Summary.CompletionTokens)
			assert.Equal(t, int64(200), usageReport.Summary.TotalTokens)
			assert.Equal(t, int64(1150), usageReport.Summary.CustomerQuota)
			assert.Equal(t, int64(800), usageReport.Summary.WholesaleQuota)

			// Same OIDC subject can now register an isolated account on both official (reseller_id=0) and another reseller!
			officialTenantSSO, err := GetOrCreateSSOUserForTenant(0, "legacy-shared-oidc-sub")
			require.NoError(t, err)
			secondTenantSSO, err := GetOrCreateSSOUserForTenant(seededReseller2.Id, "legacy-shared-oidc-sub")
			require.NoError(t, err)
			assert.NotEqual(t, 1, officialTenantSSO.UserId)
			assert.NotEqual(t, 1, secondTenantSSO.UserId)
			assert.NotEqual(t, officialTenantSSO.UserId, secondTenantSSO.UserId)

			// Verify second-boot idempotency after upgrade
			recorder := &sqlDDLRecorder{}
			DB = DB.Session(&gorm.Session{Logger: recorder})
			LOG_DB = LOG_DB.Session(&gorm.Session{Logger: recorder})
			require.NoError(t, migrateDB())
			require.NoError(t, migrateLOGDB())

			recorder.mu.Lock()
			alterStatements := append([]string(nil), recorder.statements...)
			recorder.mu.Unlock()
			assert.Empty(t, alterStatements, "second-boot migration after upgrade emitted unexpected ALTER TABLE statements")
		})
	}

	if legacy32BitDSN != "" {
		t.Run("rejects_legacy_32bit_user_quota_schema", func(t *testing.T) {
			t.Setenv("SQL_DSN", legacy32BitDSN)
			t.Setenv("LOG_SQL_DSN", "")

			seedDB, dbType, err := chooseDB("SQL_DSN", false)
			require.NoError(t, err)
			sqlSeed, err := seedDB.DB()
			require.NoError(t, err)
			defer sqlSeed.Close()

			if dbType == common.DatabaseTypePostgreSQL {
				require.NoError(t, seedDB.Exec(`CREATE TABLE users (
					id SERIAL PRIMARY KEY,
					username VARCHAR(20) NOT NULL,
					quota INTEGER DEFAULT 0,
					used_quota BIGINT DEFAULT 0,
					aff_quota BIGINT DEFAULT 0,
					aff_history BIGINT DEFAULT 0
				)`).Error)
			} else {
				require.NoError(t, seedDB.Exec("CREATE TABLE `users` ("+
					"`id` INT NOT NULL AUTO_INCREMENT PRIMARY KEY,"+
					"`username` VARCHAR(20) NOT NULL,"+
					"`quota` INT DEFAULT 0,"+
					"`used_quota` BIGINT DEFAULT 0,"+
					"`aff_quota` BIGINT DEFAULT 0,"+
					"`aff_history` BIGINT DEFAULT 0"+
					")").Error)
			}

			err = InitDB()
			require.Error(t, err)
			assert.ErrorContains(t, err, "32-bit is not supported")
		})
	}
}

func TestMigrateLegacyProductionOfficialPricingItemsAndZeroGroupRatios(t *testing.T) {
	prevDB := DB
	prevLogDB := LOG_DB
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevRedis := common.RedisEnabled
	prevKeyCol := commonKeyCol
	prevGroupCol := commonGroupCol
	t.Cleanup(func() {
		DB = prevDB
		LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMainType, prevLogType)
		common.RedisEnabled = prevRedis
		commonKeyCol = prevKeyCol
		commonGroupCol = prevGroupCol
	})

	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	commonKeyCol = "`key`"
	commonGroupCol = "`group`"

	dbPath := filepath.Join(t.TempDir(), "prod-items-upgrade.db")
	testDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := testDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	DB = testDB
	LOG_DB = testDB
	require.NoError(t, migrateDB())
	require.NoError(t, migrateLOGDB())

	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error {
		savedConfig[k] = v
		return nil
	}))
	origRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 1.0
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = origRate
		_ = config.GlobalConfig.LoadFromDB(savedConfig)
	})

	// Remove migration flags created by fresh InitDB so we can exercise the legacy production upgrade path.
	require.NoError(t, DB.Where(commonKeyCol+" IN ?", []string{
		MoziaPricingFoundationMigratedOptionKey,
		MoziaResellerV2MigratedOptionKey,
	}).Delete(&Option{}).Error)

	seedOptions := map[string]string{
		"USDExchangeRate": "1",
		"billing_setting.official_pricing": `{
			"moonshotai/kimi-k3":{"currency":"CNY","source_url":"https://platform.kimi.com/docs/pricing/chat-k3","verified_at":"2026-08-31","items":{"token:input":20,"token:cache_read":2,"token:output":100}},
			"deepseek/deepseek-v4.1-flash-1017":{"currency":"CNY","source_url":"https://api-docs.deepseek.com/zh-cn/quick_start/pricing/","verified_at":"2026-11-11","items":{"token:input:time_tier=0":2,"token:output:time_tier=0":8,"token:cache_read:time_tier=0":0.04,"token:input:time_tier=1":1,"token:output:time_tier=1":4,"token:cache_read:time_tier=1":0.02}},
			"minimax/minimax-h3-fl2va":{"currency":"CNY","source_url":"https://platform.minimax.io/subscribe/token-plan","verified_at":"2026-08-31","items":{"task:second":0.5}},
			"doubao/seedance-2.5-pro-1080p":{"currency":"CNY","source_url":"https://www.volcengine.com/product/doubao","verified_at":"2026-08-31","items":{"token:input:reference_video=false":77,"token:output:reference_video=false":77,"token:input:reference_video=true":46,"token:output:reference_video=true":46}},
			"wan-ai/wan3.0-video":{"currency":"CNY","source_url":"https://help.aliyun.com/zh/model-studio/wan3-0-video","verified_at":"2026-08-31","items":{"task:second:resolution=480p":0.3,"task:second:resolution=720p":0.6,"task:second:resolution=1080p":1.2}}
		}`,
		"ModelRatio":       `{"moonshotai/kimi-k3":5.5}`,
		"CompletionRatio":  `{"moonshotai/kimi-k3":5}`,
		"CacheRatio":       `{"moonshotai/kimi-k3":0.1}`,
		"CreateCacheRatio": `{"moonshotai/kimi-k3":1}`,
		"billing_setting.billing_mode": `{
			"deepseek/deepseek-v4.1-flash-1017":"tiered_expr",
			"minimax/minimax-h3-fl2va":"tiered_expr",
			"doubao/seedance-2.5-pro-1080p":"tiered_expr",
			"wan-ai/wan3.0-video":"tiered_expr"
		}`,
		"billing_setting.billing_expr": `{
			"deepseek/deepseek-v4.1-flash-1017":"(weekday(\"Asia/Shanghai\") >= 1 && weekday(\"Asia/Shanghai\") <= 5 && ((hour(\"Asia/Shanghai\") >= 9 && hour(\"Asia/Shanghai\") < 12) || (hour(\"Asia/Shanghai\") >= 14 && hour(\"Asia/Shanghai\") < 18))) ? tier(\"peak\", p * 1 + c * 4 + cr * 0.02) : tier(\"off_peak\", p * 0.5 + c * 2 + cr * 0.01)",
			"minimax/minimax-h3-fl2va":"tier(\"base\", ceil(u(\"seconds\")) * 0.1)",
			"doubao/seedance-2.5-pro-1080p":"u(\"video_input\") == \"video\" ? tier(\"ref_video\", u(\"completion_tokens\") * 46 / 1000000) : tier(\"standard\", u(\"completion_tokens\") * 77 / 1000000)",
			"wan-ai/wan3.0-video":"u(\"resolution\") == \"1080p\" ? tier(\"1080p\", ceil(u(\"seconds\")) * 0.84) : (u(\"resolution\") == \"480p\" ? tier(\"480p\", ceil(u(\"seconds\")) * 0.21) : tier(\"720p\", ceil(u(\"seconds\")) * 0.42))"
		}`,
		"GroupGroupRatio": `{"zeo_tts_trial":{"tts_test":0,"tts_test_b":0},"vip":{"default":0.8}}`,
		"mozia_setting.user_model_ratios": `{
			"42:moonshotai/kimi-k3":{"user_id":42,"scope":"model","model":"moonshotai/kimi-k3","ratio":0.8181818181818182},
			"77:minimax/minimax-h3-fl2va":{"user_id":77,"scope":"model","model":"minimax/minimax-h3-fl2va","ratio":0.66}
		}`,
	}
	for k, v := range seedOptions {
		require.NoError(t, saveOptionTx(DB, k, v))
	}

	reseller := Reseller{Name: "Prod Upgrade Agency", Status: ResellerStatusActive}
	require.NoError(t, DB.Create(&reseller).Error)
	rule := ResellerPriceRule{
		ResellerId:    reseller.Id,
		Kind:          ResellerPriceRuleKindWholesale,
		ModelName:     "moonshotai/kimi-k3",
		CustomerId:    0,
		Version:       1,
		MultiplierPPM: 909_091,
		Enabled:       true,
		EffectiveAt:   1000,
		CreatedBy:     "platform",
		CreatedAt:     1000,
	}
	require.NoError(t, DB.Create(&rule).Error)

	// Seed a settled row with SkipHooks to mimic pre-V2 rows whose token columns & daily rollups were not yet populated.
	require.NoError(t, DB.Session(&gorm.Session{SkipHooks: true}).Create(&ResellerRequestSettlement{
		RequestId:              "prod-settle-1",
		ResellerId:             reseller.Id,
		CustomerId:             10,
		UserId:                 42,
		ModelName:              "deepseek/deepseek-v4-flash",
		Status:                 ResellerSettlementStatusSettled,
		WholesaleMultiplierPPM: 500000,
		RetailMultiplierPPM:    700000,
		ActualCustomerQuota:    1400,
		ActualWholesaleQuota:   1000,
		UpstreamCostQuota:      600,
		UsageJSON:              `{"prompt_tokens":255531,"completion_tokens":946,"total_tokens":256477,"prompt_cache_hit_tokens":255104,"prompt_tokens_details":{"cached_tokens":255104}}`,
		CreatedAt:              1789000000,
		UpdatedAt:              1789000000,
	}).Error)

	InitOptionMap()
	require.NoError(t, MigrateMoziaPricingFoundation())
	require.NoError(t, MigrateMoziaResellerV2())

	// 1. All 5 OfficialPricing models now carry non-empty valid BillingExpr.
	for _, m := range []string{
		"moonshotai/kimi-k3",
		"deepseek/deepseek-v4.1-flash-1017",
		"minimax/minimax-h3-fl2va",
		"doubao/seedance-2.5-pro-1080p",
		"wan-ai/wan3.0-video",
	} {
		off, ok := billing_setting.GetOfficialPricing(m)
		require.True(t, ok, "expected official pricing for %s", m)
		assert.NotEmpty(t, off.BillingExpr, "expected migrated billing_expr for %s", m)
	}

	// 2. Direct customer platform_default discounts & user overrides match pre-migration exact charges.
	assert.InDelta(t, 0.55, ResolveMoziaCustomerPricing(999, "moonshotai/kimi-k3", "moonshotai/kimi-k3").OfficialFactor, 1e-6)
	assert.InDelta(t, 0.45, ResolveMoziaCustomerPricing(42, "moonshotai/kimi-k3", "moonshotai/kimi-k3").OfficialFactor, 1e-6)
	assert.InDelta(t, 0.50, ResolveMoziaCustomerPricing(999, "deepseek/deepseek-v4.1-flash-1017", "deepseek/deepseek-v4.1-flash-1017").OfficialFactor, 1e-6)
	assert.InDelta(t, 0.20, ResolveMoziaCustomerPricing(999, "minimax/minimax-h3-fl2va", "minimax/minimax-h3-fl2va").OfficialFactor, 1e-6)
	assert.InDelta(t, 0.132, ResolveMoziaCustomerPricing(77, "minimax/minimax-h3-fl2va", "minimax/minimax-h3-fl2va").OfficialFactor, 1e-6)
	assert.InDelta(t, 0.70, ResolveMoziaCustomerPricing(999, "wan-ai/wan3.0-video", "wan-ai/wan3.0-video").OfficialFactor, 1e-6)
	assert.InDelta(t, 1.00, ResolveMoziaCustomerPricing(999, "doubao/seedance-2.5-pro-1080p", "doubao/seedance-2.5-pro-1080p").OfficialFactor, 1e-6)

	// 3. Reseller rule 909,091 * 0.55 rescaled cleanly to 500,000 PPM (5折 of official ¥20 = ¥10).
	var upgradedRule ResellerPriceRule
	require.NoError(t, DB.First(&upgradedRule, rule.Id).Error)
	assert.Equal(t, int64(500_000), upgradedRule.MultiplierPPM)

	// 4. Zero-billing GroupGroupRatio preserved while positive discount stripped.
	var ggrOpt Option
	require.NoError(t, DB.Where(commonKeyCol+" = ?", "GroupGroupRatio").First(&ggrOpt).Error)
	assert.JSONEq(t, `{"zeo_tts_trial":{"tts_test":0,"tts_test_b":0}}`, ggrOpt.Value)
	ggrVal, hasGGR := ratio_setting.GetGroupGroupRatio("zeo_tts_trial", "tts_test")
	assert.True(t, hasGGR)
	assert.Zero(t, ggrVal)

	// 5. Daily rollup extracted nested prompt_tokens_details.cached_tokens accurately.
	usageRes, err := ListResellerUsage(reseller.Id, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(255531), usageRes.Summary.PromptTokens)
	assert.Equal(t, int64(255104), usageRes.Summary.CachedTokens)
}

func TestEnsureMoziaPriceBookGroupIndexesUpgradeAndIdempotency(t *testing.T) {
	prevDB := DB
	prevLogDB := LOG_DB
	prevRedis := common.RedisEnabled
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevSnap := SetMoziaPriceBookSnapshotForTest(nil)
	t.Cleanup(func() {
		SetMoziaPriceBookSnapshotForTest(prevSnap)
		DB = prevDB
		LOG_DB = prevLogDB
		common.RedisEnabled = prevRedis
		common.SetDatabaseTypes(prevMainType, prevLogType)
	})

	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	dbPath := filepath.Join(t.TempDir(), "pricebook-group-upgrade.db")
	testDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := testDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	DB = testDB
	LOG_DB = testDB

	// Simulate pre-group-dimension schema where unique indexes lacked group_name.
	require.NoError(t, DB.Exec(`CREATE TABLE mozia_price_books (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		code VARCHAR(128) NOT NULL,
		name VARCHAR(191) NOT NULL,
		kind VARCHAR(32) NOT NULL,
		reseller_id INTEGER NOT NULL DEFAULT 0,
		is_default BOOLEAN NOT NULL DEFAULT 0,
		default_official_discount REAL NOT NULL DEFAULT 1,
		description TEXT NOT NULL DEFAULT '',
		enabled BOOLEAN NOT NULL DEFAULT 1,
		created_at INTEGER,
		updated_at INTEGER
	)`).Error)
	require.NoError(t, DB.Exec(`CREATE TABLE mozia_price_book_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		price_book_id INTEGER NOT NULL,
		model_name VARCHAR(191) NOT NULL,
		mode VARCHAR(32) NOT NULL,
		official_discount REAL NOT NULL DEFAULT 1,
		currency VARCHAR(8) NOT NULL DEFAULT '',
		custom_expr TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		created_at INTEGER,
		updated_at INTEGER
	)`).Error)
	require.NoError(t, DB.Exec(`CREATE UNIQUE INDEX uq_mozia_price_book_item ON mozia_price_book_items (price_book_id, model_name)`).Error)
	require.NoError(t, DB.Exec(`CREATE TABLE mozia_user_price_overrides (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		model_name VARCHAR(191) NOT NULL,
		source VARCHAR(128) NOT NULL,
		official_discount REAL NOT NULL DEFAULT 1,
		expires_at INTEGER NOT NULL DEFAULT 0,
		note VARCHAR(512) NOT NULL DEFAULT '',
		created_at INTEGER,
		updated_at INTEGER
	)`).Error)
	require.NoError(t, DB.Exec(`CREATE UNIQUE INDEX uq_mozia_user_price_override ON mozia_user_price_overrides (user_id, model_name, source)`).Error)

	require.NoError(t, DB.Exec(`INSERT INTO mozia_price_books (id, code, name, kind, reseller_id, is_default, default_official_discount, description, enabled) VALUES (1, 'platform_default', 'Default', 'platform_direct', 0, 1, 1, '', 1)`).Error)
	require.NoError(t, DB.Exec(`INSERT INTO mozia_price_book_items (price_book_id, model_name, mode, official_discount, currency, custom_expr, note) VALUES (1, 'claude-opus-4-7', 'official_discount', 0.8, '', '', '')`).Error)
	require.NoError(t, DB.Exec(`INSERT INTO mozia_user_price_overrides (user_id, model_name, source, official_discount, expires_at, note) VALUES (42, 'claude-opus-4-7', 'promo', 0.6, 0, '')`).Error)

	// Upgrade migration twice to verify legacy index drop + new composite unique index + idempotency.
	for range 2 {
		require.NoError(t, DB.AutoMigrate(&MoziaPriceBook{}, &MoziaPriceBookItem{}, &MoziaUserPriceBookBinding{}, &MoziaUserPriceOverride{}))
		require.NoError(t, EnsureMoziaPriceBookGroupIndexes())
	}

	assert.False(t, DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item"))
	assert.True(t, DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item_group"))
	assert.False(t, DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override"))
	assert.True(t, DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override_group"))

	// Legacy row survives with empty group_name, and adding same model in a distinct group succeeds.
	_, err = UpsertMoziaPriceBookItem(1, MoziaPriceBookItem{
		GroupName:        "aws_bedrock",
		ModelName:        "claude-opus-4-7",
		Mode:             MoziaPriceBookItemModeOfficialDiscount,
		OfficialDiscount: 0.64,
	})
	require.NoError(t, err)

	var itemCount int64
	require.NoError(t, DB.Model(&MoziaPriceBookItem{}).Where("price_book_id = ? AND model_name = ?", 1, "claude-opus-4-7").Count(&itemCount).Error)
	assert.Equal(t, int64(2), itemCount)

	// Direct duplicate insert must violate the new composite unique constraint.
	dupErr := DB.Create(&MoziaPriceBookItem{
		PriceBookId:      1,
		GroupName:        "aws_bedrock",
		ModelName:        "claude-opus-4-7",
		Mode:             MoziaPriceBookItemModeOfficialDiscount,
		OfficialDiscount: 0.70,
	}).Error
	assert.Error(t, dupErr)

	// Legacy override row survives and group-scoped override for same model/source coexists.
	_, err = UpsertMoziaUserPriceOverride(MoziaUserPriceOverride{
		UserId:           42,
		GroupName:        "aws_bedrock",
		ModelName:        "claude-opus-4-7",
		Source:           "promo",
		OfficialDiscount: 0.55,
	})
	require.NoError(t, err)

	var ovCount int64
	require.NoError(t, DB.Model(&MoziaUserPriceOverride{}).Where("user_id = ? AND model_name = ? AND source = ?", 42, "claude-opus-4-7", "promo").Count(&ovCount).Error)
	assert.Equal(t, int64(2), ovCount)
}
