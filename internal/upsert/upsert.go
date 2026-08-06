package upsert

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/markets"
	"encoding/json"
	"fmt"
	"log"
	"strings"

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

		catIDs[urlKey] = categoryID
	}

	return catIDs
}

const batchSize = 500

func UpsertProducts(products []markets.Product, catIDs map[string]int) {
	total := len(products)
	if total == 0 {
		return
	}

	for i := 0; i < total; i += batchSize {
		end := i + batchSize
		if end > total {
			end = total
		}
		batch := products[i:end]

		if err := upsertBatch(batch, catIDs); err != nil {
			log.Printf("Batch upsert error at %d-%d: %v, falling back to single inserts", i, end, err)
			for _, p := range batch {
				upsertSingle(p, catIDs)
			}
		}

		if end%1000 == 0 || end == total {
			log.Printf("UpsertProducts progress: %d/%d", end, total)
		}
	}

	log.Printf("UpsertProducts done: %d products", total)
}

func upsertBatch(batch []markets.Product, catIDs map[string]int) error {
	type dedupKey struct {
		name       string
		categoryID int
	}
	seen := map[dedupKey]int{}
	var deduped []struct {
		p          markets.Product
		categoryID int
	}
	for _, p := range batch {
		categoryID, ok := catIDs[p.Category]
		if !ok {
			continue
		}
		key := dedupKey{p.Name, categoryID}
		if idx, exists := seen[key]; exists {
			deduped[idx].p = p
			continue
		}
		seen[key] = len(deduped)
		deduped = append(deduped, struct {
			p          markets.Product
			categoryID int
		}{p, categoryID})
	}

	var valueStrings []string
	var args []any
	argIdx := 1

	for _, item := range deduped {
		p := item.p
		categoryID := item.categoryID

		currency := p.Currency
		if currency == "" {
			currency = "USD"
		}

		var rawSpecsJSON []byte
		if len(p.RawSpecs) > 0 {
			rawSpecsJSON, _ = json.Marshal(p.RawSpecs)
		}

		inStock := true
		if p.StockQuantity.Valid && p.StockQuantity.Int64 == 0 {
			inStock = false
		}

		valueStrings = append(valueStrings, fmt.Sprintf(
			"($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,NOW(),NOW())",
			argIdx, argIdx+1, argIdx+2, argIdx+3, argIdx+4,
			argIdx+5, argIdx+6, argIdx+7, argIdx+8, argIdx+9, argIdx+10,
		))
		args = append(args,
			p.Name, p.Img, p.URL, p.Price, p.OldPrice,
			currency, p.MinQuantity, p.StockQuantity, rawSpecsJSON, categoryID, inStock,
		)
		argIdx += 11
	}

	if len(valueStrings) == 0 {
		return nil
	}

	query := fmt.Sprintf(`
		INSERT INTO products (
			product_name, product_img, product_url,
			product_price, product_oldprice, product_currency,
			min_quantity, stock_quantity, raw_specs, category_id,
			in_stock, created_at, updated_at
		)
		VALUES %s
		ON CONFLICT (product_name, category_id)
		DO UPDATE SET
			product_img      = EXCLUDED.product_img,
			product_url      = EXCLUDED.product_url,
			product_price    = EXCLUDED.product_price,
			product_oldprice = EXCLUDED.product_oldprice,
			product_currency = EXCLUDED.product_currency,
			min_quantity     = EXCLUDED.min_quantity,
			stock_quantity   = EXCLUDED.stock_quantity,
			raw_specs        = EXCLUDED.raw_specs,
			in_stock         = EXCLUDED.in_stock,
			updated_at       = NOW()
	`, strings.Join(valueStrings, ","))

	_, err := db.DB.Exec(query, args...)
	return err
}

func upsertSingle(p markets.Product, catIDs map[string]int) {
	categoryID, ok := catIDs[p.Category]
	if !ok {
		return
	}

	currency := p.Currency
	if currency == "" {
		currency = "USD"
	}

	var rawSpecsJSON []byte
	if len(p.RawSpecs) > 0 {
		rawSpecsJSON, _ = json.Marshal(p.RawSpecs)
	}

	inStock := true
	if p.StockQuantity.Valid && p.StockQuantity.Int64 == 0 {
		inStock = false
	}

	_, err := db.DB.Exec(`
		INSERT INTO products (
			product_name, product_img, product_url,
			product_price, product_oldprice, product_currency,
			min_quantity, stock_quantity, raw_specs, category_id,
			in_stock, created_at, updated_at
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NOW(),NOW())
		ON CONFLICT (product_name, category_id)
		DO UPDATE SET
			product_img      = EXCLUDED.product_img,
			product_url      = EXCLUDED.product_url,
			product_price    = EXCLUDED.product_price,
			product_oldprice = EXCLUDED.product_oldprice,
			product_currency = EXCLUDED.product_currency,
			min_quantity     = EXCLUDED.min_quantity,
			stock_quantity   = EXCLUDED.stock_quantity,
			raw_specs        = EXCLUDED.raw_specs,
			in_stock         = EXCLUDED.in_stock,
			updated_at       = NOW()
	`, p.Name, p.Img, p.URL, p.Price, p.OldPrice,
		currency, p.MinQuantity, p.StockQuantity, rawSpecsJSON, categoryID, inStock)

	if err != nil {
		log.Printf("Error upserting %s: %v", p.Name, err)
	}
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

func deduplicateByURL(products []internal.Product) []internal.Product {
	seen := make(map[string]bool, len(products))
	deduped := make([]internal.Product, 0, len(products))
	skipped := 0
	for _, p := range products {
		if p.URL != "" {
			if seen[p.URL] {
				skipped++
				continue
			}
			seen[p.URL] = true
		}
		deduped = append(deduped, p)
	}
	if skipped > 0 {
		log.Printf("Dedup by URL: removed %d same-shop duplicates (kept %d)", skipped, len(deduped))
	}
	return deduped
}

func UpsertAll(shopName string, categories []internal.ParsedCategory, products []internal.Product) {
	if len(products) == 0 {
		return
	}

	shopID := UpsertShop(shopName)

	catIDs := UpsertCategories(shopID, categories)

	products = deduplicateByURL(products)
	UpsertProducts(products, catIDs)

	productNames := make([]string, len(products))
	for i, p := range products {
		productNames[i] = p.Name
	}
	DisableMissingProducts(shopID, productNames)

	fmt.Printf("Upsert completed for %s\n", shopName)
}
