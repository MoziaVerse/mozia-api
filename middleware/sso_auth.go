package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	maxSSOSubLength       = 255
	ssoResellerHeaderName = "X-SSO-RESELLER-ID"
)

func parseSSOResellerHeader(c *gin.Context) (int, bool, bool) {
	rawValues := c.Request.Header.Values(ssoResellerHeaderName)
	if len(rawValues) == 0 {
		return 0, false, true
	}
	if len(rawValues) > 1 {
		return 0, false, false
	}
	raw := rawValues[0]
	if raw == "" || strings.TrimSpace(raw) != raw || len(raw) > 12 {
		return 0, false, false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false, false
		}
	}
	resellerId, err := strconv.Atoi(raw)
	if err != nil || resellerId < 0 {
		return 0, false, false
	}
	return resellerId, true, true
}

// SSOAuth authenticates internal Matrix BFF requests to /api/sso/*.
// Only a Root-owned scoped personal access token (nap_*) carrying the route's
// sso_bridge:read or sso_bridge:write scope and paired with a server-verified
// OIDC subject (X-SSO-SUB) is accepted. Browser sessions, legacy unscoped
// tokens, and non-Root tokens are strictly rejected.
func SSOAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		if _, started := c.Get(accessTokenAuditContextKey); !started {
			defer finishAccessTokenAudit(c)
		}

		authorizations := c.Request.Header.Values("Authorization")
		raw := ""
		if len(authorizations) == 1 {
			if parsed, ok := authorizationToken(authorizations[0]); ok && strings.HasPrefix(parsed, model.AccessTokenPrefix) {
				raw = parsed
			}
		}
		if raw == "" {
			rateLimitFactory(60, 60, "sso-auth")(c)
			if c.IsAborted() {
				return
			}
			writeDashboardAuthError(c, service.ErrAuthTokenInvalid)
			return
		}

		lookup := lookupAccessToken(c, raw)
		if lookup.user != nil {
			beginAccessTokenAudit(c, lookup.user, lookup.ref)
		}
		if lookup.err != nil {
			if errors.Is(lookup.err, model.ErrAccessTokenExpired) {
				setAccessTokenAuditParam(c, "failure_reason", "expired")
			} else {
				rateLimitFactory(60, 60, "sso-auth")(c)
				if c.IsAborted() {
					return
				}
			}
			writeDashboardAuthError(c, lookup.err)
			return
		}
		if lookup.legacy || lookup.token == nil || lookup.user == nil {
			rateLimitFactory(60, 60, "sso-auth")(c)
			if c.IsAborted() {
				return
			}
			writeDashboardAuthError(c, service.ErrAuthTokenInvalid)
			return
		}
		if lookup.user.Status != common.UserStatusEnabled {
			setAccessTokenAuditParam(c, "failure_reason", "user_disabled")
			abortWithWebMessage(c, http.StatusUnauthorized, "AUTH_USER_DISABLED", common.NewMessage("User has been banned"))
			return
		}
		if lookup.user.Role < common.RoleRootUser {
			setAccessTokenAuditParam(c, "failure_reason", "insufficient_privilege")
			abortWithWebMessage(c, http.StatusForbidden, "AUTH_INSUFFICIENT_PRIVILEGE", common.NewMessage("Unauthorized, insufficient privileges"))
			return
		}
		if !validUserInfo(lookup.user.Username, lookup.user.Role) {
			abortWithWebMessage(c, http.StatusUnauthorized, "AUTH_USER_INVALID", common.NewMessage("Unauthorized, invalid user info"))
			return
		}
		if !enforceAccessTokenRoute(c, lookup, true) {
			return
		}

		if !allowResellerServiceRequest(c, fmt.Sprintf("sso-pat:%s", lookup.ref)) {
			return
		}

		ssoSubs := c.Request.Header.Values("X-SSO-SUB")
		if len(ssoSubs) != 1 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "缺少或重复的 X-SSO-SUB 请求头",
			})
			c.Abort()
			return
		}
		ssoSub := strings.TrimSpace(ssoSubs[0])
		if ssoSub == "" || len(ssoSub) > maxSSOSubLength || strings.ContainsAny(ssoSub, "\r\n\x00") {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "无效的 X-SSO-SUB 请求头",
			})
			c.Abort()
			return
		}

		resellerId, explicitTenant, validTenantHeader := parseSSOResellerHeader(c)
		if !validTenantHeader {
			setAccessTokenAuditParam(c, "failure_reason", "invalid_sso_reseller_id")
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "无效或重复的 X-SSO-RESELLER-ID 请求头",
			})
			c.Abort()
			return
		}

		setAccessTokenContext(c, lookup)
		setAccessTokenAuditParam(c, "sso_sub", ssoSub)
		if explicitTenant {
			setAccessTokenAuditParam(c, "sso_reseller_id", resellerId)
		}

		var (
			userSSO *model.UserSSO
			err     error
		)
		if explicitTenant {
			userSSO, err = model.GetOrCreateSSOUserForTenant(resellerId, ssoSub)
		} else {
			userSSO, err = model.GetOrCreateSSOUser(ssoSub)
		}
		if err != nil {
			if errors.Is(err, model.ErrResellerNotFound) {
				setAccessTokenAuditParam(c, "failure_reason", "reseller_not_found")
				c.JSON(http.StatusNotFound, gin.H{
					"success": false,
					"code":    "AUTH_TENANT_NOT_FOUND",
					"message": "代理商租户不存在",
				})
				c.Abort()
				return
			}
			if errors.Is(err, model.ErrResellerForbidden) {
				setAccessTokenAuditParam(c, "failure_reason", "reseller_or_customer_disabled")
				c.JSON(http.StatusForbidden, gin.H{
					"success": false,
					"code":    "AUTH_USER_DISABLED",
					"message": "租户或客户账户已被停用",
				})
				c.Abort()
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{
				"success": false,
				"message": "SSO 用户创建失败: " + err.Error(),
			})
			c.Abort()
			return
		}

		ssoUser, err := model.GetUserById(userSSO.UserId, true)
		if err != nil || ssoUser == nil {
			c.JSON(http.StatusInternalServerError, gin.H{
				"success": false,
				"message": "SSO 用户查询失败",
			})
			c.Abort()
			return
		}
		setAccessTokenAuditParam(c, "sso_user_id", ssoUser.Id)
		if ssoUser.Status != common.UserStatusEnabled {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "AUTH_USER_DISABLED",
				"message": "用户已被封禁",
			})
			c.Abort()
			return
		}

		c.Set("id", ssoUser.Id)
		c.Set("username", ssoUser.Username)
		c.Set("role", ssoUser.Role)
		c.Set("status", ssoUser.Status)
		c.Set("group", ssoUser.Group)
		c.Set("user_group", ssoUser.Group)
		c.Set("sso_sub", userSSO.SSOSub)
		c.Set("sso_reseller_id", userSSO.ResellerId)
		c.Set("use_access_token", false)
		ssoUser.ToBaseUser().WriteContext(c)
		c.Next()
	}
}
