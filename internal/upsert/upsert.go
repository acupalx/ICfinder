package upsert

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/markets"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"

	"github.com/lib/pq"
)

func UpsertShop(shopName string) int {
	var shopID int
	err := db.DB.QueryRow(`
		INSERT INTO shops (shop_name)
		VALUES ($1)
		ON CONFLICT (shop_name)
		DO UPDATE SET shop_name = EXCLUDED.shop_name
		RETURNING shop_id
	`, shopName).Scan(&shopID)

	if err != nil {
		log.Fatalf("UpsertShop error: %v", err)
	}
	return shopID
}

func UpsertCategories(shopID int, categories []internal.ParsedCategory) map[string]int {
	catIDs := make(map[string]int)

	for _, cat := range categories {
		displayName := cat.Normalized
		if displayName == "" {
			displayName = cat.URL
		}

		urlKey := cat.URL
		if urlKey == "" {
			urlKey = displayName
		}

		if _, exists := catIDs[urlKey]; exists {
			continue
		}

		var categoryID int
		err := db.DB.QueryRow(`
		    INSERT INTO categories (category_name, category_url, shop_id)
		    VALUES ($1, $2, $3)
		    ON CONFLICT (category_url, shop_id)
		    DO UPDATE SET category_name = EXCLUDED.category_name
		    RETURNING category_id
		`, displayName, urlKey, shopID).Scan(&categoryID)

		if err != nil {
			log.Printf("UpsertCategories error (%s): %v", urlKey, err)
			continue
		}
		log.Printf("Inserted/updated category: %s", displayName)

		catIDs[urlKey] = categoryID
	}

	return catIDs
}

func GetNextProductID() (int, error) {
	var nextID int
	err := db.DB.QueryRow(`
		SELECT COALESCE(MIN(p.product_id) + 1, 1)
		FROM products p
		LEFT JOIN products p2 ON p.product_id + 1 = p2.product_id
		WHERE p2.product_id IS NULL
	`).Scan(&nextID)

	if err != nil {
		return 0, err
	}
	return nextID, nil
}

func UpsertProducts(products []markets.Product, catIDs map[string]int) {
	total := len(products)
	for i, p := range products {
		if (i+1)%1000 == 0 {
			log.Printf("UpsertProducts progress: %d/%d", i+1, total)
		}

		categoryID, ok := catIDs[p.Category]
		if !ok {
			log.Printf("Category not found for %s", p.Name)
			continue
		}

		currency := p.Currency
		if currency == "" {
			currency = "USD"
		}

		var rawSpecsJSON []byte
		if len(p.RawSpecs) > 0 {
			rawSpecsJSON, _ = json.Marshal(p.RawSpecs)
		}

		var productID int
		err := db.DB.QueryRow(`
			SELECT product_id FROM products
			WHERE product_name = $1
		`, p.Name).Scan(&productID)

		if err == sql.ErrNoRows {
			productID, err = GetNextProductID()
			if err != nil {
				log.Printf("Failed to get next product_id: %v", err)
				continue
			}

			_, err = db.DB.Exec(`
				INSERT INTO products (
					product_id,
					product_name,
					product_img,
					product_url,
					product_price,
					product_oldprice,
					product_currency,
					min_quantity,
					stock_quantity,
					raw_specs,
					category_id,
					in_stock,
					created_at,
					updated_at
				)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,TRUE,NOW(),NOW())
			`, productID, p.Name, p.Img, p.URL, p.Price, p.OldPrice,
				currency, p.MinQuantity, p.StockQuantity, rawSpecsJSON, categoryID)

		} else if err == nil {
			_, err = db.DB.Exec(`
				UPDATE products SET
					product_img = $1,
					product_url = $2,
					product_price = $3,
					product_oldprice = $4,
					product_currency = $5,
					min_quantity = $6,
					stock_quantity = $7,
					raw_specs = $8,
					category_id = $9,
					in_stock = TRUE,
					updated_at = NOW()
				WHERE product_id = $10
			`, p.Img, p.URL, p.Price, p.OldPrice,
				currency, p.MinQuantity, p.StockQuantity, rawSpecsJSON, categoryID, productID)
		}

		if err != nil {
			log.Printf("Error upserting %s: %v", p.Name, err)
		}
	}

	log.Printf("UpsertProducts done: %d products", len(products))
}

func DisableMissingProducts(shopID int, names []string) {
	if len(names) == 0 {
		return
	}

	res, err := db.DB.Exec(`
		UPDATE products
		SET product_price    = NULL,
		    product_oldprice = NULL,
		    in_stock         = FALSE,
		    updated_at       = NOW()
		WHERE category_id IN (SELECT category_id FROM categories WHERE shop_id = $1)
		  AND product_name != ALL($2)
		  AND in_stock = TRUE
	`, shopID, pq.Array(names))

	if err != nil {
		log.Printf("DisableMissingProducts error: %v", err)
		return
	}

	rows, _ := res.RowsAffected()
	if rows > 0 {
		fmt.Printf("Disabled %d missing products in distributor %d\n", rows, shopID)
	}
}

func UpsertAll(shopName string, categories []internal.ParsedCategory, products []internal.Product) {
	if len(products) == 0 {
		return
	}

	shopID := UpsertShop(shopName)

	catIDs := UpsertCategories(shopID, categories)

	UpsertProducts(products, catIDs)

	productNames := make([]string, len(products))
	for i, p := range products {
		productNames[i] = p.Name
	}
	DisableMissingProducts(shopID, productNames)

	fmt.Printf("Upsert completed for %s\n", shopName)
}
