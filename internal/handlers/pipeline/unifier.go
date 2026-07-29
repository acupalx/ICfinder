package pipeline

import (
	"ICFinder/db"
	"fmt"
	"log"
	"regexp"
	"strings"
	"unicode"
)

type UnifierStats struct {
	GroupsCreated  int
	ProductsMapped int
}

type unifyProd struct {
	id     int
	name   string
	shopID int
}

var tokenSplitter = regexp.MustCompile(`[\s,;()/]+`)

func extractPartNumber(name string) string {
	tokens := tokenSplitter.Split(name, -1)
	var best string
	for _, t := range tokens {
		t = strings.TrimSpace(t)
		if len(t) < 3 {
			continue
		}
		if isPartLike(t) && len(t) > len(best) {
			best = t
		}
	}
	return strings.ToUpper(strings.TrimRight(best, "+-"))
}

func isPartLike(s string) bool {
	if len(s) < 4 {
		return false
	}
	hasLatin := false
	hasDigit := false
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			hasLatin = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	return hasLatin && hasDigit
}

func loadUnmappedProducts() ([]unifyProd, error) {
	rows, err := db.DB.Query(`
		SELECT p.product_id, p.product_name, c.shop_id
		FROM products p
		JOIN categories c ON c.category_id = p.category_id
		WHERE p.unified_id IS NULL
		ORDER BY p.product_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var products []unifyProd
	for rows.Next() {
		var p unifyProd
		if err := rows.Scan(&p.id, &p.name, &p.shopID); err != nil {
			continue
		}
		products = append(products, p)
	}
	return products, nil
}

func createUnifiedGroup(name string, prods []unifyProd) (int, int) {
	var unifiedID int
	err := db.DB.QueryRow(`
		INSERT INTO unified_products (unified_name, unified_status)
		VALUES ($1, false) RETURNING unified_id
	`, name).Scan(&unifiedID)
	if err != nil {
		log.Printf("create group error: %v", err)
		return 0, 0
	}
	mapped := 0
	for _, p := range prods {
		_, err := db.DB.Exec(`UPDATE products SET unified_id = $1 WHERE product_id = $2 AND unified_id IS NULL`, unifiedID, p.id)
		if err == nil {
			mapped++
		}
	}
	return unifiedID, mapped
}

func bestName(prods []unifyProd) string {
	best := prods[0].name
	for _, p := range prods[1:] {
		if len(p.name) > len(best) {
			best = p.name
		}
	}
	return best
}

func ResetUnified(sse *sseWriter) error {
	sse.log("Clearing products.unified_id…")
	res, err := db.DB.Exec(`UPDATE products SET unified_id = NULL WHERE unified_id IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("clear unified_id: %w", err)
	}
	n, _ := res.RowsAffected()
	sse.log(fmt.Sprintf("Cleared unified_id on %d products", n))

	sse.log("Deleting unified_product_specs…")
	db.DB.Exec(`DELETE FROM unified_product_specs`)

	sse.log("Deleting unified_products…")
	res, err = db.DB.Exec(`DELETE FROM unified_products`)
	if err != nil {
		return fmt.Errorf("delete unified_products: %w", err)
	}
	n, _ = res.RowsAffected()
	sse.log(fmt.Sprintf("Deleted %d unified groups", n))

	sse.log("Reset complete")
	return nil
}

func RunUnifier(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	var total, unmapped int
	db.DB.QueryRow(`SELECT COUNT(*) FROM products`).Scan(&total)
	db.DB.QueryRow(`SELECT COUNT(*) FROM products WHERE unified_id IS NULL`).Scan(&unmapped)
	sse.log(fmt.Sprintf("Products: %d total, %d unmapped", total, unmapped))

	if unmapped == 0 {
		sse.log("Nothing to unify")
		return stats, nil
	}

	// Stage 1: Exact case-insensitive name match
	sse.log("Stage 1: exact name match…")
	s1, err := exactNameMatch(sse)
	if err != nil {
		return stats, fmt.Errorf("stage 1: %w", err)
	}
	stats.GroupsCreated += s1.GroupsCreated
	stats.ProductsMapped += s1.ProductsMapped

	// Stage 2: Part number match
	sse.log("Stage 2: part number match…")
	s2, err := partNumberMatch(sse)
	if err != nil {
		return stats, fmt.Errorf("stage 2: %w", err)
	}
	stats.GroupsCreated += s2.GroupsCreated
	stats.ProductsMapped += s2.ProductsMapped

	// Stage 3: Solo entries for all remaining unmatched
	sse.log("Stage 3: creating solo entries…")
	s3, err := createSoloEntries(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Stage 3 error: %v", err))
	} else {
		stats.GroupsCreated += s3.GroupsCreated
		stats.ProductsMapped += s3.ProductsMapped
	}

	return stats, nil
}

func exactNameMatch(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, err
	}
	sse.log(fmt.Sprintf("Loaded %d unmapped products", len(products)))

	nameGroups := map[string][]int{}
	for i, p := range products {
		key := strings.ToUpper(strings.TrimSpace(p.name))
		nameGroups[key] = append(nameGroups[key], i)
	}

	for _, indices := range nameGroups {
		shopSet := map[int]bool{}
		for _, i := range indices {
			shopSet[products[i].shopID] = true
		}
		if len(shopSet) < 2 {
			continue
		}
		seen := map[int]bool{}
		var group []unifyProd
		for _, i := range indices {
			p := products[i]
			if !seen[p.shopID] {
				seen[p.shopID] = true
				group = append(group, p)
			}
		}
		_, mapped := createUnifiedGroup(bestName(group), group)
		stats.GroupsCreated++
		stats.ProductsMapped += mapped
	}

	sse.log(fmt.Sprintf("Stage 1 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
	return stats, nil
}

func partNumberMatch(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, err
	}
	if len(products) == 0 {
		return stats, nil
	}
	sse.log(fmt.Sprintf("Stage 2: %d unmapped products", len(products)))

	pnMap := map[string][]int{}
	for i, p := range products {
		pn := extractPartNumber(p.name)
		if pn != "" {
			pnMap[pn] = append(pnMap[pn], i)
		}
	}

	for _, indices := range pnMap {
		shopSet := map[int]bool{}
		for _, i := range indices {
			shopSet[products[i].shopID] = true
		}
		if len(shopSet) < 2 {
			continue
		}

		// Skip ambiguous groups (multiple products from same shop)
		shopCount := map[int]int{}
		for _, i := range indices {
			shopCount[products[i].shopID]++
		}
		ambiguous := false
		for _, c := range shopCount {
			if c > 1 {
				ambiguous = true
				break
			}
		}
		if ambiguous {
			continue
		}

		var group []unifyProd
		for _, i := range indices {
			group = append(group, products[i])
		}
		_, mapped := createUnifiedGroup(bestName(group), group)
		stats.GroupsCreated++
		stats.ProductsMapped += mapped
	}

	sse.log(fmt.Sprintf("Stage 2 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
	return stats, nil
}

func createSoloEntries(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	rows, err := db.DB.Query(`
		SELECT product_id, product_name
		FROM products
		WHERE unified_id IS NULL
		ORDER BY product_id
	`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()

	type soloProd struct {
		id   int
		name string
	}
	var remaining []soloProd
	for rows.Next() {
		var p soloProd
		if err := rows.Scan(&p.id, &p.name); err != nil {
			continue
		}
		remaining = append(remaining, p)
	}

	if len(remaining) == 0 {
		sse.log("Stage 3: all products already unified")
		return stats, nil
	}
	sse.log(fmt.Sprintf("Stage 3: %d products need solo entries", len(remaining)))

	for i, p := range remaining {
		var unifiedID int
		err := db.DB.QueryRow(`
			INSERT INTO unified_products (unified_name, unified_status)
			VALUES ($1, false) RETURNING unified_id
		`, p.name).Scan(&unifiedID)
		if err != nil {
			continue
		}
		_, err = db.DB.Exec(`UPDATE products SET unified_id = $1 WHERE product_id = $2`, unifiedID, p.id)
		if err != nil {
			continue
		}
		stats.GroupsCreated++
		stats.ProductsMapped++

		if (i+1)%5000 == 0 {
			sse.log(fmt.Sprintf("Stage 3: %d/%d solo entries…", i+1, len(remaining)))
		}
	}

	sse.log(fmt.Sprintf("Stage 3 done: %d solo entries", stats.GroupsCreated))
	return stats, nil
}
