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

	// Stage 3: keyword match — segment overlap between category and normalized names
	if err := normalizeByKeywords(); err != nil {
		log.Printf("Normalize stage 3 (keywords) error: %v", err)
	}

	// Stage 4: AI match via Ollama for remaining unmatched
	if err := normalizeWithAI(); err != nil {
		log.Printf("Normalize stage 4 (AI) error: %v", err)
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

func extractWords(name string) map[string]bool {
	parts := reWordSplit.Split(strings.ToLower(name), -1)
	words := make(map[string]bool)
	for _, w := range parts {
		w = strings.TrimSpace(w)
		if w == "" || len([]rune(w)) < 4 {
			continue
		}
		words[w] = true
		if strings.Contains(w, "-") {
			words[strings.ReplaceAll(w, "-", "")] = true
		}
	}
	return words
}

func leafPart(name string) string {
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		return strings.TrimSpace(name[idx+1:])
	}
	return name
}

func normalizeByKeywords() error {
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
		return nil
	}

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

	type ncIndex struct {
		id        int
		name      string
		words     map[string]bool
		leafWords map[string]bool
		depth     int
		isParent  bool
	}

	var index []ncIndex
	for _, e := range existing {
		allWords := extractWords(e.name)
		lw := extractWords(leafPart(e.name))
		depth := len(strings.Split(e.name, "/"))
		index = append(index, ncIndex{id: e.id, name: e.name, words: allWords, leafWords: lw, depth: depth})
	}

	// Mark parent categories so keyword matching only targets leaves
	for i := range index {
		prefix := index[i].name + "/"
		for j := range index {
			if i != j && strings.HasPrefix(index[j].name, prefix) {
				index[i].isParent = true
				break
			}
		}
	}

	matched := 0
	for _, c := range unmatched {
		catWords := extractWords(c.name)
		catLeafWords := extractWords(leafPart(c.name))

		bestScore := 0
		bestDepth := 0
		bestID := 0

		for _, nc := range index {
			if nc.isParent {
				continue
			}

			score := 0
			for w := range catWords {
				if nc.words[w] {
					score += 2
					if nc.leafWords[w] {
						score++
					}
				} else {
					for nw := range nc.words {
						if strings.Contains(nw, w) || strings.Contains(w, nw) {
							score++
							if nc.leafWords[nw] {
								score++
							}
							break
						}
					}
				}
			}
			for w := range catLeafWords {
				if nc.leafWords[w] {
					score += 2
				} else {
					for nw := range nc.leafWords {
						if strings.Contains(nw, w) || strings.Contains(w, nw) {
							score++
							break
						}
					}
				}
			}

			if score > bestScore || (score == bestScore && nc.depth > bestDepth) {
				bestScore = score
				bestDepth = nc.depth
				bestID = nc.id
			}
		}

		if bestScore >= 4 {
			DB.Exec(`UPDATE categories SET normalized_id = $1 WHERE category_id = $2 AND normalized_id IS NULL`, bestID, c.id)
			matched++
		}
	}

	if matched > 0 {
		log.Printf("Normalize stage 3 (keywords): matched %d categories", matched)
	}
	return nil
}

func buildTranslatePrompt() string {
	return `Translate electronic component category slugs to Ukrainian names.

INPUT: numbered URL slugs (transliterated Ukrainian, separated by " / " for hierarchy).
OUTPUT: {"results":[{"i":0,"name":"Українська назва"},...]}

Transliteration rules:
- zdnuvach = З'єднувач, kondesatori = Конденсатори, rezistori = Резистори
- svtlododi = Світлодіоди, mkroskhemi = Мікросхеми, zapobzhniki = Запобіжники
- koaksialnrf = Коаксіальні РЧ, signaln = Сигнальні, promislov = Промислові
- dzherela-zvuku = Джерела звуку, akustichn = Акустичні, pzoperetvoryuvach = П'єзоперетворювач
- krugl = Круглі, pererivniki = Переривники, trimach = Тримачі
- shtekern = Штекерні, planki = Планки, gnzda = Гнізда, kabeln = Кабельні
- nakonechniki = Наконечники, zolovan = Ізольовані, nezolovan = Неізольовані
- zatiskn = Затискні, vtulki = Втулки, payaln = Паяльні, shtifti = Штифти
- rastr = Растр, rastrov = Растрові, audo = Аудіо, vdeo = Відео
- Hyphens separate words. "/" separates hierarchy levels.
- If input is already in Ukrainian, keep as-is.
- Unknown/garbage → "Інше"

Examples:
Input: 0: zdnuvach / zdnuvach-audo-vdeo / zdnuvach-jack
Output: {"results":[{"i":0,"name":"З'єднувач/З'єднувач аудіо-відео/З'єднувач Jack"}]}

Input: 0: zapobzhniki--pererivniki / zapobzhniki-5x20mm
Output: {"results":[{"i":0,"name":"Запобіжники-переривники/Запобіжники 5x20мм"}]}

Input: 0: Конденсатори керамічні
Output: {"results":[{"i":0,"name":"Конденсатори керамічні"}]}`
}

func splitSegments(name string) []string {
	var segs []string
	for _, s := range strings.Split(name, "/") {
		s = strings.TrimSpace(s)
		if s != "" {
			segs = append(segs, strings.ToLower(s))
		}
	}
	return segs
}

func matchTranslatedName(name string, existing []ncEntry) *int {
	nameLower := strings.ToLower(strings.TrimSpace(name))
	if nameLower == "" || nameLower == "інше" {
		return nil
	}

	// 1. Exact full match
	for _, e := range existing {
		if strings.ToLower(e.name) == nameLower {
			return &e.id
		}
	}

	nameSegs := splitSegments(name)
	nameLeaf := nameSegs[len(nameSegs)-1]

	// 2. Exact leaf match
	for _, e := range existing {
		eSegs := splitSegments(e.name)
		eLeaf := eSegs[len(eSegs)-1]
		if eLeaf == nameLeaf {
			return &e.id
		}
	}

	// 3. Leaf contains/contained-by (handles "LiFePo4 акумулятори" vs "LiFePo4")
	// Skip very short leaves (< 4 chars) to avoid false matches like "інше"
	bestID := (*int)(nil)
	bestLen := 0
	for _, e := range existing {
		eSegs := splitSegments(e.name)
		eLeaf := eSegs[len(eSegs)-1]
		if len([]rune(eLeaf)) < 4 || len([]rune(nameLeaf)) < 4 {
			continue
		}
		if strings.Contains(nameLeaf, eLeaf) || strings.Contains(eLeaf, nameLeaf) {
			if len(eLeaf) > bestLen {
				bestLen = len(eLeaf)
				id := e.id
				bestID = &id
			}
		}
	}
	if bestID != nil {
		return bestID
	}

	// 4. Any segment of input matches any leaf of existing (exact only, skip short)
	for _, seg := range nameSegs {
		if len([]rune(seg)) < 4 {
			continue
		}
		for _, e := range existing {
			eSegs := splitSegments(e.name)
			eLeaf := eSegs[len(eSegs)-1]
			if seg == eLeaf {
				return &e.id
			}
		}
	}

	return nil
}

type translateResult struct {
	I    int    `json:"i"`
	Name string `json:"name"`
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
	log.Printf("Normalize stage 3 (AI): %d categories to translate & match", len(unmatched))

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

	systemPrompt := buildTranslatePrompt()

	matched, created := 0, 0
	const batchSize = 10
	for i := 0; i < len(unmatched); i += batchSize {
		end := i + batchSize
		if end > len(unmatched) {
			end = len(unmatched)
		}
		batch := unmatched[i:end]

		var userMsg strings.Builder
		for j, c := range batch {
			fmt.Fprintf(&userMsg, "%d: %s\n", j, c.name)
		}

		log.Printf("── AI batch %d-%d/%d ──", i+1, end, len(unmatched))

		response, err := callOllamaChat(systemPrompt, userMsg.String())
		if err != nil {
			log.Printf("AI error: %v", err)
			continue
		}

		cleaned := extractJSONArray(response)

		var results []translateResult
		if err := json.Unmarshal([]byte(cleaned), &results); err != nil {
			// Fallback: try regex extraction
			for _, objStr := range reObj.FindAllString(cleaned, -1) {
				var r translateResult
				if json.Unmarshal([]byte(objStr), &r) == nil && r.Name != "" {
					results = append(results, r)
				}
			}
			if len(results) == 0 {
				log.Printf("  parse error: %v (%.200s)", err, response)
				continue
			}
		}

		for _, r := range results {
			if r.I < 0 || r.I >= len(batch) || r.Name == "" {
				continue
			}
			cat := batch[r.I]

			if ncID := matchTranslatedName(r.Name, existing); ncID != nil {
				DB.Exec(`UPDATE categories SET normalized_id = $1 WHERE category_id = $2 AND normalized_id IS NULL`, *ncID, cat.id)
				log.Printf("  [%d] %q → %q → NC #%d", r.I, cat.name, r.Name, *ncID)
				matched++
			} else {
				var ncID int
				err := DB.QueryRow(`
					INSERT INTO normalizedCategories (normalized_name)
					VALUES ($1)
					ON CONFLICT (normalized_name) DO UPDATE SET normalized_name = EXCLUDED.normalized_name
					RETURNING normalized_id
				`, r.Name).Scan(&ncID)
				if err != nil {
					log.Printf("  [%d] %q → ERROR creating %q: %v", r.I, cat.name, r.Name, err)
					continue
				}
				DB.Exec(`UPDATE categories SET normalized_id = $1 WHERE category_id = $2 AND normalized_id IS NULL`, ncID, cat.id)
				log.Printf("  [%d] %q → %q → NEW NC #%d", r.I, cat.name, r.Name, ncID)
				existing = append(existing, ncEntry{ncID, r.Name})
				created++
			}
		}
	}

	log.Printf("Normalize stage 3 (AI): matched %d to existing, created %d new", matched, created)
	return nil
}

func extractJSONArray(raw string) string {
	// Strip think blocks (closed and unclosed) to get the "answer" part
	stripped := reThinkBlock.ReplaceAllString(raw, "")
	stripped = reUnclosedThink.ReplaceAllString(stripped, "")
	stripped = strings.TrimSpace(stripped)

	// Try the stripped version first; if empty, search the full text
	candidates := []string{stripped, raw}
	for _, s := range candidates {
		if s == "" {
			continue
		}

		// Check if it's a wrapper object like {"results":[...]}
		var wrapper map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(s)), &wrapper) == nil {
			for _, key := range []string{"results", "result", "data", "output"} {
				if v, ok := wrapper[key]; ok && len(v) > 0 && v[0] == '[' {
					return string(v)
				}
			}
			if len(wrapper) == 1 {
				for _, v := range wrapper {
					if len(v) > 0 && v[0] == '[' {
						return string(v)
					}
				}
			}
		}

		// Already a valid array
		trimmed := strings.TrimSpace(s)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			if endIdx := strings.LastIndex(trimmed, "]"); endIdx >= 0 {
				return trimmed[:endIdx+1]
			}
		}

		// Find the last complete [...] in the text
		lastClose := strings.LastIndex(s, "]")
		if lastClose < 0 {
			continue
		}
		depth := 0
		for i := lastClose; i >= 0; i-- {
			if s[i] == ']' {
				depth++
			} else if s[i] == '[' {
				depth--
				if depth == 0 {
					candidate := s[i : lastClose+1]
					var test []json.RawMessage
					if json.Unmarshal([]byte(candidate), &test) == nil {
						return candidate
					}
				}
			}
		}
	}
	return stripped
}

var reObj = regexp.MustCompile(`\{[^{}]*\}`)
var reWordSplit = regexp.MustCompile(`[\s/,;()]+`)


var reThinkBlock = regexp.MustCompile(`(?s)<think>.*?</think>`)
var reUnclosedThink = regexp.MustCompile(`(?s)<think>.*`)

func callOllamaChat(system, user string) (string, error) {
	messages := []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	}

	reqBody, _ := json.Marshal(map[string]interface{}{
		"model":    "qwen:32b",
		"stream":   false,
		"format": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"results": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"i":    map[string]string{"type": "integer"},
							"name": map[string]string{"type": "string"},
						},
						"required": []string{"i", "name"},
					},
				},
			},
			"required": []string{"results"},
		},
		"messages": messages,
		"options": map[string]interface{}{
			"temperature": 0,
			"num_ctx":     4096,
			"num_predict": 2048,
		},
	})

	resp, err := http.Post("http://localhost:11434/api/chat",
		"application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("ollama http: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var chat struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &chat); err != nil {
		return "", fmt.Errorf("ollama unmarshal: %w (raw: %.200s)", err, string(raw))
	}
	if chat.Error != "" {
		return "", fmt.Errorf("ollama error: %s", chat.Error)
	}

	return chat.Message.Content, nil
}
