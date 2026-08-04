package search

import (
	"ICFinder/db"
	"ICFinder/internal/handlers"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	vectorDistanceThreshold      = 0.3
	minResultsBeforeVectorSearch = 5
	maxSearchResults             = 100
)

type ollamaEmbedRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

type ollamaEmbedResponse struct {
	Embedding []float64 `json:"embedding"`
}

func getQueryEmbedding(query string) ([]float64, error) {
	reqBody, err := json.Marshal(ollamaEmbedRequest{
		Model:  "nomic-embed-text",
		Prompt: query,
	})
	if err != nil {
		return nil, err
	}

	resp, err := http.Post(
		"http://localhost:11434/api/embeddings",
		"application/json",
		bytes.NewBuffer(reqBody),
	)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var embedResp ollamaEmbedResponse
	if err := json.Unmarshal(body, &embedResp); err != nil {
		return nil, err
	}

	return embedResp.Embedding, nil
}

func floatArrayToStrings(arr []float64) []string {
	result := make([]string, len(arr))
	for i, v := range arr {
		result[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return result
}

func Handler(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	shopsQ := c.Query("shops")

	if query == "" {
		c.JSON(http.StatusOK, gin.H{"products": []handlers.Product{}})
		return
	}

	var selectedShops []string
	if shopsQ != "" {
		for _, s := range strings.Split(shopsQ, ",") {
			if s = strings.TrimSpace(s); s != "" {
				selectedShops = append(selectedShops, s)
			}
		}
	}

	products, err := doSearch(query, selectedShops)
	if err != nil {
		log.Println("SearchHandler error:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"products": products})
}

func doSearch(query string, selectedShops []string) ([]handlers.Product, error) {
	cleanQuery := strings.ToLower(query)

	words := strings.Fields(cleanQuery)
	if len(words) == 0 {
		return nil, nil
	}

	var args []any
	argID := 1

	// Full query as one ILIKE pattern
	fullLikeParam := fmt.Sprintf("$%d", argID)
	args = append(args, "%"+cleanQuery+"%")
	argID++

	exactParam := fmt.Sprintf("$%d", argID)
	args = append(args, cleanQuery)
	argID++

	// Per-word ILIKE conditions
	var wordLikes []string
	var wordCountParts []string
	for _, w := range words {
		param := fmt.Sprintf("$%d", argID)
		args = append(args, "%"+w+"%")
		wordLikes = append(wordLikes, fmt.Sprintf("p.product_name ILIKE %s", param))
		wordCountParts = append(wordCountParts, fmt.Sprintf("CASE WHEN p.product_name ILIKE %s THEN 1 ELSE 0 END", param))
		argID++
	}
	wordWhere := strings.Join(wordLikes, " OR ")
	wordMatchCount := strings.Join(wordCountParts, " + ")

	shopJoin := ""
	shopWhere := ""
	if len(selectedShops) > 0 {
		placeholders := make([]string, len(selectedShops))
		for i, shop := range selectedShops {
			placeholders[i] = fmt.Sprintf("$%d", argID)
			args = append(args, shop)
			argID++
		}
		shopJoin = " JOIN shops s ON s.shop_id = c.shop_id"
		shopWhere = fmt.Sprintf(" AND s.shop_name IN (%s)", strings.Join(placeholders, ","))
	}

	finalSQL := fmt.Sprintf(`
		SELECT
			MIN(p.product_id) AS id,
			MIN(COALESCE(up.unified_name, p.product_name)) AS name,
			(array_agg(p.product_img ORDER BY p.product_id) FILTER (WHERE p.product_img IS NOT NULL))[1] AS img,
			MIN(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS min_price,
			MAX(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS max_price,
			COALESCE(BOOL_OR(p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0), false) AS any_in_stock
		FROM products p
		LEFT JOIN unified_products up ON up.unified_id = p.unified_id
		JOIN categories c ON c.category_id = p.category_id
		%s
		WHERE (%s)%s
		GROUP BY UPPER(COALESCE(up.unified_name, p.product_name))
		ORDER BY
			MAX(CASE WHEN p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0 THEN 1 ELSE 0 END) DESC,
			CASE
				WHEN UPPER(MIN(COALESCE(up.unified_name, p.product_name))) = UPPER(%s) THEN 0
				WHEN UPPER(MIN(COALESCE(up.unified_name, p.product_name))) LIKE UPPER(%s) THEN 1
				ELSE 2
			END,
			MAX(%s) DESC,
			COUNT(*) DESC
		LIMIT %d`,
		shopJoin, wordWhere, shopWhere,
		exactParam, fullLikeParam, wordMatchCount, maxSearchResults)

	rows, err := db.DB.Query(finalSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products := []handlers.Product{}
	for rows.Next() {
		var p handlers.Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax, &p.InStock); err != nil {
			log.Println("Scan error:", err)
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}

	if len(products) < minResultsBeforeVectorSearch && (len(words) > 1 || len(cleanQuery) >= 20) {
		vectorProducts, err := vectorSearch(cleanQuery, selectedShops)
		if err != nil {
			log.Printf("Vector search fallback error: %v", err)
		} else if len(vectorProducts) > 0 {
			seen := map[string]bool{}
			for _, p := range products {
				seen[strings.ToUpper(p.Name)] = true
			}
			for _, vp := range vectorProducts {
				if !seen[strings.ToUpper(vp.Name)] {
					products = append(products, vp)
					seen[strings.ToUpper(vp.Name)] = true
				}
			}
		}
	}

	return products, nil
}

func vectorSearch(query string, selectedShops []string) ([]handlers.Product, error) {
	embedding, err := getQueryEmbedding(query)
	if err != nil {
		return nil, fmt.Errorf("get query embedding: %w", err)
	}
	if len(embedding) == 0 {
		return nil, nil
	}

	vecStr := fmt.Sprintf("[%s]", strings.Join(floatArrayToStrings(embedding), ","))

	shopFilter := ""
	var args []any
	args = append(args, vecStr, vectorDistanceThreshold)

	if len(selectedShops) > 0 {
		placeholders := make([]string, len(selectedShops))
		for i, shop := range selectedShops {
			placeholders[i] = fmt.Sprintf("$%d", i+3)
			args = append(args, shop)
		}
		shopFilter = fmt.Sprintf("AND s.shop_name IN (%s)", strings.Join(placeholders, ","))
	}

	vecSQL := fmt.Sprintf(`
		SELECT
			MIN(p.product_id) AS id,
			up.unified_name AS name,
			(array_agg(p.product_img ORDER BY p.product_id) FILTER (WHERE p.product_img IS NOT NULL))[1] AS img,
			MIN(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS min_price,
			MAX(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS max_price,
			COALESCE(BOOL_OR(p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0), false) AS any_in_stock
		FROM unified_products up
		JOIN products p ON p.unified_id = up.unified_id
		JOIN categories c ON c.category_id = p.category_id
		JOIN shops s ON s.shop_id = c.shop_id
		WHERE up.embedding IS NOT NULL
		  AND (up.embedding <=> $1::vector) < $2
		  %s
		GROUP BY up.unified_id, up.unified_name
		ORDER BY
			MAX(CASE WHEN p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0 THEN 1 ELSE 0 END) DESC,
			up.embedding <=> $1::vector
		LIMIT %d
	`, shopFilter, maxSearchResults)

	rows, err := db.DB.Query(vecSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var products []handlers.Product
	for rows.Next() {
		var p handlers.Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax, &p.InStock); err != nil {
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}
	return products, nil
}
