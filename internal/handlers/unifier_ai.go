package handlers

import (
	"ICFinder/db"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const matchModel = "gpt-oss:20b"

func ollamaChat(model, system, user string) (string, error) {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	req := struct {
		Model    string `json:"model"`
		Messages []msg  `json:"messages"`
		Format   string `json:"format"`
		Stream   bool   `json:"stream"`
	}{
		Model: model,
		Messages: []msg{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Format: "json",
		Stream: false,
	}

	body, _ := json.Marshal(req)
	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Post("http://localhost:11434/api/chat", "application/json", bytes.NewBuffer(body))
	if err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	if resp.StatusCode != 200 {
		preview := string(respBody)
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, preview)
	}

	var chatResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	return chatResp.Message.Content, nil
}

func testOllama() error {
	_, err := ollamaChat(matchModel, "Reply with {\"ok\":true}", "test")
	if err != nil {
		return fmt.Errorf("ollama test failed (is %s pulled?): %w", matchModel, err)
	}
	return nil
}

func formatProduct(p unifyProd) string {
	parts := []string{fmt.Sprintf("[%d] \"%s\" (shop:%d)", p.id, p.name, p.shopID)}
	for _, key := range []string{"Виробник", "Тип корпусу", "Корпус", "Назва", "Короткий опис"} {
		if v, ok := p.specs[key]; ok && v != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", key, v))
		}
	}
	return strings.Join(parts, " | ")
}

// Phase 2: AI picks the right match when multiple candidates exist
func aiDisambiguate(sse *sseWriter, matches []ambiguousMatch) (UnifierStats, error) {
	var stats UnifierStats

	if err := testOllama(); err != nil {
		return stats, err
	}

	const sysPrompt = `You match electronic components. Given a target product and candidates, decide which candidate (if any) is the SAME component.
Same part number = same component. Suffixes like -REEL7, -TR, -ARM are packaging variants, still the same part.
Different part numbers (e.g. AD8313 vs AD8318) are DIFFERENT components.

Return JSON: {"match_id": <candidate_id>} or {"match_id": null} if none match confidently.`

	for i, m := range matches {
		sse.log(fmt.Sprintf("Phase 2: [%d/%d] %q vs %d candidates…", i+1, len(matches), m.product.name, len(m.candidates)))

		var sb strings.Builder
		sb.WriteString("Target: ")
		sb.WriteString(formatProduct(m.product))
		sb.WriteString("\n\nCandidates:\n")
		for _, c := range m.candidates {
			sb.WriteString("- ")
			sb.WriteString(formatProduct(c))
			sb.WriteString("\n")
		}

		raw, err := ollamaChat(matchModel, sysPrompt, sb.String())
		if err != nil {
			sse.log(fmt.Sprintf("Phase 2: [%d/%d] error: %v", i+1, len(matches), err))
			continue
		}

		var result struct {
			MatchID *int `json:"match_id"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			sse.log(fmt.Sprintf("Phase 2: [%d/%d] parse error: %v", i+1, len(matches), err))
			continue
		}

		if result.MatchID == nil {
			sse.log(fmt.Sprintf("Phase 2: [%d/%d] no match", i+1, len(matches)))
			continue
		}

		// Find the matched candidate
		var winner *unifyProd
		for j := range m.candidates {
			if m.candidates[j].id == *result.MatchID {
				winner = &m.candidates[j]
				break
			}
		}
		if winner == nil {
			continue
		}

		sse.log(fmt.Sprintf("Phase 2: [%d/%d] matched → %q", i+1, len(matches), winner.name))
		group := []unifyProd{m.product, *winner}
		_, mapped := createUnifiedGroup(bestName(group), group)
		stats.GroupsCreated++
		stats.ProductsMapped += mapped
	}

	sse.log(fmt.Sprintf("Phase 2 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
	return stats, nil
}

// Phase 4: AI batch matching for remaining unmatched products
func aiMatchRemaining(sse *sseWriter) (UnifierStats, error) {
	var stats UnifierStats

	if err := testOllama(); err != nil {
		return stats, err
	}

	// Find categories with unmatched products from 2+ shops
	rows, err := db.DB.Query(`
		SELECT c.normalized_id
		FROM products p
		JOIN categories c ON c.category_id = p.category_id
		WHERE p.unified_id IS NULL AND c.normalized_id IS NOT NULL AND c.normalized_id > 0
		GROUP BY c.normalized_id
		HAVING COUNT(DISTINCT c.shop_id) > 1
	`)
	if err != nil {
		return stats, err
	}
	var catIDs []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err == nil {
			catIDs = append(catIDs, id)
		}
	}
	rows.Close()

	if len(catIDs) == 0 {
		sse.log("Phase 4: no categories with cross-shop unmatched products")
		return stats, nil
	}
	sse.log(fmt.Sprintf("Phase 4: %d categories to process", len(catIDs)))

	const sysPrompt = `You match electronic components across two shops. Given product lists from Shop A and Shop B in the same category, find pairs that are the SAME component.
Same part number = same component. Packaging suffixes (-REEL7, -TR, -ARM) don't matter.
Different part numbers = different components. Don't match by description similarity alone.

Return JSON: {"pairs": [{"a": <shop_a_id>, "b": <shop_b_id>}, ...]}
Only include confident matches. Empty array if no matches found.`

	const maxPerShop = 25

	for ci, catID := range catIDs {
		// Load products for this category, grouped by shop
		catRows, err := db.DB.Query(`
			SELECT p.product_id, p.product_name, c.shop_id, COALESCE(c.normalized_id,0), p.raw_specs
			FROM products p
			JOIN categories c ON c.category_id = p.category_id
			WHERE p.unified_id IS NULL AND c.normalized_id = $1
			ORDER BY p.product_id
		`, catID)
		if err != nil {
			continue
		}

		byShop := map[int][]unifyProd{}
		for catRows.Next() {
			var p unifyProd
			var rawSpecs []byte
			if err := catRows.Scan(&p.id, &p.name, &p.shopID, &p.normID, &rawSpecs); err != nil {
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
			byShop[p.shopID] = append(byShop[p.shopID], p)
		}
		catRows.Close()

		if len(byShop) < 2 {
			continue
		}

		// Get two shop IDs
		shopIDs := make([]int, 0, len(byShop))
		for sid := range byShop {
			shopIDs = append(shopIDs, sid)
		}
		shopA := shopIDs[0]
		shopB := shopIDs[1]
		prodsA := byShop[shopA]
		prodsB := byShop[shopB]

		// Process in batches
		for offA := 0; offA < len(prodsA); offA += maxPerShop {
			endA := offA + maxPerShop
			if endA > len(prodsA) {
				endA = len(prodsA)
			}
			batchA := prodsA[offA:endA]

			for offB := 0; offB < len(prodsB); offB += maxPerShop {
				endB := offB + maxPerShop
				if endB > len(prodsB) {
					endB = len(prodsB)
				}
				batchB := prodsB[offB:endB]

				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("Shop A (id:%d):\n", shopA))
				for _, p := range batchA {
					sb.WriteString("- ")
					sb.WriteString(formatProduct(p))
					sb.WriteString("\n")
				}
				sb.WriteString(fmt.Sprintf("\nShop B (id:%d):\n", shopB))
				for _, p := range batchB {
					sb.WriteString("- ")
					sb.WriteString(formatProduct(p))
					sb.WriteString("\n")
				}

				raw, err := ollamaChat(matchModel, sysPrompt, sb.String())
				if err != nil {
					log.Printf("AI match error for cat %d: %v", catID, err)
					continue
				}

				var result struct {
					Pairs []struct {
						A int `json:"a"`
						B int `json:"b"`
					} `json:"pairs"`
				}
				if err := json.Unmarshal([]byte(raw), &result); err != nil {
					log.Printf("AI match parse error: %v", err)
					continue
				}

				// Build lookup for quick validation
				aSet := map[int]*unifyProd{}
				for i := range batchA {
					aSet[batchA[i].id] = &batchA[i]
				}
				bSet := map[int]*unifyProd{}
				for i := range batchB {
					bSet[batchB[i].id] = &batchB[i]
				}

				for _, pair := range result.Pairs {
					pa, okA := aSet[pair.A]
					pb, okB := bSet[pair.B]
					if !okA || !okB {
						continue
					}

					// Verify not already matched
					var existingA, existingB int
					db.DB.QueryRow(`SELECT COALESCE(unified_id, 0) FROM products WHERE product_id = $1`, pa.id).Scan(&existingA)
					db.DB.QueryRow(`SELECT COALESCE(unified_id, 0) FROM products WHERE product_id = $1`, pb.id).Scan(&existingB)
					if existingA != 0 || existingB != 0 {
						continue
					}

					group := []unifyProd{*pa, *pb}
					_, mapped := createUnifiedGroup(bestName(group), group)
					stats.GroupsCreated++
					stats.ProductsMapped += mapped
				}
			}
		}

		if (ci+1)%10 == 0 || ci+1 == len(catIDs) {
			sse.log(fmt.Sprintf("Phase 4: %d/%d categories, %d groups so far", ci+1, len(catIDs), stats.GroupsCreated))
		}
	}

	sse.log(fmt.Sprintf("Phase 4 done: %d groups, %d products", stats.GroupsCreated, stats.ProductsMapped))
	return stats, nil
}
