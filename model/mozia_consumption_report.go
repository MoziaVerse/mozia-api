package model

import (
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

// MoziaConsumptionReportRow contains consumption by source, not recharge receipts.
// Subscription allowance is separate: its purchase/gift provenance is not in
// the wallet ledger and must not be guessed from the subscription's presence.
type MoziaConsumptionReportRow struct {
	UserId      int    `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	ModelName   string `json:"model_name"`
	Source      string `json:"source"`
	Quota       int64  `json:"quota"`
}

type MoziaReportWalletAmounts struct {
	Paid int64 `json:"paid"`
	Gift int64 `json:"gift"`
}

type MoziaSettledConsumptionReport struct {
	Rows      []MoziaConsumptionReportRow `json:"rows"`
	Pending   MoziaReportWalletAmounts    `json:"pending"`
	WalletNet MoziaReportWalletAmounts    `json:"wallet_net"`
}

func GetMoziaSettledConsumptionReport(start, end int64) (*MoziaSettledConsumptionReport, error) {
	if start <= 0 || end <= start || end-start > 31*86400 {
		return nil, errors.New("statistics range must be positive and at most 31 days")
	}
	report := &MoziaSettledConsumptionReport{}
	hasRollups := hasMoziaWalletRollupTable()
	var settled []MoziaConsumptionReportRow
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reservations []struct {
			UserId    int
			ModelName string
			Status    string
			Paid      int64
			Gift      int64
		}
		if err := tx.Model(&MoziaWalletReservation{}).
			Select("user_id, model_name, status, SUM(paid_quota) AS paid, SUM(gift_quota) + SUM(legacy_quota) AS gift").
			Where("created_time >= ? AND created_time < ?", start, end).
			Where("status IN ?", []string{MoziaWalletReservationSettled, MoziaWalletReservationReserved}).
			Group("user_id, model_name, status").Scan(&reservations).Error; err != nil {
			return err
		}
		for _, row := range reservations {
			if row.Status == MoziaWalletReservationReserved {
				report.Pending.Paid += row.Paid
				report.Pending.Gift += row.Gift
				continue
			}
			if row.Paid != 0 {
				settled = append(settled, MoziaConsumptionReportRow{UserId: row.UserId, ModelName: row.ModelName, Source: MoziaWalletSourcePaid, Quota: row.Paid})
			}
			if row.Gift != 0 {
				settled = append(settled, MoziaConsumptionReportRow{UserId: row.UserId, ModelName: row.ModelName, Source: MoziaWalletSourceGift, Quota: row.Gift})
			}
		}
		if hasRollups {
			archived, err := moziaConsumptionRollups(tx, moziaWalletRollupKindReservation, start, end)
			if err != nil {
				return err
			}
			settled = append(settled, archived...)
		}
		movements, err := moziaWalletNetRows(tx, start, end, hasRollups)
		if err != nil {
			return err
		}
		for _, row := range movements {
			switch row.Source {
			case MoziaWalletSourcePaid:
				report.WalletNet.Paid += row.Quota
			case MoziaWalletSourceGift, mozLegacyWalletSource:
				report.WalletNet.Gift += row.Quota
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	report.Rows, err = moziaConsumptionRows(settled, start, end)
	if err != nil {
		return nil, err
	}
	return report, nil
}

func GetMoziaConsumptionReport(start, end int64) ([]MoziaConsumptionReportRow, error) {
	if start <= 0 || end <= start || end-start > 31*86400 {
		return nil, errors.New("statistics range must be positive and at most 31 days")
	}
	rows, err := moziaWalletNetRows(DB, start, end, hasMoziaWalletRollupTable())
	if err != nil {
		return nil, err
	}
	return moziaConsumptionRows(rows, start, end)
}

func moziaConsumptionRollups(tx *gorm.DB, kind string, start, end int64) ([]MoziaConsumptionReportRow, error) {
	var rows []MoziaConsumptionReportRow
	err := tx.Model(&MoziaWalletHourlyRollup{}).
		Select("user_id, model_name, source, SUM(quota) AS quota").
		Where("kind = ? AND bucket_time >= ? AND bucket_time < ?", kind, start, end).
		Group("user_id, model_name, source").Scan(&rows).Error
	return rows, err
}

func moziaWalletNetRows(tx *gorm.DB, start, end int64, hasRollups bool) ([]MoziaConsumptionReportRow, error) {
	// Keep refunds negative, including refunds of earlier days. Clamping each
	// user/source to zero would inflate the platform total and break reconciliation.
	var rawRows []MoziaConsumptionReportRow
	if err := tx.Model(&MoziaWalletTransaction{}).
		Select("user_id, model_name, source, -SUM(delta) AS quota").
		Where("created_time >= ? AND created_time < ?", start, end).
		Where("event_type IN ?", []string{MoziaWalletEventConsume, MoziaWalletEventRefund}).
		Group("user_id, model_name, source").Scan(&rawRows).Error; err != nil {
		return nil, err
	}
	if hasRollups {
		rollupRows, err := moziaConsumptionRollups(tx, moziaWalletRollupKindConsumptionReport, start, end)
		if err != nil {
			return nil, err
		}
		rawRows = append(rawRows, rollupRows...)
	}
	return rawRows, nil
}

func moziaConsumptionRows(rawRows []MoziaConsumptionReportRow, start, end int64) ([]MoziaConsumptionReportRow, error) {
	rows := make([]MoziaConsumptionReportRow, 0, len(rawRows))
	type reportKey struct {
		userId    int
		modelName string
		source    string
	}
	indexByKey := make(map[reportKey]int, len(rawRows))
	for _, row := range rawRows {
		if row.Source == mozLegacyWalletSource {
			row.Source = MoziaWalletSourceGift
		}
		key := reportKey{userId: row.UserId, modelName: row.ModelName, source: row.Source}
		if idx, exists := indexByKey[key]; exists {
			rows[idx].Quota += row.Quota
			continue
		}
		indexByKey[key] = len(rows)
		rows = append(rows, row)
	}

	// Logs and wallets can live in different databases. Aggregate on the log
	// connection rather than joining them. Other is compact JSON written by the
	// gateway; a request-body copy escapes quotes and cannot match this marker.
	var subscriptions []MoziaConsumptionReportRow
	if err := LOG_DB.Model(&Log{}).
		Select("user_id, model_name, SUM(CASE WHEN type = 2 THEN quota ELSE -quota END) AS quota").
		Where("created_at >= ? AND created_at < ?", start, end).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Where("other LIKE ?", `%"billing_source":"subscription"%`).
		Group("user_id, model_name").Scan(&subscriptions).Error; err != nil {
		return nil, err
	}
	for _, row := range subscriptions {
		row.Source = "subscription"
		rows = append(rows, row)
	}

	ids := make([]int, 0)
	seen := make(map[int]bool)
	for _, row := range rows {
		if !seen[row.UserId] {
			seen[row.UserId] = true
			ids = append(ids, row.UserId)
		}
	}
	names := make(map[int]User)
	for offset := 0; offset < len(ids); offset += 500 {
		var users []User
		if err := DB.Unscoped().Select("id, username, display_name").
			Where("id IN ?", ids[offset:min(offset+500, len(ids))]).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, user := range users {
			names[user.Id] = user
		}
	}
	for i := range rows {
		rows[i].Username = names[rows[i].UserId].Username
		rows[i].DisplayName = names[rows[i].UserId].DisplayName
	}
	return rows, nil
}
