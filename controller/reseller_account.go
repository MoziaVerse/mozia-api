package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const resellerPlanItemBodyLimit = 32 << 10

type resellerAccountAdjustRequest struct {
	DeltaQuota     *int64          `json:"delta_quota"`
	IdempotencyKey string          `json:"idempotency_key"`
	ReferenceType  string          `json:"reference_type"`
	ReferenceId    string          `json:"reference_id"`
	Operator       string          `json:"operator"`
	Note           string          `json:"note"`
	ResellerId     json.RawMessage `json:"reseller_id"`
}

type resellerAccountPolicyRequest struct {
	CreditLimitQuota                 *int64          `json:"credit_limit_quota"`
	WarningThresholdQuota            *int64          `json:"warning_threshold_quota"`
	DefaultWholesaleOfficialDiscount *string         `json:"default_wholesale_official_discount"`
	Operator                         string          `json:"operator"`
	Note                             string          `json:"note"`
	ResellerId                       json.RawMessage `json:"reseller_id"`
}

type resellerPricePlanRequest struct {
	Code          string          `json:"code"`
	Name          string          `json:"name"`
	DefaultMode   string          `json:"default_mode"`
	DefaultFactor string          `json:"default_factor"`
	Description   string          `json:"description"`
	Enabled       *bool           `json:"enabled"`
	IsDefault     *bool           `json:"is_default"`
	ResellerId    json.RawMessage `json:"reseller_id"`
}

type resellerPricePlanItemRequest struct {
	Model      string          `json:"model"`
	Mode       string          `json:"mode"`
	Factor     string          `json:"factor"`
	Currency   string          `json:"currency"`
	CustomExpr string          `json:"custom_expr"`
	Note       string          `json:"note"`
	ResellerId json.RawMessage `json:"reseller_id"`
}

type resellerCustomerPricePlanAssignRequest struct {
	PricePlanId *int64          `json:"price_plan_id"`
	ResellerId  json.RawMessage `json:"reseller_id"`
}

type resellerCustomerGrantRequest struct {
	DeltaQuota     *int            `json:"delta_quota"`
	Source         string          `json:"source"`
	IdempotencyKey string          `json:"idempotency_key"`
	Note           string          `json:"note"`
	ResellerId     json.RawMessage `json:"reseller_id"`
}

type resellerCreateRedemptionsRequest struct {
	Name         string          `json:"name"`
	Quota        int             `json:"quota"`
	Count        int             `json:"count"`
	WalletSource string          `json:"wallet_source"`
	ExpiredTime  int64           `json:"expired_time"`
	ResellerId   json.RawMessage `json:"reseller_id"`
}

func platformActorFromContext(c *gin.Context, fallback string) string {
	actor := strings.TrimSpace(c.GetHeader("X-Platform-Actor-Subject"))
	if actor != "" && model.ValidResellerSubject(actor) {
		return actor
	}
	fallback = strings.TrimSpace(fallback)
	if fallback != "" && model.ValidResellerSubject(fallback) {
		return fallback
	}
	return "platform"
}

// ---------------------------------------------------------------------------
// Platform Reseller Account & Price Plan Endpoints (MOZIA_MEGA_SERVICE_TOKEN)
// ---------------------------------------------------------------------------

func GetResellerPlatformAccount(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	view, err := model.GetResellerAccountView(resellerId)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, view)
}

func AdjustResellerPlatformAccountBalance(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerAccountAdjustRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 || req.DeltaQuota == nil || *req.DeltaQuota == 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	operator := platformActorFromContext(c, req.Operator)
	view, ledger, applied, err := model.AdjustResellerWholesaleBalance(model.ResellerAccountAdjustParams{
		ResellerId:     resellerId,
		DeltaQuota:     *req.DeltaQuota,
		IdempotencyKey: req.IdempotencyKey,
		ReferenceType:  req.ReferenceType,
		ReferenceId:    req.ReferenceId,
		Operator:       operator,
		Note:           req.Note,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	status := http.StatusOK
	if applied {
		status = http.StatusCreated
	}
	writeResellerAdminSuccess(c, status, gin.H{
		"account": view,
		"ledger":  ledger,
		"applied": applied,
	})
}

func UpdateResellerPlatformAccountPolicy(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerAccountPolicyRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	var defaultDiscountPPM *int64
	if req.DefaultWholesaleOfficialDiscount != nil {
		parsed, err := model.ParseResellerMultiplier(*req.DefaultWholesaleOfficialDiscount)
		if err != nil {
			middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid default_wholesale_official_discount")
			return
		}
		defaultDiscountPPM = &parsed
	}
	operator := platformActorFromContext(c, req.Operator)
	view, err := model.UpdateResellerAccountPolicy(model.UpdateResellerAccountPolicyParams{
		ResellerId:                          resellerId,
		CreditLimitQuota:                    req.CreditLimitQuota,
		WarningThresholdQuota:               req.WarningThresholdQuota,
		DefaultWholesaleOfficialDiscountPPM: defaultDiscountPPM,
		Operator:                            operator,
		Note:                                req.Note,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, view)
}

func ListResellerPlatformAccountLedgers(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	page, pageSize, ok := resellerTaskPageQuery(c)
	if !ok {
		return
	}
	entryType, ok := optionalSafeQueryText(c, "entry_type")
	if !ok {
		return
	}
	filter := ""
	if entryType != nil {
		filter = *entryType
	}
	result, err := model.ListResellerAccountLedgers(resellerId, page, pageSize, filter)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, result)
}

func ListResellerPlatformPricePlans(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	plans, err := model.ListResellerPricePlans(resellerId)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, plans)
}

func GrantResellerPlatformCustomerQuota(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	customerId, ok := resellerCustomerPathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerCustomerGrantRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 || req.DeltaQuota == nil || *req.DeltaQuota == 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	operator := platformActorFromContext(c, "")
	result, err := model.GrantOrAdjustResellerCustomerQuota(model.ResellerCustomerQuotaGrantParams{
		ResellerId:     resellerId,
		CustomerId:     customerId,
		DeltaQuota:     *req.DeltaQuota,
		Source:         req.Source,
		IdempotencyKey: req.IdempotencyKey,
		Operator:       operator,
		Note:           req.Note,
	}, true)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, result)
}

func AssignResellerPlatformCustomerPricePlan(c *gin.Context) {
	resellerId, ok := positivePathID(c)
	if !ok {
		return
	}
	customerId, ok := resellerCustomerPathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerCustomerPricePlanAssignRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 || req.PricePlanId == nil || *req.PricePlanId < 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	customer, err := model.AssignResellerCustomerPricePlan(resellerId, customerId, *req.PricePlanId, true)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, customer)
}

// ---------------------------------------------------------------------------
// Reseller Tenant Management Endpoints (MATRIX_RESELLER_MANAGEMENT_TOKEN)
// ---------------------------------------------------------------------------

func GetResellerManagementAccount(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	view, err := model.GetResellerAccountView(resellerContext.ResellerId)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, view)
}

func ListResellerManagementAccountLedgers(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	page, pageSize, ok := resellerTaskPageQuery(c)
	if !ok {
		return
	}
	entryType, ok := optionalSafeQueryText(c, "entry_type")
	if !ok {
		return
	}
	filter := ""
	if entryType != nil {
		filter = *entryType
	}
	result, err := model.ListResellerAccountLedgers(resellerContext.ResellerId, page, pageSize, filter)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, result)
}

func ListResellerManagementPricePlans(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	plans, err := model.ListResellerPricePlans(resellerContext.ResellerId)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, plans)
}

func CreateResellerManagementPricePlan(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerPricePlanRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	plan, err := model.CreateResellerPricePlan(model.SaveResellerPricePlanParams{
		ResellerId:    resellerContext.ResellerId,
		Code:          req.Code,
		Name:          req.Name,
		DefaultMode:   req.DefaultMode,
		DefaultFactor: req.DefaultFactor,
		Description:   req.Description,
		Enabled:       req.Enabled,
		IsDefault:     req.IsDefault,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusCreated, plan)
}

func UpdateResellerManagementPricePlan(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	planId, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || planId < 1 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerPricePlanRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	plan, err := model.UpdateResellerPricePlan(resellerContext.ResellerId, planId, model.SaveResellerPricePlanParams{
		ResellerId:    resellerContext.ResellerId,
		Name:          req.Name,
		DefaultMode:   req.DefaultMode,
		DefaultFactor: req.DefaultFactor,
		Description:   req.Description,
		Enabled:       req.Enabled,
		IsDefault:     req.IsDefault,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, plan)
}

func DeleteResellerManagementPricePlan(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	planId, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || planId < 1 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	if err := model.DeleteResellerPricePlan(resellerContext.ResellerId, planId); err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, gin.H{"deleted_id": planId})
}

func UpsertResellerManagementPricePlanItem(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	planId, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || planId < 1 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	body, ok := resellerRequestBody(c, resellerPlanItemBodyLimit)
	if !ok {
		return
	}
	var req resellerPricePlanItemRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	if !common.StringsContains(resellerPricingModels(), strings.TrimSpace(req.Model)) {
		handleResellerAccountError(c, model.ErrResellerPricingModelUnavailable)
		return
	}
	item, err := model.UpsertResellerPricePlanItem(model.UpsertResellerPricePlanItemParams{
		ResellerId:  resellerContext.ResellerId,
		PricePlanId: planId,
		ModelName:   req.Model,
		Mode:        req.Mode,
		Factor:      req.Factor,
		Currency:    req.Currency,
		CustomExpr:  req.CustomExpr,
		Note:        req.Note,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, item)
}

func DeleteResellerManagementPricePlanItem(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	planId, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || planId < 1 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	modelName, ok := optionalSafeQueryText(c, "model")
	if !ok || modelName == nil {
		if ok {
			middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		}
		return
	}
	if err := model.DeleteResellerPricePlanItem(resellerContext.ResellerId, planId, *modelName); err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, gin.H{"price_plan_id": planId, "model": *modelName})
}

func AssignResellerManagementCustomerPricePlan(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller pricing write forbidden")
		return
	}
	customerId, ok := positivePathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerCustomerPricePlanAssignRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 || req.PricePlanId == nil || *req.PricePlanId < 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	customer, err := model.AssignResellerCustomerPricePlan(resellerContext.ResellerId, customerId, *req.PricePlanId, resellerContext.Role == model.ResellerRoleOwner)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, customer)
}

func GrantResellerManagementCustomerQuota(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller write forbidden")
		return
	}
	customerId, ok := positivePathID(c)
	if !ok {
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerCustomerGrantRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 || req.DeltaQuota == nil || *req.DeltaQuota == 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	result, err := model.GrantOrAdjustResellerCustomerQuota(model.ResellerCustomerQuotaGrantParams{
		ResellerId:     resellerContext.ResellerId,
		CustomerId:     customerId,
		DeltaQuota:     *req.DeltaQuota,
		Source:         req.Source,
		IdempotencyKey: req.IdempotencyKey,
		Operator:       resellerContext.Subject,
		Note:           req.Note,
	}, resellerContext.Role == model.ResellerRoleOwner)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, result)
}

func ListResellerManagementRedemptions(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	page, pageSize, ok := resellerTaskPageQuery(c)
	if !ok {
		return
	}
	result, err := model.ListResellerRedemptionCodes(resellerContext.ResellerId, page, pageSize)
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, result)
}

func CreateResellerManagementRedemptions(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller write forbidden")
		return
	}
	body, ok := resellerRequestBody(c, resellerManagementBodyLimit)
	if !ok {
		return
	}
	var req resellerCreateRedemptionsRequest
	if common.Unmarshal(body, &req) != nil || len(req.ResellerId) != 0 {
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, "invalid request")
		return
	}
	result, err := model.CreateResellerRedemptionCodes(model.CreateResellerRedemptionParams{
		ResellerId:   resellerContext.ResellerId,
		Name:         req.Name,
		Quota:        req.Quota,
		Count:        req.Count,
		WalletSource: req.WalletSource,
		ExpiredTime:  req.ExpiredTime,
	})
	if err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusCreated, result)
}

func DeleteResellerManagementRedemption(c *gin.Context) {
	resellerContext, ok := resellerManagementContext(c)
	if !ok {
		return
	}
	if !resellerManagementWriteAllowed(resellerContext.Role) {
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, "reseller write forbidden")
		return
	}
	redemptionId, ok := positivePathID(c)
	if !ok {
		return
	}
	if err := model.DeleteResellerRedemptionCode(resellerContext.ResellerId, redemptionId); err != nil {
		handleResellerAccountError(c, err)
		return
	}
	writeResellerAdminSuccess(c, http.StatusOK, gin.H{"deleted_id": redemptionId})
}

func handleResellerAccountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrInvalidResellerAccount),
		errors.Is(err, model.ErrInvalidResellerPricePlan),
		errors.Is(err, model.ErrInvalidResellerPriceRule),
		errors.Is(err, model.ErrInvalidResellerCustomerGrant),
		errors.Is(err, model.ErrInvalidResellerRedemption),
		errors.Is(err, model.ErrResellerQuotaOverflow):
		middleware.AbortResellerRequest(c, http.StatusBadRequest, middleware.ResellerErrorInvalidRequest, err.Error())
	case errors.Is(err, model.ErrResellerNotFound),
		errors.Is(err, model.ErrResellerCustomerNotFound),
		errors.Is(err, model.ErrResellerPricePlanNotFound),
		errors.Is(err, model.ErrResellerRedemptionNotFound):
		middleware.AbortResellerRequest(c, http.StatusNotFound, middleware.ResellerErrorNotFound, err.Error())
	case errors.Is(err, model.ErrResellerWholesaleBalanceInsufficient),
		errors.Is(err, model.ErrMoziaWalletInsufficient):
		middleware.AbortResellerRequest(c, http.StatusConflict, middleware.ResellerErrorInsufficientBalance, err.Error())
	case errors.Is(err, model.ErrResellerPriceMarginConflict):
		middleware.AbortResellerRequest(c, http.StatusConflict, middleware.ResellerErrorPricingMargin, "retail price must be greater than or equal to wholesale price")
	case errors.Is(err, model.ErrResellerPricingModelUnavailable):
		middleware.AbortResellerRequest(c, http.StatusConflict, middleware.ResellerErrorModelUnavailable, "model is unavailable; refresh the model list before changing its price")
	case errors.Is(err, model.ErrResellerPricePlanCodeConflict),
		errors.Is(err, model.ErrResellerDefaultPricePlanLocked),
		errors.Is(err, model.ErrResellerConflict):
		middleware.AbortResellerRequest(c, http.StatusConflict, middleware.ResellerErrorConflict, err.Error())
	case errors.Is(err, model.ErrResellerPricePlanInUse):
		middleware.AbortResellerRequest(c, http.StatusConflict, middleware.ResellerErrorPricePlanInUse, err.Error())
	case errors.Is(err, model.ErrResellerForbidden):
		middleware.AbortResellerRequest(c, http.StatusForbidden, middleware.ResellerErrorForbidden, err.Error())
	default:
		logger.LogError(c.Request.Context(), "reseller account/plan database error: "+err.Error())
		middleware.AbortResellerRequest(c, http.StatusInternalServerError, middleware.ResellerErrorInternal, "internal error")
	}
}
