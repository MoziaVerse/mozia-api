package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRootSessionOnlyAndMegaCatalogAuth(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	gin.SetMode(gin.TestMode)

	rootLegacy := "legacy-root-pat-token"
	rootUser := createMiddlewarePATUser(t, "root-session-user", rootLegacy)
	require.NoError(t, model.DB.Model(rootUser).Update("role", common.RoleRootUser).Error)
	rootBundle, err := service.CreateLoginSession(rootUser.Id, "password", "127.0.0.1", "root-auth-test")
	require.NoError(t, err)
	rootScopedPAT, _ := createMiddlewareScopedToken(t, rootUser.Id, 0, "ops:write", "user:write")

	adminUser := createMiddlewarePATUser(t, "admin-session-user", "legacy-admin-pat-token")
	require.NoError(t, model.DB.Model(adminUser).Update("role", common.RoleAdminUser).Error)
	adminBundle, err := service.CreateLoginSession(adminUser.Id, "password", "127.0.0.1", "root-auth-test")
	require.NoError(t, err)

	const megaCatalogToken = "mega-catalog-secret-token"
	t.Setenv(MoziaMegaCatalogServiceTokenEnv, megaCatalogToken)
	t.Setenv("RESELLER_SERVICE_READ_RATE_LIMIT", "1000")
	t.Setenv("RESELLER_SERVICE_WRITE_RATE_LIMIT", "1000")

	router := gin.New()
	router.GET("/api/mozia/user-model-redirect", RootSessionOnlyAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true, "id": c.GetInt("id")})
	})
	router.GET("/api/mozia/vendor-filing", MegaCatalogOrRootSessionAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true, "id": c.GetInt("id"), "username": c.GetString("username")})
	})

	call := func(path, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// RootSessionOnlyAuth: accepts live Root login JWT, rejects Admin JWT, PATs, and Mega catalog token.
	res := call("/api/mozia/user-model-redirect", rootBundle.AccessToken)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.JSONEq(t, `{"id":1,"success":true}`, res.Body.String())

	assert.Equal(t, http.StatusForbidden, call("/api/mozia/user-model-redirect", adminBundle.AccessToken).Code)
	assert.Equal(t, http.StatusForbidden, call("/api/mozia/user-model-redirect", rootLegacy).Code)
	assert.Equal(t, http.StatusForbidden, call("/api/mozia/user-model-redirect", rootScopedPAT).Code)
	assert.Equal(t, http.StatusUnauthorized, call("/api/mozia/user-model-redirect", megaCatalogToken).Code)

	// MegaCatalogOrRootSessionAuth: accepts Mega catalog service token or live Root login JWT; rejects PATs and Admin JWT.
	res = call("/api/mozia/vendor-filing", megaCatalogToken)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.JSONEq(t, `{"id":0,"success":true,"username":"mozia-mega-service"}`, res.Body.String())

	res = call("/api/mozia/vendor-filing", rootBundle.AccessToken)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.JSONEq(t, `{"id":1,"success":true,"username":"root-session-user"}`, res.Body.String())

	assert.Equal(t, http.StatusForbidden, call("/api/mozia/vendor-filing", adminBundle.AccessToken).Code)
	assert.Equal(t, http.StatusForbidden, call("/api/mozia/vendor-filing", rootLegacy).Code)
	assert.Equal(t, http.StatusForbidden, call("/api/mozia/vendor-filing", rootScopedPAT).Code)
}
