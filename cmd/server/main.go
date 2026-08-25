package main

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/cache"
	"ICFinder/internal/handlers/catalog"
	"ICFinder/internal/handlers/product"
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

	registerDebugRoutes(server)

	server.GET("/", func(c *gin.Context) {
		c.HTML(http.StatusOK, "main.html", gin.H{"shops": cache.Shops})
	})

	server.Static("/static", "./web/static")

	server.GET("/api/variants/*name", product.VariantsHandler)
	server.GET("/api/categories", catalog.CategoriesHandler)
	server.GET("/api/catalog", catalog.CatalogHandler)
	server.GET("/search", search.Handler)
	server.GET("/product/*name", product.PageHandler)

	addr := fmt.Sprintf(":%d", cfg.ServerPort)
	log.Printf("Server starting on http://localhost%s", addr)
	if err := server.Run(addr); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
