package middleware

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const MoziaMegaCatalogServiceTokenEnv = "MOZIA_MEGA_CATALOG_SERVICE_TOKEN"

// RootSessionOnlyAuth requires an active, server-verified Root dashboard login session.
// Both legacy personal access tokens and scoped PATs (nap_*) are strictly rejected.
func RootSessionOnlyAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		if _, started := c.Get(accessTokenAuditContextKey); !started {
			defer finishAccessTokenAudit(c)
		}
		user, identity, credentialKind, err := classifyDashboardCredential(c)
		if credentialKind == dashboardCredentialPAT {
			setAccessTokenAuditParam(c, "failure_reason", "session_required")
			abortWithWebMessage(c, http.StatusForbidden, "AUTH_SESSION_REQUIRED", common.NewMessage(accessTokenSessionRequiredMsg))
			return
		}
		if err != nil {
			writeDashboardAuthError(c, err)
			return
		}
		if credentialKind != dashboardCredentialInternal || user == nil {
			writeDashboardAuthError(c, service.ErrAuthTokenInvalid)
			return
		}
		if user.Status != common.UserStatusEnabled {
			abortWithWebMessage(c, http.StatusUnauthorized, "AUTH_USER_DISABLED", common.NewMessage("User has been banned"))
			return
		}
		if user.Role < common.RoleRootUser {
			abortWithWebMessage(c, http.StatusForbidden, "AUTH_INSUFFICIENT_PRIVILEGE", common.NewMessage("Unauthorized, insufficient privileges"))
			return
		}
		if !validUserInfo(user.Username, user.Role) {
			abortWithWebMessage(c, http.StatusUnauthorized, "AUTH_USER_INVALID", common.NewMessage("Unauthorized, invalid user info"))
			return
		}

		setDashboardAuthContext(c, user, identity, false)
		auditWriter := beginAdminAudit(c)
		c.Next()
		finishAdminAudit(c, auditWriter)
	}
}

// MegaCatalogOrRootSessionAuth guards /api/mozia/vendor-filing and /api/mozia/openrouter-model.
// Per Q10 / D12, it accepts ONLY:
// 1. Mozia Mega's dedicated catalog service credential (MOZIA_MEGA_CATALOG_SERVICE_TOKEN), or
// 2. A live Root dashboard login session.
// Personal access tokens (both legacy users.access_token and nap_* PATs) are strictly rejected.
func MegaCatalogOrRootSessionAuth() func(c *gin.Context) {
	rootSessionHandler := RootSessionOnlyAuth()
	return func(c *gin.Context) {
		expectedToken := strings.TrimSpace(os.Getenv(MoziaMegaCatalogServiceTokenEnv))
		authorizations := c.Request.Header.Values("Authorization")
		if expectedToken != "" && len(authorizations) == 1 && len(authorizations[0]) > len("Bearer ") &&
			strings.EqualFold(authorizations[0][:len("Bearer ")], "Bearer ") &&
			resellerServiceTokensEqual(strings.TrimSpace(authorizations[0][len("Bearer "):]), expectedToken) {
			if !allowResellerServiceRequest(c, fmt.Sprintf("%s:%x", MoziaMegaCatalogServiceTokenEnv, sha256.Sum256([]byte(expectedToken)))) {
				return
			}
			c.Set("id", 0)
			c.Set("username", "mozia-mega-service")
			c.Set("role", common.RoleRootUser)
			c.Set("status", common.UserStatusEnabled)
			c.Set("use_access_token", false)
			c.Set("auth_method_override", "service_token")
			auditWriter := beginAdminAudit(c)
			c.Next()
			finishAdminAudit(c, auditWriter)
			return
		}
		rootSessionHandler(c)
	}
}
