package newapi

import "net/http"

// Route declares an upstream mozia-api HTTP endpoint and the PAT scope
// required by mozia-api's router/middleware. Every entry here is verified
// against the host repository by tools/contractcheck.
type Route struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Scope  string `json:"scope"` // empty means anonymous/public route (e.g. /api/status, /readyz)
}

var (
	// Ops & system status
	RouteStatus           = Route{Method: http.MethodGet, Path: "/api/status", Scope: ""}
	RouteReadyz           = Route{Method: http.MethodGet, Path: "/readyz", Scope: ""}
	RouteUserSelf         = Route{Method: http.MethodGet, Path: "/api/user/self", Scope: "profile:read"}
	RouteGroupList        = Route{Method: http.MethodGet, Path: "/api/group/", Scope: "group:read"}
	RouteModelsMissing    = Route{Method: http.MethodGet, Path: "/api/models/missing", Scope: "model:read"}
	RoutePerformanceStats = Route{Method: http.MethodGet, Path: "/api/performance/stats", Scope: "ops:read"}
	RouteSystemInstances  = Route{Method: http.MethodGet, Path: "/api/system-info/instances", Scope: "ops:read"}
	RouteSystemSync       = Route{Method: http.MethodGet, Path: "/api/system-info/sync", Scope: "ops:read"}

	// Logs, usage data, audit & consumption report
	RouteLogsList               = Route{Method: http.MethodGet, Path: "/api/log/", Scope: "log:read"}
	RouteLogsStat               = Route{Method: http.MethodGet, Path: "/api/log/stat", Scope: "log:read"}
	RouteDataAll                = Route{Method: http.MethodGet, Path: "/api/data/", Scope: "log:read"}
	RouteDataByUser             = Route{Method: http.MethodGet, Path: "/api/data/users", Scope: "log:read"}
	RouteAuditList              = Route{Method: http.MethodGet, Path: "/api/audit", Scope: "audit:read"}
	RouteMoziaConsumptionReport = Route{Method: http.MethodGet, Path: "/api/mozia/wallet/consumption-report", Scope: "user_quota:read"}

	// Channels
	RouteChannelList             = Route{Method: http.MethodGet, Path: "/api/channel/", Scope: "channel:read"}
	RouteChannelSearch           = Route{Method: http.MethodGet, Path: "/api/channel/search", Scope: "channel:read"}
	RouteChannelGet              = Route{Method: http.MethodGet, Path: "/api/channel/:id", Scope: "channel:read"}
	RouteChannelTest             = Route{Method: http.MethodGet, Path: "/api/channel/test/:id", Scope: "channel:operate"}
	RouteChannelStatusUpdate     = Route{Method: http.MethodPost, Path: "/api/channel/:id/status", Scope: "channel:operate"}
	RouteChannelStatusBatch      = Route{Method: http.MethodPost, Path: "/api/channel/status/batch", Scope: "channel:operate"}
	RouteChannelFetchModelsByID  = Route{Method: http.MethodGet, Path: "/api/channel/fetch_models/:id", Scope: "channel:operate"}
	RouteChannelFixAbilities     = Route{Method: http.MethodPost, Path: "/api/channel/fix", Scope: "channel:operate"}
	RouteChannelCreate           = Route{Method: http.MethodPost, Path: "/api/channel/", Scope: "channel:sensitive_write"}
	RouteChannelCopy             = Route{Method: http.MethodPost, Path: "/api/channel/copy/:id", Scope: "channel:sensitive_write"}
	RouteChannelUpdate           = Route{Method: http.MethodPut, Path: "/api/channel/", Scope: "channel:write"}
	RouteChannelDelete           = Route{Method: http.MethodDelete, Path: "/api/channel/:id", Scope: "channel:sensitive_write"}
	RouteChannelDeleteBatch      = Route{Method: http.MethodPost, Path: "/api/channel/batch", Scope: "channel:sensitive_write"}
	RouteChannelPriorityOrder    = Route{Method: http.MethodGet, Path: "/api/channel/priority/order", Scope: "channel:read"}
	RouteChannelPriorityReorder  = Route{Method: http.MethodPost, Path: "/api/channel/priority/reorder", Scope: "channel:write"}
	RouteMoziaChannelMigratePrev = Route{Method: http.MethodGet, Path: "/api/mozia/channels/migrate-task-plugins", Scope: "channel:read"}
	RouteMoziaChannelMigrateRun  = Route{Method: http.MethodPost, Path: "/api/mozia/channels/migrate-task-plugins", Scope: "channel:write"}

	// Mozia price books, overrides, official pricing & channel costs
	RouteMoziaPriceBooksList      = Route{Method: http.MethodGet, Path: "/api/mozia/price-books/", Scope: "model_pricing:read"}
	RouteMoziaPriceBookCreate     = Route{Method: http.MethodPost, Path: "/api/mozia/price-books/", Scope: "model_pricing:write"}
	RouteMoziaPriceBookUpdate     = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/:id", Scope: "model_pricing:write"}
	RouteMoziaPriceBookClone      = Route{Method: http.MethodPost, Path: "/api/mozia/price-books/:id/clone", Scope: "model_pricing:write"}
	RouteMoziaPriceBookItemUpsert = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/:id/items", Scope: "model_pricing:write"}
	RouteMoziaPriceBookItemDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/price-books/:id/items", Scope: "model_pricing:write"}
	RouteMoziaBindingsList        = Route{Method: http.MethodGet, Path: "/api/mozia/price-books/bindings", Scope: "user_ratio:read"}
	RouteMoziaBindingUpsert       = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/bindings", Scope: "user_ratio:write"}
	RouteMoziaBindingDelete       = Route{Method: http.MethodDelete, Path: "/api/mozia/price-books/bindings/:user_id", Scope: "user_ratio:write"}
	RouteMoziaOverridesList       = Route{Method: http.MethodGet, Path: "/api/mozia/user-price-overrides/", Scope: "user_ratio:read"}
	RouteMoziaOverrideUpsert      = Route{Method: http.MethodPost, Path: "/api/mozia/user-price-overrides/", Scope: "user_ratio:write"}
	RouteMoziaOverrideDelete      = Route{Method: http.MethodDelete, Path: "/api/mozia/user-price-overrides/:user_id", Scope: "user_ratio:write"}
	RouteMoziaModelPricingOpts    = Route{Method: http.MethodGet, Path: "/api/mozia/model-pricing/", Scope: "model_pricing:read"}
	RouteMoziaPreviewExpr         = Route{Method: http.MethodPost, Path: "/api/mozia/model-pricing/preview-expr", Scope: "model_pricing:read"}
	RouteMoziaOfficialPriceUpsert = Route{Method: http.MethodPut, Path: "/api/mozia/model-pricing/official-pricing", Scope: "model_pricing:write"}
	RouteMoziaOfficialPriceDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/model-pricing/official-pricing", Scope: "model_pricing:write"}
	RouteMoziaChannelCostsList    = Route{Method: http.MethodGet, Path: "/api/mozia/model-pricing/channel-costs", Scope: "model_pricing:read"}
	RouteMoziaChannelCostUpsert   = Route{Method: http.MethodPut, Path: "/api/mozia/model-pricing/channel-costs", Scope: "model_pricing:write"}
	RouteMoziaChannelCostDelete   = Route{Method: http.MethodDelete, Path: "/api/mozia/model-pricing/channel-costs/:id", Scope: "model_pricing:write"}

	// Options & base model pricing
	RouteOptionList          = Route{Method: http.MethodGet, Path: "/api/option/", Scope: "option:read"}
	RouteOptionUpdate        = Route{Method: http.MethodPut, Path: "/api/option/", Scope: "option:write"}
	RouteModelPricingGet     = Route{Method: http.MethodGet, Path: "/api/option/model_pricing", Scope: "option:read"}
	RouteModelPricingPatch   = Route{Method: http.MethodPatch, Path: "/api/option/model_pricing", Scope: "option:write"}
	RouteModelPricingPreview = Route{Method: http.MethodPost, Path: "/api/option/model_pricing/preview", Scope: "option:read"}

	// Vendors, model catalog metadata & vendor filings
	RouteVendorList         = Route{Method: http.MethodGet, Path: "/api/vendors/", Scope: "model:read"}
	RouteVendorSearch       = Route{Method: http.MethodGet, Path: "/api/vendors/search", Scope: "model:read"}
	RouteVendorCreate       = Route{Method: http.MethodPost, Path: "/api/vendors/", Scope: "model:write"}
	RouteVendorUpdate       = Route{Method: http.MethodPut, Path: "/api/vendors/", Scope: "model:write"}
	RouteModelList          = Route{Method: http.MethodGet, Path: "/api/models/", Scope: "model:read"}
	RouteModelSearch        = Route{Method: http.MethodGet, Path: "/api/models/search", Scope: "model:read"}
	RouteModelCreate        = Route{Method: http.MethodPost, Path: "/api/models/", Scope: "model:write"}
	RouteModelUpdate        = Route{Method: http.MethodPut, Path: "/api/models/", Scope: "model:write"}
	RouteVendorFilingList   = Route{Method: http.MethodGet, Path: "/api/mozia/vendor-filing/", Scope: "vendor_filing:read"}
	RouteVendorFilingGet    = Route{Method: http.MethodGet, Path: "/api/mozia/vendor-filing/:id", Scope: "vendor_filing:read"}
	RouteVendorFilingCreate = Route{Method: http.MethodPost, Path: "/api/mozia/vendor-filing/", Scope: "vendor_filing:write"}
	RouteVendorFilingUpdate = Route{Method: http.MethodPut, Path: "/api/mozia/vendor-filing/", Scope: "vendor_filing:write"}
	RouteVendorFilingDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/vendor-filing/:id", Scope: "vendor_filing:write"}

	// Dual-ledger wallet & model quota-source policies
	RouteMoziaWalletGet         = Route{Method: http.MethodGet, Path: "/api/mozia/wallet/users/:id", Scope: "user_quota:read"}
	RouteMoziaWalletConsumption = Route{Method: http.MethodGet, Path: "/api/mozia/wallet/users/:id/consumption", Scope: "user_quota:read"}
	RouteMoziaWalletAdjust      = Route{Method: http.MethodPost, Path: "/api/mozia/wallet/users/:id/adjust", Scope: "user_quota:write"}
	RouteMoziaQuotaPolicyList   = Route{Method: http.MethodGet, Path: "/api/mozia/quota-policy/", Scope: "quota_policy:read"}
	RouteMoziaQuotaPolicyCreate = Route{Method: http.MethodPost, Path: "/api/mozia/quota-policy/", Scope: "quota_policy:write"}
	RouteMoziaQuotaPolicyUpdate = Route{Method: http.MethodPut, Path: "/api/mozia/quota-policy/:id", Scope: "quota_policy:write"}
	RouteMoziaQuotaPolicyDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/quota-policy/:id", Scope: "quota_policy:write"}

	// Async task limits & entitlements
	RouteMoziaTaskLimitWorkers        = Route{Method: http.MethodGet, Path: "/api/mozia/task-limit/workers", Scope: "task_limit:read"}
	RouteMoziaTaskLimitOverrides      = Route{Method: http.MethodGet, Path: "/api/mozia/task-limit/overrides", Scope: "task_limit:read"}
	RouteMoziaTaskLimitOverrideUpsert = Route{Method: http.MethodPost, Path: "/api/mozia/task-limit/overrides", Scope: "task_limit:write"}
	RouteMoziaTaskLimitOverrideDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/task-limit/overrides/:user_id", Scope: "task_limit:write"}
	RouteMoziaTaskLimitUserUsage      = Route{Method: http.MethodGet, Path: "/api/mozia/task-limit/users/:user_id", Scope: "task_limit:read"}
	RouteMoziaTaskLimitSyncClusters   = Route{Method: http.MethodGet, Path: "/api/mozia/task-limit/sync-clusters", Scope: "task_limit:read"}
	RouteMoziaTaskLimitCatalog        = Route{Method: http.MethodGet, Path: "/api/mozia/task-limit/catalog", Scope: "task_limit:read"}

	// Users & minimal-scope group management
	RouteUserSearch           = Route{Method: http.MethodGet, Path: "/api/user/search", Scope: "user:read"}
	RouteUserGet              = Route{Method: http.MethodGet, Path: "/api/user/:id", Scope: "user:read"}
	RouteUserCreate           = Route{Method: http.MethodPost, Path: "/api/user/", Scope: "user:write"}
	RouteUserUpdate           = Route{Method: http.MethodPut, Path: "/api/user/", Scope: "user:write"}
	RouteUserGroupUpdate      = Route{Method: http.MethodPut, Path: "/api/user/:id/group", Scope: "user_management:group_write"}
	RouteUserTokenGroupGet    = Route{Method: http.MethodGet, Path: "/api/user/:id/tokens/:token_id/group", Scope: "user_management:read"}
	RouteUserTokenGroupUpdate = Route{Method: http.MethodPut, Path: "/api/user/:id/tokens/:token_id/group", Scope: "user_management:group_write"}
)

// AllDeclaredRoutes lists every route constant used by tools so contractcheck
// can verify 100% of them against the mozia-api source tree.
var AllDeclaredRoutes = []Route{
	RouteStatus, RouteReadyz, RouteUserSelf, RouteGroupList, RouteModelsMissing,
	RoutePerformanceStats, RouteSystemInstances, RouteSystemSync,
	RouteLogsList, RouteLogsStat, RouteDataAll, RouteDataByUser, RouteAuditList, RouteMoziaConsumptionReport,
	RouteChannelList, RouteChannelSearch, RouteChannelGet, RouteChannelTest, RouteChannelStatusUpdate, RouteChannelStatusBatch,
	RouteChannelFetchModelsByID, RouteChannelFixAbilities, RouteChannelCreate, RouteChannelCopy, RouteChannelUpdate,
	RouteChannelDelete, RouteChannelDeleteBatch, RouteChannelPriorityOrder, RouteChannelPriorityReorder,
	RouteMoziaChannelMigratePrev, RouteMoziaChannelMigrateRun,
	RouteMoziaPriceBooksList, RouteMoziaPriceBookCreate, RouteMoziaPriceBookUpdate, RouteMoziaPriceBookClone,
	RouteMoziaPriceBookItemUpsert, RouteMoziaPriceBookItemDelete, RouteMoziaBindingsList, RouteMoziaBindingUpsert,
	RouteMoziaBindingDelete, RouteMoziaOverridesList, RouteMoziaOverrideUpsert, RouteMoziaOverrideDelete,
	RouteMoziaModelPricingOpts, RouteMoziaPreviewExpr,
	RouteMoziaOfficialPriceUpsert, RouteMoziaOfficialPriceDelete,
	RouteMoziaChannelCostsList, RouteMoziaChannelCostUpsert, RouteMoziaChannelCostDelete,
	RouteOptionList, RouteOptionUpdate, RouteModelPricingGet, RouteModelPricingPatch, RouteModelPricingPreview,
	RouteVendorList, RouteVendorSearch, RouteVendorCreate, RouteVendorUpdate,
	RouteModelList, RouteModelSearch, RouteModelCreate, RouteModelUpdate,
	RouteVendorFilingList, RouteVendorFilingGet, RouteVendorFilingCreate, RouteVendorFilingUpdate, RouteVendorFilingDelete,
	RouteMoziaWalletGet, RouteMoziaWalletConsumption, RouteMoziaWalletAdjust,
	RouteMoziaQuotaPolicyList, RouteMoziaQuotaPolicyCreate, RouteMoziaQuotaPolicyUpdate, RouteMoziaQuotaPolicyDelete,
	RouteMoziaTaskLimitWorkers, RouteMoziaTaskLimitOverrides, RouteMoziaTaskLimitOverrideUpsert,
	RouteMoziaTaskLimitOverrideDelete, RouteMoziaTaskLimitUserUsage, RouteMoziaTaskLimitSyncClusters, RouteMoziaTaskLimitCatalog,
	RouteUserSearch, RouteUserGet, RouteUserCreate, RouteUserUpdate,
	RouteUserGroupUpdate, RouteUserTokenGroupGet, RouteUserTokenGroupUpdate,
}
