package middleware

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	MoziaSSOServiceTokenEnv = "MOZIA_SSO_SERVICE_TOKEN"
	maxSSOSubLength         = 255
)

// SSOAuth authenticates internal Matrix BFF requests to /api/sso/*.
// Per Q09 (mozia-api#39), only the dedicated service credential MOZIA_SSO_SERVICE_TOKEN
// paired with a server-verified OIDC subject (X-SSO-SUB) is accepted.
// Personal dashboard sessions, New-Api-User headers, legacy access tokens, and
// scoped PATs are strictly rejected.
func SSOAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		expectedToken := strings.TrimSpace(os.Getenv(MoziaSSOServiceTokenEnv))
		authorizations := c.Request.Header.Values("Authorization")
		authorization := ""
		if len(authorizations) == 1 {
			authorization = authorizations[0]
		}
		if expectedToken == "" || len(authorizations) != 1 || len(authorization) <= len("Bearer ") ||
			!strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") ||
			!resellerServiceTokensEqual(strings.TrimSpace(authorization[len("Bearer "):]), expectedToken) {
			rateLimitFactory(60, 60, "sso-auth")(c)
			if c.IsAborted() {
				return
			}
			c.JSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"code":    "SSO_SERVICE_UNAUTHORIZED",
				"message": "无权进行此操作，SSO 服务凭证校验失败",
			})
			c.Abort()
			return
		}

		if !allowResellerServiceRequest(c, fmt.Sprintf("%s:%x", MoziaSSOServiceTokenEnv, sha256.Sum256([]byte(expectedToken)))) {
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

		userSSO, err := model.GetOrCreateSSOUser(ssoSub)
		if err != nil {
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
		c.Set("use_access_token", false)
		c.Set("auth_method_override", "service_token")
		ssoUser.ToBaseUser().WriteContext(c)
		c.Next()
	}
}
