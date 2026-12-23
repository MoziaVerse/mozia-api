package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestMoziaConsumptionReportSeparatesSourcesAndNetsRefunds(t *testing.T) {
	truncateTables(t)
	const start int64 = 1800000000
	const end = start + 86400
	require.NoError(t, DB.Create(&User{Id: 101, Username: "report-user", DisplayName: "Report User"}).Error)
	transactions := []MoziaWalletTransaction{
		{UserId: 101, ModelName: "model-a", Source: "paid", EventType: "consume", Delta: -100, CreatedTime: start},
		{UserId: 101, ModelName: "model-a", Source: "paid", EventType: "refund", Delta: 20, CreatedTime: start + 1},
		{UserId: 101, ModelName: "model-a", Source: "gift", EventType: "consume", Delta: -30, CreatedTime: end - 1},
		{UserId: 102, ModelName: "model-b", Source: "paid", EventType: "refund", Delta: 50, CreatedTime: start + 1},
		{UserId: 102, ModelName: "model-b", Source: "gift", EventType: "consume", Delta: -5, CreatedTime: start + 1},
		{UserId: 102, ModelName: "model-b", Source: "legacy", EventType: "consume", Delta: -7, CreatedTime: start + 2},
		{UserId: 101, Source: "paid", EventType: "topup", Delta: 9999, CreatedTime: start},
		{UserId: 101, Source: "gift", EventType: "adjust", Delta: -9999, CreatedTime: start},
		{UserId: 101, ModelName: "model-a", Source: "paid", EventType: "consume", Delta: -9999, CreatedTime: start - 1},
		{UserId: 101, ModelName: "model-a", Source: "paid", EventType: "consume", Delta: -9999, CreatedTime: end},
	}
	require.NoError(t, DB.Create(&transactions).Error)
	logs := []Log{
		{UserId: 101, ModelName: "model-c", Type: LogTypeConsume, Quota: 60, CreatedAt: start, Other: `{"billing_source":"subscription"}`},
		{UserId: 101, ModelName: "model-c", Type: LogTypeRefund, Quota: 10, CreatedAt: end - 1, Other: `{"billing_source":"subscription"}`},
		{UserId: 101, ModelName: "model-c", Type: LogTypeConsume, Quota: 9999, CreatedAt: end, Other: `{"billing_source":"subscription"}`},
		{UserId: 101, ModelName: "model-a", Type: LogTypeConsume, Quota: 80, CreatedAt: start, Other: `{"billing_source":"wallet","request_body":"{\"billing_source\":\"subscription\"}"}`},
	}
	require.NoError(t, LOG_DB.Create(&logs).Error)
	rows, err := GetMoziaConsumptionReport(start, end)
	require.NoError(t, err)
	assert.ElementsMatch(t, []MoziaConsumptionReportRow{
		{UserId: 101, Username: "report-user", DisplayName: "Report User", ModelName: "model-a", Source: "paid", Quota: 80},
		{UserId: 101, Username: "report-user", DisplayName: "Report User", ModelName: "model-a", Source: "gift", Quota: 30},
		{UserId: 102, ModelName: "model-b", Source: "paid", Quota: -50},
		{UserId: 102, ModelName: "model-b", Source: "gift", Quota: 12},
		{UserId: 101, Username: "report-user", DisplayName: "Report User", ModelName: "model-c", Source: "subscription", Quota: 50},
	}, rows)
}

func TestMoziaConsumptionReportRejectsUnboundedRanges(t *testing.T) {
	for _, interval := range [][2]int64{{0, 1}, {10, 10}, {20, 10}, {1, 32*86400 + 1}} {
		_, err := GetMoziaConsumptionReport(interval[0], interval[1])
		require.Error(t, err)
		_, err = GetMoziaSettledConsumptionReport(interval[0], interval[1])
		require.Error(t, err)
	}
}

func TestMoziaSettledConsumptionReport(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				if os.Getenv("TEST_MYSQL_DSN") == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "report_test_"}})
			require.NoError(t, err)
			connection, err := db.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			previousDB, previousLogDB := DB, LOG_DB
			previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
			tables := []any{&User{}, &MoziaWalletBalance{}, &MoziaWalletReservation{}, &MoziaWalletTransaction{}, &MoziaWalletHourlyRollup{}, &Log{}}
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			t.Cleanup(func() {
				DB, LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousMain, previousLog)
				assert.NoError(t, db.Migrator().DropTable(tables...))
				assert.NoError(t, connection.Close())
			})
			require.NoError(t, db.AutoMigrate(tables...))
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)

			const start int64 = 1797868800
			const end = start + 86400
			require.NoError(t, db.Create(&User{Id: 101, Username: "report-user"}).Error)
			require.NoError(t, db.Create(&[]MoziaWalletReservation{
				{RequestId: "earlier", UserId: 101, ModelName: "video", Status: "refunded", CreatedTime: start - 1, UpdatedTime: start},
				{RequestId: "later", UserId: 101, ModelName: "video", Status: "refunded", CreatedTime: end - 1, UpdatedTime: end},
				{RequestId: "mixed", UserId: 101, ModelName: "chat", Status: "settled", PaidQuota: 70, GiftQuota: 20, LegacyQuota: 10, ActualQuota: 100, CreatedTime: start, UpdatedTime: end + 1},
				{RequestId: "debt", UserId: 101, ModelName: "chat", Status: "settled", PaidQuota: 5, UnpaidQuota: 4, ActualQuota: 9, CreatedTime: start + 1},
				{RequestId: "pending", UserId: 101, ModelName: "waiting", Status: "reserved", PaidQuota: 20, GiftQuota: 10, CreatedTime: start + 2},
				{RequestId: "tomorrow", UserId: 101, ModelName: "next", Status: "settled", PaidQuota: 90, ActualQuota: 90, CreatedTime: end},
			}).Error)
			require.NoError(t, db.Create(&[]MoziaWalletTransaction{
				{UserId: 101, RequestId: "earlier", ReferenceType: "reservation", Source: "paid", EventType: "consume", Delta: -300, CreatedTime: start - 1},
				{UserId: 101, RequestId: "earlier", ReferenceType: "reservation", Source: "paid", EventType: "refund", Delta: 300, CreatedTime: start},
				{UserId: 101, RequestId: "mixed", ReferenceType: "reservation", Source: "paid", EventType: "consume", Delta: -100, CreatedTime: start},
				{UserId: 101, RequestId: "mixed", ReferenceType: "reservation", Source: "legacy", EventType: "consume", Delta: -10, CreatedTime: start},
				{UserId: 101, RequestId: "mixed", ReferenceType: "reservation", Source: "gift", EventType: "consume", Delta: -20, CreatedTime: start},
				{UserId: 101, RequestId: "mixed", ReferenceType: "reservation", Source: "paid", EventType: "refund", Delta: 30, CreatedTime: end + 1},
				{UserId: 101, RequestId: "debt", ReferenceType: "reservation", Source: "paid", EventType: "consume", Delta: -5, CreatedTime: start + 1},
				{UserId: 101, RequestId: "pending", ReferenceType: "reservation", Source: "paid", EventType: "consume", Delta: -20, CreatedTime: start + 2},
				{UserId: 101, RequestId: "pending", ReferenceType: "reservation", Source: "gift", EventType: "consume", Delta: -10, CreatedTime: start + 2},
				{UserId: 101, RequestId: "later", ReferenceType: "reservation", Source: "paid", EventType: "consume", Delta: -50, CreatedTime: end - 1},
				{UserId: 101, RequestId: "later", ReferenceType: "reservation", Source: "paid", EventType: "refund", Delta: 50, CreatedTime: end},
			}).Error)
			require.NoError(t, db.Create(&Log{UserId: 101, ModelName: "plan", Type: LogTypeConsume, Quota: 13, Other: `{"billing_source":"subscription"}`, CreatedAt: start}).Error)
			for _, compact := range []bool{false, true} {
				if compact {
					summary, err := CompactMoziaWalletHistory(t.Context(), MoziaWalletCompactionOptions{CutoffTime: end, BatchSize: 1})
					require.NoError(t, err)
					require.Positive(t, summary.ReservationsCompacted)
					require.Positive(t, summary.TransactionsCompacted)
				}
				report, err := GetMoziaSettledConsumptionReport(start, end)
				require.NoError(t, err)
				assert.ElementsMatch(t, []MoziaConsumptionReportRow{
					{UserId: 101, Username: "report-user", ModelName: "chat", Source: "paid", Quota: 75},
					{UserId: 101, Username: "report-user", ModelName: "chat", Source: "gift", Quota: 30},
					{UserId: 101, Username: "report-user", ModelName: "plan", Source: "subscription", Quota: 13},
				}, report.Rows)
				assert.Equal(t, int64(20), report.Pending.Paid)
				assert.Equal(t, int64(10), report.Pending.Gift)
				assert.Equal(t, int64(-125), report.WalletNet.Paid)
				assert.Equal(t, int64(40), report.WalletNet.Gift)
			}
		})
	}
}
