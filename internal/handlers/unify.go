package handlers

import (
	"ICFinder/db"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// ============================================================================
// TYPES
// ============================================================================

type UnifiedGroup struct {
	ID           int            `json:"id"`
	Name         string         `json:"name"`
	Manufacturer string         `json:"manufacturer"`
	PartFamily   string         `json:"part_family"`
	Package      string         `json:"package"`
	Products     []UnifyProduct `json:"products"`
}

type UnifyProduct struct {
	ProductID    int    `json:"product_id"`
	ProductName  string `json:"product_name"`
	Manufacturer string `json:"manufacturer"`
	PartFamily   string `json:"part_family"`
	Package      string `json:"package"`
	ShopName     string `json:"shop_name"`
	ShopIcon     string `json:"shop_icon"`
	Price        string `json:"price"`
	Img          string `json:"img"`
}

type SimilarGroup struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Manufacturer string  `json:"manufacturer"`
	PartFamily   string  `json:"part_family"`
	Package      string  `json:"package"`
	Score        float64 `json:"score"`
	ProductCount int     `json:"product_count"`
}

type SimilarProduct struct {
	ProductID    int     `json:"product_id"`
	ProductName  string  `json:"product_name"`
	Manufacturer string  `json:"manufacturer"`
	PartFamily   string  `json:"part_family"`
	Package      string  `json:"package"`
	ShopName     string  `json:"shop_name"`
	ShopIcon     string  `json:"shop_icon"`
	Price        string  `json:"price"`
	Img          string  `json:"img"`
	Score        float64 `json:"score"`
}

// ============================================================================
// GET /api/unify/group/:id
// ============================================================================

func GetUnifyGroupByIDHandler(c *gin.Context) {
	unifiedID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	g := fetchGroupByID(unifiedID)
	if g == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "group not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"group": g})
}

// ============================================================================
// GET /api/unify/groups?page=N
// ============================================================================

func GetUnifyGroupsHandler(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}

	const limit = 20
	offset := (page - 1) * limit

	rows, err := db.DB.Query(`
		SELECT
			up.unified_id,
			up.unified_name,
			COALESCE(ups.manufacturer,  ''),
			COALESCE(ups.part_family,   ''),
			COALESCE(ups.package,       '')
		FROM unified_products up
		LEFT JOIN unified_product_specs ups ON ups.unified_id = up.unified_id
		WHERE up.unified_status = false
		ORDER BY up.unified_id DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		log.Println("GetUnifyGroupsHandler:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error"})
		return
	}
	defer rows.Close()

	var groups []UnifiedGroup
	for rows.Next() {
		var g UnifiedGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.Manufacturer, &g.PartFamily, &g.Package); err != nil {
			continue
		}
		g.Products = fetchGroupProducts(g.ID)
		groups = append(groups, g)
	}
	if groups == nil {
		groups = []UnifiedGroup{}
	}

	var total int
	db.DB.QueryRow(`SELECT COUNT(*) FROM unified_products WHERE unified_status = false`).Scan(&total)

	c.JSON(http.StatusOK, gin.H{
		"groups": groups,
		"total":  total,
		"page":   page,
		"limit":  limit,
	})
}

// ============================================================================
// GET /api/unify/similar/:id
// ============================================================================

func GetSimilarForGroupHandler(c *gin.Context) {
	unifiedID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	var manufacturer, partFamily, pkg string
	err = db.DB.QueryRow(`
		SELECT up.unified_name, COALESCE(ups.manufacturer,''), COALESCE(ups.part_family,''), COALESCE(ups.package,'')
		FROM unified_products up
		LEFT JOIN unified_product_specs ups ON ups.unified_id = up.unified_id
		WHERE up.unified_id = $1
	`, unifiedID).Scan(new(string), &manufacturer, &partFamily, &pkg)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "group not found"})
		return
	}

	similarGroups := fetchSimilarGroups(unifiedID, partFamily, manufacturer, pkg)
	excludedShopIDs := fetchGroupShopIDs(unifiedID)
	similarProducts := fetchSimilarProducts(unifiedID, partFamily, manufacturer, pkg, excludedShopIDs)

	c.JSON(http.StatusOK, gin.H{
		"similar_groups":   similarGroups,
		"similar_products": similarProducts,
	})
}

// ============================================================================
// POST /api/unify/approve/:id
// ============================================================================

func ApproveGroupHandler(c *gin.Context) {
	unifiedID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	_, err = db.DB.Exec(
		`UPDATE unified_products SET unified_status = true WHERE unified_id = $1`,
		unifiedID,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ============================================================================
// POST /api/unify/add-product
// Body: { unified_id: int, product_id: int }
// ============================================================================

func AddProductToGroupHandler(c *gin.Context) {
	var body struct {
		UnifiedID int `json:"unified_id"`
		ProductID int `json:"product_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}

	_, err := db.DB.Exec(`
		UPDATE products SET unified_id = $1 WHERE product_id = $2
	`, body.UnifiedID, body.ProductID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error"})
		return
	}

	if err := recalcGroupName(body.UnifiedID); err != nil {
		log.Println("recalcGroupName:", err)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "group": fetchGroupByID(body.UnifiedID)})
}

// ============================================================================
// POST /api/unify/merge
// Body: { target_id: int, source_id: int }
// ============================================================================

func MergeGroupsHandler(c *gin.Context) {
	var body struct {
		TargetID int `json:"target_id"`
		SourceID int `json:"source_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}

	_, err := db.DB.Exec(
		`UPDATE products SET unified_id = $1 WHERE unified_id = $2`,
		body.TargetID, body.SourceID,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error moving products"})
		return
	}

	_, err = db.DB.Exec(
		`DELETE FROM unified_products WHERE unified_id = $1`,
		body.SourceID,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error deleting source"})
		return
	}

	if err := recalcGroupName(body.TargetID); err != nil {
		log.Println("recalcGroupName after merge:", err)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "group": fetchGroupByID(body.TargetID)})
}

// ============================================================================
// DELETE /api/unify/product/:product_id/from/:unified_id
// ============================================================================

func RemoveProductFromGroupHandler(c *gin.Context) {
	productID, err := strconv.Atoi(c.Param("product_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid product_id"})
		return
	}
	unifiedID, err := strconv.Atoi(c.Param("unified_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid unified_id"})
		return
	}

	_, err = db.DB.Exec(
		`UPDATE products SET unified_id = NULL WHERE product_id = $1`,
		productID,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "DB error"})
		return
	}

	if err := recalcGroupName(unifiedID); err != nil {
		log.Println("recalcGroupName:", err)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "group": fetchGroupByID(unifiedID)})
}

// ============================================================================
// DB HELPERS
// ============================================================================

func fetchGroupByID(unifiedID int) *UnifiedGroup {
	var g UnifiedGroup
	err := db.DB.QueryRow(`
		SELECT up.unified_id, up.unified_name,
		       COALESCE(ups.manufacturer,''), COALESCE(ups.part_family,''), COALESCE(ups.package,'')
		FROM unified_products up
		LEFT JOIN unified_product_specs ups ON ups.unified_id = up.unified_id
		WHERE up.unified_id = $1
	`, unifiedID).Scan(&g.ID, &g.Name, &g.Manufacturer, &g.PartFamily, &g.Package)
	if err != nil {
		return nil
	}
	g.Products = fetchGroupProducts(g.ID)
	return &g
}

func fetchGroupProducts(unifiedID int) []UnifyProduct {
	rows, err := db.DB.Query(`
		SELECT
			p.product_id,
			p.product_name,
			COALESCE(ups.manufacturer,  ''),
			COALESCE(ups.part_family,   ''),
			COALESCE(ups.package,       ''),
			COALESCE(s.shop_name, ''),
			COALESCE(s.shop_icon, ''),
			COALESCE(p.product_price, ''),
			COALESCE(p.product_img,   '')
		FROM products p
		JOIN categories c   ON c.category_id  = p.category_id
		JOIN shops      s   ON s.shop_id      = c.shop_id
		LEFT JOIN unified_product_specs ups ON ups.unified_id = p.unified_id
		WHERE p.unified_id = $1
		ORDER BY p.product_id
	`, unifiedID)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var products []UnifyProduct
	for rows.Next() {
		var pr UnifyProduct
		if err := rows.Scan(
			&pr.ProductID, &pr.ProductName,
			&pr.Manufacturer, &pr.PartFamily, &pr.Package,
			&pr.ShopName, &pr.ShopIcon,
			&pr.Price, &pr.Img,
		); err != nil {
			continue
		}
		products = append(products, pr)
	}
	if products == nil {
		return []UnifyProduct{}
	}
	return products
}

func fetchGroupShopIDs(unifiedID int) []int {
	rows, err := db.DB.Query(`
		SELECT DISTINCT c.shop_id
		FROM products p
		JOIN categories c ON c.category_id = p.category_id
		WHERE p.unified_id = $1
	`, unifiedID)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var ids []int
	for rows.Next() {
		var sid int
		if rows.Scan(&sid) == nil {
			ids = append(ids, sid)
		}
	}
	return ids
}

func fetchSimilarGroups(excludeID int, partFamily, manufacturer, pkg string) []SimilarGroup {
	rows, err := db.DB.Query(`
		SELECT
			up.unified_id,
			up.unified_name,
			COALESCE(ups.manufacturer,  ''),
			COALESCE(ups.part_family,   ''),
			COALESCE(ups.package,       ''),
			1.0 AS score,
			COUNT(p.product_id) AS product_count
		FROM unified_products up
		LEFT JOIN unified_product_specs ups ON ups.unified_id = up.unified_id
		LEFT JOIN products p ON p.unified_id = up.unified_id
		WHERE up.unified_id    != $1
		  AND up.unified_status = false
		  AND ($2 = '' OR ups.part_family   = $2)
		  AND ($3 = '' OR ups.manufacturer  = $3)
		  AND ($4 = '' OR ups.package       = $4)
		GROUP BY up.unified_id, up.unified_name, ups.manufacturer, ups.part_family, ups.package
		ORDER BY up.unified_id DESC
		LIMIT 10
	`, excludeID, partFamily, manufacturer, pkg)
	if err != nil {
		log.Println("fetchSimilarGroups:", err)
		return []SimilarGroup{}
	}
	defer rows.Close()

	var result []SimilarGroup
	for rows.Next() {
		var g SimilarGroup
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Manufacturer, &g.PartFamily, &g.Package, &g.Score, &g.ProductCount,
		); err != nil {
			continue
		}
		result = append(result, g)
	}
	if result == nil {
		return []SimilarGroup{}
	}
	return result
}

func fetchSimilarProducts(excludeUnifiedID int, partFamily, manufacturer, pkg string, excludeShopIDs []int) []SimilarProduct {
	args := []any{excludeUnifiedID, partFamily, manufacturer, pkg}

	shopFilter := ""
	if len(excludeShopIDs) > 0 {
		placeholders := make([]string, len(excludeShopIDs))
		for i, sid := range excludeShopIDs {
			placeholders[i] = fmt.Sprintf("$%d", len(args)+1)
			args = append(args, sid)
		}
		shopFilter = fmt.Sprintf("AND c.shop_id NOT IN (%s)", strings.Join(placeholders, ","))
	}

	query := fmt.Sprintf(`
		SELECT
			p.product_id,
			p.product_name,
			'',
			'',
			'',
			COALESCE(s.shop_name, ''),
			COALESCE(s.shop_icon, ''),
			COALESCE(p.product_price, ''),
			COALESCE(p.product_img,   ''),
			1.0 AS score
		FROM products p
		JOIN categories c ON c.category_id = p.category_id
		JOIN shops      s ON s.shop_id     = c.shop_id
		WHERE (p.unified_id IS NULL OR p.unified_id != $1)
		  %s
		ORDER BY p.product_id DESC
		LIMIT 20
	`, shopFilter)

	rows, err := db.DB.Query(query, args...)
	if err != nil {
		log.Println("fetchSimilarProducts:", err)
		return []SimilarProduct{}
	}
	defer rows.Close()

	var result []SimilarProduct
	for rows.Next() {
		var pr SimilarProduct
		if err := rows.Scan(
			&pr.ProductID, &pr.ProductName,
			&pr.Manufacturer, &pr.PartFamily, &pr.Package,
			&pr.ShopName, &pr.ShopIcon,
			&pr.Price, &pr.Img, &pr.Score,
		); err != nil {
			continue
		}
		result = append(result, pr)
	}
	if result == nil {
		return []SimilarProduct{}
	}
	return result
}

// ============================================================================
// recalcGroupName -- re-derives name/manufacturer/part_family/package from remaining products.
// Deletes the group if no products remain.
// ============================================================================

func recalcGroupName(unifiedID int) error {
	var count int
	if err := db.DB.QueryRow(
		`SELECT COUNT(*) FROM products WHERE unified_id = $1`, unifiedID,
	).Scan(&count); err != nil {
		return err
	}

	if count == 0 {
		_, err := db.DB.Exec(`DELETE FROM unified_products WHERE unified_id = $1`, unifiedID)
		return err
	}

	var newName string
	db.DB.QueryRow(`
		SELECT product_name
		FROM products
		WHERE unified_id = $1
		ORDER BY LENGTH(product_name) DESC
		LIMIT 1
	`, unifiedID).Scan(&newName)

	_, err := db.DB.Exec(`
		UPDATE unified_products SET unified_name = $1 WHERE unified_id = $2
	`, newName, unifiedID)
	return err
}

// ============================================================================
// EMBEDDING HELPERS
// ============================================================================

func getEmbeddingForText(text string) (string, error) {
	type req struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
	}
	type resp struct {
		Embedding []float64 `json:"embedding"`
	}

	body, _ := json.Marshal(req{Model: "paraphrase-multilingual", Prompt: text})
	r, err := http.Post("http://localhost:11434/api/embeddings", "application/json", bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}
	defer r.Body.Close()

	raw, _ := io.ReadAll(r.Body)
	var emb resp
	if err := json.Unmarshal(raw, &emb); err != nil {
		return "", err
	}

	parts := make([]string, len(emb.Embedding))
	for i, v := range emb.Embedding {
		parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprintf("[%s]", strings.Join(parts, ",")), nil
}
