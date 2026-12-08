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
		_, err = UpsertMoziaUserPriceBookBinding(walletUser.Id, kaBook.Id, "3DB KA")
		require.NoError(t, err)
		_, err = UpsertMoziaUserPriceOverride(MoziaUserPriceOverride{
			UserId:           walletUser.Id,
			ModelName:        "deepseek-v3",
			Source:           "scenario_pack",
			OfficialDiscount: 0.5,
		})
		require.NoError(t, err)
		resolved := ResolveMoziaCustomerPricing(walletUser.Id, "deepseek-v3", "deepseek-v3")
		assert.InDelta(t, 0.5, resolved.OfficialFactor, 1e-9)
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

			require.NoError(t, seedDB.AutoMigrate(&MoziaWalletBalance{}, &Task{}, &Reseller{}, &ResellerDomain{}, &Channel{}, &Option{}))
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
