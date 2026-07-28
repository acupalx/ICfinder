package handlers

import (
	"ICFinder/db"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
)

const (
	trigramSimilarityThreshold   = 0.2
	vectorDistanceThreshold      = 0.3
	minResultsBeforeVectorSearch = 5
	maxSearchResults             = 100
	vectorWeight                 = 0.5
	trigramWeight                = 0.5
)

var synonyms = map[string]string{}
var stopWords = map[string]bool{}

type Product struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	Img      string   `json:"img"`
	PriceMin *float64 `json:"priceMin"`
	PriceMax *float64 `json:"priceMax"`
}

type Variant struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	Img      string   `json:"img"`
	OldPrice *float64 `json:"oldprice"`
	NewPrice *float64 `json:"newprice"`
	InStock  bool     `json:"inStock"`
	ShopName string   `json:"shopName"`
	ShopIcon string   `json:"shopicon"`
}

type OllamaEmbedRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

type OllamaEmbedResponse struct {
	Embedding []float64 `json:"embedding"`
}

func getQueryEmbedding(query string) ([]float64, error) {
	reqBody, err := json.Marshal(OllamaEmbedRequest{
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

	var embedResp OllamaEmbedResponse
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

func preProcessQuery(q string) string {
	q = strings.ToLower(q)
	for k, v := range synonyms {
		if strings.Contains(q, k) {
			q = strings.ReplaceAll(q, k, v)
		}
	}
	return q
}

func cleanStopWords(q string) string {
	words := strings.Fields(strings.ToLower(q))
	var clean []string
	for _, w := range words {
		if !stopWords[w] {
			clean = append(clean, w)
		}
	}
	return strings.Join(clean, " ")
}

func SearchHandler(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	shopsQ := c.Query("shops")

	if query == "" {
		c.JSON(http.StatusOK, gin.H{"products": []Product{}})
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

func doSearch(query string, selectedShops []string) ([]Product, error) {
	enrichedQuery := preProcessQuery(query)
	cleanQuery := cleanStopWords(enrichedQuery)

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

	products := []Product{}
	for rows.Next() {
		var p Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax); err != nil {
			log.Println("Scan error:", err)
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}

	// Vector search fallback: if trigram returned too few results, use embeddings
	if len(products) < minResultsBeforeVectorSearch {
		vectorProducts, err := vectorSearch(cleanQuery, selectedShops, products)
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

func vectorSearch(query string, selectedShops []string, _ []Product) ([]Product, error) {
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

	var products []Product
	for rows.Next() {
		var p Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax); err != nil {
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}
	return products, nil
}
