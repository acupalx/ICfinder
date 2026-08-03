package db

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
)

type OllamaBatchEmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type OllamaBatchEmbedResponse struct {
	Embeddings [][]float64 `json:"embeddings"`
}

func getBatchEmbeddings(texts []string) ([][]float64, error) {
	reqBody, err := json.Marshal(OllamaBatchEmbedRequest{
		Model: "nomic-embed-text",
		Input: texts,
	})
	if err != nil {
		return nil, err
	}

	resp, err := http.Post(
		"http://localhost:11434/api/embed",
		"application/json",
		bytes.NewBuffer(reqBody),
	)
	if err != nil {
		return nil, fmt.Errorf("ollama request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != 200 {
		preview := string(body)
		if len(preview) > 300 {
			preview = preview[:300]
		}
		return nil, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, preview)
	}

	var embedResp OllamaBatchEmbedResponse
	if err := json.Unmarshal(body, &embedResp); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	if len(embedResp.Embeddings) == 0 {
		return nil, fmt.Errorf("ollama returned 0 embeddings for %d inputs", len(texts))
	}

	return embedResp.Embeddings, nil
}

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

	_, err = getBatchEmbeddings([]string{products[0].Name})
	if err != nil {
		return fmt.Errorf("ollama test failed (is it running? is nomic-embed-text pulled?): %w", err)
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

		embeddings, err := getBatchEmbeddings(names)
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
