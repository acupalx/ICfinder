package main

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/cache"
	"ICFinder/internal/handlers"
	"fmt"
	"github.com/gin-gonic/gin"
	"log"
	"net/http"
)

var cachedShops []string

func main() {
	for i, name := range internal.RegistryOrder {
		fmt.Printf("%d: %s\n", i+1, name)
	}
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)

	cfg, err := db.LoadConfig("cmd/server/config.json")
	//------preload possible error--------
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

	//--start server

	server := gin.Default()
	server.LoadHTMLGlob("./web/static/*.html")
	cache.RefreshShops()
	server.GET("/sync", func(c *gin.Context) {
		c.HTML(http.StatusOK, "sync.html", gin.H{"shops": internal.RegistryOrder})
	})
	server.GET("/api/sync", handlers.SyncHandler(cache.RefreshShops))
	server.GET("/", func(c *gin.Context) {
		c.HTML(http.StatusOK, "main.html", gin.H{"shops": cache.Shops})
	})

	// Serve static folder (css/js/images)
	server.Static("/static", "./web/static")

	server.GET("/api/variants/*name", handlers.ProductVariantsHandler)
	server.GET("/api/categories", handlers.CategoriesHandler)
	server.GET("/api/catalog", handlers.CatalogHandler)
	server.GET("/search", handlers.SearchHandler)
	server.GET("/product/*name", handlers.ProductPageHandler)
	api := server.Group("/api/unify")
	{
		api.GET("/groups", handlers.GetUnifyGroupsHandler)
		api.GET("/group/:id", handlers.GetUnifyGroupByIDHandler)
		api.GET("/similar/:id", handlers.GetSimilarForGroupHandler)
		api.POST("/approve/:id", handlers.ApproveGroupHandler)
		api.POST("/add-product", handlers.AddProductToGroupHandler)
		api.POST("/merge", handlers.MergeGroupsHandler)
		api.DELETE("/product/:product_id/from/:unified_id", handlers.RemoveProductFromGroupHandler)
	}
	server.GET("/unify", func(c *gin.Context) {
		c.HTML(http.StatusOK, "unify.html", nil)
	})

	log.Println("Server starting on http://localhost:8080")
	if err := server.Run(":8080"); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
