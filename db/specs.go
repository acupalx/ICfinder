package db

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const specsMappingFile = "db/specs_key_mapping.json"

var descriptionKeys = map[string]bool{
	"опис": true, "назва": true, "код": true, "артикул": true,
	"категорія": true, "наявність": true, "уктзед": true,
	"примітка": true, "короткий опис": true, "функціональний опис": true,
	"функц.опис": true, "може замінити:": true, "відмінні особливості": true,
	"характеристики": true,
}

func isDescriptionKey(key string) bool {
	return descriptionKeys[key]
}

var specsColumns = []string{
	"manufacturer", "part_family", "package",
	"voltage_min", "voltage_max", "current_max", "power_max",
	"pin_count", "temp_min", "temp_max", "frequency",
	"capacitance", "resistance", "tolerance", "dielectric",
	"form_factor", "series",
}

type SpecKeyMapping struct {
	Key    string `json:"key"`
	Column string `json:"column"`
}

func loadSpecsMapping() (map[string]string, error) {
	data, err := os.ReadFile(specsMappingFile)
	if err != nil {
		return nil, err
	}
	var mappings []SpecKeyMapping
	if err := json.Unmarshal(data, &mappings); err != nil {
		return nil, err
	}
	m := make(map[string]string, len(mappings))
	for _, entry := range mappings {
		if entry.Column != "" && entry.Column != "skip" {
			m[strings.ToLower(entry.Key)] = entry.Column
		}
	}
	return m, nil
}

func saveSpecsMapping(mappings []SpecKeyMapping) error {
	data, err := json.MarshalIndent(mappings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(specsMappingFile, data, 0644)
}

func BuildSpecsKeyMapping() error {
	existing, _ := loadSpecsMapping()
	if existing == nil {
		existing = map[string]string{}
	}

	rows, err := DB.Query(`
		SELECT key, AVG(LENGTH(raw_specs->>key))::int AS avg_len
		FROM products, jsonb_object_keys(raw_specs) AS key
		WHERE raw_specs IS NOT NULL AND raw_specs != 'null' AND raw_specs != '{}'
		GROUP BY key
		ORDER BY key
	`)
	if err != nil {
		return fmt.Errorf("query unique keys: %w", err)
	}
	defer rows.Close()

	var allKeys []string
	autoSkipped := 0
	for rows.Next() {
		var k string
		var avgLen int
		if rows.Scan(&k, &avgLen) != nil {
			continue
		}
		kLower := strings.ToLower(k)
		if avgLen > 50 || isDescriptionKey(kLower) {
			if _, ok := existing[kLower]; !ok {
				existing[kLower] = "skip"
				autoSkipped++
			}
		}
		allKeys = append(allKeys, k)
	}
	if autoSkipped > 0 {
		log.Printf("Specs mapping: auto-skipped %d description/long-value keys", autoSkipped)
	}

	var unmapped []string
	for _, k := range allKeys {
		if _, ok := existing[strings.ToLower(k)]; !ok {
			unmapped = append(unmapped, k)
		}
	}

	if len(unmapped) == 0 {
		log.Printf("Specs mapping: all %d keys already mapped", len(allKeys))
		return nil
	}

	log.Printf("Specs mapping: %d keys total, %d unmapped — sending to AI", len(allKeys), len(unmapped))

	colList := strings.Join(specsColumns, ", ")
	systemPrompt := fmt.Sprintf(`You map raw product spec keys to normalized database columns.

INPUT: numbered spec key names (Ukrainian or transliterated).
OUTPUT: ONLY a JSON array. No text before or after. No markdown.

Available columns: %s

Rules:
- If a key maps to a column, return: {"i":0,"col":"manufacturer"}
- If a key does NOT map to any column, return: {"i":0,"col":"skip"}
- "col" is ONLY one of the column names listed above, or "skip". Nothing else.
- Keys about voltage/напруга: if it's a single value, map to voltage_max. If range, map both.
- Keys about power/потужність: map to power_max
- Keys about temperature/температура: map to temp_max (or temp_min if it says min/мін)
- Keys about current/струм: map to current_max
- Keys about pins/контакти: map to pin_count
- "Виробник" = manufacturer, "Корпус"/"Типорозмір" = package, "Серія" = series
- "Точність"/"ТКО" = tolerance, "Діелектрик" = dielectric
- "Ємність" = capacitance, "Номінал" for resistors = resistance
- Description/text keys = skip. If a key name is a long sentence or describes a measurement method rather than a spec name, skip it.
- "Опис"/"Назва"/"Код"/"Артикул"/"Категорія"/"Наявність"/"УКТЗЕД"/"Примітка" = skip
- If a key contains a full measurement with units (like "Напруга колектор-емітер Uceo, В"), map it to the closest column (voltage_max).

Example: [{"i":0,"col":"manufacturer"},{"i":1,"col":"skip"},{"i":2,"col":"package"}]
`, colList)

	const batchSize = 10
	var allMappings []SpecKeyMapping

	for _, e := range allKeys {
		if col, ok := existing[strings.ToLower(e)]; ok {
			allMappings = append(allMappings, SpecKeyMapping{Key: e, Column: col})
		}
	}

	for i := 0; i < len(unmapped); i += batchSize {
		end := i + batchSize
		if end > len(unmapped) {
			end = len(unmapped)
		}
		batch := unmapped[i:end]

		var userMsg strings.Builder
		for j, k := range batch {
			fmt.Fprintf(&userMsg, "%d: %s\n", j, k)
		}

		log.Printf("── Specs mapping batch %d-%d/%d ──", i+1, end, len(unmapped))

		response, err := callOllamaChat(systemPrompt, userMsg.String())
		if err != nil {
			log.Printf("AI error: %v", err)
			continue
		}

		var results []specAIResult
		cleaned := strings.TrimSpace(response)
		if idx := strings.Index(cleaned, "["); idx >= 0 {
			if endIdx := strings.LastIndex(cleaned, "]"); endIdx > idx {
				cleaned = cleaned[idx : endIdx+1]
			}
		}
		if err := json.Unmarshal([]byte(cleaned), &results); err != nil {
			results = parseSpecResultsDirect(cleaned)
			if len(results) == 0 {
				log.Printf("AI parse error: %v", err)
				continue
			}
		}

		for _, r := range results {
			if r.I < 0 || r.I >= len(batch) {
				continue
			}
			col := r.Col
			if col == "" {
				col = "skip"
			}

			valid := col == "skip"
			if !valid {
				for _, c := range specsColumns {
					if c == col {
						valid = true
						break
					}
				}
			}
			if !valid {
				log.Printf("  [%d] %q → invalid column %q, skipping", r.I, batch[r.I], col)
				col = "skip"
			}

			log.Printf("  [%d] %q → %s", r.I, batch[r.I], col)
			allMappings = append(allMappings, SpecKeyMapping{Key: batch[r.I], Column: col})
		}
	}

	if err := saveSpecsMapping(allMappings); err != nil {
		return fmt.Errorf("save mapping: %w", err)
	}
	log.Printf("Specs mapping saved: %d entries to %s", len(allMappings), specsMappingFile)
	return nil
}

type specAIResult struct {
	I   int    `json:"i"`
	Col string `json:"col"`
}

func parseSpecResultsDirect(raw string) []specAIResult {
	var results []specAIResult
	reSpecObj := regexp.MustCompile(`\{[^{}]*\}`)
	for _, objStr := range reSpecObj.FindAllString(raw, -1) {
		var r specAIResult
		if json.Unmarshal([]byte(objStr), &r) == nil && r.Col != "" {
			results = append(results, r)
		}
	}
	return results
}

var reNumeric = regexp.MustCompile(`[-+]?\d+[.,]?\d*`)

func parseNumericValue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return 0, false
	}
	match := reNumeric.FindString(s)
	if match == "" {
		return 0, false
	}
	match = strings.Replace(match, ",", ".", 1)
	v, err := strconv.ParseFloat(match, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func FillUnifiedSpecs() error {
	mapping, err := loadSpecsMapping()
	if err != nil {
		return fmt.Errorf("load mapping: %w (run BuildSpecsKeyMapping first)", err)
	}
	log.Printf("Loaded specs mapping: %d entries", len(mapping))

	rows, err := DB.Query(`
		SELECT p.unified_id, jsonb_agg(p.raw_specs) AS all_specs
		FROM products p
		WHERE p.unified_id IS NOT NULL
		  AND p.raw_specs IS NOT NULL AND p.raw_specs != 'null' AND p.raw_specs != '{}'
		  AND NOT EXISTS (SELECT 1 FROM unified_product_specs ups WHERE ups.unified_id = p.unified_id)
		GROUP BY p.unified_id
	`)
	if err != nil {
		return fmt.Errorf("query products: %w", err)
	}
	defer rows.Close()

	type specRow struct {
		unifiedID int
		allSpecs  string
	}
	var pending []specRow
	for rows.Next() {
		var sr specRow
		if rows.Scan(&sr.unifiedID, &sr.allSpecs) == nil {
			pending = append(pending, sr)
		}
	}

	if len(pending) == 0 {
		log.Println("FillUnifiedSpecs: nothing to fill")
		return nil
	}
	log.Printf("FillUnifiedSpecs: %d unified groups to process", len(pending))

	count := 0
	for _, sr := range pending {
		var specsList []map[string]interface{}
		if json.Unmarshal([]byte(sr.allSpecs), &specsList) != nil {
			continue
		}

		merged := map[string]string{}
		for _, specs := range specsList {
			for k, v := range specs {
				col, ok := mapping[strings.ToLower(k)]
				if !ok || col == "skip" {
					continue
				}
				valStr := fmt.Sprintf("%v", v)
				if valStr == "" || valStr == "-" || len(valStr) > 200 {
					continue
				}
				if _, exists := merged[col]; !exists {
					merged[col] = valStr
				}
			}
		}

		if len(merged) == 0 {
			continue
		}

		cols := []string{"unified_id"}
		vals := []string{"$1"}
		args := []any{sr.unifiedID}
		argIdx := 2

		for _, col := range specsColumns {
			val, ok := merged[col]
			if !ok {
				continue
			}

			switch col {
			case "voltage_min", "voltage_max", "current_max", "power_max", "frequency":
				if n, ok := parseNumericValue(val); ok {
					cols = append(cols, col)
					vals = append(vals, fmt.Sprintf("$%d", argIdx))
					args = append(args, n)
					argIdx++
				}
			case "pin_count":
				if n, ok := parseNumericValue(val); ok && n > 0 && n < 10000 {
					cols = append(cols, col)
					vals = append(vals, fmt.Sprintf("$%d", argIdx))
					args = append(args, int(n))
					argIdx++
				}
			case "temp_min", "temp_max":
				if n, ok := parseNumericValue(val); ok && n > -300 && n < 1000 {
					cols = append(cols, col)
					vals = append(vals, fmt.Sprintf("$%d", argIdx))
					args = append(args, int(n))
					argIdx++
				}
			default:
				cols = append(cols, col)
				vals = append(vals, fmt.Sprintf("$%d", argIdx))
				args = append(args, val)
				argIdx++
			}
		}

		query := fmt.Sprintf(
			`INSERT INTO unified_product_specs (%s) VALUES (%s) ON CONFLICT (unified_id) DO NOTHING`,
			strings.Join(cols, ","), strings.Join(vals, ","),
		)
		if _, err := DB.Exec(query, args...); err != nil {
			log.Printf("Insert specs for unified_id=%d: %v", sr.unifiedID, err)
			continue
		}

		count++
		if count%5000 == 0 {
			log.Printf("FillUnifiedSpecs progress: %d/%d", count, len(pending))
		}
	}

	log.Printf("FillUnifiedSpecs done: %d/%d groups filled", count, len(pending))
	return nil
}
