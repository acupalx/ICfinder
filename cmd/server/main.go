package main

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/cache"
	"ICFinder/internal/handlers/catalog"
	"ICFinder/internal/handlers/pipeline"
	"ICFinder/internal/handlers/product"
	"ICFinder/internal/handlers/review"
	"ICFinder/internal/handlers/search"
	"fmt"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

func main() {
	for i, name := range internal.RegistryOrder {
		fmt.Printf("%d: %s\n", i+1, name)
	}
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)

	cfg, err := db.LoadConfig("cmd/server/config.json")
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	if err := db.InitDB(cfg); err != nil {
		log.Fatalf("Failed to connect to DB: %v", err)
	}

	if err := db.CreateTables(); err != nil {
		log.Fatalf("Failed to create tables: %v", err)
	}
	if err := db.SeedNormalizedCategories(); err != nil {
		log.Fatalf("Failed to seed categories: %v", err)
	}
	log.Println("Database initialized successfully")

	server := gin.Default()
	server.LoadHTMLGlob("./web/static/*.html")
	cache.RefreshShops()

	server.GET("/sync", func(c *gin.Context) {
		c.HTML(http.StatusOK, "sync.html", gin.H{"shops": internal.RegistryOrder})
	})
	server.GET("/api/sync", pipeline.SyncHandler(cache.RefreshShops))

	server.GET("/", func(c *gin.Context) {
		c.HTML(http.StatusOK, "main.html", gin.H{"shops": cache.Shops})
	})

	server.Static("/static", "./web/static")

	server.GET("/api/variants/*name", product.VariantsHandler)
	server.GET("/api/categories", catalog.CategoriesHandler)
	server.GET("/api/catalog", catalog.CatalogHandler)
	server.GET("/search", search.Handler)
	server.GET("/product/*name", product.PageHandler)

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

	log.Println("Server starting on http://localhost:8080")
	if err := server.Run(":8080"); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
