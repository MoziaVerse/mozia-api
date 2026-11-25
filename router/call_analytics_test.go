package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCallAnalyticsRoutesEnforceGeneralAdminWithoutUserManagement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSession{},
		&model.AuditLog{},
		&model.Option{},
		&model.CasbinRule{},
		&model.AuthzRole{},
	))
	oldDB, oldMaster, oldRedis, oldLimit := model.DB, common.IsMasterNode, common.RedisEnabled, common.GlobalApiRateLimitEnable
	model.DB, common.IsMasterNode, common.RedisEnabled, common.GlobalApiRateLimitEnable = db, true, false, false
	t.Cleanup(func() {
		require.NoError(t, authz.ClearUserPermissions(42))
		model.DB, common.IsMasterNode, common.RedisEnabled, common.GlobalApiRateLimitEnable = oldDB, oldMaster, oldRedis, oldLimit
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, authz.Init(db))
	require.NoError(t, authz.SetUserPermissions(42, authz.PermissionsMap{authz.ResourceUserManage: {authz.ActionRead: false}}))

	operator := model.User{
		Id:          42,
		Username:    "analytics_operator",
		AffCode:     "analytics42",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&operator).Error)
	adminBundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "analytics-test")
	require.NoError(t, err)

	ordinaryUser := model.User{
		Id:          43,
		Username:    "ordinary_member",
		AffCode:     "ordinary43",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&ordinaryUser).Error)
	ordinaryBundle, err := service.CreateLoginSession(ordinaryUser.Id, "password", "127.0.0.1", "analytics-test")
	require.NoError(t, err)

	engine := gin.New()
	SetApiRouter(engine)
	request := func(path string, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		return response
	}
	paths := []string{
		"/api/log/analytics?page_size=101",
		"/api/log/analytics/requests?page_size=101",
		"/api/log/call-report?page_size=101",
		"/api/log/call-report/requests?page_size=101",
	}
	for _, path := range paths {
		anonymous := request(path, "")
		assert.Equal(t, http.StatusUnauthorized, anonymous.Code)
		ordinary := request(path, ordinaryBundle.AccessToken)
		assert.Contains(t, ordinary.Body.String(), `"success":false`)
		assert.NotContains(t, ordinary.Body.String(), `"data"`)
	}
	assert.False(t, authz.Can(42, common.RoleAdminUser, authz.UserManageRead))
	assert.True(t, authz.Can(42, common.RoleAdminUser, authz.GeneralAdminAccess))
	for _, path := range paths {
		analytics := request(path, adminBundle.AccessToken)
		assert.Equal(t, http.StatusBadRequest, analytics.Code)
		assert.Contains(t, analytics.Body.String(), "invalid pagination")
	}
	require.NoError(t, authz.SetUserPermissions(42, authz.PermissionsMap{authz.ResourceGeneralAdmin: {authz.ActionAccess: false}}))
	for _, path := range paths {
		denied := request(path, adminBundle.AccessToken)
		assert.Equal(t, http.StatusForbidden, denied.Code)
		assert.NotContains(t, denied.Body.String(), `"data"`)
	}
}
