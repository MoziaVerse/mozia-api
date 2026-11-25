package model

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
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

func (r *sqlDDLRecorder) Info(context.Context, string, ...any) {}
func (r *sqlDDLRecorder) Warn(context.Context, string, ...any) {}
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

	expectedModels := []any{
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
		&AuditLog{},
		&Log{},
		// Mozia 25 domain tables
		&VendorFiling{},
		&OpenRouterModelMeta{},
		&MoziaWalletBalance{},
		&MoziaWalletTransaction{},
		&MoziaWalletReservation{},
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
		&Supplier{},
		&SupplierPool{},
		&SupplierBinding{},
		&SupplierRoutingRule{},
		&RoutingRevision{},
		&SupplierAttempt{},
	}
	for _, m := range expectedModels {
		assert.Truef(t, firstDB.Migrator().HasTable(m), "missing table for %T after first migration", m)
	}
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
