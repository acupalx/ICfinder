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
	trigramSimilarityThreshold   = 0.2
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

	_, _ = db.DB.Exec(fmt.Sprintf("SET pg_trgm.similarity_threshold = %f", trigramSimilarityThreshold))

	baseSelect := `
		SELECT
			MIN(p.product_id) AS id,
			COALESCE(up.unified_name, p.product_name) AS name,
			(array_agg(p.product_img ORDER BY p.product_id) FILTER (WHERE p.product_img IS NOT NULL))[1] AS img,
			MIN(p.product_price::NUMERIC) AS min_price,
			MAX(p.product_price::NUMERIC) AS max_price
		FROM products p
		LEFT JOIN unified_products up ON up.unified_id = p.unified_id
		JOIN categories c ON c.category_id = p.category_id`

	var whereClauses []string
	var args []any
	argID := 1

	whereClauses = append(whereClauses, fmt.Sprintf(
		"(p.product_name ILIKE $%d OR p.product_name %% $%d)", argID, argID+1))
	args = append(args, "%"+cleanQuery+"%", cleanQuery)
	argID += 2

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
		%s%s
		WHERE %s%s
		GROUP BY COALESCE(p.unified_id, -p.product_id), COALESCE(up.unified_name, p.product_name)
		ORDER BY MAX(similarity(p.product_name, $2)) DESC
		LIMIT %d`, baseSelect, shopJoin, strings.Join(whereClauses, " AND "), shopWhere, maxSearchResults)

	rows, err := db.DB.Query(finalSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products := []handlers.Product{}
	for rows.Next() {
		var p handlers.Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax); err != nil {
			log.Println("Scan error:", err)
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}

	if len(products) < minResultsBeforeVectorSearch {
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
			MIN(p.product_price::NUMERIC) AS min_price,
			MAX(p.product_price::NUMERIC) AS max_price
		FROM unified_products up
		JOIN products p ON p.unified_id = up.unified_id
		JOIN categories c ON c.category_id = p.category_id
		JOIN shops s ON s.shop_id = c.shop_id
		WHERE up.embedding IS NOT NULL
		  AND (up.embedding <=> $1::vector) < $2
		  %s
		GROUP BY up.unified_id, up.unified_name
		ORDER BY up.embedding <=> $1::vector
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
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax); err != nil {
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}
	return products, nil
}
