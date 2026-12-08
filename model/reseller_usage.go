package model

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

type ResellerUsageItem struct {
	CustomerId        int    `json:"customer_id"`
	Model             string `json:"model"`
	RequestCount      int64  `json:"request_count"`
	PromptTokens      int64  `json:"prompt_tokens"`
	CompletionTokens  int64  `json:"completion_tokens"`
	CachedTokens      int64  `json:"cached_tokens"`
	TotalTokens       int64  `json:"total_tokens"`
	CustomerQuota     int64  `json:"customer_quota"`
	WholesaleQuota    int64  `json:"-"`
	UpstreamCostQuota int64  `json:"-"`
}

type ResellerUsageSummary struct {
	RequestCount      int64 `json:"request_count"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
	CachedTokens      int64 `json:"cached_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	CustomerQuota     int64 `json:"customer_quota"`
	WholesaleQuota    int64 `json:"-"`
	UpstreamCostQuota int64 `json:"-"`
	ModelCount        int   `json:"model_count"`
}

type ResellerUsageResult struct {
	Summary    ResellerUsageSummary      `json:"summary"`
	Items      []ResellerUsageItem       `json:"items"`
	DailySpend []ResellerDailyUsageSpend `json:"daily_spend"`
}

type ResellerDailyUsageSpend struct {
	Date           string `json:"date"`
	CustomerQuota  int64  `json:"customer_quota"`
	WholesaleQuota int64  `json:"-"`
}

type ResellerTaskItem struct {
	CustomerId  int    `json:"customer_id"`
	TaskId      string `json:"task_id"`
	Platform    string `json:"platform"`
	Model       string `json:"model"`
	Action      string `json:"action"`
	Status      string `json:"status"`
	Progress    string `json:"progress"`
	SubmittedAt int64  `json:"submitted_at"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at"`
}

type ResellerTaskPage struct {
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Total    int64              `json:"total"`
	Items    []ResellerTaskItem `json:"items"`
}

type resellerTaskUsageJSON struct {
	Kind                 string `json:"kind"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	CachedTokens         int64  `json:"cached_tokens"`
	CacheTokens          int64  `json:"cache_tokens"`
	PromptCacheHitTokens int64  `json:"prompt_cache_hit_tokens"`
	CacheReadInputTokens int64  `json:"cache_read_input_tokens"`
	InputTokens          int64  `json:"input_tokens"`
	OutputTokens         int64  `json:"output_tokens"`
	TotalTokens          int64  `json:"total_tokens"`
	PromptTokensDetails  struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type resellerTaskRow struct {
	ID         int64
	TaskID     string
	UserID     int
	Platform   constant.TaskPlatform
	Action     string
	Status     TaskStatus
	Progress   string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Properties Properties
}

type resellerAggregatedItemRow struct {
	CustomerId        int
	ModelName         string
	RequestCount      int64
	PromptTokens      int64
	CompletionTokens  int64
	CachedTokens      int64
	TotalTokens       int64
	CustomerQuota     int64
	WholesaleQuota    int64
	UpstreamCostQuota int64
}

func isUTCDayAlignedRange(startTimestamp *int64, endTimestamp *int64) (string, string, bool) {
	if startTimestamp == nil && endTimestamp == nil {
		return "", "", true
	}
	if startTimestamp == nil || endTimestamp == nil || *startTimestamp < 0 || *endTimestamp < *startTimestamp {
		return "", "", false
	}
	if *startTimestamp%86400 != 0 || (*endTimestamp+1)%86400 != 0 {
		return "", "", false
	}
	startDate := time.Unix(*startTimestamp, 0).UTC().Format("2006-01-02")
	endDate := time.Unix(*endTimestamp, 0).UTC().Format("2006-01-02")
	return startDate, endDate, true
}

func ListResellerUsage(resellerId int, customerId *int, startTimestamp *int64, endTimestamp *int64, modelName *string) (*ResellerUsageResult, error) {
	result := &ResellerUsageResult{
		Items:      make([]ResellerUsageItem, 0),
		DailySpend: make([]ResellerDailyUsageSpend, 0),
	}

	hasDaily := DB.Migrator().HasTable(&ResellerUsageDaily{})
	startDate, endDate, dayAligned := isUTCDayAlignedRange(startTimestamp, endTimestamp)
	if dayAligned && hasDaily {
		return listResellerUsageFromDailyTable(resellerId, customerId, startDate, endDate, modelName)
	}
	if hasDaily && startTimestamp != nil && endTimestamp != nil && *startTimestamp >= 0 && *endTimestamp >= *startTimestamp {
		return listResellerUsageHybrid(resellerId, customerId, *startTimestamp, *endTimestamp, modelName, result)
	}
	return listResellerUsageFromSettlementSlice(resellerId, customerId, startTimestamp, endTimestamp, modelName, result)
}

func listResellerUsageHybrid(resellerId int, customerId *int, startTs int64, endTs int64, modelName *string, result *ResellerUsageResult) (*ResellerUsageResult, error) {
	firstFullDayStart := startTs
	if rem := startTs % 86400; rem != 0 {
		firstFullDayStart = startTs + (86400 - rem)
	}
	lastFullDayEnd := endTs
	if rem := (endTs + 1) % 86400; rem != 0 {
		lastFullDayEnd = (endTs + 1) - rem - 1
	}

	if firstFullDayStart > lastFullDayEnd {
		return listResellerUsageFromSettlementSlice(resellerId, customerId, &startTs, &endTs, modelName, result)
	}

	type itemKey struct {
		customerId int
		modelName  string
	}
	mergedItems := make(map[itemKey]*resellerAggregatedItemRow)
	mergedDaily := make(map[string]*ResellerDailyUsageSpend)

	mergeItem := func(row resellerAggregatedItemRow) {
		trimmedModel := strings.TrimSpace(row.ModelName)
		key := itemKey{customerId: row.CustomerId, modelName: trimmedModel}
		dst := mergedItems[key]
		if dst == nil {
			dst = &resellerAggregatedItemRow{CustomerId: row.CustomerId, ModelName: trimmedModel}
			mergedItems[key] = dst
		}
		dst.RequestCount += row.RequestCount
		dst.PromptTokens += row.PromptTokens
		dst.CompletionTokens += row.CompletionTokens
		dst.CachedTokens += row.CachedTokens
		dst.TotalTokens += row.TotalTokens
		dst.CustomerQuota += row.CustomerQuota
		dst.WholesaleQuota += row.WholesaleQuota
		dst.UpstreamCostQuota += row.UpstreamCostQuota
	}
	mergeDay := func(date string, customerQuota int64, wholesaleQuota int64) {
		dst := mergedDaily[date]
		if dst == nil {
			dst = &ResellerDailyUsageSpend{Date: date}
			mergedDaily[date] = dst
		}
		dst.CustomerQuota += customerQuota
		dst.WholesaleQuota += wholesaleQuota
	}

	startDate := time.Unix(firstFullDayStart, 0).UTC().Format("2006-01-02")
	endDate := time.Unix(lastFullDayEnd, 0).UTC().Format("2006-01-02")
	dailyPart, err := listResellerUsageFromDailyTable(resellerId, customerId, startDate, endDate, modelName)
	if err != nil {
		return nil, err
	}
	for _, it := range dailyPart.Items {
		mergeItem(resellerAggregatedItemRow{
			CustomerId:        it.CustomerId,
			ModelName:         it.Model,
			RequestCount:      it.RequestCount,
			PromptTokens:      it.PromptTokens,
			CompletionTokens:  it.CompletionTokens,
			CachedTokens:      it.CachedTokens,
			TotalTokens:       it.TotalTokens,
			CustomerQuota:     it.CustomerQuota,
			WholesaleQuota:    it.WholesaleQuota,
			UpstreamCostQuota: it.UpstreamCostQuota,
		})
	}
	for _, d := range dailyPart.DailySpend {
		mergeDay(d.Date, d.CustomerQuota, d.WholesaleQuota)
	}

	var slicesToScan [][2]int64
	if startTs < firstFullDayStart {
		slicesToScan = append(slicesToScan, [2]int64{startTs, firstFullDayStart - 1})
	}
	if lastFullDayEnd < endTs {
		slicesToScan = append(slicesToScan, [2]int64{lastFullDayEnd + 1, endTs})
	}
	for _, bound := range slicesToScan {
		sStart, sEnd := bound[0], bound[1]
		part := &ResellerUsageResult{
			Items:      make([]ResellerUsageItem, 0),
			DailySpend: make([]ResellerDailyUsageSpend, 0),
		}
		if _, err := listResellerUsageFromSettlementSlice(resellerId, customerId, &sStart, &sEnd, modelName, part); err != nil {
			return nil, err
		}
		for _, it := range part.Items {
			mergeItem(resellerAggregatedItemRow{
				CustomerId:        it.CustomerId,
				ModelName:         it.Model,
				RequestCount:      it.RequestCount,
				PromptTokens:      it.PromptTokens,
				CompletionTokens:  it.CompletionTokens,
				CachedTokens:      it.CachedTokens,
				TotalTokens:       it.TotalTokens,
				CustomerQuota:     it.CustomerQuota,
				WholesaleQuota:    it.WholesaleQuota,
				UpstreamCostQuota: it.UpstreamCostQuota,
			})
		}
		for _, d := range part.DailySpend {
			mergeDay(d.Date, d.CustomerQuota, d.WholesaleQuota)
		}
	}

	if len(mergedItems) == 0 {
		return result, nil
	}
	itemRows := make([]resellerAggregatedItemRow, 0, len(mergedItems))
	for _, v := range mergedItems {
		itemRows = append(itemRows, *v)
	}
	if err := populateResellerUsageItemsAndSummary(result, itemRows); err != nil {
		return nil, err
	}
	for _, d := range mergedDaily {
		if d.CustomerQuota > 0 || d.WholesaleQuota > 0 {
			result.DailySpend = append(result.DailySpend, *d)
		}
	}
	slices.SortFunc(result.DailySpend, func(a, b ResellerDailyUsageSpend) int {
		return strings.Compare(a.Date, b.Date)
	})
	return result, nil
}

func listResellerUsageFromDailyTable(resellerId int, customerId *int, startDate string, endDate string, modelName *string) (*ResellerUsageResult, error) {
	result := &ResellerUsageResult{
		Items:      make([]ResellerUsageItem, 0),
		DailySpend: make([]ResellerDailyUsageSpend, 0),
	}

	baseScope := func() *gorm.DB {
		q := DB.Model(&ResellerUsageDaily{}).Where("reseller_id = ?", resellerId)
		if customerId != nil {
			q = q.Where("customer_id = ?", *customerId)
		}
		if startDate != "" && endDate != "" {
			q = q.Where("usage_date >= ? AND usage_date <= ?", startDate, endDate)
		}
		if modelName != nil {
			q = q.Where("model_name = ?", strings.TrimSpace(*modelName))
		}
		return q
	}

	var itemRows []resellerAggregatedItemRow
	if err := baseScope().
		Select("customer_id, model_name, COALESCE(SUM(request_count), 0) AS request_count, COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(completion_tokens), 0) AS completion_tokens, COALESCE(SUM(cached_tokens), 0) AS cached_tokens, COALESCE(SUM(total_tokens), 0) AS total_tokens, COALESCE(SUM(customer_quota), 0) AS customer_quota, COALESCE(SUM(wholesale_quota), 0) AS wholesale_quota, COALESCE(SUM(upstream_cost_quota), 0) AS upstream_cost_quota").
		Group("customer_id, model_name").
		Having("COALESCE(SUM(request_count), 0) > 0 OR COALESCE(SUM(customer_quota), 0) > 0 OR COALESCE(SUM(wholesale_quota), 0) > 0").
		Order("customer_id ASC, model_name ASC").
		Scan(&itemRows).Error; err != nil {
		return nil, err
	}
	if len(itemRows) == 0 {
		return result, nil
	}

	if err := populateResellerUsageItemsAndSummary(result, itemRows); err != nil {
		return nil, err
	}

	var dailyRows []struct {
		UsageDate      string
		CustomerQuota  int64
		WholesaleQuota int64
	}
	if err := baseScope().
		Select("usage_date, COALESCE(SUM(customer_quota), 0) AS customer_quota, COALESCE(SUM(wholesale_quota), 0) AS wholesale_quota").
		Group("usage_date").
		Having("COALESCE(SUM(request_count), 0) > 0 OR COALESCE(SUM(customer_quota), 0) > 0 OR COALESCE(SUM(wholesale_quota), 0) > 0").
		Order("usage_date ASC").
		Scan(&dailyRows).Error; err != nil {
		return nil, err
	}
	for _, row := range dailyRows {
		result.DailySpend = append(result.DailySpend, ResellerDailyUsageSpend{
			Date:           row.UsageDate,
			CustomerQuota:  row.CustomerQuota,
			WholesaleQuota: row.WholesaleQuota,
		})
	}
	return result, nil
}

func listResellerUsageFromSettlementSlice(resellerId int, customerId *int, startTimestamp *int64, endTimestamp *int64, modelName *string, result *ResellerUsageResult) (*ResellerUsageResult, error) {
	baseScope := func() *gorm.DB {
		q := DB.Model(&ResellerRequestSettlement{}).
			Where("reseller_id = ? AND status = ?", resellerId, ResellerSettlementStatusSettled)
		if customerId != nil {
			q = q.Where("customer_id = ?", *customerId)
		}
		if startTimestamp != nil && endTimestamp != nil {
			q = q.Where("created_at >= ? AND created_at <= ?", *startTimestamp, *endTimestamp)
		}
		if modelName != nil {
			q = q.Where("model_name = ?", strings.TrimSpace(*modelName))
		}
		return q
	}

	var itemRows []resellerAggregatedItemRow
	if err := baseScope().
		Select("customer_id, model_name, COUNT(*) AS request_count, COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(completion_tokens), 0) AS completion_tokens, COALESCE(SUM(cached_tokens), 0) AS cached_tokens, COALESCE(SUM(total_tokens), 0) AS total_tokens, COALESCE(SUM(actual_customer_quota), 0) AS customer_quota, COALESCE(SUM(actual_wholesale_quota), 0) AS wholesale_quota, COALESCE(SUM(upstream_cost_quota), 0) AS upstream_cost_quota").
		Group("customer_id, model_name").
		Order("customer_id ASC, model_name ASC").
		Scan(&itemRows).Error; err != nil {
		return nil, err
	}
	if len(itemRows) == 0 {
		return result, nil
	}

	// If any pre-V2 historical rows inside this narrow (<24h) boundary slice still
	// have unextracted usage_json tokens, supplement token counts incrementally.
	var unparsedCount int64
	if err := baseScope().
		Where("prompt_tokens = 0 AND completion_tokens = 0 AND total_tokens = 0 AND usage_json <> ''").
		Count(&unparsedCount).Error; err == nil && unparsedCount > 0 {
		type key struct {
			cid   int
			model string
		}
		byKey := make(map[key]*resellerAggregatedItemRow, len(itemRows))
		for i := range itemRows {
			byKey[key{cid: itemRows[i].CustomerId, model: strings.TrimSpace(itemRows[i].ModelName)}] = &itemRows[i]
		}
		var lastID int64
		for {
			var legacyBatch []ResellerRequestSettlement
			if err := baseScope().
				Select("id, customer_id, model_name, usage_json").
				Where("id > ? AND prompt_tokens = 0 AND completion_tokens = 0 AND total_tokens = 0 AND usage_json <> ''", lastID).
				Order("id ASC").
				Limit(2000).
				Find(&legacyBatch).Error; err != nil || len(legacyBatch) == 0 {
				break
			}
			for _, lr := range legacyBatch {
				lastID = lr.Id
				pt, ct, cacht, tt := parseResellerUsageTokenDetails(lr.UsageJSON)
				if dst := byKey[key{cid: lr.CustomerId, model: strings.TrimSpace(lr.ModelName)}]; dst != nil {
					dst.PromptTokens += pt
					dst.CompletionTokens += ct
					dst.CachedTokens += cacht
					dst.TotalTokens += tt
				}
			}
		}
	}

	if err := populateResellerUsageItemsAndSummary(result, itemRows); err != nil {
		return nil, err
	}

	dayBucketExpr := "created_at / 86400"
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		dayBucketExpr = "FLOOR(created_at / 86400)"
	}
	var bucketRows []struct {
		DayIndex       int64
		CustomerQuota  int64
		WholesaleQuota int64
	}
	if err := baseScope().
		Select(dayBucketExpr + " AS day_index, COALESCE(SUM(actual_customer_quota), 0) AS customer_quota, COALESCE(SUM(actual_wholesale_quota), 0) AS wholesale_quota").
		Group(dayBucketExpr).
		Order("day_index ASC").
		Scan(&bucketRows).Error; err != nil {
		return nil, err
	}
	for _, row := range bucketRows {
		result.DailySpend = append(result.DailySpend, ResellerDailyUsageSpend{
			Date:           time.Unix(row.DayIndex*86400, 0).UTC().Format("2006-01-02"),
			CustomerQuota:  row.CustomerQuota,
			WholesaleQuota: row.WholesaleQuota,
		})
	}
	slices.SortFunc(result.DailySpend, func(a, b ResellerDailyUsageSpend) int {
		return strings.Compare(a.Date, b.Date)
	})
	return result, nil
}

func populateResellerUsageItemsAndSummary(result *ResellerUsageResult, itemRows []resellerAggregatedItemRow) error {
	models := make(map[string]struct{}, len(itemRows))
	result.Items = make([]ResellerUsageItem, 0, len(itemRows))
	for _, row := range itemRows {
		if row.CustomerQuota < 0 || row.WholesaleQuota < 0 ||
			result.Summary.CustomerQuota > math.MaxInt64-row.CustomerQuota ||
			result.Summary.WholesaleQuota > math.MaxInt64-row.WholesaleQuota {
			return ErrResellerQuotaOverflow
		}
		trimmedModel := strings.TrimSpace(row.ModelName)
		models[trimmedModel] = struct{}{}
		result.Summary.RequestCount += row.RequestCount
		result.Summary.PromptTokens += row.PromptTokens
		result.Summary.CompletionTokens += row.CompletionTokens
		result.Summary.CachedTokens += row.CachedTokens
		result.Summary.TotalTokens += row.TotalTokens
		result.Summary.CustomerQuota += row.CustomerQuota
		result.Summary.WholesaleQuota += row.WholesaleQuota
		result.Summary.UpstreamCostQuota += row.UpstreamCostQuota
		result.Items = append(result.Items, ResellerUsageItem{
			CustomerId:        row.CustomerId,
			Model:             trimmedModel,
			RequestCount:      row.RequestCount,
			PromptTokens:      row.PromptTokens,
			CompletionTokens:  row.CompletionTokens,
			CachedTokens:      row.CachedTokens,
			TotalTokens:       row.TotalTokens,
			CustomerQuota:     row.CustomerQuota,
			WholesaleQuota:    row.WholesaleQuota,
			UpstreamCostQuota: row.UpstreamCostQuota,
		})
	}
	slices.SortFunc(result.Items, func(a, b ResellerUsageItem) int {
		if a.CustomerId != b.CustomerId {
			return a.CustomerId - b.CustomerId
		}
		return strings.Compare(a.Model, b.Model)
	})
	result.Summary.ModelCount = len(models)
	return nil
}

func ListResellerCustomerTasks(customer *ResellerCustomerRecord, page int, pageSize int, startTimestamp *int64, endTimestamp *int64, taskID *string) (*ResellerTaskPage, error) {
	taskPage := &ResellerTaskPage{
		Page:     page,
		PageSize: pageSize,
		Items:    make([]ResellerTaskItem, 0),
	}
	if customer == nil || customer.UserId <= 0 {
		return taskPage, nil
	}

	startBound := customer.JoinedAt
	if startTimestamp != nil && *startTimestamp > startBound {
		startBound = *startTimestamp
	}

	query := DB.Model(&Task{}).
		Where("user_id = ? AND submit_time >= ?", customer.UserId, startBound)
	if endTimestamp != nil {
		query = query.Where("submit_time <= ?", *endTimestamp)
	}
	if taskID != nil {
		query = query.Where("task_id = ?", *taskID)
	}

	if err := query.Count(&taskPage.Total).Error; err != nil {
		return nil, err
	}

	rows := make([]resellerTaskRow, 0, pageSize)
	offset := (page - 1) * pageSize
	if err := query.Select("id, user_id, task_id, platform, action, status, progress, submit_time, start_time, finish_time, properties").
		Order("submit_time DESC").
		Order("id DESC").
		Offset(offset).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	taskPage.Items = make([]ResellerTaskItem, 0, len(rows))
	for _, row := range rows {
		taskPage.Items = append(taskPage.Items, ResellerTaskItem{
			CustomerId:  customer.Id,
			TaskId:      row.TaskID,
			Platform:    string(row.Platform),
			Model:       strings.TrimSpace(row.Properties.OriginModelName),
			Action:      row.Action,
			Status:      string(row.Status),
			Progress:    row.Progress,
			SubmittedAt: row.SubmitTime,
			StartedAt:   row.StartTime,
			FinishedAt:  row.FinishTime,
		})
	}
	return taskPage, nil
}

func ListResellerTasks(resellerId int, page int, pageSize int, startTimestamp *int64, endTimestamp *int64, taskID *string) (*ResellerTaskPage, error) {
	taskPage := &ResellerTaskPage{
		Page:     page,
		PageSize: pageSize,
		Items:    make([]ResellerTaskItem, 0),
	}

	customers, err := ListResellerCustomerRecords(resellerId, false)
	if err != nil {
		return nil, err
	}

	userCustomerMap := make(map[int]ResellerCustomerRecord, len(customers))
	for _, customer := range customers {
		if customer.UserId <= 0 {
			continue
		}
		current, ok := userCustomerMap[customer.UserId]
		if !ok || customer.JoinedAt > current.JoinedAt || (customer.JoinedAt == current.JoinedAt && customer.Id > current.Id) {
			userCustomerMap[customer.UserId] = customer
		}
	}

	var scope *gorm.DB
	hasCustomerWithUser := false
	for _, customer := range userCustomerMap {
		startBound := customer.JoinedAt
		if startTimestamp != nil && *startTimestamp > startBound {
			startBound = *startTimestamp
		}
		if scope == nil {
			scope = DB.Where("user_id = ? AND submit_time >= ?", customer.UserId, startBound)
		} else {
			scope = scope.Or("user_id = ? AND submit_time >= ?", customer.UserId, startBound)
		}
		hasCustomerWithUser = true
	}
	if !hasCustomerWithUser {
		return taskPage, nil
	}

	query := DB.Model(&Task{}).Where(scope)
	if endTimestamp != nil {
		query = query.Where("submit_time <= ?", *endTimestamp)
	}
	if taskID != nil {
		query = query.Where("task_id = ?", *taskID)
	}

	if err := query.Count(&taskPage.Total).Error; err != nil {
		return nil, err
	}

	rows := make([]resellerTaskRow, 0, pageSize)
	offset := (page - 1) * pageSize
	if err := query.Select("id, user_id, task_id, platform, action, status, progress, submit_time, start_time, finish_time, properties").
		Order("submit_time DESC").
		Order("id DESC").
		Offset(offset).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	taskPage.Items = make([]ResellerTaskItem, 0, len(rows))
	for _, row := range rows {
		customer, ok := userCustomerMap[row.UserID]
		if !ok {
			continue
		}
		taskPage.Items = append(taskPage.Items, ResellerTaskItem{
			CustomerId:  customer.Id,
			TaskId:      row.TaskID,
			Platform:    string(row.Platform),
			Model:       strings.TrimSpace(row.Properties.OriginModelName),
			Action:      row.Action,
			Status:      string(row.Status),
			Progress:    row.Progress,
			SubmittedAt: row.SubmitTime,
			StartedAt:   row.StartTime,
			FinishedAt:  row.FinishTime,
		})
	}
	return taskPage, nil
}

func parseResellerUsageTokenDetails(raw string) (int64, int64, int64, int64) {
	if strings.TrimSpace(raw) == "" {
		return 0, 0, 0, 0
	}
	var usage resellerTaskUsageJSON
	if err := common.UnmarshalJsonStr(raw, &usage); err != nil {
		return 0, 0, 0, 0
	}
	promptTokens := usage.PromptTokens
	if promptTokens == 0 {
		promptTokens = usage.InputTokens
	}
	completionTokens := usage.CompletionTokens
	if completionTokens == 0 {
		completionTokens = usage.OutputTokens
	}
	cachedTokens := usage.CachedTokens
	if cachedTokens == 0 {
		cachedTokens = usage.CacheTokens
	}
	if cachedTokens == 0 {
		cachedTokens = usage.PromptTokensDetails.CachedTokens
	}
	if cachedTokens == 0 {
		cachedTokens = usage.PromptCacheHitTokens
	}
	if cachedTokens == 0 {
		cachedTokens = usage.CacheReadInputTokens
	}
	totalTokens := usage.TotalTokens
	if totalTokens == 0 {
		totalTokens = promptTokens + completionTokens
	}
	return max(promptTokens, 0), max(completionTokens, 0), max(cachedTokens, 0), max(totalTokens, 0)
}
