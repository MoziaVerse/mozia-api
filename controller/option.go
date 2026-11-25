package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

var completionRatioMetaOptionKeys = []string{
	"ModelPrice",
	"ModelRatio",
	"CompletionRatio",
	"CacheRatio",
	"CreateCacheRatio",
	"ImageRatio",
	"AudioRatio",
	"AudioCompletionRatio",
	"VideoInputRatio",
	"ReferenceVideoPrice",
	billing_setting.BillingModeOptionKey,
	billing_setting.BillingExprOptionKey,
	billing_setting.TaskBillingOptionKey,
	billing_setting.OfficialPricingOptionKey,
}

const contextKeyModelPricingOptionOnly = "model_pricing_option_only"

func isPaymentComplianceOptionKey(key string) bool {
	return strings.HasPrefix(key, "payment_setting.compliance_")
}

func isPositiveOptionValue(value string) bool {
	intValue, err := strconv.Atoi(strings.TrimSpace(value))
	if err == nil {
		return intValue > 0
	}
	floatValue, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return err == nil && floatValue > 0
}

func collectModelNamesFromOptionValue(raw string, modelNames map[string]struct{}) {
	if strings.TrimSpace(raw) == "" {
		return
	}

	var parsed map[string]any
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return
	}

	for modelName := range parsed {
		modelNames[modelName] = struct{}{}
	}
}

func buildCompletionRatioMetaValue(optionValues map[string]string) string {
	modelNames := make(map[string]struct{})
	for _, key := range completionRatioMetaOptionKeys {
		collectModelNamesFromOptionValue(optionValues[key], modelNames)
	}

	meta := make(map[string]ratio_setting.CompletionRatioInfo, len(modelNames))
	for modelName := range modelNames {
		meta[modelName] = ratio_setting.GetCompletionRatioInfo(modelName)
	}

	jsonBytes, err := common.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(jsonBytes)
}

func GetOptions(c *gin.Context) {
	var options []*model.Option
	optionValues := make(map[string]string)
	common.OptionMapRWMutex.Lock()
	for k, v := range common.OptionMap {
		if k == "theme.frontend" || k == "billing_setting.billing_mode" || k == "billing_setting.billing_expr" || k == "ResendKeyConfigured" {
			continue
		}
		value := common.Interface2String(v)
		isSensitiveKey := strings.HasSuffix(k, "Token") ||
			strings.HasSuffix(k, "Secret") ||
			strings.HasSuffix(k, "Key") ||
			strings.HasSuffix(k, "secret") ||
			strings.HasSuffix(k, "api_key") ||
			strings.HasSuffix(k, "private_key")
		if isSensitiveKey || (k == model.SupplierRoutingOptionKey || k == model.SupplierResourceStateKey || k == model.SupplierRoutingSettingsKey) {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: value,
		})
		if slices.Contains(completionRatioMetaOptionKeys, k) {
			optionValues[k] = value
		}
	}
	options = append(options, &model.Option{
		Key: "ResendKeyConfigured", Value: strconv.FormatBool(strings.TrimSpace(common.OptionMap["ResendApiKey"]) != ""),
	})
	common.OptionMapRWMutex.Unlock()
	// Display the same effective expressions used by pricing and settlement,
	// including built-in defaults absent from persisted administrator options.
	for key, values := range map[string]map[string]string{
		"billing_setting.billing_mode": billing_setting.GetBillingModeCopy(),
		"billing_setting.billing_expr": billing_setting.GetBillingExprCopy(),
	} {
		encoded, err := common.Marshal(values)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
			return
		}
		options = append(options, &model.Option{Key: key, Value: string(encoded)})
	}
	options = append(options, &model.Option{
		Key:   "CompletionRatioMeta",
		Value: buildCompletionRatioMetaValue(optionValues),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
}

func GetModelPricingOptions(c *gin.Context) {
	options := make([]*model.Option, 0, len(completionRatioMetaOptionKeys)+1)
	optionValues := make(map[string]string, len(completionRatioMetaOptionKeys))
	common.OptionMapRWMutex.RLock()
	for _, key := range completionRatioMetaOptionKeys {
		value := common.Interface2String(common.OptionMap[key])
		optionValues[key] = value
		options = append(options, &model.Option{Key: key, Value: value})
	}
	common.OptionMapRWMutex.RUnlock()
	options = append(options, &model.Option{
		Key:   "CompletionRatioMeta",
		Value: buildCompletionRatioMetaValue(optionValues),
	})
	common.ApiSuccess(c, options)
}

func UpdateModelPricingOption(c *gin.Context) {
	c.Set(contextKeyModelPricingOptionOnly, true)
	UpdateOption(c)
}

func validateModelPricingOptionValue(key, value string) error {
	switch key {
	case billing_setting.TaskBillingOptionKey:
		return billing_setting.ValidateTaskBillingJSONString(value)
	case billing_setting.BillingModeOptionKey:
		return billing_setting.ValidateBillingModeJSONString(value)
	case billing_setting.BillingExprOptionKey:
		var expressions map[string]string
		if err := common.UnmarshalJsonStr(value, &expressions); err != nil {
			return err
		}
		storedVariants := billing_setting.GetPluginBillingExprCopy()
		for modelName, expression := range expressions {
			if strings.TrimSpace(modelName) == "" {
				return fmt.Errorf("billing expression model name is required")
			}
			variants := make(map[string]any)
			for key, variantExpr := range storedVariants {
				if plugin, name, ok := billing_setting.SplitPluginBillingExprKey(key); ok && name == modelName {
					variants[plugin] = variantExpr
				}
			}
			if err := model.ValidateModelPricing(modelName, model.PricingValues{
				"billing_setting.billing_expr":          expression,
				billing_setting.PluginBillingExprOption: variants,
			}); err != nil {
				return err
			}
		}
		return nil
	case billing_setting.OfficialPricingOptionKey:
		return fmt.Errorf("official pricing must use the dedicated endpoint")
	}

	var values map[string]float64
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		return err
	}
	for modelName, number := range values {
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("model name is required")
		}
		if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			return fmt.Errorf("price or ratio for model %q must be non-negative", modelName)
		}
		if key == "VideoInputRatio" && number == 0 {
			return fmt.Errorf("reference video ratio for model %q must be positive", modelName)
		}
	}
	return nil
}

func UpdateModelPricingOptionsBulk(c *gin.Context) {
	var request struct {
		ModelName string                     `json:"model_name"`
		Values    map[string]json.RawMessage `json:"values"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || len(request.Values) == 0 {
		common.ApiErrorMsg(c, "无效的参数")
		return
	}
	request.ModelName = strings.TrimSpace(request.ModelName)
	if request.ModelName == "" || len(request.ModelName) > 191 {
		common.ApiErrorMsg(c, "模型名称无效")
		return
	}
	if len(request.Values) > len(completionRatioMetaOptionKeys) {
		common.ApiErrorMsg(c, "模型定价配置项过多")
		return
	}
	keys := make([]string, 0, len(request.Values))
	for key, value := range request.Values {
		if !slices.Contains(completionRatioMetaOptionKeys, key) {
			common.ApiErrorMsg(c, "该接口只允许修改模型定价配置")
			return
		}
		if string(value) == "null" {
			keys = append(keys, key)
			continue
		}
		wrapped, err := common.Marshal(map[string]json.RawMessage{request.ModelName: value})
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if err := validateModelPricingOptionValue(key, string(wrapped)); err != nil {
			common.ApiErrorMsg(c, fmt.Sprintf("模型定价配置 %s 失败: %v", key, err))
			return
		}
		keys = append(keys, key)
	}
	if err := model.UpdateSingleModelPricingOptions(request.ModelName, request.Values); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_pricing.bulk_update", map[string]interface{}{"model_name": request.ModelName, "keys": keys})
	model.InvalidatePricingCache()
	common.ApiSuccess(c, gin.H{"updated": len(request.Values)})
}

func UpsertOfficialPricing(c *gin.Context) {
	var request struct {
		ModelName string                          `json:"model_name"`
		Pricing   billing_setting.OfficialPricing `json:"pricing"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorMsg(c, "无效的参数")
		return
	}
	request.ModelName = strings.TrimSpace(request.ModelName)
	if request.ModelName == "" || len(request.ModelName) > 191 {
		common.ApiErrorMsg(c, "模型名称无效")
		return
	}
	value, err := common.Marshal(map[string]billing_setting.OfficialPricing{request.ModelName: request.Pricing})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := billing_setting.ValidateOfficialPricingJSONString(string(value)); err != nil {
		common.ApiErrorMsg(c, "官方价格配置失败: "+err.Error())
		return
	}
	if err := model.UpsertOfficialPricing(request.ModelName, request.Pricing); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_pricing.official_pricing.update", map[string]interface{}{
		"model_name": request.ModelName,
	})
	common.ApiSuccess(c, gin.H{"model_name": request.ModelName})
}

func DeleteOfficialPricing(c *gin.Context) {
	var request struct {
		ModelName string `json:"model_name"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorMsg(c, "无效的参数")
		return
	}
	request.ModelName = strings.TrimSpace(request.ModelName)
	if request.ModelName == "" || len(request.ModelName) > 191 {
		common.ApiErrorMsg(c, "模型名称无效")
		return
	}

	deleted, err := model.DeleteOfficialPricing(request.ModelName)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_pricing.official_pricing.delete", map[string]interface{}{
		"model_name": request.ModelName,
		"deleted":    deleted,
	})
	common.ApiSuccess(c, gin.H{"model_name": request.ModelName, "deleted": deleted})
}

type OptionUpdateRequest struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func UpdatePasskeyDomains(c *gin.Context) {
	var request struct {
		RPID                *string `json:"rp_id"`
		LegacyRPIDs         *string `json:"legacy_rp_ids"`
		Origins             *string `json:"origins"`
		Preview             bool    `json:"preview"`
		RemovalConfirmation string  `json:"removal_confirmation"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.RPID == nil || request.LegacyRPIDs == nil || request.Origins == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	change, err := model.UpdatePasskeyDomainOptions(map[string]string{
		"passkey.rp_id": *request.RPID, "passkey.legacy_rp_ids": *request.LegacyRPIDs, "passkey.origins": *request.Origins,
	}, request.Preview, request.RemovalConfirmation)
	if err != nil {
		writePasskeyDomainSettingsError(c, err)
		if !request.Preview {
			recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", err)
		}
		return
	}
	if !request.Preview {
		recordPasskeyDomainAudit(c, change, request.RemovalConfirmation != "", nil)
	}
	common.ApiSuccess(c, change)
}

func writePasskeyDomainSettingsError(c *gin.Context, err error) {
	var removal *model.PasskeyDomainRemovalError
	if errors.As(err, &removal) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Review the affected Passkeys and confirm the domain removal. If the settings or impact have changed, confirmation is required again."), gin.H{
			"code": "PASSKEY_RP_ID_REMOVAL_CONFIRMATION_REQUIRED",
			"data": removal.Change,
		})
		return
	}
	if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
		writeSecurityOperationError(c, err)
		return
	}
	common.ApiError(c, err)
}

func UpdateOption(c *gin.Context) {
	var option OptionUpdateRequest
	err := common.DecodeJson(c.Request.Body, &option)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if option.Key == model.SupplierRoutingOptionKey || option.Key == model.SupplierResourceStateKey || option.Key == model.SupplierRoutingSettingsKey {
		common.ApiErrorMsg(c, "Supplier routing must use its dedicated publication endpoint")
		return
	}

	if c.GetBool(contextKeyModelPricingOptionOnly) {
		if !slices.Contains(completionRatioMetaOptionKeys, option.Key) {
			common.ApiErrorMsg(c, "该接口只允许修改模型定价配置")
			return
		}
	}
	switch option.Value.(type) {
	case bool:
		option.Value = common.Interface2String(option.Value.(bool))
	case float64:
		option.Value = common.Interface2String(option.Value.(float64))
	case int:
		option.Value = common.Interface2String(option.Value.(int))
	default:
		option.Value = fmt.Sprintf("%v", option.Value)
	}
	switch option.Key {
	case "QuotaForInviter", "QuotaForInvitee":
		if isPositiveOptionValue(option.Value.(string)) && !operation_setting.IsPaymentComplianceConfirmed() {
			common.ApiErrorT(c, "Payment, redemption, subscription, and invitation reward features are disabled. The administrator must confirm compliance terms before enabling them.")
			return
		}
	default:
		if isPaymentComplianceOptionKey(option.Key) {
			common.ApiErrorT(c, "Compliance confirmation fields cannot be changed through the general settings API")
			return
		}
		// The request plugin API validates each instance config.
		if option.Key == request_plugin_setting.InstancesOption {
			common.ApiErrorT(c, "Request plugin instances cannot be changed through the general settings API")
			return
		}
	}
	if option.Key == "TaskPublicAddress" && option.Value.(string) != "" {
		if err := service.ValidateTaskArtifactBaseURL(option.Value.(string)); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	switch option.Key {
	case "GitHubOAuthEnabled":
		if option.Value == "true" && common.GitHubClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "GitHub OAuth"})
			return
		}
	case "discord.enabled":
		if option.Value == "true" && system_setting.GetDiscordSettings().ClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "Discord OAuth"})
			return
		}
	case "oidc.enabled":
		if option.Value == "true" && system_setting.GetOIDCSettings().ClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "OIDC"})
			return
		}
	case "LinuxDOOAuthEnabled":
		if option.Value == "true" && common.LinuxDOClientId == "" {
			common.ApiErrorT(c, "Cannot enable {{provider}}. Enter the {{provider}} Client ID and Client Secret first.", map[string]any{"provider": "LinuxDO OAuth"})
			return
		}
	case "EmailDomainRestrictionEnabled":
		if option.Value == "true" && len(common.EmailDomainWhitelist) == 0 {
			common.ApiErrorT(c, "Cannot enable the email domain restriction. Enter the allowed email domains first.")
			return
		}
	case "WeChatAuthEnabled":
		if option.Value == "true" && common.WeChatServerAddress == "" {
			common.ApiErrorT(c, "Cannot enable WeChat login. Enter the WeChat login settings first.")
			return
		}
	case "TurnstileCheckEnabled":
		if option.Value == "true" && common.TurnstileSiteKey == "" {
			common.ApiErrorT(c, "Cannot enable Turnstile verification. Enter the Turnstile settings first.")
			return
		}
	case "TelegramOAuthEnabled":
		if option.Value == "true" && !system_setting.GetTelegramSettings().IsConfigured() {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"code":    "TELEGRAM_OAUTH_NOT_CONFIGURED",
				"message": "Telegram OAuth is not configured or enabled. Please contact your administrator.",
			})
			return
		}
	case "theme.frontend":
		if option.Value != "default" {
			common.ApiErrorT(c, "The Classic frontend has been removed. The theme can only be set to default")
			return
		}
	case "GroupRatio":
		err = ratio_setting.CheckGroupRatio(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "gemini.safety_settings":
		err = model_setting.ValidateGeminiSafetySettings(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "claude.default_max_tokens":
		err = model_setting.ValidateClaudeDefaultMaxTokens(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case operation_setting.ToolPriceOptionKey:
		err = operation_setting.ValidateToolPricesJSON(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the image ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the audio ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the audio completion ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case "VideoInputRatio":
		err = ratio_setting.UpdateVideoInputRatioByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "参考视频倍率设置失败: " + err.Error(),
			})
			return
		}
	case "ReferenceVideoPrice":
		err = ratio_setting.UpdateReferenceVideoPriceByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "参考视频单价设置失败: " + err.Error(),
			})
			return
		}
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(option.Value.(string))
		if err != nil {
			common.ApiErrorT(c, "Failed to set the cache creation ratio: {{error}}", map[string]any{"error": err.Error()})
			return
		}
	case billing_setting.TaskBillingOptionKey:
		err = billing_setting.ValidateTaskBillingJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "任务参数计费配置失败: " + err.Error(),
			})
			return
		}
	case billing_setting.OfficialPricingOptionKey:
		err = billing_setting.ValidateOfficialPricingJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "官方价格配置失败: " + err.Error(),
			})
			return
		}
	case billing_setting.BillingModeOptionKey:
		err = billing_setting.ValidateBillingModeJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "模型计费模式配置失败: " + err.Error(),
			})
			return
		}
	case billing_setting.BillingExprOptionKey:
		expressions := make(map[string]string)
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil {
			common.ApiErrorT(c, "Billing expressions must be a JSON object mapping models to expressions: {{error}}", map[string]any{"error": err.Error()})
			return
		}
		models := make([]string, 0, len(expressions))
		for modelName := range expressions {
			models = append(models, modelName)
		}
		sort.Strings(models)
		storedVariants := billing_setting.GetPluginBillingExprCopy()
		for _, modelName := range models {
			variants := make(map[string]any)
			for key, expression := range storedVariants {
				if plugin, name, ok := billing_setting.SplitPluginBillingExprKey(key); ok && name == modelName {
					variants[plugin] = expression
				}
			}
			err = model.ValidateModelPricing(modelName, model.PricingValues{
				"billing_setting.billing_expr":          expressions[modelName],
				billing_setting.PluginBillingExprOption: variants,
			})
			if err != nil {
				common.ApiErrorT(c, "Invalid billing expression for model {{model}}: {{error}}", map[string]any{"model": modelName, "error": err.Error()})
				return
			}
		}
	case "ModelRequestRateLimitGroup":
		err = setting.CheckModelRequestRateLimitGroup(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticDisableStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticRetryStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case billing_setting.PluginBillingExprOption:
		var expressions map[string]string
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil || expressions == nil {
			common.ApiErrorMsg(c, "plugin billing expressions must be a JSON object")
			return
		}
		for key, expression := range expressions {
			plugin, name, valid := billing_setting.SplitPluginBillingExprKey(key)
			if !valid {
				common.ApiErrorMsg(c, "invalid plugin billing expression key: "+key)
				return
			}
			if err = model.ValidateModelPricing(name, model.PricingValues{
				billing_setting.PluginBillingExprOption: map[string]any{plugin: expression},
			}); err != nil {
				common.ApiError(c, err)
				return
			}
		}
	case "console_setting.api_info":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "ApiInfo")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.announcements":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "Announcements")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.faq":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "FAQ")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.uptime_kuma_groups":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "UptimeKumaGroups")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if model.IsPasskeyDomainOption(option.Key) {
		change, updateErr := model.UpdatePasskeyDomainOptions(map[string]string{option.Key: option.Value.(string)}, false, "")
		if updateErr != nil {
			writePasskeyDomainSettingsError(c, updateErr)
			recordPasskeyDomainAudit(c, change, false, updateErr)
			return
		}
		recordPasskeyDomainAudit(c, change, false, nil)
		common.ApiSuccess(c, change)
		return
	}
	err = model.UpdateOption(option.Key, option.Value.(string))
	if err != nil {
		if errors.Is(err, system_setting.ErrPasskeyRPIDInvalid) {
			writeSecurityOperationError(c, err)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	// 出于安全考虑只记录被修改的配置项名称，不记录配置值（可能含密钥等敏感信息）。
	action := "option.update"
	if c.GetBool(contextKeyModelPricingOptionOnly) {
		action = "model_pricing.update"
	}
	recordManageAudit(c, action, map[string]any{
		"key": option.Key,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}
