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

func createTestScopedPAT(t *testing.T, userID int, expiresAt int64, scopes ...string) string {
	t.Helper()
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	rawPAT := model.AccessTokenPrefix + suffix
	scopedPAT := model.UserAccessToken{
		Name:      "test-pat",
		TokenHash: model.AccessTokenFingerprint(rawPAT),
		TokenHint: model.AccessTokenHint(rawPAT),
		ExpiresAt: expiresAt,
	}
	require.NoError(t, scopedPAT.SetScopes(scopes))
	require.NoError(t, model.CreateUserAccessToken(userID, &scopedPAT, service.AccessTokenMaxPerUser))
	return rawPAT
}

func TestSSOScopedPATEnforcesLeastPrivilegeExpiryAndIdempotentTopUp(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSSO{}, &model.AuditLog{}))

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

	admin := model.User{
		Username:    "admin-sso-test",
		Password:    "password",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AffCode:     "admsso",
	}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))

	unscopedRootPAT := createTestScopedPAT(t, root.Id, 0, "wallet:write", "profile:read")
	readOnlyBridgePAT := createTestScopedPAT(t, root.Id, 0, "sso_bridge:read")
	fullBridgePAT := createTestScopedPAT(t, root.Id, 0, "sso_bridge:read", "sso_bridge:write")
	expiredBridgePAT := createTestScopedPAT(t, root.Id, common.GetTimestamp()-60, "sso_bridge:read", "sso_bridge:write")
	adminSpoofedPAT := createTestScopedPAT(t, admin.Id, 0, "sso_bridge:read", "sso_bridge:write")

	engine := gin.New()
	ssoGroup := engine.Group("/api/sso", middleware.AccessTokenAudit(), middleware.SSOAuth())
	ssoGroup.GET("/user/wallet", GetSSOMoziaWallet)
	ssoGroup.POST("/user/topup", SSOTopUp)

	for _, tc := range []struct {
		name       string
		method     string
		path       string
		authHeader string
		ssoSub     string
		wantCode   int
	}{
		{"missing auth", http.MethodGet, "/api/sso/user/wallet", "", "oidc-sub-1", http.StatusUnauthorized},
		{"unknown nap token", http.MethodGet, "/api/sso/user/wallet", "Bearer nap_unknown000000000000000000000000000000000000", "oidc-sub-1", http.StatusUnauthorized},
		{"root dashboard session rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + sessionBundle.AccessToken, "oidc-sub-1", http.StatusUnauthorized},
		{"legacy root PAT rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + legacyPAT, "oidc-sub-1", http.StatusUnauthorized},
		{"root PAT without sso_bridge scope rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + unscopedRootPAT, "oidc-sub-1", http.StatusForbidden},
		{"non-root PAT rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + adminSpoofedPAT, "oidc-sub-1", http.StatusForbidden},
		{"expired root PAT rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + expiredBridgePAT, "oidc-sub-1", http.StatusUnauthorized},
		{"read-only bridge PAT allowed on GET", http.MethodGet, "/api/sso/user/wallet", "Bearer " + readOnlyBridgePAT, "oidc-sub-1", http.StatusOK},
		{"read-only bridge PAT denied on POST topup", http.MethodPost, "/api/sso/user/topup", "Bearer " + readOnlyBridgePAT, "oidc-sub-1", http.StatusForbidden},
		{"missing X-SSO-SUB", http.MethodGet, "/api/sso/user/wallet", "Bearer " + fullBridgePAT, "", http.StatusBadRequest},
		{"header injection in X-SSO-SUB rejected", http.MethodGet, "/api/sso/user/wallet", "Bearer " + fullBridgePAT, "oidc-sub\r\ninjected", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"delta_quota":100,"source":"paid","idempotency_key":"k1"}`))
			req.Header.Set("Content-Type", "application/json")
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

	// Valid Root sso_bridge:write PAT + X-SSO-SUB succeeds and idempotent top-up applies once.
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/api/sso/user/topup",
			strings.NewReader(`{"delta_quota":500,"source":"paid","reason":"order-9001","idempotency_key":"pay-order-9001"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+fullBridgePAT)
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

	// Audit log attributes the request to the Root PAT owner with hashed TokenRef and sso_sub, never the raw token.
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("category = ? AND token_ref = ?", model.AuditCategoryAccessToken, model.AccessTokenFingerprint(fullBridgePAT)).Find(&audits).Error)
	require.NotEmpty(t, audits)
	for _, entry := range audits {
		assert.Equal(t, root.Id, entry.UserId)
		assert.NotContains(t, fmt.Sprintf("%+v", entry), fullBridgePAT)
	}

	// Banned SSO user is rejected with 403.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", ssoLink.UserId).Update("status", common.UserStatusDisabled).Error)
	req := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
	req.Header.Set("Authorization", "Bearer "+fullBridgePAT)
	req.Header.Set("X-SSO-SUB", "oidc-customer-9001")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestVendorFilingScopedPATAndRootBoundaries(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VendorFiling{}, &model.Option{}, &model.AuditLog{}))

	root := model.User{
		Username:    "root-catalog",
		Password:    "password",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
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

	// Non-Root cannot even be granted vendor_filing:* or sso_bridge:* in AccessTokenCatalog.
	_, err = service.NormalizeAccessTokenScopes(admin.Id, common.RoleAdminUser, []string{"vendor_filing:read"})
	assert.ErrorIs(t, err, service.ErrAccessTokenScopeForbidden)
	_, err = service.NormalizeAccessTokenScopes(admin.Id, common.RoleAdminUser, []string{"sso_bridge:read"})
	assert.ErrorIs(t, err, service.ErrAccessTokenScopeForbidden)

	unrelatedRootPAT := createTestScopedPAT(t, root.Id, 0, "option:read", "option:write")
	filingReadPAT := createTestScopedPAT(t, root.Id, 0, "vendor_filing:read")
	filingWritePAT := createTestScopedPAT(t, root.Id, 0, "vendor_filing:read", "vendor_filing:write")

	engine := gin.New()
	mozia := engine.Group("/api/mozia", middleware.AccessTokenAudit())
	vf := mozia.Group("/vendor-filing", middleware.RootAuth())
	vf.GET("/", GetAllVendorFilings)
	vf.POST("/", CreateVendorFiling)
	authzGroup := engine.Group("/api/authz", middleware.AccessTokenAudit(), middleware.RootAuth())
	authzGroup.GET("/admins", GetManagedAdmins)

	// Root session and Root PAT with vendor_filing:read succeed on GET.
	for _, token := range []string{rootSession.AccessToken, filingReadPAT, filingWritePAT} {
		req := httptest.NewRequest(http.MethodGet, "/api/mozia/vendor-filing/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	// Admin session and Root PAT without vendor_filing:read are rejected with 403.
	for _, rejected := range []string{adminSession.AccessToken, unrelatedRootPAT} {
		req := httptest.NewRequest(http.MethodGet, "/api/mozia/vendor-filing/", nil)
		req.Header.Set("Authorization", "Bearer "+rejected)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}

	// vendor_filing:read PAT cannot POST to /api/mozia/vendor-filing/ and cannot read /api/authz/admins.
	reqWriteDenied := httptest.NewRequest(http.MethodPost, "/api/mozia/vendor-filing/", strings.NewReader(`{"name":"test"}`))
	reqWriteDenied.Header.Set("Content-Type", "application/json")
	reqWriteDenied.Header.Set("Authorization", "Bearer "+filingReadPAT)
	recWriteDenied := httptest.NewRecorder()
	engine.ServeHTTP(recWriteDenied, reqWriteDenied)
	assert.Equal(t, http.StatusForbidden, recWriteDenied.Code)

	reqAuthzDenied := httptest.NewRequest(http.MethodGet, "/api/authz/admins", nil)
	reqAuthzDenied.Header.Set("Authorization", "Bearer "+filingWritePAT)
	recAuthzDenied := httptest.NewRecorder()
	engine.ServeHTTP(recAuthzDenied, reqAuthzDenied)
	assert.Equal(t, http.StatusForbidden, recAuthzDenied.Code)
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

func TestSSOMultiTenantResellerIsolationAndRedemptionBoundary(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.UserSSO{},
		&model.Reseller{},
		&model.ResellerCustomer{},
		&model.Redemption{},
		&model.AuditLog{},
	))
	model.InvalidateResellerRuntimeCache()
	t.Cleanup(model.InvalidateResellerRuntimeCache)

	root := model.User{
		Username:    "root-tenant-sso",
		Password:    "password",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
		AffCode:     "rttnt1",
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, model.PublishUserAuthCache(root.Id))
	bridgePAT := createTestScopedPAT(t, root.Id, 0, "sso_bridge:read", "sso_bridge:write")

	resellerA := model.Reseller{Name: "Tenant A", Status: model.ResellerStatusActive}
	resellerB := model.Reseller{Name: "Tenant B", Status: model.ResellerStatusActive}
	resellerSuspended := model.Reseller{Name: "Tenant Suspended", Status: model.ResellerStatusSuspended}
	require.NoError(t, db.Create(&resellerA).Error)
	require.NoError(t, db.Create(&resellerB).Error)
	require.NoError(t, db.Create(&resellerSuspended).Error)

	suspendedCustomer := model.ResellerCustomer{
		ResellerId: resellerA.Id,
		Subject:    "oidc-suspended-sub",
		Status:     model.ResellerCustomerStatusSuspend,
	}
	require.NoError(t, db.Create(&suspendedCustomer).Error)

	engine := gin.New()
	ssoGroup := engine.Group("/api/sso", middleware.AccessTokenAudit(), middleware.SSOAuth())
	ssoGroup.GET("/user/wallet", GetSSOMoziaWallet)
	ssoGroup.POST("/user/topup", SSOTopUp)

	// 1. OWASP ASVS V5.1 / V4.1 / V4.2: header smuggling, malformed tenant IDs, unknown/suspended reseller, and suspended customer.
	t.Run("rejects duplicate malformed unknown or suspended tenant headers", func(t *testing.T) {
		dupReq := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
		dupReq.Header.Set("Authorization", "Bearer "+bridgePAT)
		dupReq.Header.Set("X-SSO-SUB", "oidc-dup-header")
		dupReq.Header.Add("X-SSO-RESELLER-ID", "0")
		dupReq.Header.Add("X-SSO-RESELLER-ID", fmt.Sprint(resellerA.Id))
		dupRec := httptest.NewRecorder()
		engine.ServeHTTP(dupRec, dupReq)
		assert.Equal(t, http.StatusBadRequest, dupRec.Code)

		for _, badHeader := range []string{"-1", "abc", "1\r\nX-Injected: 1", "99999999999999999999"} {
			req := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
			req.Header.Set("Authorization", "Bearer "+bridgePAT)
			req.Header.Set("X-SSO-SUB", "oidc-bad-tenant")
			req.Header[http.CanonicalHeaderKey("X-SSO-RESELLER-ID")] = []string{badHeader}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "header=%q", badHeader)
		}

		unknownReq := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
		unknownReq.Header.Set("Authorization", "Bearer "+bridgePAT)
		unknownReq.Header.Set("X-SSO-SUB", "oidc-unknown-tenant")
		unknownReq.Header.Set("X-SSO-RESELLER-ID", "999999")
		unknownRec := httptest.NewRecorder()
		engine.ServeHTTP(unknownRec, unknownReq)
		assert.Equal(t, http.StatusNotFound, unknownRec.Code)

		suspTenantReq := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
		suspTenantReq.Header.Set("Authorization", "Bearer "+bridgePAT)
		suspTenantReq.Header.Set("X-SSO-SUB", "oidc-susp-tenant")
		suspTenantReq.Header.Set("X-SSO-RESELLER-ID", fmt.Sprint(resellerSuspended.Id))
		suspTenantRec := httptest.NewRecorder()
		engine.ServeHTTP(suspTenantRec, suspTenantReq)
		assert.Equal(t, http.StatusForbidden, suspTenantRec.Code)

		suspCustReq := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
		suspCustReq.Header.Set("Authorization", "Bearer "+bridgePAT)
		suspCustReq.Header.Set("X-SSO-SUB", "oidc-suspended-sub")
		suspCustReq.Header.Set("X-SSO-RESELLER-ID", fmt.Sprint(resellerA.Id))
		suspCustRec := httptest.NewRecorder()
		engine.ServeHTTP(suspCustRec, suspCustReq)
		assert.Equal(t, http.StatusForbidden, suspCustRec.Code)

		var leakedCount int64
		require.NoError(t, db.Model(&model.UserSSO{}).Where("sso_sub = ?", "oidc-suspended-sub").Count(&leakedCount).Error)
		assert.Zero(t, leakedCount, "rejected suspended customer must roll back any provisional UserSSO row")
	})

	// 2. Multi-tenant (reseller_id, sso_sub) account, wallet, and audit isolation for the same natural person.
	const sharedSub = "oidc-shared-natural-person"
	callWallet := func(tenantHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/sso/user/wallet", nil)
		req.Header.Set("Authorization", "Bearer "+bridgePAT)
		req.Header.Set("X-SSO-SUB", sharedSub)
		if tenantHeader != "" {
			req.Header.Set("X-SSO-RESELLER-ID", tenantHeader)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}

	require.Equal(t, http.StatusOK, callWallet("0").Code)
	require.Equal(t, http.StatusOK, callWallet(fmt.Sprint(resellerA.Id)).Code)
	require.Equal(t, http.StatusOK, callWallet(fmt.Sprint(resellerB.Id)).Code)

	officialLink, err := model.GetUserSSOByTenantSub(0, sharedSub)
	require.NoError(t, err)
	tenantALink, err := model.GetUserSSOByTenantSub(resellerA.Id, sharedSub)
	require.NoError(t, err)
	tenantBLink, err := model.GetUserSSOByTenantSub(resellerB.Id, sharedSub)
	require.NoError(t, err)

	assert.NotEqual(t, officialLink.UserId, tenantALink.UserId)
	assert.NotEqual(t, officialLink.UserId, tenantBLink.UserId)
	assert.NotEqual(t, tenantALink.UserId, tenantBLink.UserId)

	// Top up official account (+800 paid) via omitted header (resolves reseller_id = 0) and grant Tenant A (+350 gift).
	topupReq := httptest.NewRequest(http.MethodPost, "/api/sso/user/topup",
		strings.NewReader(`{"delta_quota":800,"source":"paid","reason":"official-order","idempotency_key":"official-800"}`))
	topupReq.Header.Set("Content-Type", "application/json")
	topupReq.Header.Set("Authorization", "Bearer "+bridgePAT)
	topupReq.Header.Set("X-SSO-SUB", sharedSub)
	topupRec := httptest.NewRecorder()
	engine.ServeHTTP(topupRec, topupReq)
	require.Equal(t, http.StatusOK, topupRec.Code, topupRec.Body.String())

	var custA model.ResellerCustomer
	require.NoError(t, db.Where("reseller_id = ? AND subject = ?", resellerA.Id, sharedSub).First(&custA).Error)
	assert.Equal(t, tenantALink.UserId, custA.UserId)
	grantRes, err := model.GrantOrAdjustResellerCustomerQuota(model.ResellerCustomerQuotaGrantParams{
		ResellerId:     resellerA.Id,
		CustomerId:     custA.Id,
		DeltaQuota:     350,
		Source:         model.MoziaWalletSourceGift,
		IdempotencyKey: "tenant-a-trial-350",
		Operator:       "owner-a",
		Note:           "trial credit",
	}, true)
	require.NoError(t, err)
	assert.True(t, grantRes.Applied)

	officialWallet, err := model.GetMoziaWalletView(officialLink.UserId)
	require.NoError(t, err)
	tenantAWallet, err := model.GetMoziaWalletView(tenantALink.UserId)
	require.NoError(t, err)
	tenantBWallet, err := model.GetMoziaWalletView(tenantBLink.UserId)
	require.NoError(t, err)

	assert.Equal(t, 800, officialWallet.Sources[model.MoziaWalletSourcePaid])
	assert.Equal(t, 350, tenantAWallet.Sources[model.MoziaWalletSourceGift])
	assert.Equal(t, 0, tenantAWallet.Sources[model.MoziaWalletSourcePaid])
	assert.Equal(t, 0, tenantBWallet.Total)

	// 3. Strict tenant boundary on redemption codes: cross-tenant redemption is blocked in every direction.
	batchA, err := model.CreateResellerRedemptionCodes(model.CreateResellerRedemptionParams{
		ResellerId:   resellerA.Id,
		Name:         "TenantA-Card",
		Quota:        600,
		Count:        1,
		WalletSource: model.MoziaWalletSourcePaid,
	})
	require.NoError(t, err)
	codeA := batchA.Codes[0]

	officialRedemption := model.Redemption{
		ResellerId:  0,
		Name:        "Official-Card",
		Key:         common.GetUUID(),
		Status:      common.RedemptionCodeStatusEnabled,
		Quota:       900,
		CreatedTime: common.GetTimestamp(),
	}
	require.NoError(t, db.Create(&officialRedemption).Error)

	_, err = model.Redeem(codeA, officialLink.UserId)
	require.Error(t, err, "official user must not redeem reseller A code")
	_, err = model.Redeem(codeA, tenantBLink.UserId)
	require.Error(t, err, "reseller B user must not redeem reseller A code")
	_, err = model.Redeem(officialRedemption.Key, tenantALink.UserId)
	require.Error(t, err, "reseller A user must not redeem official platform code")

	redeemedQuota, err := model.Redeem(codeA, tenantALink.UserId)
	require.NoError(t, err)
	assert.Equal(t, 600, redeemedQuota)

	tenantAWalletAfter, err := model.GetMoziaWalletView(tenantALink.UserId)
	require.NoError(t, err)
	assert.Equal(t, 600, tenantAWalletAfter.Sources[model.MoziaWalletSourcePaid])
	assert.Equal(t, 350, tenantAWalletAfter.Sources[model.MoziaWalletSourceGift])
	assert.Equal(t, 950, tenantAWalletAfter.Total)

	// Audit entries never expose raw PAT credentials and record tenant scope.
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("category = ? AND token_ref = ?", model.AuditCategoryAccessToken, model.AccessTokenFingerprint(bridgePAT)).Find(&audits).Error)
	require.NotEmpty(t, audits)
	for _, entry := range audits {
		assert.NotContains(t, fmt.Sprintf("%+v", entry), bridgePAT)
	}
}
