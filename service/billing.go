package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
	// 资金在 key 本身（self_funded key）：预扣/结算/退款全部由令牌额度那一步完成
	BillingSourceToken = "token"

	ErrorCodeInsufficientResellerWholesaleQuota = types.ErrorCode("reseller_wholesale_balance_insufficient")
)

func isLocalBillingQuotaError(apiErr *types.NewAPIError) bool {
	return types.IsLocalQuotaError(apiErr) || (apiErr != nil && apiErr.GetErrorCode() == ErrorCodeInsufficientResellerWholesaleQuota)
}

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
// 会话已存在时（任务重试换到另一个渠道）把预扣补到 preConsumedQuota，
// 和首次预扣一样必须由余额覆盖。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	customerPreConsumedQuota, settlementCreated, apiErr := prepareResellerBilling(relayInfo, preConsumedQuota)
	if apiErr != nil {
		if relayInfo != nil {
			RecordQuotaErrorLog(c, relayInfo.UserId, relayInfo.OriginModelName, apiErr)
		}
		return apiErr
	}
	if relayInfo != nil && relayInfo.Billing != nil {
		if err := relayInfo.Billing.ReserveBeforeSubmit(customerPreConsumedQuota); err != nil {
			failNewResellerBillingSettlement(relayInfo, settlementCreated)
			var reserveAPIErr *types.NewAPIError
			if errors.As(err, &reserveAPIErr) {
				return reserveAPIErr
			}
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		return nil
	}
	session, apiErr := NewBillingSession(c, relayInfo, customerPreConsumedQuota)
	if apiErr != nil {
		failNewResellerBillingSettlement(relayInfo, settlementCreated)
		RecordQuotaErrorLog(c, relayInfo.UserId, relayInfo.OriginModelName, apiErr)
		reason := "db_or_internal_error"
		if isLocalBillingQuotaError(apiErr) {
			reason = "insufficient_quota"
		}
		metrics.RecordBillingError("pre_consume", reason)
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// RecordQuotaErrorLog records a final local rejection, after billing fallbacks.
// Channel 0 keeps account quota failures separate from upstream channel failures.
func RecordQuotaErrorLog(c *gin.Context, userId int, modelName string, apiErr *types.NewAPIError) {
	if !constant.ErrorLogEnabled || !isLocalBillingQuotaError(apiErr) || !types.IsRecordErrorLog(apiErr) {
		return
	}
	other := model.NewLogOther()
	other.SetPublic("error_stage", "billing")
	other.SetPublic("error_type", apiErr.GetErrorType())
	other.SetPublic("error_code", apiErr.GetErrorCode())
	other.SetPublic("status_code", apiErr.StatusCode)
	if c.Request != nil && c.Request.URL != nil {
		other.SetPublic("request_path", c.Request.URL.Path)
	}
	useTime := 0
	if start := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime); !start.IsZero() {
		useTime = int(time.Since(start).Seconds())
	}
	model.CaptureRequestBodyLog(c)
	model.RecordErrorLog(c, userId, 0, modelName, c.GetString("token_name"), apiErr.MaskSensitiveErrorWithStatusCode(),
		c.GetInt("token_id"), useTime, common.GetContextKeyBool(c, constant.ContextKeyIsStream), c.GetString("group"), other)
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	customerActualQuota, err := beginResellerBillingSettlement(relayInfo, actualQuota)
	if err != nil {
		return err
	}
	if relayInfo.Billing != nil {
		var logCtx context.Context
		if ctx != nil {
			logCtx = ctx
		}
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := customerActualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(logCtx, common.LogText("charging the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(delta),
				logger.FormatQuota(customerActualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(logCtx, common.LogText("refunding the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(-delta),
				logger.FormatQuota(customerActualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(logCtx, common.LogText("pre-consumed quota matches the actual quota, no adjustment: %s (per-request billing)",
				logger.FormatQuota(customerActualQuota),
			))
		}

		if settleErr := relayInfo.Billing.Settle(customerActualQuota); settleErr != nil {
			if session, ok := relayInfo.Billing.(*BillingSession); ok && session.isFinanciallySettled() {
				if completeErr := completeResellerBillingSettlement(relayInfo); completeErr != nil {
					return completeErr
				}
			}
			return settleErr
		}
		if err := completeResellerBillingSettlement(relayInfo); err != nil {
			return err
		}

		// 发送额度通知（订阅计费使用订阅剩余额度；自带资金令牌不触发钱包低余额提醒）
		if customerActualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else if relayInfo.BillingSource != BillingSourceToken {
				checkAndSendQuotaNotify(relayInfo)
			}
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := customerActualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		if err := PostConsumeQuota(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true); err != nil {
			return err
		}
	}
	return completeResellerBillingSettlement(relayInfo)
}
