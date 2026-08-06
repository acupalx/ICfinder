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
	id           int
	name         string
	shopID       int
	normalizedID *int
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
		SELECT p.product_id, p.product_name, c.shop_id, c.normalized_id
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
		if err := rows.Scan(&p.id, &p.name, &p.shopID, &p.normalizedID); err != nil {
			continue
		}
		products = append(products, p)
	}
	return products, nil
}

func pickNormalizedID(prods []unifyProd) *int {
	counts := map[int]int{}
	for _, p := range prods {
		if p.normalizedID != nil {
			counts[*p.normalizedID]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	bestID, bestCount := 0, 0
	for id, c := range counts {
		if c > bestCount {
			bestID = id
			bestCount = c
		}
	}
	return &bestID
}

func createUnifiedGroup(name string, prods []unifyProd) (int, int) {
	ncID := pickNormalizedID(prods)

	var unifiedID int
	err := db.DB.QueryRow(`
		INSERT INTO unified_products (unified_name, unified_status, normalized_id)
		VALUES ($1, false, $2) RETURNING unified_id
	`, name, ncID).Scan(&unifiedID)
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

	// Stage 1a: Attach unmapped to existing groups by exact name
	sse.log("Stage 1a: match unmapped → existing groups (exact name)…")
	s1a, err := attachToExistingByName(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Stage 1a error: %v", err))
	} else {
		stats.ProductsMapped += s1a.ProductsMapped
	}

	// Stage 1b: Attach unmapped to existing groups by part number
	sse.log("Stage 1b: match unmapped → existing groups (part number)…")
	s1b, err := attachToExistingByPN(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Stage 1b error: %v", err))
	} else {
		stats.ProductsMapped += s1b.ProductsMapped
	}

	// Stage 1c: Strip Ukrainian component prefixes and match to existing groups
	sse.log("Stage 1c: match unmapped → existing groups (prefix strip)…")
	s1c, err := attachByPrefixStrip(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Stage 1c error: %v", err))
	} else {
		stats.ProductsMapped += s1c.ProductsMapped
	}

	// Stage 2: Exact case-insensitive name match among remaining unmapped
	sse.log("Stage 2: exact name match (new groups)…")
	s2, err := exactNameMatch(sse)
	if err != nil {
		return stats, fmt.Errorf("stage 2: %w", err)
	}
	stats.GroupsCreated += s2.GroupsCreated
	stats.ProductsMapped += s2.ProductsMapped

	// Stage 3: Part number match among remaining unmapped
	sse.log("Stage 3: part number match (new groups)…")
	s3, err := partNumberMatch(sse)
	if err != nil {
		return stats, fmt.Errorf("stage 3: %w", err)
	}
	stats.GroupsCreated += s3.GroupsCreated
	stats.ProductsMapped += s3.ProductsMapped

	// Stage 4: Solo entries for all remaining unmatched
	sse.log("Stage 4: creating solo entries…")
	s4, err := createSoloEntries(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Stage 4 error: %v", err))
	} else {
		stats.GroupsCreated += s4.GroupsCreated
		stats.ProductsMapped += s4.ProductsMapped
	}

	return stats, nil
}

// attachToExistingByName matches unmapped products to existing unified groups
// where the unified_name matches the product name (case-insensitive).
func attachToExistingByName(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	res, err := db.DB.Exec(`
		UPDATE products p
		SET unified_id = u.unified_id
		FROM unified_products u
		WHERE p.unified_id IS NULL
		  AND UPPER(TRIM(p.product_name)) = UPPER(TRIM(u.unified_name))
	`)
	if err != nil {
		return stats, err
	}
	n, _ := res.RowsAffected()
	stats.ProductsMapped = int(n)
	sse.log(fmt.Sprintf("Stage 1a done: %d products attached to existing groups", n))
	return stats, nil
}

// attachToExistingByPN matches unmapped products to existing groups by checking
// if the product's part number matches any mapped product's part number in that group.
func attachToExistingByPN(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, err
	}
	if len(products) == 0 {
		sse.log("Stage 1b done: no unmapped products")
		return stats, nil
	}

	// Build PN → unified_id index from already-mapped products
	rows, err := db.DB.Query(`
		SELECT p.product_name, p.unified_id
		FROM products p
		WHERE p.unified_id IS NOT NULL
	`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()

	pnToUnified := map[string]int{}
	for rows.Next() {
		var name string
		var uid int
		if rows.Scan(&name, &uid) != nil {
			continue
		}
		pn := extractPartNumber(name)
		if pn != "" {
			if _, exists := pnToUnified[pn]; !exists {
				pnToUnified[pn] = uid
			}
		}
	}

	for _, p := range products {
		pn := extractPartNumber(p.name)
		if pn == "" {
			continue
		}
		uid, ok := pnToUnified[pn]
		if !ok {
			continue
		}
		_, err := db.DB.Exec(`UPDATE products SET unified_id = $1 WHERE product_id = $2 AND unified_id IS NULL`, uid, p.id)
		if err == nil {
			stats.ProductsMapped++
		}
	}

	sse.log(fmt.Sprintf("Stage 1b done: %d products attached by part number", stats.ProductsMapped))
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
		if stripped := stripUAPrefix(p.name); stripped != "" {
			sKey := strings.ToUpper(stripped)
			nameGroups[sKey] = append(nameGroups[sKey], i)
		}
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

	sse.log(fmt.Sprintf("Stage 2 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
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
	sse.log(fmt.Sprintf("Stage 3: %d unmapped products", len(products)))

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

	sse.log(fmt.Sprintf("Stage 3 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
	return stats, nil
}

var uaPrefixes = []struct {
	pattern string
	length  int
}{
	{"мікросхема стабілізатор ", 23},
	{"мікроконтроллер ", 16},
	{"мікроконтролер ", 15},
	{"мікросхема, ", 11},
	{"мікросхема ", 10},
	{"транзистор біполярний ", 21},
	{"транзистор польовий ", 19},
	{"транзистор ", 11},
	{"стабілітрон ", 11},
	{"діод ", 4},
}

func stripUAPrefix(name string) string {
	lower := strings.ToLower(name)
	for _, pfx := range uaPrefixes {
		if strings.HasPrefix(lower, pfx.pattern) {
			stripped := strings.TrimSpace(name[len(pfx.pattern):])
			if len(stripped) >= 3 {
				return stripped
			}
		}
	}
	return ""
}

func attachByPrefixStrip(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, err
	}

	// Build upper(name) → unified_id from existing unified groups
	rows, err := db.DB.Query(`SELECT unified_id, unified_name FROM unified_products`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()

	nameToUID := map[string]int{}
	for rows.Next() {
		var uid int
		var uname string
		if rows.Scan(&uid, &uname) == nil {
			nameToUID[strings.ToUpper(strings.TrimSpace(uname))] = uid
		}
	}

	// Also index product names → unified_id for broader matching
	prows, err := db.DB.Query(`SELECT UPPER(TRIM(product_name)), unified_id FROM products WHERE unified_id IS NOT NULL`)
	if err != nil {
		return stats, err
	}
	defer prows.Close()

	for prows.Next() {
		var pname string
		var uid int
		if prows.Scan(&pname, &uid) == nil {
			if _, exists := nameToUID[pname]; !exists {
				nameToUID[pname] = uid
			}
		}
	}

	for _, p := range products {
		stripped := stripUAPrefix(p.name)
		if stripped == "" {
			continue
		}
		uid, ok := nameToUID[strings.ToUpper(stripped)]
		if !ok {
			continue
		}
		_, err := db.DB.Exec(`UPDATE products SET unified_id = $1 WHERE product_id = $2 AND unified_id IS NULL`, uid, p.id)
		if err == nil {
			stats.ProductsMapped++
		}
	}

	sse.log(fmt.Sprintf("Stage 1c done: %d products attached by prefix stripping", stats.ProductsMapped))
	return stats, nil
}

func createSoloEntries(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	rows, err := db.DB.Query(`
		SELECT p.product_id, p.product_name, c.normalized_id
		FROM products p
		JOIN categories c ON c.category_id = p.category_id
		WHERE p.unified_id IS NULL
		ORDER BY p.product_id
	`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()

	type soloProd struct {
		id           int
		name         string
		normalizedID *int
	}
	var remaining []soloProd
	for rows.Next() {
		var p soloProd
		if err := rows.Scan(&p.id, &p.name, &p.normalizedID); err != nil {
			continue
		}
		remaining = append(remaining, p)
	}

	if len(remaining) == 0 {
		sse.log("Stage 4: all products already unified")
		return stats, nil
	}
	sse.log(fmt.Sprintf("Stage 4: %d products need solo entries", len(remaining)))

	for i, p := range remaining {
		var unifiedID int
		err := db.DB.QueryRow(`
			INSERT INTO unified_products (unified_name, unified_status, normalized_id)
			VALUES ($1, false, $2) RETURNING unified_id
		`, p.name, p.normalizedID).Scan(&unifiedID)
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
			sse.log(fmt.Sprintf("Stage 4: %d/%d…", i+1, len(remaining)))
		}
	}

	sse.log(fmt.Sprintf("Stage 4 done: %d solo entries", stats.GroupsCreated))
	return stats, nil
}
