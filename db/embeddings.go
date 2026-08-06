package db

import (
	"ICFinder/db/llm"
	"fmt"
	"log"
	"strconv"
	"strings"
)

func floatArrayToStrings(arr []float64) []string {
	result := make([]string, len(arr))
	for i, v := range arr {
		result[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return result
}

func GenerateEmbeddings() error {
	log.Println("Starting embedding generation...")

	const minNameLen = 20

	rows, err := DB.Query("SELECT unified_id, unified_name FROM unified_products WHERE embedding IS NULL AND LENGTH(unified_name) >= $1", minNameLen)
	if err != nil {
		return fmt.Errorf("query products: %w", err)
	}
	defer rows.Close()

	type Product struct {
		ID   int
		Name string
	}
	var products []Product
	for rows.Next() {
		var p Product
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			continue
		}
		products = append(products, p)
	}

	log.Printf("Found %d products needing embeddings", len(products))
	if len(products) == 0 {
		return nil
	}

	_, err = llm.LLM.Embed([]string{products[0].Name})
	if err != nil {
		return fmt.Errorf("embedding test failed: %w", err)
	}

	const batchSize = 200
	count := 0
	errors := 0

	for i := 0; i < len(products); i += batchSize {
		end := i + batchSize
		if end > len(products) {
			end = len(products)
		}

		batch := products[i:end]
		names := make([]string, len(batch))
		for j, p := range batch {
			names[j] = p.Name
		}

		embeddings, err := llm.LLM.Embed(names)
		if err != nil {
			log.Printf("Batch %d-%d failed: %v", i, end, err)
			errors += len(batch)
			continue
		}

		if len(embeddings) != len(batch) {
			log.Printf("Batch %d-%d: got %d embeddings for %d items", i, end, len(embeddings), len(batch))
		}

		n := len(batch)
		if len(embeddings) < n {
			n = len(embeddings)
		}

		var sb strings.Builder
		sb.WriteString("UPDATE unified_products SET embedding = v.emb::vector FROM (VALUES ")
		args := make([]interface{}, 0, n*2)
		for j := 0; j < n; j++ {
			if j > 0 {
				sb.WriteString(",")
			}
			sb.WriteString(fmt.Sprintf("($%d::int, $%d::text)", j*2+1, j*2+2))
			strVector := fmt.Sprintf("[%s]", strings.Join(floatArrayToStrings(embeddings[j]), ","))
			args = append(args, batch[j].ID, strVector)
		}
		sb.WriteString(") AS v(id, emb) WHERE unified_products.unified_id = v.id")

		_, err = DB.Exec(sb.String(), args...)
		if err != nil {
			log.Printf("Batch update %d-%d failed: %v", i, end, err)
			errors += n
		} else {
			count += n
		}

		if (i+len(batch))%2000 < batchSize || (i+len(batch)) == len(products) {
			log.Printf("Embeddings: %d/%d done (%d errors)", count, len(products), errors)
		}
	}

	log.Printf("Embedding generation complete: %d successful, %d errors", count, errors)
	return nil
}
