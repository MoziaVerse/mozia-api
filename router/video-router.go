package router

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetVideoRouter(router *gin.Engine) {
	volcengineRouter := router.Group(constant.VolcengineVideoTaskPath)
	volcengineRouter.Use(middleware.RouteTag("relay"))
	volcengineRouter.POST(
		"",
		defaultPluginDispatcher.handOffUnauthenticatedVolcengine,
		middleware.TokenAuth(),
		defaultPluginDispatcher.handOffVolcengineSubmit,
		middleware.Distribute(),
		controller.RelayTask,
	)
	volcengineRouter.GET("", middleware.TokenAuth(), controller.RelayVolcengineVideoTaskList)
	volcengineRouter.GET(
		"/:task_id",
		defaultPluginDispatcher.handOffUnauthenticatedVolcengine,
		middleware.TokenAuth(),
		defaultPluginDispatcher.handOffVolcengineQuery,
		controller.RelayVolcengineVideoTaskFetch,
	)
	volcengineRouter.DELETE("/:task_id", middleware.TokenAuth(), controller.RelayVolcengineVideoTaskFetch)

	// Video proxy: accepts either session auth (dashboard) or token auth (API clients)
	videoProxyRouter := router.Group("/v1")
	videoProxyRouter.Use(middleware.RouteTag("relay"))
	videoProxyRouter.Use(middleware.TokenOrUserAuth())
	{
		videoProxyRouter.GET("/video/generations/:task_id/content", controller.VideoProxy)
		videoProxyRouter.HEAD("/video/generations/:task_id/content", controller.VideoProxy)
	}

	signedVideoProxyRouter := router.Group("/v1")
	signedVideoProxyRouter.Use(middleware.RouteTag("relay"))
	{
		signedVideoProxyRouter.GET("/video/generations/:task_id/content/:filename", controller.SignedVideoProxy)
		signedVideoProxyRouter.HEAD("/video/generations/:task_id/content/:filename", controller.SignedVideoProxy)
		signedVideoProxyRouter.GET("/videos/:task_id/content/:filename", controller.SignedVideoProxy)
		signedVideoProxyRouter.HEAD("/videos/:task_id/content/:filename", controller.SignedVideoProxy)
	}

	videoSharedRouter := router.Group("/v1")
	videoSharedRouter.Use(middleware.RouteTag("relay"))
	videoSharedRouter.Use(middleware.TokenAuth())
	videoSharedRouter.Use(middleware.SystemPerformanceCheck())
	videoSharedRouter.POST(
		"/video/generations",
		defaultPluginDispatcher.handOffVideoGenerationsSubmit,
		middleware.PinTaskPluginEndpoint(),
		middleware.TaskPluginEndpointOnly(middleware.ModelRequestRateLimit()),
		middleware.PrepareTaskPluginEndpoint(),
		middleware.Distribute(),
		func(c *gin.Context) {
			controller.RelayTaskPluginEndpoint(c, controller.RelayTask)
		},
	)

	videoV1Router := router.Group("/v1")
	videoV1Router.Use(middleware.RouteTag("relay"))
	videoV1Router.Use(middleware.TokenAuth(), middleware.Distribute())
	{
		videoV1Router.GET("/video/generations/:task_id", defaultPluginDispatcher.handOffVideoGenerationsQuery, controller.RelayTaskFetch)
		videoV1Router.POST("/videos/:video_id/remix", controller.RelayTask)
	}
}
