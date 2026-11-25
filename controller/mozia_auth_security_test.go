package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSSOServiceCredentialRejectsPersonalTokensAndSupportsIdempotentTopUp(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSSO{}))
	t.Setenv("MOZIA_SSO_SERVICE_TOKEN", "sso-service-secret-token")

	legacyPAT := "legacy-root-pat-token"
	root := model.User{
		Username:    "root-sso-test",
		Password:    "password",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AccessToken: &legacyPAT,
		AffCode:     "rootsso",
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, model.PublishUserAuthCache(root.Id))
	sessionBundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "sso-auth-test")
	require.NoError(t, err)

	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	rawPAT := model.AccessTokenPrefix + suffix
	scopedPAT := model.UserAccessToken{
		Name:      "root-pat",
		TokenHash: model.AccessTokenFingerprint(rawPAT),
		TokenHint: model.AccessTokenHint(rawPAT),
	}
	require.NoError(t, scopedPAT.SetScopes([]string{"wallet:write", "profile:read"}))
	require.NoError(t, model.CreateUserAccessToken(root.Id, &scopedPAT, service.AccessTokenMaxPerUser))

	engine := gin.New()
	ssoGroup := engine.Group("/api/sso", middleware.SSOAuth())
	ssoGroup.GET("/user/wallet", GetSSOMoziaWallet)
	ssoGroup.POST("/user/topup", SSOTopUp)

	for _, tc := range []struct {
		name       string
		authHeader string
		ssoSub     string
		wantCode   int
	}{
		{"missing auth", "", "oidc-sub-1", http.StatusUnauthorized},
		{"wrong service token", "Bearer wrong-token", "oidc-sub-1", http.StatusUnauthorized},
		{"root dashboard session rejected", "Bearer " + sessionBundle.AccessToken, "oidc-sub-1", http.StatusUnauthorized},
		{"legacy root PAT rejected", "Bearer " + legacyPAT, "oidc-sub-1", http.StatusUnauthorized},
		{"scoped root PAT rejected", "Bearer " + rawPAT, "oidc-sub-1", http.StatusUnauthorized},
		{"missing X-SSO-SUB", "Bearer sso-service-secret-token", "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			if tc.ssoSub != "" {
				req.Header.Set("X-SSO-SUB", tc.ssoSub)
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			assert.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
		})
	}

	// Valid service token + X-SSO-SUB succeeds and idempotent top-up applies exactly once.
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/api/sso/user/topup",
			strings.NewReader(`{"delta_quota":500,"source":"paid","reason":"order-9001","idempotency_key":"pay-order-9001"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sso-service-secret-token")
		req.Header.Set("X-SSO-SUB", "oidc-customer-9001")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), fmt.Sprintf(`"applied":%t`, i == 0))
	}

	var ssoLink model.UserSSO
	require.NoError(t, db.Where("sso_sub = ?", "oidc-customer-9001").First(&ssoLink).Error)
	wallet, err := model.GetMoziaWalletView(ssoLink.UserId)
	require.NoError(t, err)
	assert.Equal(t, 500, wallet.Sources[model.MoziaWalletSourcePaid])
	assert.Equal(t, 500, wallet.Total)

	var topupLogs int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id = ? AND type = ?", ssoLink.UserId, model.LogTypeTopup).Count(&topupLogs).Error)
	assert.EqualValues(t, 1, topupLogs)

	// Banned SSO user is rejected with 403.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", ssoLink.UserId).Update("status", common.UserStatusDisabled).Error)
	req := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
	req.Header.Set("Authorization", "Bearer sso-service-secret-token")
	req.Header.Set("X-SSO-SUB", "oidc-customer-9001")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestMegaCatalogCredentialAndRootSessionBoundaries(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VendorFiling{}, &model.OpenRouterModelMeta{}, &model.Option{}))
	t.Setenv("MOZIA_MEGA_CATALOG_SERVICE_TOKEN", "mega-catalog-secret-token")

	legacyPAT := "legacy-root-catalog-pat"
	root := model.User{
		Username:    "root-catalog",
		Password:    "password",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AccessToken: &legacyPAT,
		AffCode:     "rootcat",
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, model.PublishUserAuthCache(root.Id))
	rootSession, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "mega-test")
	require.NoError(t, err)

	admin := model.User{
		Username:    "admin-catalog",
		Password:    "password",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AffCode:     "admcat",
	}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))
	adminSession, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "mega-test")
	require.NoError(t, err)

	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	rawPAT := model.AccessTokenPrefix + suffix
	scopedPAT := model.UserAccessToken{
		Name:      "root-scoped-pat",
		TokenHash: model.AccessTokenFingerprint(rawPAT),
		TokenHint: model.AccessTokenHint(rawPAT),
	}
	require.NoError(t, scopedPAT.SetScopes([]string{"option:read", "option:write", "user:read"}))
	require.NoError(t, model.CreateUserAccessToken(root.Id, &scopedPAT, service.AccessTokenMaxPerUser))

	engine := gin.New()
	engine.Use(middleware.AccessTokenAudit())
	vf := engine.Group("/api/mozia/vendor-filing", middleware.MegaCatalogOrRootSessionAuth())
	vf.GET("/", GetAllVendorFilings)
	or := engine.Group("/api/mozia/openrouter-model", middleware.MegaCatalogOrRootSessionAuth())
	or.GET("/", GetAllOpenRouterModelMetas)
	redirect := engine.Group("/api/mozia/user-model-redirect", middleware.RootSessionOnlyAuth())
	redirect.GET("/", GetMoziaUserModelRedirects)
	authzGroup := engine.Group("/api/authz", middleware.RootAuth())
	authzGroup.GET("/admins", GetManagedAdmins)

	// Mega service token accesses ONLY vendor-filing and openrouter-model.
	for _, path := range []string{"/api/mozia/vendor-filing/", "/api/mozia/openrouter-model/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer mega-catalog-secret-token")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, path)

		// Root session also succeeds.
		reqSession := httptest.NewRequest(http.MethodGet, path, nil)
		reqSession.Header.Set("Authorization", "Bearer "+rootSession.AccessToken)
		recSession := httptest.NewRecorder()
		engine.ServeHTTP(recSession, reqSession)
		assert.Equal(t, http.StatusOK, recSession.Code, path)

		// Legacy PAT, scoped PAT, and non-Root session are rejected with 403.
		for _, rejectedToken := range []string{legacyPAT, rawPAT, adminSession.AccessToken} {
			reqRejected := httptest.NewRequest(http.MethodGet, path, nil)
			reqRejected.Header.Set("Authorization", "Bearer "+rejectedToken)
			recRejected := httptest.NewRecorder()
			engine.ServeHTTP(recRejected, reqRejected)
			assert.Equal(t, http.StatusForbidden, recRejected.Code, "%s with token %s", path, rejectedToken)
		}
	}

	// Mega catalog credential MUST NOT access user-model-redirect or /api/authz/*.
	for _, forbiddenPath := range []string{"/api/mozia/user-model-redirect/", "/api/authz/admins"} {
		req := httptest.NewRequest(http.MethodGet, forbiddenPath, nil)
		req.Header.Set("Authorization", "Bearer mega-catalog-secret-token")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, forbiddenPath)
	}
}

func TestUpdateManagedAdminPermissionsRequiresStepUpVerification(t *testing.T) {
	db := setupManageUserTestDB(t)
	wasMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = wasMaster })
	require.NoError(t, authz.Init(db))

	targetAdmin := model.User{
		Username:    "managed-admin",
		Password:    "password",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AffCode:     "mgdadm",
	}
	require.NoError(t, db.Create(&targetAdmin).Error)

	identity, validProof := manageUserProof(t, db, service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserUpdate,
		Context: []byte(fmt.Sprintf(`{"user_id":%d}`, targetAdmin.Id)),
	})
	wrongBinding, err := service.BindVerificationOperation(service.VerificationOperation{
		Scope:   service.VerificationScopeAdminUserUpdate,
		Context: []byte(fmt.Sprintf(`{"user_id":%d}`, targetAdmin.Id+999)),
	})
	require.NoError(t, err)
	wrongTargetProof, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPassword, wrongBinding)
	require.NoError(t, err)

	callUpdate := func(proof string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(targetAdmin.Id)}}
		c.Request = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/authz/admins/%d", targetAdmin.Id),
			strings.NewReader(`{"permissions":{"user_quota":{"write":true}}}`))
		c.Request.Header.Set("Content-Type", "application/json")
		if proof != "" {
			c.Request.Header.Set("X-Security-Proof", proof)
		}
		c.Set("id", identity.UserID)
		c.Set("role", common.RoleRootUser)
		c.Set("username", "root-operator")
		c.Set("session_id", identity.SessionID)
		c.Set("auth_version", identity.UserAuthVersion)
		c.Set("session_version", identity.SessionVersion)
		UpdateManagedAdminPermissions(c)
		return rec
	}

	// Without step-up proof: rejected, permission remains false.
	recNoProof := callUpdate("")
	assert.Equal(t, http.StatusForbidden, recNoProof.Code)
	assert.False(t, authz.Can(targetAdmin.Id, common.RoleAdminUser, authz.UserQuotaWrite))

	// With proof bound to another user: rejected, permission remains false.
	recWrongTarget := callUpdate(wrongTargetProof)
	assert.Equal(t, http.StatusForbidden, recWrongTarget.Code)
	assert.False(t, authz.Can(targetAdmin.Id, common.RoleAdminUser, authz.UserQuotaWrite))

	// With matching step-up proof: succeeds, permission granted and audited.
	recValid := callUpdate(validProof)
	require.Equal(t, http.StatusOK, recValid.Code, recValid.Body.String())
	assert.True(t, authz.Can(targetAdmin.Id, common.RoleAdminUser, authz.UserQuotaWrite))

	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "authz.permissions_update").Order("id desc").First(&audit).Error)
	assert.True(t, audit.Success)
	assert.JSONEq(t, `"password"`, fmt.Sprintf("%s", audit.Other.Op.Params["verification_method"]))
}
