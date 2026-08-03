package db

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
)

func NormalizeCategories() error {
	if err := SeedNormalizedCategories(); err != nil {
		return err
	}

	// Stage 1: exact name match
	res, err := DB.Exec(`
		UPDATE categories c
		SET normalized_id = nc.normalized_id
		FROM normalizedCategories nc
		WHERE c.category_name = nc.normalized_name
		  AND c.normalized_id IS NULL
	`)
	if err != nil {
		return fmt.Errorf("stage 1 (exact): %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("Normalize stage 1 (exact): matched %d categories", n)
	}

	// Stage 2: leaf match — last segment after "/" matches
	res, err = DB.Exec(`
		UPDATE categories c
		SET normalized_id = nc.normalized_id
		FROM normalizedCategories nc
		WHERE c.normalized_id IS NULL
		  AND TRIM(SPLIT_PART(c.category_name, '/', -1))
		    = TRIM(SPLIT_PART(nc.normalized_name, '/', -1))
		  AND TRIM(SPLIT_PART(c.category_name, '/', -1)) != ''
	`)
	if err != nil {
		res, err = DB.Exec(`
			UPDATE categories c
			SET normalized_id = sub.normalized_id
			FROM (
				SELECT c2.category_id,
				       (SELECT nc.normalized_id FROM normalizedCategories nc
				        WHERE TRIM(REVERSE(SPLIT_PART(REVERSE(nc.normalized_name), '/', 1)))
				            = TRIM(REVERSE(SPLIT_PART(REVERSE(c2.category_name), '/', 1)))
				          AND TRIM(REVERSE(SPLIT_PART(REVERSE(c2.category_name), '/', 1))) != ''
				        LIMIT 1) AS normalized_id
				FROM categories c2
				WHERE c2.normalized_id IS NULL
			) sub
			WHERE c.category_id = sub.category_id
			  AND sub.normalized_id IS NOT NULL
		`)
		if err != nil {
			log.Printf("Normalize stage 2 (leaf) error: %v", err)
		}
	}
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			log.Printf("Normalize stage 2 (leaf): matched %d categories", n)
		}
	}

	// Stage 3: AI match via Ollama for remaining unmatched
	if err := normalizeWithAI(); err != nil {
		log.Printf("Normalize stage 3 (AI) error: %v", err)
	}

	var total, matched int
	DB.QueryRow(`SELECT COUNT(*) FROM categories`).Scan(&total)
	DB.QueryRow(`SELECT COUNT(*) FROM categories WHERE normalized_id IS NOT NULL`).Scan(&matched)
	log.Printf("Normalization complete: %d/%d categories matched", matched, total)

	return nil
}

type unmatchedCat struct {
	id   int
	name string
}

type ncEntry struct {
	id   int
	name string
}

func buildSystemPrompt(existing []ncEntry) string {
	var sb strings.Builder
	sb.WriteString(`You classify electronic component categories.

INPUT: numbered category names (often URL slugs in transliterated Ukrainian).
OUTPUT: ONLY a JSON array, nothing else. No text before or after. No markdown.

Rules:
- If a category matches an existing one, return: {"i":0,"match":123}
- If no match, return a NEW Ukrainian name: {"i":1,"new":"Датчики температури"}
- "match" is ONLY the integer id. "new" is ONLY a string name. Never both.
- Translate URL slugs to Ukrainian: "datchiki-temperaturi" → "Датчики температури"
- Unknown/numeric categories → "Інше"
- Use "/" for hierarchy: "Оптоелектроніка/Дисплеї"

Example output (this exact format, no extra text):
[{"i":0,"match":42},{"i":1,"new":"Світлодіоди"},{"i":2,"match":7}]

Existing normalized categories:
`)
	for _, e := range existing {
		fmt.Fprintf(&sb, "%d: %s\n", e.id, e.name)
	}
	return sb.String()
}

func normalizeWithAI() error {
	rows, err := DB.Query(`
		SELECT category_id, category_name
		FROM categories
		WHERE normalized_id IS NULL
		ORDER BY category_id
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var unmatched []unmatchedCat
	for rows.Next() {
		var c unmatchedCat
		if rows.Scan(&c.id, &c.name) == nil {
			unmatched = append(unmatched, c)
		}
	}

	if len(unmatched) == 0 {
		log.Println("Normalize stage 3 (AI): nothing to match")
		return nil
	}
	log.Printf("Normalize stage 3 (AI): %d categories to match", len(unmatched))

	ncRows, err := DB.Query(`SELECT normalized_id, normalized_name FROM normalizedCategories ORDER BY normalized_id`)
	if err != nil {
		return err
	}
	defer ncRows.Close()

	var existing []ncEntry
	for ncRows.Next() {
		var e ncEntry
		if ncRows.Scan(&e.id, &e.name) == nil {
			existing = append(existing, e)
		}
	}

	ncLookup := map[int]string{}
	for _, e := range existing {
		ncLookup[e.id] = e.name
	}

	systemPrompt := buildSystemPrompt(existing)
	systemChanged := false

	const batchSize = 3
	for i := 0; i < len(unmatched); i += batchSize {
		end := i + batchSize
		if end > len(unmatched) {
			end = len(unmatched)
		}
		batch := unmatched[i:end]

		if systemChanged {
			systemPrompt = buildSystemPrompt(existing)
			systemChanged = false
		}

		var userMsg strings.Builder
		for j, c := range batch {
			fmt.Fprintf(&userMsg, "%d: %s\n", j, c.name)
		}

		log.Printf("── AI batch %d-%d/%d ──", i+1, end, len(unmatched))
		log.Printf("REQUEST:\n%s", userMsg.String())

		response, err := callOllamaChat(systemPrompt, userMsg.String())
		if err != nil {
			log.Printf("AI error: %v", err)
			continue
		}

		log.Printf("RESPONSE: %s", response)

		var results []aiResult

		cleaned := strings.TrimSpace(response)
		if strings.HasPrefix(cleaned, "```") {
			lines := strings.Split(cleaned, "\n")
			var jsonLines []string
			inBlock := false
			for _, l := range lines {
				if strings.HasPrefix(l, "```") {
					inBlock = !inBlock
					continue
				}
				if inBlock {
					jsonLines = append(jsonLines, l)
				}
			}
			cleaned = strings.Join(jsonLines, "\n")
		}

		// Extract JSON array even if surrounded by text
		if idx := strings.Index(cleaned, "["); idx >= 0 {
			if end := strings.LastIndex(cleaned, "]"); end > idx {
				cleaned = cleaned[idx : end+1]
			}
		}

		if err := json.Unmarshal([]byte(cleaned), &results); err != nil {
			// Fallback: try to parse individual objects with regex
			results = parseAIResultsFallback(cleaned)
			if len(results) == 0 {
				log.Printf("AI parse error: %v", err)
				continue
			}
			log.Printf("  (parsed %d results via fallback)", len(results))
		}

		for _, r := range results {
			if r.I < 0 || r.I >= len(batch) {
				continue
			}
			cat := batch[r.I]

			if r.Match != nil {
				ncName := ncLookup[*r.Match]
				if ncName == "" {
					log.Printf("  [%d] %q → SKIP (NC id=%d not found)", r.I, cat.name, *r.Match)
					continue
				}
				DB.Exec(`UPDATE categories SET normalized_id = $1 WHERE category_id = $2 AND normalized_id IS NULL`, *r.Match, cat.id)
				log.Printf("  [%d] %q → NC #%d %q", r.I, cat.name, *r.Match, ncName)
			} else if r.New != "" {
				var ncID int
				err := DB.QueryRow(`
					INSERT INTO normalizedCategories (normalized_name)
					VALUES ($1)
					ON CONFLICT (normalized_name) DO UPDATE SET normalized_name = EXCLUDED.normalized_name
					RETURNING normalized_id
				`, r.New).Scan(&ncID)
				if err != nil {
					log.Printf("  [%d] %q → ERROR creating NC %q: %v", r.I, cat.name, r.New, err)
					continue
				}
				DB.Exec(`UPDATE categories SET normalized_id = $1 WHERE category_id = $2 AND normalized_id IS NULL`, ncID, cat.id)
				log.Printf("  [%d] %q → NEW NC #%d %q", r.I, cat.name, ncID, r.New)

				existing = append(existing, ncEntry{ncID, r.New})
				ncLookup[ncID] = r.New
				systemChanged = true
			}
		}
	}

	return nil
}

var reObj = regexp.MustCompile(`\{[^{}]*\}`)

type aiResult struct {
	I     int    `json:"i"`
	Match *int   `json:"match"`
	New   string `json:"new"`
}

func parseAIResultsFallback(raw string) []aiResult {
	var results []aiResult
	seen := map[int]bool{}

	for _, objStr := range reObj.FindAllString(raw, -1) {
		var r aiResult
		if json.Unmarshal([]byte(objStr), &r) == nil && !seen[r.I] {
			if r.Match != nil || r.New != "" {
				seen[r.I] = true
				results = append(results, r)
			}
		}
	}

	return results
}

func callOllamaChat(system, user string) (string, error) {
	messages := []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	}

	reqBody, _ := json.Marshal(map[string]interface{}{
		"model":    "gpt-oss:20b",
		"stream":   false,
		"messages": messages,
		"options": map[string]interface{}{
			"temperature": 0,
			"num_ctx":     16384,
			"num_keep":    -1,
		},
	})

	resp, err := http.Post("http://localhost:11434/api/chat",
		"application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("ollama http: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	var chat struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &chat); err != nil {
		return "", fmt.Errorf("ollama unmarshal: %w", err)
	}
	return chat.Message.Content, nil
}
