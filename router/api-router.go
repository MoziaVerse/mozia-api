package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.AccessTokenAudit())
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	// Internal callers authenticate and use their own service budgets, not the
	// public IP budget shared by all users behind a Matrix/Mega backend.
	registerResellerRoutes(apiRouter)
	apiRouter.Use(middleware.GlobalAPIRateLimit())
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()
	{
		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/status/test", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.DisableCache(), middleware.HeaderNavModuleAuth("pricing"), controller.GetPricing)
		perfMetricsRoute := apiRouter.Group("/perf-metrics")
		perfMetricsRoute.Use(middleware.DisableCache(), middleware.HeaderNavModulePublicOrUserAuth("pricing"))
		{
			perfMetricsRoute.GET("/summary", controller.GetPerfMetricsSummary)
			perfMetricsRoute.GET("", controller.GetPerfMetrics)
		}
		apiRouter.GET("/rankings", middleware.HeaderNavModuleAuth("rankings"), controller.GetRankings)
		apiRouter.GET("/verification", middleware.DisableCache(), middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.DisableCache(), middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.DisableCache(), middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard
		apiRouter.POST("/oauth/state", middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), anonymousRequestBodyLimit, controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindStart)
		apiRouter.POST("/oauth/email/bind/resend", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindResend)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.DisableCache(), controller.EmailBind)
		// WeChat uses its existing authorization-code service.
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.POST("/oauth/telegram/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.GET("/oauth/telegram/bind/:flow_token", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO, Telegram) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", middleware.ObservePaymentWebhook("stripe"), anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", middleware.ObservePaymentWebhook("creem"), anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", middleware.ObservePaymentWebhook("waffo"), anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", middleware.ObservePaymentWebhook("waffo_pancake"), anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.GET("/verify/methods", middleware.UserAuth(), middleware.DisableCache(), controller.GetVerificationMethods)
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/auth/refresh", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.RefreshAuth)
			userRoute.POST("/auth/logout", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.AuthLogout)
			userRoute.POST("/register", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.GET("/login/encryption-key", middleware.DisableCache(), controller.GetPasswordEncryptionKey)
			userRoute.POST("/login", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/login/verify", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.VerifyLogin)
			userRoute.POST("/login/passkey/begin", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyBegin)
			userRoute.POST("/login/passkey/finish", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyFinish)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.POST("/epay/notify", middleware.ObservePaymentWebhook("epay"), anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/epay/notify", middleware.ObservePaymentWebhook("epay"), controller.EpayNotify)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.DisableCache(), middleware.UserAuth())
			{
				selfRoute.GET("/sessions", middleware.DisableCache(), controller.GetLoginSessions)
				selfRoute.DELETE("/sessions/:sid", middleware.DisableCache(), controller.DeleteLoginSession)
				selfRoute.POST("/sessions/revoke-others", middleware.DisableCache(), controller.RevokeOtherLoginSessions)
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.PUT("/self", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.UpdateSelf)
				selfRoute.DELETE("/self", middleware.DisableCache(), controller.DeleteSelf)
				accessTokenRoute := selfRoute.Group("/access_tokens")
				accessTokenRoute.Use(middleware.DisableCache())
				{
					accessTokenRoute.GET("", controller.ListAccessTokens)
					accessTokenRoute.GET("/catalog", controller.GetAccessTokenCatalog)
					accessTokenRoute.GET("/scopes", controller.GetAccessTokenScopes)
					accessTokenRoute.POST("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.CreateAccessToken)
					accessTokenRoute.PATCH("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.UpdateAccessToken)
					accessTokenRoute.DELETE("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.DeleteAccessToken)
					accessTokenRoute.DELETE("/legacy", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.RevokeLegacyAccessToken)
				}
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", middleware.DisableCache(), controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/waffo/amount", controller.RequestWaffoAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/waffo-pancake/amount", controller.RequestWaffoPancakeAmount)
				selfRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPancakePay)
				selfRoute.POST("/aff_transfer", middleware.UserCriticalRateLimit("aff-transfer"), controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Setup2FA)
				selfRoute.POST("/2fa/enable", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Enable2FA)
				selfRoute.POST("/2fa/disable", middleware.DisableCache(), controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", middleware.DisableCache(), controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", middleware.RequirePermission(authz.UserManageRead), controller.GetAllUsers)
				adminRoute.GET("/topup", middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllTopUps)
				adminRoute.POST("/topup/complete", middleware.RequirePermission(authz.GeneralAdminAccess), controller.AdminCompleteTopUp)
				adminRoute.GET("/search", middleware.RequirePermission(authz.UserManageRead), controller.SearchUsers)
				adminRoute.GET("/:id/oauth/bindings", middleware.RequirePermission(authz.UserManageRead), controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", middleware.RequirePermission(authz.UserManageWrite), controller.UnbindCustomOAuthByAdmin)
				adminRoute.DELETE("/:id/bindings/:binding_type", middleware.RequirePermission(authz.UserManageWrite), controller.AdminClearUserBinding)
				adminRoute.GET("/:id", middleware.RequirePermission(authz.UserManageRead), controller.GetUser)
				adminRoute.POST("/", middleware.RequirePermission(authz.UserManageWrite), controller.CreateUser)
				adminRoute.POST("/manage", controller.ManageUser)
				adminRoute.PUT("/", middleware.RequirePermission(authz.UserManageWrite), controller.UpdateUser)
				adminRoute.PUT("/:id/group", middleware.RequirePermission(authz.UserManageGroupWrite), controller.UpdateUserGroup)
				adminRoute.GET("/:id/tokens/:token_id/group", middleware.RequirePermission(authz.UserManageRead), controller.GetUserTokenGroup)
				adminRoute.PUT("/:id/tokens/:token_id/group", middleware.RequirePermission(authz.UserManageGroupWrite), controller.UpdateUserTokenGroup)
				adminRoute.DELETE("/:id", middleware.RequirePermission(authz.UserManageWrite), controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", middleware.RequirePermission(authz.UserManageWrite), controller.AdminResetPasskey)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", middleware.RequirePermission(authz.UserManageRead), controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", middleware.RequirePermission(authz.UserManageWrite), controller.AdminDisable2FA)
			}
		}

		// Subscription billing (plans, purchase, admin management)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/plans", controller.GetSubscriptionPlans)
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/balance/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestBalancePay)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestWaffoPancakePay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		subscriptionAdminRoute.Use(middleware.RequirePermission(authz.GeneralAdminAccess))
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)
			subscriptionAdminRoute.POST("/plans/:id/subscriptions/reset", controller.AdminResetPlanSubscriptions)

			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/users/:id/subscriptions/reset", controller.AdminResetUserSubscriptionsByPlan)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.GET("/request_policy", controller.GetRequestPolicy)
			optionRoute.PATCH("/request_policy", controller.UpdateRequestPolicy)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.PUT("/passkey/domains", controller.UpdatePasskeyDomains)
			optionRoute.GET("/model_pricing", controller.GetModelPricingConfig)
			optionRoute.GET("/model_pricing/issues", controller.GetModelPricingIssues)
			optionRoute.PATCH("/model_pricing", controller.UpdateModelPricingConfig)
			optionRoute.POST("/model_pricing/convert", controller.PreviewModelPricingConversion)
			optionRoute.POST("/model_pricing/preview", controller.PreviewModelPricing)
			optionRoute.POST("/payment_compliance", controller.ConfirmPaymentCompliance)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.GET("/waffo-pancake/catalog", controller.ListWaffoPancakeCatalog)
			optionRoute.POST("/waffo-pancake/pair", controller.CreateWaffoPancakePair)
			optionRoute.POST("/waffo-pancake/save", controller.SaveWaffoPancake)
			optionRoute.POST("/waffo-pancake/subscription-product", controller.CreateWaffoPancakeSubscriptionProduct)
			optionRoute.GET("/waffo-pancake/subscription-product-options", controller.ListWaffoPancakeSubscriptionProductOptions)
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance")
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		taskPluginRoute := apiRouter.Group("/plugin/task")
		taskPluginRoute.Use(middleware.RootAuth())
		{
			taskPluginRoute.GET("", controller.ListTaskPlugins)
			taskPluginRoute.POST("", controller.UploadTaskPlugin)
			taskPluginRoute.PUT("", controller.UploadTaskPlugin)
			taskPluginRoute.GET("/runtime/status", controller.GetTaskPluginRuntime)
			taskPluginRoute.GET("/marketplace/sources", controller.GetTaskPluginMarketplaceSources)
			taskPluginRoute.PUT("/marketplace/sources", controller.UpdateTaskPluginMarketplaceSources)
			taskPluginRoute.GET("/:key", controller.GetTaskPlugin)
			taskPluginRoute.GET("/:key/icon", controller.GetTaskPluginIcon)
			taskPluginRoute.GET("/:key/versions", controller.GetTaskPluginVersions)
			taskPluginRoute.POST("/:key/activate", controller.ActivateTaskPlugin)
			taskPluginRoute.POST("/:key/status", controller.SetTaskPluginStatus)
			taskPluginRoute.POST("/:key/dryrun", controller.DryRunTaskPlugin)
			taskPluginRoute.DELETE("/:key/versions/:version", controller.DeleteTaskPluginVersion)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/task_plugin_options", authz.TaskPluginBind, controller.GetTaskPluginOptions)
		// Channel editors read the instances to bind them; changing them is
		// plugin management, as installing a plugin is.
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/request_plugin/instances", authz.TaskPluginBind, controller.GetRequestPluginInstances)
		requestPluginRoute := apiRouter.Group("/request_plugin")
		requestPluginRoute.Use(middleware.RootAuth())
		{
			requestPluginRoute.PUT("/instances", controller.UpdateRequestPluginInstances)
			requestPluginRoute.POST("/dry_run", controller.DryRunRequestPlugins)
		}
		registerChannelRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		tokenRoute.Use(middleware.TokenOperationAudit())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/auto-groups", controller.GetTokenAutoGroups)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		redemptionRoute.Use(middleware.RequirePermission(authz.GeneralAdminAccess))
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.POST("/batch", controller.DeleteRedemptionBatch)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.DisableCache(), middleware.AdminAuth()), http.MethodGet, "/audit", authz.AuditRead, controller.GetAuditLogs)
		apiRouter.GET("/audit/self", middleware.DisableCache(), middleware.UserAuth(), controller.GetAuditLogs)
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/export", middleware.AdminAuth(), controller.ExportAllLogs)
		logRoute.GET("/self/export", middleware.UserAuth(), controller.ExportUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		systemTaskRoute := apiRouter.Group("/system-task")
		systemTaskRoute.Use(middleware.RootAuth())
		{
			systemTaskRoute.POST("/log-cleanup", controller.CreateLogCleanupSystemTask)
			systemTaskRoute.GET("/list", controller.ListSystemTasks)
			systemTaskRoute.DELETE("/history", controller.DeleteSystemTaskHistory)
			systemTaskRoute.GET("/current", controller.GetCurrentSystemTask)
			systemTaskRoute.GET("/:task_id", controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info")
		systemInfoRoute.Use(middleware.RootAuth())
		{
			systemInfoRoute.GET("/instances", controller.ListSystemInstances)
			systemInfoRoute.GET("/sync", controller.GetNodeSync)
			systemInfoRoute.DELETE("/stale-instances", controller.DeleteStaleSystemInstances)
			systemInfoRoute.DELETE("/instances/:node_name", controller.DeleteStaleSystemInstance)
		}

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/perf-metrics/summary", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetDashboardPerfMetricsSummary)
		dataRoute.GET("/", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/flow", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		groupRoute.Use(middleware.RequireAnyPermission(authz.UserManageRead, authz.ModelPricingRead, authz.UserRatioRead))
		{
			groupRoute.GET("/", controller.GetGroups)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		prefillGroupRoute.Use(middleware.RequirePermission(authz.GeneralAdminAccess))
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("", middleware.AdminAuth(), middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetAllTask)
			taskRoute.GET("/:task_id/artifacts", middleware.UserAuth(), controller.GetDashboardTaskArtifacts)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.POST("/operations/preview", middleware.RequirePermission(authz.GeneralAdminAccess), controller.PreviewVendorOperation)
			vendorRoute.POST("/operations", middleware.RequirePermission(authz.GeneralAdminAccess), controller.ApplyVendorOperation)
			vendorRoute.GET("/", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.GetAllVendors)
			vendorRoute.GET("/search", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.SearchVendors)
			vendorRoute.GET("/:id", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.GetVendorMeta)
			vendorRoute.POST("/", middleware.RequirePermission(authz.GeneralAdminAccess), controller.CreateVendorMeta)
			vendorRoute.PUT("/", middleware.RequirePermission(authz.GeneralAdminAccess), controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", middleware.RequirePermission(authz.GeneralAdminAccess), controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", middleware.RequirePermission(authz.GeneralAdminAccess), controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", middleware.RequirePermission(authz.GeneralAdminAccess), controller.SyncUpstreamModels)
			modelsRoute.POST("/delete", middleware.RequirePermission(authz.GeneralAdminAccess), controller.BatchDeleteModelMeta)
			modelsRoute.GET("/missing", middleware.RequirePermission(authz.GeneralAdminAccess), controller.GetMissingModels)
			modelsRoute.GET("/square_usage", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.GetModelSquareUsage)
			modelsRoute.GET("/", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.GetAllModelsMeta)
			modelsRoute.GET("/search", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.SearchModelsMeta)
			modelsRoute.GET("/:id", middleware.RequireAnyPermission(authz.GeneralAdminAccess, authz.ModelPricingRead), controller.GetModelMeta)
			modelsRoute.POST("/", middleware.RequirePermission(authz.GeneralAdminAccess), controller.CreateModelMeta)
			modelsRoute.PUT("/", middleware.RequirePermission(authz.GeneralAdminAccess), controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", middleware.RequirePermission(authz.GeneralAdminAccess), controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		deploymentsRoute.Use(middleware.RequirePermission(authz.GeneralAdminAccess))
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}

func SetSSOApiRouter(router *gin.Engine) {
	ssoRouter := router.Group("/api/sso")
	ssoRouter.Use(middleware.AccessTokenAudit(), middleware.SSOAuth())
	{
		ssoRouter.GET("/user/self", controller.GetSelf)
		ssoRouter.GET("/user/wallet", controller.GetSSOMoziaWallet)
		ssoRouter.GET("/user/wallet/history", controller.GetSSOMoziaWalletHistory)
		ssoRouter.GET("/user/consumption", controller.GetSSOMoziaConsumption)
		ssoRouter.POST("/user/topup", controller.SSOTopUp)
		ssoRouter.POST("/user/redeem", middleware.SSOCriticalRateLimit(), controller.SSORedeem)
		ssoRouter.GET("/pricing", controller.GetPricing)
		ssoRouter.GET("/vendors", controller.GetSSOVendorsWithFiling)

		ssoTokenRoute := ssoRouter.Group("/token")
		{
			ssoTokenRoute.GET("/", controller.GetAllTokens)
			ssoTokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			ssoTokenRoute.GET("/:id", controller.GetToken)
			ssoTokenRoute.POST("/:id/key", middleware.SSOCriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			ssoTokenRoute.POST("/", controller.AddToken)
			ssoTokenRoute.PUT("/", controller.UpdateToken)
			ssoTokenRoute.DELETE("/:id", controller.DeleteToken)
			ssoTokenRoute.POST("/batch", controller.DeleteTokenBatch)
		}

		ssoLogRoute := ssoRouter.Group("/log")
		{
			ssoLogRoute.GET("/self", controller.GetUserLogs)
			ssoLogRoute.GET("/self/search", middleware.SearchRateLimit(), controller.SearchUserLogs)
			ssoLogRoute.GET("/self/stat", controller.GetLogsSelfStat)
		}

		// 自带资金令牌（权益包）的发放 / 调整 / 撤销：SSO 身份之外再过独立密钥
		fundedTokenRoute := ssoRouter.Group("/funded-token", middleware.SSOFundingAuth())
		{
			fundedTokenRoute.POST("/", controller.IssueSelfFundedToken)
			fundedTokenRoute.PUT("/:id", controller.AdjustSelfFundedToken)
			fundedTokenRoute.DELETE("/:id", controller.RevokeSelfFundedToken)
		}

		ssoDataRoute := ssoRouter.Group("/data")
		{
			ssoDataRoute.GET("/self", controller.GetUserQuotaDates)
		}
	}
}

func SetMoziaManagerRouter(router *gin.Engine) {
	moziaRouter := router.Group("/api/mozia")
	moziaRouter.Use(middleware.AccessTokenAudit())
	// 内部管理平台专用：供应商备案信息管理（超级管理员会话或携带 vendor_filing 权限的 Root 访问令牌）
	vendorFilingRoute := moziaRouter.Group("/vendor-filing")
	vendorFilingRoute.Use(middleware.RootAuth())
	{
		vendorFilingRoute.GET("/", controller.GetAllVendorFilings)
		vendorFilingRoute.GET("/:id", controller.GetVendorFiling)
		vendorFilingRoute.POST("/", controller.CreateVendorFiling)
		vendorFilingRoute.PUT("/", controller.UpdateVendorFiling)
		vendorFilingRoute.DELETE("/:id", controller.DeleteVendorFiling)
	}

	walletRoute := moziaRouter.Group("/wallet")
	walletRoute.Use(middleware.AdminAuth())
	{
		walletRoute.GET("/consumption-report", middleware.RequirePermission(authz.UserQuotaRead), controller.GetMoziaConsumptionReport)
		walletRoute.GET("/users/:id", middleware.RequirePermission(authz.UserQuotaRead), controller.GetMoziaUserWallet)
		walletRoute.GET("/users/:id/consumption", middleware.RequirePermission(authz.UserQuotaRead), controller.GetMoziaUserConsumption)
		walletRoute.POST("/users/:id/adjust", middleware.RequirePermission(authz.UserQuotaWrite), controller.AdjustMoziaUserWallet)
	}

	quotaPolicyRoute := moziaRouter.Group("/quota-policy")
	quotaPolicyRoute.Use(middleware.AdminAuth())
	{
		quotaPolicyRoute.GET("/", middleware.RequirePermission(authz.QuotaPolicyRead), controller.GetAllMoziaQuotaPolicies)
		quotaPolicyRoute.POST("/", middleware.RequirePermission(authz.QuotaPolicyWrite), controller.CreateMoziaQuotaPolicy)
		quotaPolicyRoute.PUT("/:id", middleware.RequirePermission(authz.QuotaPolicyWrite), controller.UpdateMoziaQuotaPolicy)
		quotaPolicyRoute.DELETE("/:id", middleware.RequirePermission(authz.QuotaPolicyWrite), controller.DeleteMoziaQuotaPolicy)
	}

	taskLimitRoute := moziaRouter.Group("/task-limit")
	taskLimitRoute.Use(middleware.AdminAuth())
	{
		taskLimitRoute.GET("/workers", middleware.RequirePermission(authz.TaskLimitRead), controller.GetMoziaTaskLimitWorkers)
		taskLimitRoute.GET("/overrides", middleware.RequirePermission(authz.TaskLimitRead), controller.GetMoziaTaskLimitOverrides)
		taskLimitRoute.POST("/overrides", middleware.RequirePermission(authz.TaskLimitWrite), controller.UpsertMoziaTaskLimitOverride)
		taskLimitRoute.DELETE("/overrides/:user_id", middleware.RequirePermission(authz.TaskLimitWrite), controller.DeleteMoziaTaskLimitOverride)
		taskLimitRoute.GET("/users/:user_id", middleware.RequirePermission(authz.TaskLimitRead), controller.GetMoziaTaskLimitUserUsage)
		taskLimitRoute.GET("/sync-clusters", middleware.RequirePermission(authz.TaskLimitRead), controller.GetMoziaTaskLimitSyncClusters)
		taskLimitRoute.GET("/catalog", middleware.RequirePermission(authz.TaskLimitRead), controller.GetMoziaEntitlementCatalog)
	}

	priceBookRoute := moziaRouter.Group("/price-books")
	priceBookRoute.Use(middleware.AdminAuth())
	{
		priceBookRoute.GET("/", middleware.RequirePermission(authz.ModelPricingRead), controller.GetMoziaPriceBooks)
		priceBookRoute.POST("/", middleware.RequirePermission(authz.ModelPricingWrite), controller.CreateMoziaPriceBook)
		priceBookRoute.POST("/:id/clone", middleware.RequirePermission(authz.ModelPricingWrite), controller.CloneMoziaPriceBook)
		priceBookRoute.PUT("/:id", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpdateMoziaPriceBook)
		priceBookRoute.DELETE("/:id", middleware.RequirePermission(authz.ModelPricingWrite), controller.DeleteMoziaPriceBook)
		priceBookRoute.PUT("/:id/items", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpsertMoziaPriceBookItem)
		priceBookRoute.DELETE("/:id/items", middleware.RequirePermission(authz.ModelPricingWrite), controller.DeleteMoziaPriceBookItem)
		priceBookRoute.GET("/bindings", middleware.RequirePermission(authz.UserRatioRead), controller.GetMoziaUserPriceBookBindings)
		priceBookRoute.PUT("/bindings", middleware.RequirePermission(authz.UserRatioWrite), controller.UpsertMoziaUserPriceBookBinding)
		priceBookRoute.DELETE("/bindings/:user_id", middleware.RequirePermission(authz.UserRatioWrite), controller.DeleteMoziaUserPriceBookBinding)
	}

	userPriceOverrideRoute := moziaRouter.Group("/user-price-overrides")
	userPriceOverrideRoute.Use(middleware.AdminAuth())
	{
		userPriceOverrideRoute.GET("/", middleware.RequirePermission(authz.UserRatioRead), controller.GetMoziaUserPriceOverrides)
		userPriceOverrideRoute.POST("/", middleware.RequirePermission(authz.UserRatioWrite), controller.UpsertMoziaUserPriceOverride)
		userPriceOverrideRoute.DELETE("/:user_id", middleware.RequirePermission(authz.UserRatioWrite), controller.DeleteMoziaUserPriceOverride)
	}

	userModelRatioRoute := moziaRouter.Group("/user-model-ratio")
	userModelRatioRoute.Use(middleware.AdminAuth())
	{
		userModelRatioRoute.GET("/", middleware.RequirePermission(authz.UserRatioRead), controller.GetCompatScenarioPackOverrides)
		userModelRatioRoute.POST("/", middleware.RequirePermission(authz.UserRatioWrite), controller.UpsertCompatScenarioPackOverride)
		userModelRatioRoute.DELETE("/:user_id", middleware.RequirePermission(authz.UserRatioWrite), controller.DeleteCompatScenarioPackOverride)
	}

	modelPricingRoute := moziaRouter.Group("/model-pricing")
	modelPricingRoute.Use(middleware.AdminAuth())
	{
		modelPricingRoute.GET("/", middleware.RequirePermission(authz.ModelPricingRead), controller.GetModelPricingOptions)
		modelPricingRoute.PUT("/", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpdateModelPricingOption)
		modelPricingRoute.PUT("/bulk", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpdateModelPricingOptionsBulk)
		modelPricingRoute.PUT("/official-pricing", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpsertOfficialPricing)
		modelPricingRoute.DELETE("/official-pricing", middleware.RequirePermission(authz.ModelPricingWrite), controller.DeleteOfficialPricing)
		modelPricingRoute.POST("/preview-expr", middleware.RequirePermission(authz.ModelPricingRead), controller.PreviewModelBillingExpr)
		modelPricingRoute.GET("/channel-costs", middleware.RequirePermission(authz.ModelPricingRead), controller.GetChannelCostPricing)
		modelPricingRoute.PUT("/channel-costs", middleware.RequirePermission(authz.ModelPricingWrite), controller.UpsertChannelCostPricing)
		modelPricingRoute.DELETE("/channel-costs/:id", middleware.RequirePermission(authz.ModelPricingWrite), controller.DeleteChannelCostPricing)
	}

	moziaChannelRoute := moziaRouter.Group("/channels")
	moziaChannelRoute.Use(middleware.AdminAuth())
	{
		moziaChannelRoute.GET("/migrate-task-plugins", middleware.RequirePermission(authz.ChannelRead), controller.PreviewMoziaTaskPluginChannelMigration)
		moziaChannelRoute.POST("/migrate-task-plugins", middleware.RequirePermission(authz.ChannelWrite), controller.MigrateMoziaTaskPluginChannels)
	}
}
