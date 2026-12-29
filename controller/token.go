package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type tokenAutoGroupsInput struct {
	Set    bool
	Groups []string
}

func (input *tokenAutoGroupsInput) UnmarshalJSON(data []byte) error {
	input.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		input.Groups = nil
		return nil
	}
	return common.Unmarshal(data, &input.Groups)
}

type tokenRequest struct {
	model.Token
	AutoGroups tokenAutoGroupsInput `json:"auto_groups"`
	// 指针区分“未传”和显式 false：新建时未传即开启，更新时未传则保留原值。
	AllowUserQuotaQuery *bool `json:"allow_user_quota_query"`
}

type tokenResponse struct {
	*model.Token
	AutoGroups []string `json:"auto_groups"`
}

const tokenCreateIdempotencyHeader = "Idempotency-Key"

type tokenCreateIdempotencyInput struct {
	Name                string   `json:"name"`
	ExpiredTime         int64    `json:"expired_time"`
	RemainQuota         int      `json:"remain_quota"`
	UnlimitedQuota      bool     `json:"unlimited_quota"`
	ModelLimitsEnabled  bool     `json:"model_limits_enabled"`
	ModelLimits         string   `json:"model_limits"`
	AllowIps            *string  `json:"allow_ips"`
	Group               string   `json:"group"`
	CrossGroupRetry     bool     `json:"cross_group_retry"`
	AutoGroups          []string `json:"auto_groups,omitempty"`
	AllowUserQuotaQuery bool     `json:"allow_user_quota_query"`
}

func tokenCreateIdempotencyKey(c *gin.Context) (string, bool) {
	key := strings.TrimSpace(c.GetHeader(tokenCreateIdempotencyHeader))
	if key == "" {
		return "", true
	}
	if len(key) > 128 || strings.ContainsAny(key, "\r\n\x00") {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid Idempotency-Key"))
		return "", false
	}
	// Hash the opaque header so database collation cannot merge different keys.
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:]), true
}

func hashTokenCreateRequest(request tokenRequest, group string) (string, error) {
	groups := request.AutoGroups.Groups
	if len(groups) == 0 || group != "auto" {
		groups = nil
	}
	crossGroupRetry := request.CrossGroupRetry && group == "auto"
	allowUserQuotaQuery := request.AllowUserQuotaQuery == nil || *request.AllowUserQuotaQuery
	payload := tokenCreateIdempotencyInput{
		Name:                request.Name,
		ExpiredTime:         request.ExpiredTime,
		RemainQuota:         request.RemainQuota,
		UnlimitedQuota:      request.UnlimitedQuota,
		ModelLimitsEnabled:  request.ModelLimitsEnabled,
		ModelLimits:         request.ModelLimits,
		AllowIps:            request.AllowIps,
		Group:               group,
		CrossGroupRetry:     crossGroupRetry,
		AutoGroups:          groups,
		AllowUserQuotaQuery: allowUserQuotaQuery,
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func maxTokenQuota() int {
	quota, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(1_000_000_000).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
	if err != nil {
		return common.MaxWalletQuota
	}
	return quota
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	autoGroups, err := token.GetAutoGroups()
	if err != nil {
		common.SysError(common.LogText("failed to parse auto groups for token %d: %v", token.Id, err))
		autoGroups = nil
	}
	if len(autoGroups) == 0 {
		autoGroups = nil
	}
	return &tokenResponse{Token: &maskedToken, AutoGroups: autoGroups}
}

func buildMaskedTokenResponses(tokens []*model.Token) []*tokenResponse {
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func getTokenRequestUserGroup(c *gin.Context) (string, error) {
	if userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup); userGroup != "" {
		return userGroup, nil
	}
	if userGroup := c.GetString("group"); userGroup != "" {
		return userGroup, nil
	}
	return model.GetUserGroup(c.GetInt("id"), false)
}

// validateTokenGroup is the server-side gate for a token's fixed route group.
// Matrix presents the same choices in its UI, but the gateway must re-check
// them because callers can invoke this endpoint directly. Empty groups remain
// accepted for legacy clients, while auto is the dynamic routing choice.
func validateTokenGroup(c *gin.Context, group string) bool {
	if group == "" || group == "auto" {
		return true
	}
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if group == "all" || !service.IsUserSelectableGroup(userGroup, group) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Token group {{group}} is unavailable or unauthorized", map[string]any{"group": group}))
		return false
	}
	return true
}

// validateTokenModelLimits prevents a fixed-group key from being created with
// a model whitelist that the selected route cannot serve. The gateway uses the
// enabled abilities table as the source of truth, so this check also covers
// models missing from the current pricing catalog and the `all` wildcard
// group.
func validateTokenModelLimits(c *gin.Context, group, modelLimits string, enabled bool) bool {
	if !enabled || group == "" || group == "auto" || strings.TrimSpace(modelLimits) == "" {
		return true
	}
	requested := strings.Split(modelLimits, ",")
	unavailable, err := model.FindUnavailableModelsForGroups(
		[]string{group, "all"},
		requested,
	)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if len(unavailable) == 0 {
		return true
	}
	// Matrix displays the gateway message directly. The web console translates
	// the English message key and its parameters.
	if c.GetString("sso_sub") != "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, fmt.Errorf("固定分组「%s」不支持以下模型：%s。请选择自动分组、取消模型限制，或更换为该分组支持的模型", group, strings.Join(unavailable, "、")))
	} else {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Group {{group}} does not support {{models}}. Choose Auto or change the model list.", map[string]any{
			"group": group, "models": strings.Join(unavailable, ", "),
		}))
	}
	return false
}

func setTokenAutoGroups(c *gin.Context, token *model.Token, groups []string) bool {
	if len(groups) == 0 {
		if err := token.SetAutoGroups(nil); err != nil {
			common.ApiError(c, err)
			return false
		}
		return true
	}

	maxCount := setting.GetMaxTokenAutoGroups()
	if len(groups) > maxCount {
		common.ApiErrorT(c, "A token can select at most {{max}} Auto groups", map[string]any{"max": maxCount})
		return false
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			common.ApiErrorT(c, "Auto group {{group}} is duplicated", map[string]any{"group": group})
			return false
		}
		seen[group] = struct{}{}
		if !service.IsUserSelectableGroup(userGroup, group) {
			common.ApiErrorT(c, "Auto group {{group}} is unavailable or unauthorized", map[string]any{"group": group})
			return false
		}
	}

	if err := token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenAutoGroups(c *gin.Context) {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"groups":    service.GetUserAutoGroup(userGroup),
		"max_count": setting.GetMaxTokenAutoGroups(),
	})
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError(common.LogText("failed to get token by key: %s", err.Error()))
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	data := gin.H{
		"object":               "token_usage",
		"name":                 token.Name,
		"total_granted":        token.RemainQuota + token.UsedQuota,
		"total_used":           token.UsedQuota,
		"total_available":      token.RemainQuota,
		"unlimited_quota":      token.UnlimitedQuota,
		"model_limits":         token.GetModelLimitsMap(),
		"model_limits_enabled": token.ModelLimitsEnabled,
		"expires_at":           expiredAt,
	}
	// 用户额度只在令牌允许时返回；IP 白名单已由 TokenAuthReadOnly 检查。
	if token.AllowUserQuotaQuery {
		userQuota, err := model.GetUserQuota(token.UserId, false)
		var userUsedQuota int
		if err == nil {
			userUsedQuota, err = model.GetUserUsedQuota(token.UserId)
		}
		if err != nil {
			common.SysError(common.LogText("failed to get user quota: %s", err.Error()))
			common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
			return
		}
		data["user_quota"] = gin.H{
			"total_available": userQuota,
			"total_used":      userUsedQuota,
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data":    data,
	})
}

func AddToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	params := tokenAuditParams(c)
	params["name"] = token.Name
	keyHash, ok := tokenCreateIdempotencyKey(c)
	if !ok {
		return
	}
	// self_funded 等于发钱。普通建 key 接口（含 SSO 桥上的用户操作）一律忽略该字段：
	// SSO 上下文只证明调用链身份，证明不了这是运营发放；发放走 IssueSelfFundedToken。
	token.SelfFunded = false
	token.Group = strings.TrimSpace(token.Group)
	// Matrix defaults to Auto. Native clients can leave the group blank to
	// inherit the account's group and its billing rate.
	if token.Group == "" && c.GetString("sso_sub") != "" {
		token.Group = "auto"
	}
	if token.Group != "auto" {
		token.CrossGroupRetry = false
	}
	var requestHash string
	if keyHash != "" {
		requestHash, err = hashTokenCreateRequest(request, token.Group)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		replayed, lookupErr := model.FindTokenCreateIdempotency(c.GetInt("id"), keyHash, requestHash)
		if lookupErr != nil {
			if errors.Is(lookupErr, model.ErrTokenCreateIdempotencyConflict) {
				common.ApiErrorStatus(c, http.StatusConflict, lookupErr)
			} else {
				common.ApiError(c, lookupErr)
			}
			return
		}
		if replayed != nil {
			params["id"] = replayed.Id
			common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"message": "",
			})
			return
		}
	}
	// 非幂等新请求才需要重新检查当前额度上限。相同幂等键的安全重试
	// 应该复用第一次结果，不受管理员后来调整的全局上限影响。
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	// Only a new request needs current group permissions and auto-group validation.
	// A retry with the same key and identical payload must replay the original
	// result even if an administrator changed the user's current entitlements.
	if !validateTokenGroup(c, token.Group) {
		return
	}
	if !validateTokenModelLimits(c, token.Group, token.ModelLimits, token.ModelLimitsEnabled) {
		return
	}
	if token.Group == "auto" {
		if !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	} else {
		_ = token.SetAutoGroups(nil)
	}
	// 检查用户令牌数量是否已达上限。幂等重放必须先于此检查，
	// 否则第一次请求已成功但用户后来达到上限时，安全重试会被误报失败。
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		common.ApiErrorT(c, "Maximum number of tokens reached ({{max}})", map[string]any{"max": maxTokens})
		return
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorT(c, "Failed to generate token")
		common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
		SelfFunded:         token.SelfFunded,
		AutoGroups:         token.AutoGroups,
	}
	cleanToken.AllowUserQuotaQuery = request.AllowUserQuotaQuery == nil || *request.AllowUserQuotaQuery
	err = model.CreateTokenWithIdempotency(&cleanToken, keyHash, requestHash)
	if err != nil {
		if errors.Is(err, model.ErrTokenCreateIdempotencyConflict) {
			common.ApiErrorStatus(c, http.StatusConflict, err)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	params["id"] = cleanToken.Id
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

// tokenUpdateTestHook 在「读取 token 之后、写回之前」被调用，仅测试用来固定并发扣款的交错顺序。
var tokenUpdateTestHook func()

// selfFundedDeleteGuard：自带资金的 key 是用户买到的商品，普通删除接口一律拒绝
// （删了余额就没了），不论是否经 SSO 桥；撤销走 RevokeSelfFundedToken。
func selfFundedDeleteGuard(ids []int, userId int) error {
	for _, id := range ids {
		tk, err := model.GetTokenByIds(id, userId)
		if err != nil {
			continue
		}
		if tk.SelfFunded {
			return fmt.Errorf("「%s」是权益包专用令牌，余额随令牌保存，不能删除；如不再使用请停用", tk.Name)
		}
	}
	return nil
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err := selfFundedDeleteGuard([]int{id}, userId); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	err = token.Delete()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	params := tokenAuditParams(c)
	if token.Id > 0 {
		params["id"] = token.Id
	}
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if tokenUpdateTestHook != nil {
		tokenUpdateTestHook()
	}
	params["name"] = cleanToken.Name
	previous := *cleanToken
	if statusOnly == "" {
		requestedGroup := strings.TrimSpace(token.Group)
		if cleanToken.SelfFunded {
			// A funded key's route is part of the product the user received.
			// Ordinary token updates may not silently move it to another group.
			if requestedGroup != "" && requestedGroup != cleanToken.Group {
				common.ApiErrorT(c, "A funded token's route group is fixed and cannot be changed")
				return
			}
		} else {
			if requestedGroup == "" {
				requestedGroup = cleanToken.Group
			}
			// Re-check only when the route is actually being changed. Existing
			// callers that submit a full unchanged token payload keep working,
			// while every new fixed-group assignment still goes through the
			// current user permission and ratio checks.
			routeChanged := requestedGroup != cleanToken.Group
			if routeChanged && !validateTokenGroup(c, requestedGroup) {
				return
			}
			token.Group = requestedGroup
			limitsChanged := token.ModelLimitsEnabled != cleanToken.ModelLimitsEnabled || token.ModelLimits != cleanToken.ModelLimits
			if (routeChanged || limitsChanged) && !validateTokenModelLimits(c, requestedGroup, token.ModelLimits, token.ModelLimitsEnabled) {
				return
			}
		}
	}
	if token.Status == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			common.ApiErrorT(c, "Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
			common.ApiErrorT(c, "Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			return
		}
	}
	// 启停与自带资金 key 的改名只写涉及的列：整行回写会把读取时的余额覆盖掉并发扣减
	if statusOnly != "" {
		cleanToken.Status = token.Status
		err = cleanToken.UpdateColumns("status")
	} else if cleanToken.SelfFunded {
		// 自带资金的 key 余额 / 模型 / 有效期 / 分组都是商品内容，普通更新接口只能改名和 IP 白名单，
		// 不论是否经 SSO 桥；调整权益走 AdjustSelfFundedToken。
		cleanToken.Name = token.Name
		cleanToken.AllowIps = token.AllowIps
		err = cleanToken.UpdateColumns("name", "allow_ips")
	} else {
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		cleanToken.AllowIps = token.AllowIps
		if request.AllowUserQuotaQuery != nil {
			cleanToken.AllowUserQuotaQuery = *request.AllowUserQuotaQuery
		}
		cleanToken.Group = token.Group
		cleanToken.CrossGroupRetry = token.CrossGroupRetry
		if token.Group != "auto" {
			cleanToken.CrossGroupRetry = false
			_ = cleanToken.SetAutoGroups(nil)
		} else if request.AutoGroups.Set {
			if !setTokenAutoGroups(c, cleanToken, request.AutoGroups.Groups) {
				return
			}
		}
		err = cleanToken.Update()
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	if statusOnly != "" {
		params["from"], params["to"] = previous.Status, cleanToken.Status
	} else {
		changedFields := []string{}
		for _, field := range []struct {
			name    string
			changed bool
		}{
			{"name", previous.Name != cleanToken.Name},
			{"expired_time", previous.ExpiredTime != cleanToken.ExpiredTime},
			{"remain_quota", previous.RemainQuota != cleanToken.RemainQuota},
			{"unlimited_quota", previous.UnlimitedQuota != cleanToken.UnlimitedQuota},
			{"model_limits_enabled", previous.ModelLimitsEnabled != cleanToken.ModelLimitsEnabled},
			{"model_limits", previous.ModelLimits != cleanToken.ModelLimits},
			{"allow_ips", (previous.AllowIps == nil) != (cleanToken.AllowIps == nil) ||
				(previous.AllowIps != nil && cleanToken.AllowIps != nil && *previous.AllowIps != *cleanToken.AllowIps)},
			{"allow_user_quota_query", previous.AllowUserQuotaQuery != cleanToken.AllowUserQuotaQuery},
			{"group", previous.Group != cleanToken.Group},
			{"cross_group_retry", previous.CrossGroupRetry != cleanToken.CrossGroupRetry},
			{"auto_groups", previous.AutoGroups != cleanToken.AutoGroups},
		} {
			if field.changed {
				changedFields = append(changedFields, field.name)
			}
		}
		params["changed_fields"] = changedFields
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	userId := c.GetInt("id")
	if err := selfFundedDeleteGuard(tokenBatch.Ids, userId); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["count"] = count
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	returnedIDs := make([]int, 0, len(tokens))
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
		returnedIDs = append(returnedIDs, t.Id)
	}
	params["count"] = len(tokens)
	params["returned_ids"] = returnedIDs
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
