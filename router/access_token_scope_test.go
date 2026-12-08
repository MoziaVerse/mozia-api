package router

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/uptime/status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"GET /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
	"GET /api/log/token",

	// Internal reseller and platform service-to-service routes.
	"POST /api/internal/v1/reseller/context",
	"POST /api/internal/v1/reseller/presentation",
	"GET /api/internal/v1/reseller/management/profile",
	"GET /api/internal/v1/reseller/management/account",
	"GET /api/internal/v1/reseller/management/account/ledger",
	"PUT /api/internal/v1/reseller/management/logo",
	"PUT /api/internal/v1/reseller/management/favicon",
	"PUT /api/internal/v1/reseller/management/payment/bank-transfer",
	"GET /api/internal/v1/reseller/management/members",
	"GET /api/internal/v1/reseller/management/customers",
	"GET /api/internal/v1/reseller/management/customers/:id",
	"PATCH /api/internal/v1/reseller/management/customers/:id/status",
	"PATCH /api/internal/v1/reseller/management/customers/:id/overseas-model-access",
	"PATCH /api/internal/v1/reseller/management/customers/:id/reseller-payment",
	"PATCH /api/internal/v1/reseller/management/customers/:id/remark",
	"PATCH /api/internal/v1/reseller/management/customers/:id/price-plan",
	"POST /api/internal/v1/reseller/management/customers/:id/grant",
	"GET /api/internal/v1/reseller/management/invitations",
	"POST /api/internal/v1/reseller/management/invitations",
	"POST /api/internal/v1/reseller/management/invitations/:id/revoke",
	"GET /api/internal/v1/reseller/management/pricing",
	"POST /api/internal/v1/reseller/management/pricing/retail",
	"POST /api/internal/v1/reseller/management/pricing/preview",
	"GET /api/internal/v1/reseller/management/price-plans",
	"POST /api/internal/v1/reseller/management/price-plans",
	"PATCH /api/internal/v1/reseller/management/price-plans/:id",
	"DELETE /api/internal/v1/reseller/management/price-plans/:id",
	"PUT /api/internal/v1/reseller/management/price-plans/:id/items",
	"DELETE /api/internal/v1/reseller/management/price-plans/:id/items",
	"GET /api/internal/v1/reseller/management/redemptions",
	"POST /api/internal/v1/reseller/management/redemptions",
	"DELETE /api/internal/v1/reseller/management/redemptions/:id",
	"GET /api/internal/v1/reseller/management/usage",
	"GET /api/internal/v1/reseller/management/tasks",
	"POST /api/internal/v1/reseller/registration/presentation",
	"POST /api/internal/v1/reseller/registration/invitations/consume",
	"POST /api/internal/v1/reseller/registration/customers/register",
	"POST /api/internal/v1/reseller/registration/customers/profile",
	"GET /api/internal/v1/reseller/registration/customers/pending-profiles",
	"POST /api/internal/v1/reseller/registration/customers/payment-method",
	"GET /api/internal/v1/platform/resellers",
	"GET /api/internal/v1/platform/resellers/model-catalog",
	"PUT /api/internal/v1/platform/resellers/:id/model-access",
	"POST /api/internal/v1/platform/resellers",
	"PATCH /api/internal/v1/platform/resellers/:id",
	"PUT /api/internal/v1/platform/resellers/:id/presentation",
	"PUT /api/internal/v1/platform/resellers/:id/payment/bank-transfer",
	"PATCH /api/internal/v1/platform/resellers/:id/status",
	"GET /api/internal/v1/platform/resellers/:id/account",
	"POST /api/internal/v1/platform/resellers/:id/account/adjust",
	"PATCH /api/internal/v1/platform/resellers/:id/account/policy",
	"GET /api/internal/v1/platform/resellers/:id/account/ledger",
	"GET /api/internal/v1/platform/resellers/:id/customers",
	"GET /api/internal/v1/platform/resellers/:id/customers/:customer_id/pricing",
	"POST /api/internal/v1/platform/resellers/:id/customers/:customer_id/pricing/retail",
	"PATCH /api/internal/v1/platform/resellers/:id/customers/:customer_id/price-plan",
	"POST /api/internal/v1/platform/resellers/:id/customers/:customer_id/grant",
	"GET /api/internal/v1/platform/resellers/:id/usage",
	"DELETE /api/internal/v1/platform/resellers/:id/customers/:customer_id",
	"POST /api/internal/v1/platform/resellers/:id/customers/batch-assign",
	"GET /api/internal/v1/platform/resellers/hdu-identity-route",
	"PUT /api/internal/v1/platform/resellers/hdu-identity-route",
	"GET /api/internal/v1/platform/resellers/assignment-conflicts",
	"POST /api/internal/v1/platform/resellers/assignment-conflicts/:id/resolve",
	"GET /api/internal/v1/platform/resellers/:id/pricing",
	"POST /api/internal/v1/platform/resellers/:id/pricing/wholesale",
	"POST /api/internal/v1/platform/resellers/:id/pricing/preview",
	"GET /api/internal/v1/platform/resellers/:id/price-plans",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options":      authz.TaskPluginBind,
	"GET /api/request_plugin/instances": authz.TaskPluginBind,
	"GET /api/audit":                    authz.AuditRead,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetSSOApiRouter(engine)
		SetMoziaManagerRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}
}

func TestDashboardPerfMetricsRequiresAdminReadAccess(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}, &model.CasbinRule{}, &model.AuthzRole{}))
	wasMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = wasMaster })
	require.NoError(t, authz.Init(model.DB))
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, scope string
		role, want  int
	}{
		{"guest", "", 0, http.StatusUnauthorized},
		{"member", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", "log:read", common.RoleAdminUser, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/data/perf-metrics/summary", nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				raw := model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
				require.NoError(t, token.SetScopes([]string{tc.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				req.Header.Set("Authorization", "Bearer "+raw)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		})
	}
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}
