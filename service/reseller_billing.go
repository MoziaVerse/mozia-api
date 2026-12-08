package service

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

func quotaInt(value int64) (int, error) {
	converted := int(value)
	if int64(converted) != value {
		return 0, model.ErrResellerQuotaOverflow
	}
	return converted, nil
}

// CustomerQuotaForBase applies the retail pricing rule frozen at pre-consume
// (including cost-plus wholesale markup and custom billingexpr contracts).
// Ordinary users retain the exact historical base quota path.
func CustomerQuotaForBase(relayInfo *relaycommon.RelayInfo, baseQuota int) (int, error) {
	if baseQuota < 0 {
		return 0, model.ErrInvalidResellerPriceRule
	}
	if relayInfo == nil || relayInfo.ResellerBilling == nil {
		return baseQuota, nil
	}
	wholesaleQuota, err := model.ApplyResellerMultiplier(int64(baseQuota), relayInfo.ResellerBilling.WholesaleMultiplierPPM)
	if err != nil {
		return 0, err
	}
	if snap := relayInfo.ResellerBilling.RetailCustomSnapshot; snap != nil {
		evaluated, evalOk := evaluateResellerCustomRetailActual(relayInfo, snap)
		if evalOk {
			if int64(evaluated) < wholesaleQuota {
				return quotaInt(wholesaleQuota)
			}
			return evaluated, nil
		}
	}
	quota, err := model.ApplyResellerMultiplier(int64(baseQuota), relayInfo.ResellerBilling.RetailMultiplierPPM)
	if err != nil {
		return 0, err
	}
	if quota < wholesaleQuota {
		quota = wholesaleQuota
	}
	return quotaInt(quota)
}

func evaluateResellerCustomRetailActual(relayInfo *relaycommon.RelayInfo, snap *billingexpr.BillingSnapshot) (int, bool) {
	if relayInfo == nil || snap == nil {
		return 0, false
	}
	requestInput := billingexpr.RequestInput{}
	if relayInfo.BillingRequestInput != nil {
		requestInput = *relayInfo.BillingRequestInput
	}
	if relayInfo.BillingImageCount != nil {
		requestInput.ImageCount = relayInfo.BillingImageCount
	} else if snap.EstimatedImageCount != nil {
		requestInput.ImageCount = snap.EstimatedImageCount
	}

	if snap.TaskUsageBilling {
		if baseSnap := relayInfo.TieredBillingSnapshot; baseSnap != nil && len(baseSnap.UsageFacts) > 0 {
			requestInput.Usage = baseSnap.UsageFacts
		} else if len(snap.UsageFacts) > 0 {
			requestInput.Usage = snap.UsageFacts
		}
		res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, requestInput)
		if err != nil {
			return 0, false
		}
		noteQuotaClamp(relayInfo, res.Clamp)
		return res.ActualQuotaAfterGroup, true
	}

	usage := relayInfo.ResellerBilling.ActualUsage
	if usage == nil {
		if relayInfo.ResellerBilling.TotalTokens == 0 && relayInfo.ResellerBilling.PromptTokens == 0 && relayInfo.ResellerBilling.CompletionTokens == 0 {
			if snap.EstimatedBillingUnit == billingexpr.BillingUnitRequest {
				res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, requestInput)
				if err == nil {
					noteQuotaClamp(relayInfo, res.Clamp)
					return res.ActualQuotaAfterGroup, true
				}
			}
			return 0, false
		}
		usage = &dto.Usage{
			PromptTokens:     int(relayInfo.ResellerBilling.PromptTokens),
			CompletionTokens: int(relayInfo.ResellerBilling.CompletionTokens),
			TotalTokens:      int(relayInfo.ResellerBilling.TotalTokens),
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens: int(relayInfo.ResellerBilling.CachedTokens),
			},
		}
	}
	usedVars := billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	isClaudeSemantic := usage.UsageSemantic == "anthropic"
	tokenParams := BuildTieredTokenParams(usage, isClaudeSemantic, usedVars)
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, tokenParams, requestInput)
	if err != nil {
		return 0, false
	}
	noteQuotaClamp(relayInfo, res.Clamp)
	return res.ActualQuotaAfterGroup, true
}

func buildResellerCustomRetailSnapshot(relayInfo *relaycommon.RelayInfo, expr string, currency string) (*billingexpr.BillingSnapshot, int64, error) {
	expr = strings.TrimSpace(expr)
	exprHash := billingexpr.ExprHashString(expr)
	scale, ok := billing_setting.CurrencyToBaseUnitScale(currency)
	if !ok || scale <= 0 {
		scale = 1.0
	}
	quotaPerUnit := common.QuotaPerUnit * scale

	requestInput := billingexpr.RequestInput{}
	if relayInfo.BillingRequestInput != nil {
		requestInput = *relayInfo.BillingRequestInput
	}
	if relayInfo.BillingImageCount != nil {
		requestInput.ImageCount = relayInfo.BillingImageCount
	}

	usedVars := billingexpr.UsedVarsByHash(expr, exprHash)
	if baseSnap := relayInfo.TieredBillingSnapshot; (baseSnap != nil && baseSnap.TaskUsageBilling) || usedVars["u"] {
		var usageFacts map[string]any
		if baseSnap != nil && len(baseSnap.UsageFacts) > 0 {
			usageFacts = baseSnap.UsageFacts
			requestInput.Usage = usageFacts
		}
		snap := &billingexpr.BillingSnapshot{
			BillingMode:      billing_setting.BillingModeTieredExpr,
			ModelName:        relayInfo.GetBillingModelName(),
			ExprString:       expr,
			ExprHash:         exprHash,
			GroupRatio:       1.0,
			QuotaPerUnit:     quotaPerUnit,
			ExprVersion:      billingexpr.ExprVersion(expr),
			TaskUsageBilling: true,
			UsageFacts:       usageFacts,
		}
		res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, requestInput)
		if err != nil {
			return nil, 0, err
		}
		snap.EstimatedTier = res.MatchedTier
		snap.EstimatedBillingUnit = res.BillingUnit
		snap.EstimatedFixedPrice = res.FixedPrice
		snap.EstimatedQuotaBeforeGroup = res.ActualQuotaBeforeGroup
		snap.EstimatedQuotaAfterGroup = res.ActualQuotaAfterGroup
		return snap, int64(res.ActualQuotaAfterGroup), nil
	}

	preConsumeMult, err := operation_setting.InputPreConsumeMultiplier()
	if err != nil || preConsumeMult <= 0 {
		preConsumeMult = 1
	}
	estP := relayInfo.GetEstimatePromptTokens()
	if estP == 0 && relayInfo.TieredBillingSnapshot != nil {
		estP = relayInfo.TieredBillingSnapshot.EstimatedPromptTokens
	}
	estP = max(estP, 0)
	rawCost, trace, err := billingexpr.RunExprByHashWithRequest(expr, exprHash, billingexpr.TokenParams{
		P:   float64(estP),
		C:   0,
		Len: float64(estP),
	}, requestInput)
	if err != nil {
		return nil, 0, err
	}
	quotaBeforeGroup := rawCost / 1_000_000 * quotaPerUnit
	if trace.BillingUnit != billingexpr.BillingUnitRequest {
		quotaBeforeGroup *= preConsumeMult
	}
	estimated, err := billingexpr.QuotaRoundStrict(quotaBeforeGroup)
	if err != nil {
		return nil, 0, err
	}
	snap := &billingexpr.BillingSnapshot{
		EstimatedImageCount:       trace.ImageCount,
		BillingMode:               billing_setting.BillingModeTieredExpr,
		ModelName:                 relayInfo.GetBillingModelName(),
		ExprString:                expr,
		ExprHash:                  exprHash,
		GroupRatio:                1.0,
		EstimatedPromptTokens:     estP,
		EstimatedCompletionTokens: 0,
		PreConsumeMultiplier:      preConsumeMult,
		EstimatedQuotaBeforeGroup: quotaBeforeGroup,
		EstimatedQuotaAfterGroup:  estimated,
		EstimatedTier:             trace.MatchedTier,
		EstimatedBillingUnit:      trace.BillingUnit,
		EstimatedFixedPrice:       trace.FixedPrice,
		QuotaPerUnit:              quotaPerUnit,
		ExprVersion:               billingexpr.ExprVersion(expr),
	}
	return snap, int64(estimated), nil
}

// CaptureResellerBillingUsage stores request usage and structured token counters
// on the internal relay context. It is persisted with the settlement snapshot
// and is never included in customer-facing responses.
func CaptureResellerBillingUsage(relayInfo *relaycommon.RelayInfo, usage any) {
	if relayInfo == nil || relayInfo.ResellerBilling == nil || usage == nil {
		return
	}
	switch u := usage.(type) {
	case *dto.Usage:
		if u != nil {
			copied := *u
			relayInfo.ResellerBilling.ActualUsage = &copied
			relayInfo.ResellerBilling.PromptTokens = int64(max(u.PromptTokens, 0))
			relayInfo.ResellerBilling.CompletionTokens = int64(max(u.CompletionTokens, 0))
			relayInfo.ResellerBilling.CachedTokens = int64(max(u.PromptTokensDetails.CachedTokens, 0))
			total := u.TotalTokens
			if total == 0 {
				total = u.PromptTokens + u.CompletionTokens
			}
			relayInfo.ResellerBilling.TotalTokens = int64(max(total, 0))
		}
	case *dto.RealtimeUsage:
		if u != nil {
			relayInfo.ResellerBilling.PromptTokens = int64(max(u.InputTokens, 0))
			relayInfo.ResellerBilling.CompletionTokens = int64(max(u.OutputTokens, 0))
			relayInfo.ResellerBilling.CachedTokens = int64(max(u.InputTokenDetails.CachedTokens, 0))
			total := u.TotalTokens
			if total == 0 {
				total = u.InputTokens + u.OutputTokens
			}
			relayInfo.ResellerBilling.TotalTokens = int64(max(total, 0))
		}
	}
	encoded, err := common.Marshal(usage)
	if err == nil {
		relayInfo.ResellerBilling.UsageJSON = string(encoded)
		if relayInfo.ResellerBilling.PromptTokens == 0 && relayInfo.ResellerBilling.CompletionTokens == 0 && relayInfo.ResellerBilling.TotalTokens == 0 {
			var parsed struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				CachedTokens     int64 `json:"cached_tokens"`
				CacheTokens      int64 `json:"cache_tokens"`
				InputTokens      int64 `json:"input_tokens"`
				OutputTokens     int64 `json:"output_tokens"`
				TotalTokens      int64 `json:"total_tokens"`
			}
			if common.Unmarshal(encoded, &parsed) == nil {
				p := parsed.PromptTokens
				if p == 0 {
					p = parsed.InputTokens
				}
				c := parsed.CompletionTokens
				if c == 0 {
					c = parsed.OutputTokens
				}
				cr := parsed.CachedTokens
				if cr == 0 {
					cr = parsed.CacheTokens
				}
				tot := parsed.TotalTokens
				if tot == 0 {
					tot = p + c
				}
				relayInfo.ResellerBilling.PromptTokens = max(p, 0)
				relayInfo.ResellerBilling.CompletionTokens = max(c, 0)
				relayInfo.ResellerBilling.CachedTokens = max(cr, 0)
				relayInfo.ResellerBilling.TotalTokens = max(tot, 0)
			}
		}
	}
}

func prepareResellerBilling(relayInfo *relaycommon.RelayInfo, estimatedBaseQuota int) (int, bool, *types.NewAPIError) {
	if relayInfo == nil {
		return 0, false, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if relayInfo.ResellerBilling != nil {
		customerQuota, err := CustomerQuotaForBase(relayInfo, estimatedBaseQuota)
		if err != nil {
			return 0, false, types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		}
		return customerQuota, false, nil
	}

	customer, err := model.ResolveResellerBillingCustomer(relayInfo.UserId)
	if err != nil {
		return 0, false, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	if customer == nil {
		return estimatedBaseQuota, false, nil
	}

	now := common.GetTimestamp()
	wholesale, err := model.ResolveResellerWholesalePrice(customer.ResellerId, relayInfo.OriginModelName, now)
	if err != nil {
		return 0, false, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	retail, err := model.ResolveResellerRetailPriceWithPlan(customer.ResellerId, customer.CustomerId, customer.PricePlanId, relayInfo.OriginModelName, now)
	if err != nil {
		return 0, false, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}

	estimatedWholesaleQuota, err := model.ApplyResellerMultiplier(int64(estimatedBaseQuota), wholesale.MultiplierPPM)
	if err != nil {
		return 0, false, types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
	}

	var customRetailSnap *billingexpr.BillingSnapshot
	var estimatedCustomerQuota int64
	retailMultiplierPPM := retail.MultiplierPPM
	if retail.Mode == model.ResellerPriceModeCustomExpr && retail.CustomExpr != "" {
		var customErr error
		customRetailSnap, estimatedCustomerQuota, customErr = buildResellerCustomRetailSnapshot(relayInfo, retail.CustomExpr, retail.Currency)
		if customErr != nil {
			return 0, false, types.NewError(customErr, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		}
		if estimatedCustomerQuota < estimatedWholesaleQuota {
			estimatedCustomerQuota = estimatedWholesaleQuota
		}
		if retailMultiplierPPM <= 0 {
			retailMultiplierPPM = max(wholesale.MultiplierPPM, model.ResellerDefaultMultiplierPPM)
		}
	} else {
		if retail.MultiplierPPM < wholesale.MultiplierPPM {
			return 0, false, types.NewError(model.ErrResellerPriceMarginConflict, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		}
		estimatedCustomerQuota, err = model.ApplyResellerMultiplier(int64(estimatedBaseQuota), retail.MultiplierPPM)
		if err != nil {
			return 0, false, types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		}
	}

	settlement, created, err := model.PrepareResellerRequestSettlement(&model.ResellerRequestSettlement{
		RequestId: relayInfo.RequestId, ResellerId: customer.ResellerId, CustomerId: customer.CustomerId,
		UserId: customer.UserId, PricePlanId: retail.PricePlanId, ModelName: relayInfo.OriginModelName,
		WholesaleRuleId: wholesale.RuleId, WholesaleRuleVersion: wholesale.RuleVersion,
		WholesaleMultiplierPPM: wholesale.MultiplierPPM,
		RetailRuleId:           retail.RuleId, RetailRuleVersion: retail.RuleVersion,
		RetailMultiplierPPM: retailMultiplierPPM,
		EstimatedBaseQuota:  int64(estimatedBaseQuota), EstimatedCustomerQuota: estimatedCustomerQuota,
		EstimatedWholesaleQuota: estimatedWholesaleQuota,
		UsageJSON:               "",
	})
	if err != nil {
		if errors.Is(err, model.ErrResellerWholesaleBalanceInsufficient) {
			return 0, false, types.NewErrorWithStatusCode(
				errors.New("service quota unavailable, please contact your service administrator"),
				types.ErrorCode("reseller_wholesale_balance_insufficient"),
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
			)
		}
		return 0, false, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	if !created {
		return 0, false, types.NewError(model.ErrResellerSettlementConflict, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	relayInfo.ResellerBilling = &relaycommon.ResellerBillingContext{
		SettlementRequestId:    settlement.RequestId,
		ResellerId:             settlement.ResellerId,
		CustomerId:             settlement.CustomerId,
		PricePlanId:            settlement.PricePlanId,
		RetailMode:             retail.Mode,
		RetailMultiplierPPM:    settlement.RetailMultiplierPPM,
		RetailCustomSnapshot:   customRetailSnap,
		WholesaleMultiplierPPM: settlement.WholesaleMultiplierPPM,
	}
	customerQuota, err := quotaInt(settlement.EstimatedCustomerQuota)
	if err != nil {
		failNewResellerBillingSettlement(relayInfo, created)
		return 0, false, types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
	}
	return customerQuota, created, nil
}

func resellerActualQuotas(relayInfo *relaycommon.RelayInfo, actualBaseQuota int) (int, int64, error) {
	customerQuota, err := CustomerQuotaForBase(relayInfo, actualBaseQuota)
	if err != nil {
		return 0, 0, err
	}
	wholesaleQuota, err := model.ApplyResellerMultiplier(int64(actualBaseQuota), relayInfo.ResellerBilling.WholesaleMultiplierPPM)
	if err != nil {
		return 0, 0, err
	}
	return customerQuota, wholesaleQuota, nil
}

func beginResellerBillingSettlement(relayInfo *relaycommon.RelayInfo, actualBaseQuota int) (int, error) {
	if relayInfo == nil || relayInfo.ResellerBilling == nil {
		return actualBaseQuota, nil
	}
	customerQuota, wholesaleQuota, err := resellerActualQuotas(relayInfo, actualBaseQuota)
	if err != nil {
		return 0, err
	}
	usageJSON := relayInfo.ResellerBilling.UsageJSON
	if usageJSON == "" {
		encoded, marshalErr := common.Marshal(map[string]any{"base_quota": actualBaseQuota, "kind": "per_call"})
		if marshalErr != nil {
			return 0, marshalErr
		}
		usageJSON = string(encoded)
	}
	if err := model.BeginResellerSettlementWithDetails(
		relayInfo.ResellerBilling.SettlementRequestId,
		int64(actualBaseQuota), int64(customerQuota), wholesaleQuota, usageJSON,
		model.ResellerSettlementDetails{
			PromptTokens:     relayInfo.ResellerBilling.PromptTokens,
			CompletionTokens: relayInfo.ResellerBilling.CompletionTokens,
			CachedTokens:     relayInfo.ResellerBilling.CachedTokens,
			TotalTokens:      relayInfo.ResellerBilling.TotalTokens,
			FundingSource:    relayInfo.BillingSource,
		},
	); err != nil {
		return 0, err
	}
	return customerQuota, nil
}

func completeResellerBillingSettlement(relayInfo *relaycommon.RelayInfo) error {
	if relayInfo == nil || relayInfo.ResellerBilling == nil {
		return nil
	}
	return model.CompleteResellerSettlement(relayInfo.ResellerBilling.SettlementRequestId)
}

func failNewResellerBillingSettlement(relayInfo *relaycommon.RelayInfo, created bool) {
	if !created || relayInfo == nil || relayInfo.ResellerBilling == nil {
		return
	}
	_ = model.MarkResellerSettlementFailed(relayInfo.ResellerBilling.SettlementRequestId)
}

func refundResellerSettlement(relayInfo *relaycommon.RelayInfo) error {
	if relayInfo == nil || relayInfo.ResellerBilling == nil {
		return nil
	}
	return model.RefundResellerSettlement(relayInfo.ResellerBilling.SettlementRequestId)
}
