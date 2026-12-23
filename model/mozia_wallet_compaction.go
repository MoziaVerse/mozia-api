package model

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	moziaWalletRollupKindReservation       = "reservation"
	moziaWalletRollupKindConsumptionReport = "consumption_report"

	moziaWalletCompactionDefaultRetentionDays = 30
	moziaWalletCompactionMinRetentionDays     = 7
	moziaWalletCompactionDefaultBatchSize     = 500
	moziaWalletCompactionDefaultMaxRowsPerRun = 50000
	moziaWalletCompactionClockSkewMargin      = int64(3600)
	moziaWalletCompactionStopWindowRows       = 1000
	moziaWalletRollupBucketSeconds            = int64(3600)
)

// MoziaWalletHourlyRollup stores compacted hourly aggregates of historical
// settled mozia_wallet_reservations and reservation-scoped mozia_wallet_transactions.
// Hourly buckets preserve exact boundaries for both UTC and whole-hour local
// timezones (such as UTC+8) while keeping the raw reservation and transaction
// tables bounded to recent activity plus active/unpaid records.
type MoziaWalletHourlyRollup struct {
	Id             int    `json:"id"`
	Kind           string `json:"kind" gorm:"type:varchar(32);not null;uniqueIndex:uk_mozia_wallet_hourly_rollup,priority:1;index:idx_mozia_wallet_rollup_kind_bucket,priority:1;index:idx_mozia_wallet_rollup_user_kind_bucket,priority:2"`
	BucketTime     int64  `json:"bucket_time" gorm:"bigint;not null;uniqueIndex:uk_mozia_wallet_hourly_rollup,priority:2;index:idx_mozia_wallet_rollup_kind_bucket,priority:2;index:idx_mozia_wallet_rollup_user_kind_bucket,priority:3"`
	UserId         int    `json:"user_id" gorm:"not null;uniqueIndex:uk_mozia_wallet_hourly_rollup,priority:3;index:idx_mozia_wallet_rollup_user_kind_bucket,priority:1"`
	ModelName      string `json:"model_name" gorm:"type:varchar(255);not null;uniqueIndex:uk_mozia_wallet_hourly_rollup,priority:4"`
	Source         string `json:"source" gorm:"type:varchar(32);not null;uniqueIndex:uk_mozia_wallet_hourly_rollup,priority:5"`
	Quota          int64  `json:"quota" gorm:"bigint;not null"`
	RowCount       int64  `json:"row_count" gorm:"bigint;not null"`
	MinCreatedTime int64  `json:"min_created_time" gorm:"bigint;not null"`
	UpdatedTime    int64  `json:"updated_time" gorm:"bigint;not null"`
}

type MoziaWalletCompactionOptions struct {
	// CutoffTime compacts rows strictly older than this unix timestamp (aligned
	// downward to an hour boundary). When <= 0, RetentionDays is used relative
	// to now.
	CutoffTime int64
	// RetentionDays keeps at least this many recent days in raw tables when
	// CutoffTime is not set explicitly. Defaults to 30, minimum 7.
	RetentionDays int
	// BatchSize bounds rows processed per atomic transaction. Defaults to 500.
	BatchSize int
	// MaxRowsPerRun bounds rows compacted per table in a single invocation so
	// large backlogs drain smoothly without I/O spikes. Defaults to 50,000.
	MaxRowsPerRun int
	// BatchPause sleeps between batches to keep background I/O gentle.
	BatchPause time.Duration
	// OnProgress is an optional callback invoked after each committed batch.
	OnProgress func(MoziaWalletCompactionSummary)
}

type MoziaWalletCompactionSummary struct {
	CutoffTime            int64 `json:"cutoff_time"`
	ReservationsCompacted int64 `json:"reservations_compacted"`
	ReservationsSkipped   int64 `json:"reservations_skipped"`
	TransactionsCompacted int64 `json:"transactions_compacted"`
	RollupBucketsUpserted int64 `json:"rollup_buckets_upserted"`
	ReachedRowLimit       bool  `json:"reached_row_limit"`
}

var moziaWalletRollupTableCache struct {
	mu    sync.RWMutex
	sqlDB *sql.DB
	ready bool
}

func hasMoziaWalletRollupTable() bool {
	if DB == nil {
		return false
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return false
	}
	moziaWalletRollupTableCache.mu.RLock()
	if moziaWalletRollupTableCache.ready && moziaWalletRollupTableCache.sqlDB == sqlDB {
		moziaWalletRollupTableCache.mu.RUnlock()
		return true
	}
	moziaWalletRollupTableCache.mu.RUnlock()

	if sqlDB.Ping() != nil {
		return false
	}
	ready := DB.Migrator().HasTable(&MoziaWalletHourlyRollup{})
	if ready {
		moziaWalletRollupTableCache.mu.Lock()
		moziaWalletRollupTableCache.sqlDB = sqlDB
		moziaWalletRollupTableCache.ready = true
		moziaWalletRollupTableCache.mu.Unlock()
	}
	return ready
}

func moziaWalletHourBucket(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	return (ts / moziaWalletRollupBucketSeconds) * moziaWalletRollupBucketSeconds
}

func normalizeMoziaWalletCompactionOptions(opts MoziaWalletCompactionOptions, now int64) MoziaWalletCompactionOptions {
	if opts.BatchSize <= 0 {
		opts.BatchSize = moziaWalletCompactionDefaultBatchSize
	}
	if opts.MaxRowsPerRun <= 0 {
		opts.MaxRowsPerRun = moziaWalletCompactionDefaultMaxRowsPerRun
	}
	if opts.CutoffTime <= 0 {
		days := opts.RetentionDays
		if days <= 0 {
			days = moziaWalletCompactionDefaultRetentionDays
		}
		if days < moziaWalletCompactionMinRetentionDays {
			days = moziaWalletCompactionMinRetentionDays
		}
		opts.CutoffTime = now - int64(days)*24*3600
	}
	opts.CutoffTime = moziaWalletHourBucket(opts.CutoffTime)
	return opts
}

// CompactMoziaWalletHistory atomically rolls up historical settled/refunded
// mozia_wallet_reservations (with unpaid_quota = 0) and reservation-scoped
// mozia_wallet_transactions into mozia_wallet_hourly_rollups, then deletes the
// compacted raw rows within the same transaction.
//
// In-flight reservations (status = 'reserved'), unpaid arrears (unpaid_quota > 0),
// recent rows (>= cutoff), and all non-reservation account ledger transactions
// (topup, redeem, gifts, adjust, subscription_purchase, standalone refunds) are
// never modified or deleted.
func CompactMoziaWalletHistory(ctx context.Context, opts MoziaWalletCompactionOptions) (MoziaWalletCompactionSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if DB == nil {
		return MoziaWalletCompactionSummary{}, errors.New("database is not initialized")
	}
	if !HasMoziaWalletTables() || !hasMoziaWalletRollupTable() {
		return MoziaWalletCompactionSummary{}, nil
	}

	opts = normalizeMoziaWalletCompactionOptions(opts, common.GetTimestamp())
	summary := MoziaWalletCompactionSummary{CutoffTime: opts.CutoffTime}
	if opts.CutoffTime <= 0 {
		return summary, nil
	}

	if err := compactMoziaWalletReservations(ctx, opts, &summary); err != nil {
		return summary, err
	}
	if err := compactMoziaWalletReservationTransactions(ctx, opts, &summary); err != nil {
		return summary, err
	}
	return summary, nil
}

type moziaRollupKey struct {
	kind       string
	bucketTime int64
	userId     int
	modelName  string
	source     string
}

type moziaRollupAgg struct {
	quota          int64
	rowCount       int64
	minCreatedTime int64
}

func upsertMoziaWalletHourlyRollupsTx(tx *gorm.DB, aggs map[moziaRollupKey]*moziaRollupAgg, now int64) (int64, error) {
	if len(aggs) == 0 {
		return 0, nil
	}
	keys := make([]moziaRollupKey, 0, len(aggs))
	for k := range aggs {
		keys = append(keys, k)
	}
	// Deterministic ordering avoids lock-order inversions if compaction ever
	// overlaps with another writer.
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.bucketTime != b.bucketTime {
			return a.bucketTime < b.bucketTime
		}
		if a.userId != b.userId {
			return a.userId < b.userId
		}
		if a.modelName != b.modelName {
			return a.modelName < b.modelName
		}
		return a.source < b.source
	})

	for _, key := range keys {
		agg := aggs[key]
		row := MoziaWalletHourlyRollup{
			Kind:           key.kind,
			BucketTime:     key.bucketTime,
			UserId:         key.userId,
			ModelName:      key.modelName,
			Source:         key.source,
			Quota:          agg.quota,
			RowCount:       agg.rowCount,
			MinCreatedTime: agg.minCreatedTime,
			UpdatedTime:    now,
		}
		updates := map[string]any{
			"quota":        gorm.Expr("? + ?", clause.Column{Table: clause.CurrentTable, Name: "quota"}, row.Quota),
			"row_count":    gorm.Expr("? + ?", clause.Column{Table: clause.CurrentTable, Name: "row_count"}, row.RowCount),
			"updated_time": now,
		}
		if row.MinCreatedTime > 0 {
			minimum := clause.Column{Table: clause.CurrentTable, Name: "min_created_time"}
			updates["min_created_time"] = gorm.Expr(
				"CASE WHEN ? > 0 AND ? < ? THEN ? ELSE ? END",
				minimum, minimum, row.MinCreatedTime, minimum, row.MinCreatedTime,
			)
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "kind"},
				{Name: "bucket_time"},
				{Name: "user_id"},
				{Name: "model_name"},
				{Name: "source"},
			},
			DoUpdates: clause.Assignments(updates),
		}).Create(&row).Error; err != nil {
			return 0, err
		}
	}
	return int64(len(keys)), nil
}

func addMoziaRollupAgg(aggs map[moziaRollupKey]*moziaRollupAgg, key moziaRollupKey, quota int64, createdTime int64) {
	agg, exists := aggs[key]
	if !exists {
		aggs[key] = &moziaRollupAgg{
			quota:          quota,
			rowCount:       1,
			minCreatedTime: createdTime,
		}
		return
	}
	agg.quota += quota
	agg.rowCount++
	if createdTime > 0 && (agg.minCreatedTime == 0 || createdTime < agg.minCreatedTime) {
		agg.minCreatedTime = createdTime
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func compactMoziaWalletReservations(ctx context.Context, opts MoziaWalletCompactionOptions, summary *MoziaWalletCompactionSummary) error {
	var (
		lastID              int
		consecutivePastStop int
	)
	stopThreshold := opts.CutoffTime + moziaWalletCompactionClockSkewMargin
	for summary.ReservationsCompacted < int64(opts.MaxRowsPerRun) {
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := int(min(int64(opts.BatchSize), int64(opts.MaxRowsPerRun)-summary.ReservationsCompacted))
		var chunk []MoziaWalletReservation
		if err := DB.WithContext(ctx).
			Select("id", "status", "unpaid_quota", "created_time").
			Where("id > ?", lastID).
			Order("id ASC").
			Limit(opts.BatchSize).
			Find(&chunk).Error; err != nil {
			return err
		}
		if len(chunk) == 0 {
			return nil
		}
		lastID = chunk[len(chunk)-1].Id

		eligibleIDs := make([]int, 0, len(chunk))
		for i := range chunk {
			row := &chunk[i]
			if row.CreatedTime < stopThreshold {
				consecutivePastStop = 0
			} else {
				consecutivePastStop++
			}
			if row.CreatedTime < opts.CutoffTime &&
				row.UnpaidQuota == 0 &&
				(row.Status == MoziaWalletReservationSettled || row.Status == MoziaWalletReservationRefunded) {
				if len(eligibleIDs) < remaining {
					eligibleIDs = append(eligibleIDs, row.Id)
				}
			} else if row.CreatedTime < opts.CutoffTime {
				summary.ReservationsSkipped++
			}
		}
		if len(eligibleIDs) == 0 {
			if consecutivePastStop >= moziaWalletCompactionStopWindowRows || len(chunk) < opts.BatchSize {
				return nil
			}
			continue
		}

		var batchCompacted int64
		var batchBuckets int64
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked []MoziaWalletReservation
			if err := lockForUpdate(tx).
				Select("id", "user_id", "model_name", "status", "gift_quota", "paid_quota", "legacy_quota", "unpaid_quota", "created_time").
				Where("id IN ? AND status IN ? AND unpaid_quota = 0 AND created_time < ?",
					eligibleIDs,
					[]string{MoziaWalletReservationSettled, MoziaWalletReservationRefunded},
					opts.CutoffTime,
				).
				Order("id ASC").
				Find(&locked).Error; err != nil {
				return err
			}
			if len(locked) == 0 {
				return nil
			}
			aggs := make(map[moziaRollupKey]*moziaRollupAgg)
			deleteIDs := make([]int, 0, len(locked))
			for i := range locked {
				row := &locked[i]
				deleteIDs = append(deleteIDs, row.Id)
				if row.Status != MoziaWalletReservationSettled {
					continue
				}
				bucketTime := moziaWalletHourBucket(row.CreatedTime)
				giftTotal := int64(max(row.GiftQuota, 0)) + int64(max(row.LegacyQuota, 0))
				if giftTotal > 0 {
					addMoziaRollupAgg(aggs, moziaRollupKey{
						kind:       moziaWalletRollupKindReservation,
						bucketTime: bucketTime,
						userId:     row.UserId,
						modelName:  row.ModelName,
						source:     MoziaWalletSourceGift,
					}, giftTotal, row.CreatedTime)
				}
				paidTotal := int64(max(row.PaidQuota, 0))
				if paidTotal > 0 {
					addMoziaRollupAgg(aggs, moziaRollupKey{
						kind:       moziaWalletRollupKindReservation,
						bucketTime: bucketTime,
						userId:     row.UserId,
						modelName:  row.ModelName,
						source:     MoziaWalletSourcePaid,
					}, paidTotal, row.CreatedTime)
				}
			}
			upserted, err := upsertMoziaWalletHourlyRollupsTx(tx, aggs, common.GetTimestamp())
			if err != nil {
				return err
			}
			if err := tx.Where("id IN ?", deleteIDs).Delete(&MoziaWalletReservation{}).Error; err != nil {
				return err
			}
			batchCompacted = int64(len(deleteIDs))
			batchBuckets = upserted
			return nil
		})
		if err != nil {
			return err
		}
		summary.ReservationsCompacted += batchCompacted
		summary.RollupBucketsUpserted += batchBuckets
		if opts.OnProgress != nil && batchCompacted > 0 {
			opts.OnProgress(*summary)
		}
		if summary.ReservationsCompacted >= int64(opts.MaxRowsPerRun) {
			summary.ReachedRowLimit = true
			return nil
		}
		if len(chunk) < opts.BatchSize {
			return nil
		}
		if err := sleepWithContext(ctx, opts.BatchPause); err != nil {
			return err
		}
	}
	return nil
}

func compactMoziaWalletReservationTransactions(ctx context.Context, opts MoziaWalletCompactionOptions, summary *MoziaWalletCompactionSummary) error {
	var (
		hasCursor       bool
		lastCreatedTime int64
		lastID          int
	)
	for summary.TransactionsCompacted < int64(opts.MaxRowsPerRun) {
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := int(min(int64(opts.BatchSize), int64(opts.MaxRowsPerRun)-summary.TransactionsCompacted))
		query := DB.WithContext(ctx).
			Select("id", "event_type", "reference_type", "created_time").
			Where("created_time < ?", opts.CutoffTime)
		if hasCursor {
			query = query.Where("(created_time > ? OR (created_time = ? AND id > ?))", lastCreatedTime, lastCreatedTime, lastID)
		}
		var chunk []MoziaWalletTransaction
		if err := query.Order("created_time ASC, id ASC").Limit(opts.BatchSize).Find(&chunk).Error; err != nil {
			return err
		}
		if len(chunk) == 0 {
			return nil
		}
		lastRow := chunk[len(chunk)-1]
		hasCursor = true
		lastCreatedTime = lastRow.CreatedTime
		lastID = lastRow.Id

		eligibleIDs := make([]int, 0, len(chunk))
		for i := range chunk {
			row := &chunk[i]
			if row.ReferenceType == "reservation" &&
				(row.EventType == MoziaWalletEventConsume || row.EventType == MoziaWalletEventRefund) {
				if len(eligibleIDs) < remaining {
					eligibleIDs = append(eligibleIDs, row.Id)
				}
			}
		}
		if len(eligibleIDs) == 0 {
			if len(chunk) < opts.BatchSize {
				return nil
			}
			continue
		}

		var batchCompacted int64
		var batchBuckets int64
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked []MoziaWalletTransaction
			if err := lockForUpdate(tx).
				Select("id", "user_id", "model_name", "source", "delta", "created_time").
				Where("id IN ? AND reference_type = ? AND event_type IN ? AND created_time < ?",
					eligibleIDs,
					"reservation",
					[]string{MoziaWalletEventConsume, MoziaWalletEventRefund},
					opts.CutoffTime,
				).
				Order("id ASC").
				Find(&locked).Error; err != nil {
				return err
			}
			if len(locked) == 0 {
				return nil
			}
			aggs := make(map[moziaRollupKey]*moziaRollupAgg)
			deleteIDs := make([]int, 0, len(locked))
			for i := range locked {
				row := &locked[i]
				deleteIDs = append(deleteIDs, row.Id)
				source := row.Source
				if source == mozLegacyWalletSource {
					source = MoziaWalletSourceGift
				}
				addMoziaRollupAgg(aggs, moziaRollupKey{
					kind:       moziaWalletRollupKindConsumptionReport,
					bucketTime: moziaWalletHourBucket(row.CreatedTime),
					userId:     row.UserId,
					modelName:  row.ModelName,
					source:     source,
				}, int64(-row.Delta), row.CreatedTime)
			}
			upserted, err := upsertMoziaWalletHourlyRollupsTx(tx, aggs, common.GetTimestamp())
			if err != nil {
				return err
			}
			if err := tx.Where("id IN ?", deleteIDs).Delete(&MoziaWalletTransaction{}).Error; err != nil {
				return err
			}
			batchCompacted = int64(len(deleteIDs))
			batchBuckets = upserted
			return nil
		})
		if err != nil {
			return err
		}
		summary.TransactionsCompacted += batchCompacted
		summary.RollupBucketsUpserted += batchBuckets
		if opts.OnProgress != nil && batchCompacted > 0 {
			opts.OnProgress(*summary)
		}
		if summary.TransactionsCompacted >= int64(opts.MaxRowsPerRun) {
			summary.ReachedRowLimit = true
			return nil
		}
		if len(chunk) < opts.BatchSize {
			return nil
		}
		if err := sleepWithContext(ctx, opts.BatchPause); err != nil {
			return err
		}
	}
	return nil
}
