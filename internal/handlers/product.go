package handlers

import (
	"ICFinder/db"
	"database/sql"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

type ProductVariant struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	Img        string   `json:"img"`
	OldPrice   *float64 `json:"oldprice"`
	NewPrice   *float64 `json:"newprice"`
	InStock    bool     `json:"inStock"`
	ShopIcon   string   `json:"shopicon"`
	ProductUrl string   `json:"producturl"`
}

func ProductPageHandler(c *gin.Context) {
	rawName := strings.TrimPrefix(c.Param("name"), "/")
	name, err := url.PathUnescape(rawName)
	if err != nil {
		name = rawName
	}

	displayName, variants, unifyStatus := findVariants(name)
	if displayName == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
		return
	}

	var minPrice, maxPrice float64
	var heroImg string
	var inStockCount int
	for _, v := range variants {
		if v.InStock && v.NewPrice != nil {
			price := *v.NewPrice
			if inStockCount == 0 {
				minPrice = price
				maxPrice = price
				heroImg = v.Img
			} else {
				if price < minPrice {
					minPrice = price
				}
				if price > maxPrice {
					maxPrice = price
				}
			}
			inStockCount++
		}
	}
	if heroImg == "" && len(variants) > 0 {
		heroImg = variants[0].Img
	}

	c.HTML(http.StatusOK, "product.html", gin.H{
		"unifiedName":  displayName,
		"variants":     variants,
		"minPrice":     minPrice,
		"maxPrice":     maxPrice,
		"heroImg":      heroImg,
		"inStockCount": inStockCount,
		"unifyStatus":  unifyStatus,
	})
}

func ProductVariantsHandler(c *gin.Context) {
	rawName := strings.TrimPrefix(c.Param("name"), "/")
	name, err := url.PathUnescape(rawName)
	if err != nil {
		name = rawName
	}

	_, variants, _ := findVariants(name)
	c.JSON(http.StatusOK, gin.H{"variants": variants})
}

// unifyStatus: "none" = not unified, "pending" = unified but not approved, "approved" = unified and approved
func findVariants(name string) (string, []ProductVariant, string) {
	// Try unified group first
	var unifiedID int
	var unifiedName string
	var unifiedStatus bool
	err := db.DB.QueryRow(`
		SELECT unified_id, unified_name, unified_status
		FROM unified_products
		WHERE LOWER(unified_name) = LOWER($1)
		LIMIT 1
	`, name).Scan(&unifiedID, &unifiedName, &unifiedStatus)

	if err == nil {
		variants := queryVariants(`p.unified_id = $1`, unifiedID)
		status := "pending"
		if unifiedStatus {
			status = "approved"
		}
		return unifiedName, variants, status
	}

	// Fall back: find product by name, then check if it has a unified group
	var productID int
	var productName string
	var nullableUnifiedID sql.NullInt64
	err = db.DB.QueryRow(`
		SELECT product_id, product_name, unified_id
		FROM products
		WHERE LOWER(product_name) = LOWER($1)
		LIMIT 1
	`, name).Scan(&productID, &productName, &nullableUnifiedID)
	if err != nil {
		return "", nil, "none"
	}

	if nullableUnifiedID.Valid {
		variants := queryVariants(`p.unified_id = $1`, int(nullableUnifiedID.Int64))
		db.DB.QueryRow(`SELECT unified_name, unified_status FROM unified_products WHERE unified_id = $1`,
			nullableUnifiedID.Int64).Scan(&unifiedName, &unifiedStatus)
		status := "pending"
		if unifiedStatus {
			status = "approved"
		}
		if unifiedName != "" {
			return unifiedName, variants, status
		}
	}

	variants := queryVariants(`p.product_id = $1`, productID)
	return productName, variants, "none"
}

func queryVariants(where string, arg interface{}) []ProductVariant {
	query := `
		SELECT
			p.product_id,
			p.product_name,
			COALESCE(p.product_img, ''),
			p.product_oldprice::NUMERIC,
			p.product_price::NUMERIC,
			COALESCE(p.in_stock, TRUE),
			COALESCE(s.shop_icon, ''),
			COALESCE(p.product_url, '')
		FROM products p
		JOIN categories cat ON cat.category_id = p.category_id
		JOIN shops s ON s.shop_id = cat.shop_id
		WHERE ` + where + `
		ORDER BY COALESCE(p.in_stock, TRUE) DESC,
		         p.product_price::NUMERIC ASC NULLS LAST`

	rows, err := db.DB.Query(query, arg)
	if err != nil {
		log.Printf("queryVariants error: %v", err)
		return nil
	}
	defer rows.Close()

	var variants []ProductVariant
	for rows.Next() {
		var v ProductVariant
		if err := rows.Scan(&v.ID, &v.Name, &v.Img, &v.OldPrice, &v.NewPrice, &v.InStock, &v.ShopIcon, &v.ProductUrl); err != nil {
			log.Printf("queryVariants scan: %v", err)
			continue
		}
		variants = append(variants, v)
	}
	return variants
}
