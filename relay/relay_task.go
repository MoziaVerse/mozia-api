package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/taskbilling"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type TaskSubmitResult struct {
	UpstreamTaskID string
	TaskData       []byte
	ClientResponse any
	Platform       constant.TaskPlatform
	Quota          int
	Immediate      *relaycommon.TaskInfo
	PluginState    []byte
	//PerCallPrice   types.PriceData
}

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，重试时复用同一渠道并轮换 key），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if path == constant.VolcengineVideoTaskPath {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
		}
		body, err := storage.Bytes()
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
		}
		for _, item := range gjson.GetBytes(body, "content").Array() {
			if item.Get("type").String() != "draft_task" {
				continue
			}
			id := item.Get("draft_task.id")
			if id.Type != gjson.String || strings.TrimSpace(id.String()) == "" || info.OriginTaskID != "" {
				return service.TaskErrorWrapperLocal(errors.New("exactly one draft_task.id is required"), "invalid_request", http.StatusBadRequest)
			}
			info.OriginTaskID = id.String()
		}
	}
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if !exist || (path == constant.VolcengineVideoTaskPath && originTask.Platform != constant.TaskPlatformVolcengineVideo) {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else {
			info.OriginModelName = originTask.PublicModelName()
		}
		if info.OriginModelName == "" {
			return service.TaskErrorWrapperLocal(errors.New("original task has no public model name"), "model_not_found", http.StatusBadRequest)
		}
		common.SetContextKey(c, constant.ContextKeyUserVisibleModel, originTask.PublicModelName())
	}

	// 锁定到原始任务的渠道（重试时复用同一渠道，轮换 key）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	info.LockedChannel = ch
	if path == constant.VolcengineVideoTaskPath {
		// Draft IDs belong to the original upstream credential, including on retries.
		if originTask.PrivateData.Key != "" {
			ch.Key = originTask.PrivateData.Key
			ch.ChannelInfo.IsMultiKey = false
		}
		if apiErr := middleware.SetupContextForSelectedChannel(c, ch, info.OriginModelName); apiErr != nil {
			return service.TaskErrorFromAPIError(apiErr)
		}
		info.InitChannelMeta(c)
		return nil
	}

	if originTask.ChannelId != info.ChannelId {
		key, _, newAPIError := ch.GetNextEnabledKey()
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode, common.UpstreamAddresses(c)...)
		}
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, ch.GetBaseURL())
		common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)

		info.ChannelBaseUrl = ch.GetBaseURL()
		info.ChannelId = originTask.ChannelId
		info.ChannelType = ch.Type
		info.ApiKey = key
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
	}

	return nil
}

// ApplyChannelPin copies plugin-declared origin-task facts from the prepare
// context onto RelayInfo and, when the resolved pin retries on the same
// channel, writes LockedChannel. ResolveOriginTask is unchanged.
func ApplyChannelPin(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if info == nil {
		return nil
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	if tasks, ok := common.GetContextKeyType[[]*model.Task](c, constant.ContextKeyOriginTasks); ok {
		refs := make([]relaycommon.OriginTaskRef, 0, len(tasks))
		for _, task := range tasks {
			if task == nil {
				continue
			}
			refs = append(refs, relaycommon.OriginTaskRef{
				TaskID:         task.TaskID,
				UpstreamTaskID: task.GetUpstreamTaskID(),
				Action:         task.Action,
				Status:         string(task.Status),
				Data:           append([]byte(nil), task.Data...),
			})
		}
		info.OriginTasks = refs
	}
	pin, found, _ := service.GetChannelConstraints(c).ResolvedPin()
	if !found || pin.RetryMode != dto.PinRetrySameChannel {
		return nil
	}
	ch, err := model.CacheGetChannel(pin.ChannelId)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "origin_task_channel_disabled", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "origin_task_channel_disabled", http.StatusBadRequest)
	}
	info.LockedChannel = ch
	return nil
}

// ApplyOriginTaskAffinity is the compatibility name for ApplyChannelPin.
func ApplyOriginTaskAffinity(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	return ApplyChannelPin(c, info)
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（重试时补足差额）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 共享控制器编排负责未落库退款、最终额度预留、落库和结算。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	info.InitChannelMeta(c)
	restoreRequestBody, taskErr := applyTaskParamOverride(c, info)
	if taskErr != nil {
		return nil, taskErr
	}
	if restoreRequestBody != nil {
		defer restoreRequestBody()
	}

	// The attempt's late request plugins see the client body before it is
	// validated and priced; a changed body is decoded again.
	if changed, apiErr := requestplugin.TaskAttempt(c, info); apiErr != nil {
		return nil, requestplugin.TaskError(apiErr)
	} else if changed {
		if taskErr := middleware.RefreshTaskPluginRequest(c); taskErr != nil {
			return nil, taskErr
		}
	}

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	platform, adaptor := getTaskAdaptorForRequest(c, platform)
	if adaptor == nil {
		code, message := TaskPlatformUnavailableError(platform)
		return nil, service.TaskErrorWrapperLocal(errors.New(message), code, http.StatusBadRequest)
	}
	// buildSubmitRequest runs during validation and the unreleased plugin
	// contract exposes this host-generated id to that hook.
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}
	adaptor.Init(info)
	// Plugin submit hooks run during ValidateRequestAndSetAction and cache the
	// upstream body. OriginModelName is already seeded on that line (protocol
	// resolved_task_model, legacy submit, or GenRelayInfo original_model), so
	// map before validation. The empty-name CoverTaskActionToModelName
	// synthesis happens after validate and cannot move; skip the late block
	// when early mapping ran so a chain is never applied twice.
	mappedBeforeValidate := info.OriginModelName != ""
	if mappedBeforeValidate {
		info.UpstreamModelName = info.OriginModelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}
	if apiErr := service.EnforceResellerModelAccess(info.UserId, modelName); apiErr != nil {
		return nil, service.TaskErrorFromAPIError(apiErr)
	}

	if !mappedBeforeValidate {
		info.OriginModelName = modelName
		info.UpstreamModelName = modelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}

	// 4. 价格计算：显式固定任务计费（TaskBilling）优先，其次插件/模型 tiered_expr，
	//    最后回退到基础模型价格。重试可能换了插件或渠道，每次尝试都重新定价。
	info.OriginModelName = modelName
	info.TieredBillingSnapshot = nil
	var billingBody []byte
	if provider, ok := adaptor.(channel.TaskBillingRequestProvider); ok {
		var err error
		billingBody, err = provider.BillingRequestBody()
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "invalid_task_billing", http.StatusBadRequest)
		}
	}
	taskBillingEvaluation, taskBillingConfig, hasTaskBillingConfig, err := helper.TaskBillingEvaluation(c, modelName, billingBody)
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_task_billing", http.StatusBadRequest)
	}

	var priceData types.PriceData
	pluginKey := c.GetString("task_plugin_key")
	pinnedValue, _ := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinnedPlugin, _ := pinnedValue.(jsplugin.PinnedPlugin)
	if pinnedPlugin.Plugin != nil {
		pluginKey = pinnedPlugin.Plugin.Meta.Key
	}
	exprStr, overridden, exists := billing_setting.ResolveTaskBillingExpr(pluginKey, modelName, info.UpstreamModelName)
	useTiered := !hasTaskBillingConfig && (exists || billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr)
	// A plugin that also relays the model charges its chat requests with the
	// model-level price. Its tasks share only a per-call price or a usage
	// expression; any other price would charge them a chat price.
	relaysModel := pinnedPlugin.Plugin != nil && pinnedPlugin.Plugin.Meta.RelaysModel(modelName)
	if !hasTaskBillingConfig && exists && !billing_setting.TaskPriceExpr(exprStr, overridden, relaysModel) {
		err = errors.New(i18n.T(c, i18n.MsgRelayTaskPriceNotConfigured, map[string]any{"Model": modelName, "Plugin": pluginKey}))
		return nil, service.TaskErrorWrapper(err, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
	}

	if hasTaskBillingConfig && taskBillingConfig.Mode == taskbilling.ModeTokenParametric {
		if taskBillingEvaluation.TokenPrice == nil {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("token_parametric task billing did not select a token price"),
				"invalid_task_billing",
				http.StatusBadRequest,
			)
		}
		groupRatioInfo := helper.HandleGroupRatio(c, info)
		quota := configuredTaskTokenPreconsumeQuota(taskBillingEvaluation.TokenPrice.UnitPrice, groupRatioInfo.GroupRatio)
		priceData = types.PriceData{
			FreeModel:             quota == 0,
			Quota:                 quota,
			GroupRatioInfo:        groupRatioInfo,
			TaskTokenPrice:        taskBillingEvaluation.TokenPrice,
			TaskTokenQuotaPerUnit: common.QuotaPerUnit,
			TaskBillingMode:       taskBillingConfig.Mode,
			TaskBillingVersion:    taskBillingConfig.Version,
		}
	} else if useTiered {
		provider, supported := adaptor.(channel.TaskUsageFactsProvider)
		if billingexpr.UsesFixedPricing(exprStr) {
			return nil, service.TaskErrorWrapper(fmt.Errorf("fixed pricing is not supported for task usage expressions"), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		if !exists || !supported {
			return nil, service.TaskErrorWrapper(fmt.Errorf("task model %s has no usage expression or meter", modelName), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		sharedModel := pinnedPlugin.Generation.SharedModel(modelName) || pinnedPlugin.Generation.SharedModel(info.UpstreamModelName)
		if sharedModel && pinnedPlugin.Plugin != nil {
			schema, _ := pinnedPlugin.Plugin.Meta.UsageForModels(info.UpstreamModelName, modelName)
			if !billing_setting.TaskExprCompatible(exprStr, schema) {
				return nil, service.TaskErrorWrapper(fmt.Errorf("task model %s pricing is not configured for plugin %s", modelName, pluginKey), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
			}
		}
		var facts map[string]any
		if validatedProvider, ok := adaptor.(channel.TaskValidatedUsageFactsProvider); ok {
			facts, err = validatedProvider.ExtractUsageFactsValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			facts = provider.ExtractUsageFacts(c, info)
		}
		cost, trace, runErr := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: facts})
		if runErr != nil || cost < 0 {
			if runErr == nil {
				runErr = fmt.Errorf("negative task expression result")
			}
			return nil, service.TaskErrorWrapper(runErr, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		groupRatioInfo := helper.HandleGroupRatio(c, info)
		quota, clamp := common.QuotaRoundChecked(cost * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		noteTaskQuotaClamp(info, clamp)
		priceData = types.PriceData{Quota: quota, QuotaToPreConsume: quota, GroupRatioInfo: groupRatioInfo}
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: billing_setting.BillingModeTieredExpr, ModelName: modelName, ExprString: exprStr, ExprHash: billingexpr.ExprHashString(exprStr), GroupRatio: groupRatioInfo.GroupRatio, EstimatedQuotaBeforeGroup: cost * common.QuotaPerUnit, EstimatedQuotaAfterGroup: quota, EstimatedTier: trace.MatchedTier, QuotaPerUnit: common.QuotaPerUnit, ExprVersion: billingexpr.ExprVersion(exprStr), TaskUsageBilling: true, UsageFacts: facts}
	} else {
		priceData, err = helper.ModelPriceHelperPerCall(c, info)
		if err == nil && !hasTaskBillingConfig && relaysModel && !priceData.UsePrice {
			err = errors.New(i18n.T(c, i18n.MsgRelayTaskPriceNotConfigured, map[string]any{"Model": modelName, "Plugin": pluginKey}))
		}
		if err != nil {
			return nil, service.TaskErrorWrapper(err, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
	}
	info.PriceData = priceData
	if apiErr := service.EnforceMoziaQuotaPolicy(c, info.UserId, info.OriginModelName); apiErr != nil {
		return nil, service.TaskErrorFromAPIError(apiErr)
	}
	// 4.5 并发 / 排队 / 频率限制：在预扣费与创建上游任务之前，被拦的请求不产生上游成本。
	if info.Billing == nil { // 仅首次尝试；重试时上游任务已在创建中
		if limitErr := service.CheckTaskSubmitLimit(c, info.UserId, info.UserGroup, info.TokenGroup, info.OriginModelName); limitErr != nil {
			if d, ok := limitErr.Data.(*service.TaskLimitDecision); ok && d.RetryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(d.RetryAfter))
			}
			return nil, limitErr
		}
	}

	// 5. 显式固定任务计费优先；未配置且非 tiered_expr 时让适配器根据用户请求提供 OtherRatios。
	if hasTaskBillingConfig {
		if taskBillingConfig.Mode != taskbilling.ModeTokenParametric && !info.PriceData.UsePrice {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("task billing for model %s requires a ModelPrice", modelName),
				"invalid_task_billing",
				http.StatusBadRequest,
			)
		}
		if taskBillingConfig.Mode != taskbilling.ModeTokenParametric {
			info.PriceData.TaskBillingMode = taskBillingConfig.Mode
			info.PriceData.TaskBillingVersion = taskBillingConfig.Version
			for k, v := range taskBillingEvaluation.Ratios {
				info.PriceData.AddOtherRatio(k, v)
			}
			info.PriceData.TaskBillingSurcharge = taskBillingEvaluation.Surcharge
		}
	} else if info.TieredBillingSnapshot == nil {
		var estimatedRatios map[string]float64
		if validatedProvider, ok := adaptor.(channel.TaskValidatedBillingProvider); ok {
			estimatedRatios, err = validatedProvider.EstimateBillingValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			estimatedRatios = adaptor.EstimateBilling(c, info)
		}
		if len(estimatedRatios) > 0 {
			for k, v := range estimatedRatios {
				info.PriceData.AddOtherRatio(k, v)
			}
		}
		if !info.PriceData.UsePrice && relaycommon.TaskRequestHasReferenceVideo(c) {
			if ratio, ok := ratio_setting.GetVideoInputRatio(modelName); ok {
				info.PriceData.AddOtherRatio("video_input", ratio)
			}
		}
	}

	// 6. 将 OtherRatios 应用到基础额度（饱和转换，防止溢出成负数）
	if hasTaskBillingConfig && taskBillingConfig.Mode != taskbilling.ModeTokenParametric {
		quota, clamp := configuredTaskBillingQuota(info.PriceData)
		info.PriceData.Quota = quota
		noteTaskQuotaClamp(info, clamp)
		if info.PriceData.Quota > 0 {
			info.PriceData.FreeModel = false
		}
	} else if !hasTaskBillingConfig && info.TieredBillingSnapshot == nil && !common.StringsContains(constant.TaskPricePatches, modelName) {
		quotaWithRatios := info.PriceData.ApplyOtherRatiosToFloat(float64(info.PriceData.Quota))
		quota, clamp := common.QuotaFromFloatChecked(quotaWithRatios)
		info.PriceData.Quota = quota
		noteTaskQuotaClamp(info, clamp)
	}

	// 7. 预扣费：首次尝试创建计费会话；重试时会话已存在，换到更贵的渠道要在
	//    发起上游请求前补足预扣，余额不足就不发请求。
	if info.Billing != nil || !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, info.PriceData.Quota, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	}

	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	// The egress request plugins check the body the attempt sends; the
	// reservation of a stopped attempt is refunded.
	requestBody, apiErr := requestplugin.TaskEgress(c, info, requestBody)
	if apiErr != nil {
		return nil, requestplugin.TaskError(apiErr)
	}

	// 9. 发送请求
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if resp == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("upstream returned an empty response"), "fail_to_fetch_task", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	// Any 2xx is a successful submission: task APIs commonly answer 201 Created
	// or 202 Accepted, and parseSubmitResponse receives the exact status code.
	if resp.StatusCode/100 != 2 {
		responseBody, _ := io.ReadAll(resp.Body)
		taskErr := service.TaskErrorWrapper(fmt.Errorf("%s", string(responseBody)), "fail_to_fetch_task", resp.StatusCode, common.UpstreamAddresses(c)...)
		if platform == constant.TaskPlatformVolcengineVideo {
			var errorResponse struct {
				Error json.RawMessage `json:"error"`
			}
			if common.Unmarshal(responseBody, &errorResponse) == nil && common.GetJsonType(errorResponse.Error) == "object" {
				taskErr.Data = errorResponse.Error
			}
		}
		return nil, taskErr
	}

	// 10. Parse only. The controller presents the response after the durable
	// task barrier and billing settlement.
	parsed, taskErr := adaptor.ParseResponse(c, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}
	if parsed == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("task adaptor returned an empty response"), "plugin_submit_response_invalid", http.StatusBadGateway)
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusFailure {
		finalQuota = 0
	} else if snap := info.TieredBillingSnapshot; snap != nil {
		if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusSuccess && len(parsed.Immediate.UsageFacts) > 0 {
			settlement, facts, err := service.EvaluateTaskCompletionUsage(snap, parsed.Immediate.UsageFacts)
			if err != nil {
				logger.LogWarn(c, common.LogText("task immediate usage settlement failed; retaining reserved quota: %v", err))
			} else {
				finalQuota = settlement.ActualQuotaAfterGroup
				snap.UsageFacts = facts
				snap.EstimatedTier = settlement.MatchedTier
				noteTaskQuotaClamp(info, settlement.Clamp)
			}
		}
	} else if !hasTaskBillingConfig {
		if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, parsed.TaskData); len(adjustedRatios) > 0 {
			if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
				// 基于调整后的 ratios 重新计算 quota
				finalQuota = adjustedQuota
				info.PriceData.ReplaceOtherRatios(adjustedRatios)
				info.PriceData.Quota = finalQuota
			}
		}
	}

	info.PriceData.Quota = finalQuota

	return &TaskSubmitResult{
		UpstreamTaskID: parsed.UpstreamTaskID,
		TaskData:       parsed.TaskData,
		ClientResponse: parsed.ClientResponse,
		Platform:       platform,
		Quota:          finalQuota,
		Immediate:      parsed.Immediate,
		PluginState:    parsed.PluginState,
	}, nil
}

// applyTaskParamOverride makes the selected channel's effective JSON body
// available to task validation, billing estimation, and request conversion.
// The controller retries with the original body, so each channel gets a clean
// input instead of inheriting a previous channel's overrides.
func applyTaskParamOverride(c *gin.Context, info *relaycommon.RelayInfo) (func(), *dto.TaskError) {
	if info == nil || len(info.ParamOverride) == 0 ||
		!strings.HasPrefix(c.GetHeader("Content-Type"), "application/json") {
		return nil, nil
	}

	originalStorage, err := common.GetBodyStorage(c)
	if err != nil {
		statusCode := http.StatusBadRequest
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			statusCode = http.StatusRequestEntityTooLarge
		}
		return nil, service.TaskErrorWrapperLocal(err, "read_request_body_failed", statusCode)
	}
	originalJSON, err := originalStorage.Bytes()
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}

	overriddenJSON, err := relaycommon.ApplyParamOverrideWithRelayInfo(originalJSON, info)
	if err != nil {
		apiErr := newAPIErrorFromParamOverride(err)
		taskErr := service.TaskErrorFromAPIError(apiErr)
		taskErr.LocalError = types.IsSkipRetryError(apiErr)
		return nil, taskErr
	}
	if bytes.Equal(originalJSON, overriddenJSON) {
		return nil, nil
	}

	effectiveStorage, err := common.CreateBodyStorage(overriddenJSON)
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "create_request_body_failed", http.StatusInternalServerError)
	}
	originalContentLength := c.Request.ContentLength
	c.Set(common.KeyBodyStorage, effectiveStorage)
	c.Request.Body = io.NopCloser(effectiveStorage)
	c.Request.ContentLength = effectiveStorage.Size()

	restore := func() {
		_ = effectiveStorage.Close()
		_, _ = originalStorage.Seek(0, io.SeekStart)
		c.Set(common.KeyBodyStorage, originalStorage)
		c.Request.Body = io.NopCloser(originalStorage)
		c.Request.ContentLength = originalContentLength
	}
	return restore, nil
}

// configuredTaskBillingQuota applies additive prices before the normal group
// ratio: (ModelPrice × ratios + additive price) × QuotaPerUnit × GroupRatio.
func configuredTaskBillingQuota(priceData types.PriceData) (int, *common.QuotaClamp) {
	price := priceData.ApplyOtherRatiosToFloat(priceData.ModelPrice)
	if priceData.TaskBillingSurcharge != nil {
		price += priceData.TaskBillingSurcharge.Price
	}
	return common.QuotaFromFloatChecked(price * common.QuotaPerUnit * priceData.GroupRatioInfo.GroupRatio)
}

func configuredTaskTokenPreconsumeQuota(unitPrice, groupRatio float64) int {
	if unitPrice <= 0 || groupRatio <= 0 {
		return 0
	}
	const estimatedTaskTokens = 250_000
	return max(1, billingexpr.QuotaRound(unitPrice*estimatedTaskTokens/1_000_000*common.QuotaPerUnit*groupRatio))
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := info.PriceData.RemoveOtherRatiosFromFloat(float64(info.PriceData.Quota))
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	// 应用新的 ratios
	result := priceData.ApplyOtherRatiosToFloat(baseQuota)
	quota, clamp := common.QuotaFromFloatChecked(result)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !originTask.ResultRetrievable() {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	// Polling has no request model: restore the public name saved at submission.
	defer func() {
		if taskResp != nil || len(respBody) == 0 {
			return
		}
		respBody, err = common.ReplaceResponseModel(respBody, originTask.PublicModelName())
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "invalid_response", http.StatusBadGateway)
		}
	}()

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")

	// Gemini/Vertex 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	respBody, err = publicVideoTaskResponseBody(originTask, originTask.Data)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，使用最新上游响应构建统一的公开视频任务响应。
func tryRealtimeFetch(task *model.Task, isOpenAIVideoAPI bool) []byte {
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini {
		return nil
	}

	baseURL := constant.GetChannelBaseURL(channelModel.Type)
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:     channelModel.Type,
		ChannelId:       channelModel.Id,
		ChannelBaseUrl:  baseURL,
		ApiKey:          channelModel.Key,
		ChannelSetting:  channelModel.GetSetting(),
		HeadersOverride: channelModel.GetHeaderOverride(),
	}})

	resp, err := adaptor.FetchTask(baseURL, channelModel.Key, task, proxy)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(task, resp, body)
	if err != nil || ti == nil {
		return nil
	}

	snap := task.Snapshot()
	status := model.TaskStatus(ti.Status)
	finished := status == model.TaskStatusSuccess || status == model.TaskStatusFailure
	if finished && snap.Status != model.TaskStatusSuccess && snap.Status != model.TaskStatusFailure {
		// Finishing a task settles or refunds it. Let the poller record the
		// final status, as it does for every other task, so that happens once.
		upstreamID := task.GetUpstreamTaskID()
		_ = service.UpdateVideoTasks(context.Background(), task.Platform,
			map[int][]string{task.ChannelId: {upstreamID}}, map[string]*model.Task{upstreamID: task})
	} else {
		applyRealtimeTaskInfo(task, ti)

		// 将上游最新结果更新到 task
		if strings.HasPrefix(ti.Url, "data:") {
			// data: URI — kept in Data, not ResultURL
		} else if ti.Url != "" {
			task.PrivateData.ResultURL = ti.Url
		} else if task.Status == model.TaskStatusSuccess {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}

		if !snap.Equal(task.Snapshot()) {
			_, _ = task.UpdateWithStatus(snap.Status)
		}
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	respBody, _ := publicVideoTaskResponseBody(task, body)
	return respBody
}

func applyRealtimeTaskInfo(task *model.Task, ti *relaycommon.TaskInfo) {
	if ti.Status != "" {
		task.Status = model.TaskStatus(ti.Status)
	}
	if ti.Progress != "" {
		task.Progress = ti.Progress
	}
	if ti.Reason != "" || model.TaskStatus(ti.Status) == model.TaskStatusFailure {
		task.FailReason = ti.Reason
	}
}

func normalizePublicVideoTaskStatus(status model.TaskStatus) string {
	switch strings.ToUpper(strings.TrimSpace(string(status))) {
	case string(model.TaskStatusNotStart), string(model.TaskStatusSubmitted), string(model.TaskStatusQueued):
		return "queued"
	case string(model.TaskStatusInProgress):
		return "running"
	case string(model.TaskStatusSuccess):
		return "succeeded"
	case string(model.TaskStatusFailure):
		return "failed"
	case "CANCELLED", "CANCELED":
		return "cancelled"
	case "EXPIRED":
		return "expired"
	default:
		return "unknown"
	}
}

func publicVideoTaskProgress(status string, progress string) int {
	switch status {
	case "succeeded", "failed", "cancelled", "expired":
		return 100
	}
	progress = strings.TrimSpace(strings.TrimSuffix(progress, "%"))
	if progress == "" {
		return 0
	}
	value, err := strconv.Atoi(progress)
	if err != nil {
		return 0
	}
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func publicVideoTaskMetadata(data []byte, resp *dto.PublicVideoTaskResponse) {
	if len(data) == 0 {
		return
	}
	completionTokens := int(gjson.GetBytes(data, "usage.completion_tokens").Int())
	totalTokens := int(gjson.GetBytes(data, "usage.total_tokens").Int())
	if totalTokens == 0 {
		totalTokens = completionTokens
	}
	if totalTokens > 0 {
		resp.Usage = &dto.VideoTaskUsage{CompletionTokens: completionTokens, TotalTokens: totalTokens}
	}
	var raw map[string]any
	if err := common.Unmarshal(data, &raw); err != nil {
		return
	}

	candidates := make([]map[string]any, 0, 5)
	if taskData, ok := raw["task"].(map[string]any); ok {
		if result, ok := taskData["result"].(map[string]any); ok {
			candidates = append(candidates, result)
		}
		candidates = append(candidates, taskData)
	}
	if result, ok := raw["result"].(map[string]any); ok {
		candidates = append(candidates, result)
	}
	if output, ok := raw["output"].(map[string]any); ok {
		candidates = append(candidates, output)
	}
	candidates = append(candidates, raw)

	for _, candidate := range candidates {
		if resp.Resolution == "" {
			resp.Resolution = publicVideoTaskString(candidate["resolution"])
		}
		if resp.Ratio == "" {
			resp.Ratio = publicVideoTaskString(candidate["ratio"])
			if resp.Ratio == "" {
				resp.Ratio = publicVideoTaskString(candidate["aspect_ratio"])
			}
		}
		if resp.Duration == nil {
			if duration, ok := publicVideoTaskDuration(candidate["duration"]); ok {
				resp.Duration = &duration
			} else if duration, ok := publicVideoTaskDuration(candidate["seconds"]); ok {
				resp.Duration = &duration
			}
		}
	}
}

func publicVideoTaskString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func publicVideoTaskDuration(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, value > 0
	case string:
		duration, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return duration, err == nil && duration > 0
	default:
		return 0, false
	}
}

func publicVideoTaskResponse(task *model.Task, metadataData []byte) *dto.PublicVideoTaskResponse {
	status := normalizePublicVideoTaskStatus(task.Status)
	resp := &dto.PublicVideoTaskResponse{
		ID:        task.TaskID,
		TaskID:    task.TaskID,
		Object:    "video",
		Model:     task.PublicModelName(),
		Status:    status,
		Progress:  publicVideoTaskProgress(status, task.Progress),
		CreatedAt: task.CreatedAt,
		UpdatedAt: task.UpdatedAt,
	}
	if status == "succeeded" && task.GetResultURL() != "" {
		resp.Content = &dto.PublicVideoTaskContent{URL: task.GetResultURL()}
		if task.Platform != constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMoziaArtsapi)) {
			if artifactURL, err := service.BuildTaskArtifactContentURL(task.TaskID, "video"); err == nil {
				resp.Content.URL = artifactURL
			}
		}
	}
	if status == "failed" {
		resp.Error = &dto.PublicVideoTaskFailure{
			Code:    "task_failed",
			Message: task.FailReason,
		}
	}
	publicVideoTaskMetadata(metadataData, resp)
	return resp
}

func publicVideoTaskResponseBody(task *model.Task, metadataData []byte) ([]byte, error) {
	return common.MarshalNoEscapeHTML(publicVideoTaskResponse(task, metadataData))
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	return &dto.TaskDto{
		ID:         task.ID,
		CreatedAt:  task.CreatedAt,
		UpdatedAt:  task.UpdatedAt,
		TaskID:     task.TaskID,
		Platform:   string(task.Platform),
		UserId:     task.UserId,
		Group:      task.Group,
		ChannelId:  task.ChannelId,
		Quota:      task.Quota,
		Action:     constant.NormalizeTaskAction(task.Action),
		Status:     string(task.Status),
		FailReason: task.FailReason,
		ResultURL:  task.GetResultURL(),
		SubmitTime: task.SubmitTime,
		StartTime:  task.StartTime,
		FinishTime: task.FinishTime,
		Progress:   task.Progress,
		Properties: task.Properties,
		Username:   task.Username,
		Data:       task.Data,
	}
}
