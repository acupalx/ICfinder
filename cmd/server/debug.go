//go:build debug

package main

import (
	"ICFinder/internal"
	"ICFinder/internal/cache"
	"ICFinder/internal/handlers/pipeline"
	"ICFinder/internal/handlers/review"
	"net/http"

	"github.com/gin-gonic/gin"
)

func registerDebugRoutes(server *gin.Engine) {
	server.GET("/sync", func(c *gin.Context) {
		c.HTML(http.StatusOK, "sync.html", gin.H{"shops": internal.RegistryOrder})
	})
	server.GET("/api/sync", pipeline.SyncHandler(cache.RefreshShops))

	api := server.Group("/api/unify")
	{
		api.GET("/groups", review.GetGroupsHandler)
		api.GET("/group/:id", review.GetGroupByIDHandler)
		api.GET("/similar/:id", review.GetSimilarHandler)
		api.POST("/approve/:id", review.ApproveHandler)
		api.POST("/add-product", review.AddProductHandler)
		api.POST("/merge", review.MergeHandler)
		api.DELETE("/product/:product_id/from/:unified_id", review.RemoveProductHandler)
	}
	server.GET("/unify", func(c *gin.Context) {
		c.HTML(http.StatusOK, "unify.html", nil)
	})
}
