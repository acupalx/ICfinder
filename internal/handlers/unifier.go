package handlers

import (
	"ICFinder/db"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"unicode"
)

type UnifierStats struct {
	GroupsCreated  int
	ProductsMapped int
	SpecsMerged    int
}

type unifyProd struct {
	id     int
	name   string
	shopID int
	normID int
	specs  map[string]string
}

type ambiguousMatch struct {
	product    unifyProd
	candidates []unifyProd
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

// extractBasePN returns the part before the first hyphen, stripped of trailing junk.
// e.g. "LIR2450-LBY2-3" → "LIR2450", "1N4148W" → "1N4148W"
func extractBasePN(pn string) string {
	if idx := strings.IndexByte(pn, '-'); idx >= 5 {
		base := pn[:idx]
		if isPartLike(base) {
			return base
		}
	}
	return ""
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
		SELECT p.product_id, p.product_name, c.shop_id,
		       COALESCE(c.normalized_id, 0), p.raw_specs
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
		var rawSpecs []byte
		if err := rows.Scan(&p.id, &p.name, &p.shopID, &p.normID, &rawSpecs); err != nil {
			continue
		}
		p.specs = map[string]string{}
		if len(rawSpecs) > 2 {
			var raw map[string]interface{}
			if json.Unmarshal(rawSpecs, &raw) == nil {
				for k, v := range raw {
					if s, ok := v.(string); ok {
						p.specs[k] = s
					}
				}
			}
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

	// Phase 1: Direct name match (exact + part number)
	sse.log("Phase 1: direct name match…")
	p1, ambiguous, err := unifyByName(sse)
	if err != nil {
		return stats, fmt.Errorf("phase 1: %w", err)
	}
	stats.GroupsCreated += p1.GroupsCreated
	stats.ProductsMapped += p1.ProductsMapped

	// Phase 2: AI disambiguation for multi-candidates
	if len(ambiguous) > 0 {
		sse.log(fmt.Sprintf("Phase 2: AI disambiguation for %d ambiguous matches…", len(ambiguous)))
		p2, err := aiDisambiguate(sse, ambiguous)
		if err != nil {
			sse.log(fmt.Sprintf("Phase 2 error: %v", err))
		} else {
			stats.GroupsCreated += p2.GroupsCreated
			stats.ProductsMapped += p2.ProductsMapped
		}
	} else {
		sse.log("Phase 2: no ambiguous matches")
	}

	// Phase 3: Name ↔ specs cross-reference
	sse.log("Phase 3: name ↔ specs cross-reference…")
	p3, err := unifyBySpecsCrossRef(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Phase 3 error: %v", err))
	} else {
		stats.GroupsCreated += p3.GroupsCreated
		stats.ProductsMapped += p3.ProductsMapped
	}

	// Phase 4: AI matching for remaining
	sse.log("Phase 4: AI matching for remaining…")
	p4, err := aiMatchRemaining(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Phase 4 error: %v", err))
	} else {
		stats.GroupsCreated += p4.GroupsCreated
		stats.ProductsMapped += p4.ProductsMapped
	}

	// Phase 5: Solo entries for remaining unmatched products
	sse.log("Phase 5: creating solo entries for unmatched products…")
	soloStats, err := createSoloEntries(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Solo entries error: %v", err))
	} else {
		stats.GroupsCreated += soloStats.GroupsCreated
		stats.ProductsMapped += soloStats.ProductsMapped
	}

	// Phase 6: Merge specs
	sse.log("Phase 6: merging specs…")
	merged, err := mergeGroupSpecs(sse)
	if err != nil {
		sse.log(fmt.Sprintf("Spec merge error: %v", err))
	}
	stats.SpecsMerged = merged

	return stats, nil
}

// Phase 1: exact name + part number matching
func unifyByName(sse *sseWriter) (UnifierStats, []ambiguousMatch, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, nil, err
	}
	sse.log(fmt.Sprintf("Loaded %d unmapped products", len(products)))

	// Step A: exact case-insensitive name match
	nameGroups := map[string][]int{} // UPPER(name) → product indices
	for i, p := range products {
		key := strings.ToUpper(strings.TrimSpace(p.name))
		nameGroups[key] = append(nameGroups[key], i)
	}

	matched := map[int]bool{} // product_id → matched

	for _, indices := range nameGroups {
		shopSet := map[int]bool{}
		for _, i := range indices {
			shopSet[products[i].shopID] = true
		}
		if len(shopSet) < 2 {
			continue
		}
		// Dedup: one per shop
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
		for _, p := range group {
			matched[p.id] = true
		}
		stats.GroupsCreated++
		stats.ProductsMapped += mapped
	}
	sse.log(fmt.Sprintf("Exact name: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))

	// Step B: part number matching for remaining
	pnMap := map[string][]int{} // PN → product indices (unmapped only)
	for i, p := range products {
		if matched[p.id] {
			continue
		}
		pn := extractPartNumber(p.name)
		if pn == "" {
			for _, field := range []string{"Назва", "Артикул", "Код", "Part Number", "Модель"} {
				if val, ok := p.specs[field]; ok && val != "" {
					pn = extractPartNumber(val)
					if pn != "" {
						break
					}
				}
			}
		}
		if pn != "" {
			pnMap[pn] = append(pnMap[pn], i)
		}
	}

	var ambiguous []ambiguousMatch
	pnGroups := 0
	pnProducts := 0

	for _, indices := range pnMap {
		shopSet := map[int]bool{}
		for _, i := range indices {
			shopSet[products[i].shopID] = true
		}
		if len(shopSet) < 2 {
			continue
		}

		// Check ambiguity: multiple products from same shop
		shopCount := map[int]int{}
		for _, i := range indices {
			shopCount[products[i].shopID]++
		}
		hasAmbiguity := false
		for _, c := range shopCount {
			if c > 1 {
				hasAmbiguity = true
				break
			}
		}

		if hasAmbiguity {
			var all []unifyProd
			for _, i := range indices {
				all = append(all, products[i])
			}
			ambiguous = append(ambiguous, ambiguousMatch{
				product:    all[0],
				candidates: all[1:],
			})
			continue
		}

		// Clean 1:1 per shop
		var group []unifyProd
		for _, i := range indices {
			group = append(group, products[i])
		}
		_, mapped := createUnifiedGroup(bestName(group), group)
		for _, p := range group {
			matched[p.id] = true
		}
		pnGroups++
		pnProducts += mapped
	}

	stats.GroupsCreated += pnGroups
	stats.ProductsMapped += pnProducts
	sse.log(fmt.Sprintf("Part number: %d groups, %d products", pnGroups, pnProducts))

	// Step C: base-PN matching (prefix before first hyphen)
	basePNMap := map[string][]int{}
	for i, p := range products {
		if matched[p.id] {
			continue
		}
		pn := extractPartNumber(p.name)
		if pn == "" {
			for _, field := range []string{"Назва", "Артикул", "Код", "Part Number", "Модель"} {
				if val, ok := p.specs[field]; ok && val != "" {
					pn = extractPartNumber(val)
					if pn != "" {
						break
					}
				}
			}
		}
		if pn == "" {
			continue
		}
		base := extractBasePN(pn)
		if base == "" {
			base = pn
		}
		basePNMap[base] = append(basePNMap[base], i)
	}

	baseGroups := 0
	baseProducts := 0
	for _, indices := range basePNMap {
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
		hasAmbiguity := false
		for _, c := range shopCount {
			if c > 1 {
				hasAmbiguity = true
				break
			}
		}

		if hasAmbiguity {
			var all []unifyProd
			for _, i := range indices {
				all = append(all, products[i])
			}
			ambiguous = append(ambiguous, ambiguousMatch{
				product:    all[0],
				candidates: all[1:],
			})
			continue
		}

		var group []unifyProd
		for _, i := range indices {
			group = append(group, products[i])
		}
		_, mapped := createUnifiedGroup(bestName(group), group)
		for _, p := range group {
			matched[p.id] = true
		}
		baseGroups++
		baseProducts += mapped
	}

	stats.GroupsCreated += baseGroups
	stats.ProductsMapped += baseProducts
	sse.log(fmt.Sprintf("Base PN: %d groups, %d products", baseGroups, baseProducts))
	sse.log(fmt.Sprintf("Phase 1 total: %d groups, %d products, %d ambiguous",
		stats.GroupsCreated, stats.ProductsMapped, len(ambiguous)))

	return stats, ambiguous, nil
}

// Phase 3: cross-reference product_name with specs fields from other shops
func unifyBySpecsCrossRef(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	products, err := loadUnmappedProducts()
	if err != nil {
		return stats, err
	}
	if len(products) == 0 {
		sse.log("Phase 3: no unmapped products")
		return stats, nil
	}
	sse.log(fmt.Sprintf("Phase 3: %d unmapped products", len(products)))

	// Group by shop
	byShop := map[int][]*unifyProd{}
	for i := range products {
		byShop[products[i].shopID] = append(byShop[products[i].shopID], &products[i])
	}
	if len(byShop) < 2 {
		return stats, nil
	}

	// Index A: product names per shop (UPPER(name) → product)
	nameIdx := map[int]map[string]*unifyProd{}
	for sid, prods := range byShop {
		idx := map[string]*unifyProd{}
		for _, p := range prods {
			key := strings.ToUpper(strings.TrimSpace(p.name))
			if _, exists := idx[key]; !exists {
				idx[key] = p
			}
		}
		nameIdx[sid] = idx
	}

	// Index B: part-number-like tokens from specs → product (per shop)
	specFields := []string{"Назва", "Короткий опис"}
	specIdx := map[int]map[string]*unifyProd{}
	for sid, prods := range byShop {
		idx := map[string]*unifyProd{}
		for _, p := range prods {
			for _, field := range specFields {
				val, ok := p.specs[field]
				if !ok || val == "" {
					continue
				}
				for _, t := range tokenSplitter.Split(val, -1) {
					t = strings.ToUpper(strings.TrimSpace(t))
					if isPartLike(t) {
						if _, exists := idx[t]; !exists {
							idx[t] = p
						}
					}
				}
			}
		}
		specIdx[sid] = idx
	}

	matched := map[int]bool{}

	for sid, prods := range byShop {
		for _, p := range prods {
			if matched[p.id] {
				continue
			}
			upperName := strings.ToUpper(strings.TrimSpace(p.name))
			if !isPartLike(upperName) {
				continue
			}

			for otherSid := range byShop {
				if otherSid == sid {
					continue
				}

				// Direction A: my name in other shop's spec tokens
				if other, ok := specIdx[otherSid][upperName]; ok && !matched[other.id] {
					group := []unifyProd{*p, *other}
					_, mapped := createUnifiedGroup(bestName(group), group)
					matched[p.id] = true
					matched[other.id] = true
					stats.GroupsCreated++
					stats.ProductsMapped += mapped
					break
				}

				// Direction B: my spec tokens match other shop's product name
				for _, field := range specFields {
					val, ok := p.specs[field]
					if !ok {
						continue
					}
					for _, t := range tokenSplitter.Split(val, -1) {
						t = strings.ToUpper(strings.TrimSpace(t))
						if !isPartLike(t) {
							continue
						}
						if other, ok := nameIdx[otherSid][t]; ok && !matched[other.id] {
							group := []unifyProd{*p, *other}
							_, mapped := createUnifiedGroup(bestName(group), group)
							matched[p.id] = true
							matched[other.id] = true
							stats.GroupsCreated++
							stats.ProductsMapped += mapped
							break
						}
					}
					if matched[p.id] {
						break
					}
				}
				if matched[p.id] {
					break
				}
			}
		}
	}

	sse.log(fmt.Sprintf("Phase 3 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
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
		sse.log("Phase 5: all products already unified")
		return stats, nil
	}
	sse.log(fmt.Sprintf("Phase 5: %d products need solo entries", len(remaining)))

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
			sse.log(fmt.Sprintf("Phase 5: %d/%d solo entries created…", i+1, len(remaining)))
		}
	}

	sse.log(fmt.Sprintf("Phase 5 done: %d solo entries", stats.GroupsCreated))
	return stats, nil
}

func mergeGroupSpecs(sse *sseWriter) (int, error) {
	const batch = 1000
	merged := 0
	offset := 0

	for {
		rows, err := db.DB.Query(`
			SELECT up.unified_id
			FROM unified_products up
			LEFT JOIN unified_product_specs ups ON ups.unified_id = up.unified_id
			WHERE ups.unified_id IS NULL
			ORDER BY up.unified_id
			LIMIT $1 OFFSET $2
		`, batch, offset)
		if err != nil {
			return merged, err
		}

		var groupIDs []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err == nil {
				groupIDs = append(groupIDs, id)
			}
		}
		rows.Close()

		if len(groupIDs) == 0 {
			break
		}

		for _, gid := range groupIDs {
			specRows, err := db.DB.Query(`
				SELECT p.raw_specs FROM products p
				WHERE p.unified_id = $1 AND p.raw_specs IS NOT NULL AND p.raw_specs != 'null'::jsonb
			`, gid)
			if err != nil {
				continue
			}

			allSpecs := map[string][]string{}
			for specRows.Next() {
				var raw []byte
				if err := specRows.Scan(&raw); err != nil || raw == nil {
					continue
				}
				var specs map[string]string
				if err := json.Unmarshal(raw, &specs); err != nil {
					continue
				}
				for k, v := range specs {
					k = strings.TrimSpace(k)
					v = strings.TrimSpace(v)
					if k == "" || v == "" {
						continue
					}
					found := false
					for _, existing := range allSpecs[k] {
						if strings.EqualFold(existing, v) {
							found = true
							break
						}
					}
					if !found {
						allSpecs[k] = append(allSpecs[k], v)
					}
				}
			}
			specRows.Close()

			mergedMap := map[string]string{}
			for k, vals := range allSpecs {
				if len(vals) == 1 {
					mergedMap[k] = vals[0]
				} else {
					mergedMap[k] = strings.Join(vals, " | ")
				}
			}

			rawMerged, _ := json.Marshal(mergedMap)
			_, err = db.DB.Exec(`
				INSERT INTO unified_product_specs (unified_id, raw_merged)
				VALUES ($1, $2)
				ON CONFLICT (unified_id) DO UPDATE SET raw_merged = $2
			`, gid, rawMerged)
			if err != nil {
				continue
			}
			merged++
		}

		offset += batch
		if merged > 0 && merged%1000 == 0 {
			sse.log(fmt.Sprintf("Spec merge progress: %d groups…", merged))
		}
	}

	sse.log(fmt.Sprintf("Merged specs for %d groups", merged))
	return merged, nil
}
