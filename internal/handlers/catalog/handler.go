package catalog

import (
	"ICFinder/db"
	"ICFinder/internal/handlers"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type TreeNode struct {
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	ID       *int        `json:"id,omitempty"`
	Count    int         `json:"count"`
	Children []*TreeNode `json:"children,omitempty"`
}

type flatCat struct {
	id    int
	name  string
	count int
}

func CategoriesHandler(c *gin.Context) {
	rows, err := db.DB.Query(`
		SELECT
			nc.normalized_id,
			nc.normalized_name,
			COALESCE(cnt.cnt, 0) AS cnt
		FROM normalizedCategories nc
		LEFT JOIN (
			SELECT cat.normalized_id,
			       COUNT(DISTINCT COALESCE(p.unified_id, -p.product_id)) AS cnt
			FROM categories cat
			JOIN products p ON p.category_id = cat.category_id
			WHERE cat.normalized_id IS NOT NULL
			GROUP BY cat.normalized_id
		) cnt ON cnt.normalized_id = nc.normalized_id
		ORDER BY nc.normalized_name
	`)
	if err != nil {
		log.Printf("CategoriesHandler query: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer rows.Close()

	var all []flatCat
	for rows.Next() {
		var fc flatCat
		if err := rows.Scan(&fc.id, &fc.name, &fc.count); err != nil {
			continue
		}
		all = append(all, fc)
	}

	roots := buildTree(all)
	c.JSON(http.StatusOK, gin.H{"categories": roots})
}

func buildTree(cats []flatCat) []*TreeNode {
	nodeMap := map[string]*TreeNode{}

	for _, fc := range cats {
		parts := strings.Split(fc.name, "/")
		for depth := range parts {
			path := strings.Join(parts[:depth+1], "/")
			if _, exists := nodeMap[path]; !exists {
				nodeMap[path] = &TreeNode{
					Name: parts[depth],
					Path: path,
				}
			}
		}
		leaf := nodeMap[fc.name]
		leaf.ID = &fc.id
		leaf.Count = fc.count
	}

	for path, node := range nodeMap {
		idx := strings.LastIndex(path, "/")
		if idx < 0 {
			continue
		}
		parentPath := path[:idx]
		if parent, ok := nodeMap[parentPath]; ok {
			parent.Children = append(parent.Children, node)
		}
	}

	var bubbleCount func(n *TreeNode) int
	bubbleCount = func(n *TreeNode) int {
		total := n.Count
		for _, ch := range n.Children {
			total += bubbleCount(ch)
		}
		n.Count = total
		return total
	}

	var roots []*TreeNode
	for path, node := range nodeMap {
		if !strings.Contains(path, "/") {
			roots = append(roots, node)
		}
	}

	sort.Slice(roots, func(i, j int) bool {
		return roots[i].Name < roots[j].Name
	})

	for _, r := range roots {
		bubbleCount(r)
		sortChildren(r)
	}

	return roots
}

func sortChildren(n *TreeNode) {
	sort.Slice(n.Children, func(i, j int) bool {
		return n.Children[i].Name < n.Children[j].Name
	})
	for _, ch := range n.Children {
		sortChildren(ch)
	}
}

func CatalogHandler(c *gin.Context) {
	categoryIDStr := c.Query("category_id")
	categoryPath := c.Query("path")

	if categoryIDStr == "" && categoryPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "category_id or path is required"})
		return
	}

	limit := 200
	if l := c.Query("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
			if limit > 500 {
				limit = 500
			}
		}
	}

	var selectedShops []string
	if s := strings.TrimSpace(c.Query("shops")); s != "" {
		for _, sh := range strings.Split(s, ",") {
			if t := strings.TrimSpace(sh); t != "" {
				selectedShops = append(selectedShops, t)
			}
		}
	}

	var categoryIDs []int

	if categoryIDStr != "" {
		id, err := strconv.Atoi(categoryIDStr)
		if err != nil || id < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid category_id"})
			return
		}
		categoryIDs = append(categoryIDs, id)
	} else {
		rows, err := db.DB.Query(`
			SELECT normalized_id FROM normalizedCategories
			WHERE normalized_name = $1 OR normalized_name LIKE $2
		`, categoryPath, categoryPath+"/%")
		if err != nil {
			log.Printf("CatalogHandler path resolve: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err == nil {
				categoryIDs = append(categoryIDs, id)
			}
		}
		if len(categoryIDs) == 0 {
			c.JSON(http.StatusOK, gin.H{"products": []handlers.Product{}})
			return
		}
	}

	catPlaceholders := make([]string, len(categoryIDs))
	args := make([]any, len(categoryIDs))
	for i, id := range categoryIDs {
		catPlaceholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	argID := len(categoryIDs) + 1

	baseSelect := `
		SELECT
			MIN(p.product_id) AS id,
			COALESCE(up.unified_name, p.product_name) AS name,
			(array_agg(p.product_img ORDER BY p.product_id) FILTER (WHERE p.product_img IS NOT NULL))[1] AS img,
			MIN(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS min_price,
			MAX(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) AS max_price,
			COALESCE(BOOL_OR(p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0), false) AS any_in_stock
		FROM products p
		LEFT JOIN unified_products up ON up.unified_id = p.unified_id
		JOIN categories cat ON cat.category_id = p.category_id`

	whereClauses := []string{fmt.Sprintf("cat.normalized_id IN (%s)", strings.Join(catPlaceholders, ","))}

	shopJoin := ""
	if len(selectedShops) > 0 {
		placeholders := make([]string, len(selectedShops))
		for i, shop := range selectedShops {
			placeholders[i] = fmt.Sprintf("$%d", argID)
			args = append(args, shop)
			argID++
		}
		shopJoin = " JOIN shops s ON s.shop_id = cat.shop_id"
		whereClauses = append(whereClauses, fmt.Sprintf("s.shop_name IN (%s)", strings.Join(placeholders, ",")))
	}

	finalSQL := fmt.Sprintf(`
		%s%s
		WHERE %s
		GROUP BY COALESCE(p.unified_id, -p.product_id), COALESCE(up.unified_name, p.product_name)
		ORDER BY
			MAX(CASE WHEN p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0 THEN 1 ELSE 0 END) DESC,
			MIN(NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC) FILTER (WHERE p.in_stock AND NULLIF(REGEXP_REPLACE(p.product_price, '\s', '', 'g'),'')::NUMERIC > 0) ASC NULLS LAST
		LIMIT %d`,
		baseSelect, shopJoin, strings.Join(whereClauses, " AND "), limit)

	rows, err := db.DB.Query(finalSQL, args...)
	if err != nil {
		log.Printf("CatalogHandler query: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer rows.Close()

	products := make([]handlers.Product, 0)
	for rows.Next() {
		var p handlers.Product
		var img sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &img, &p.PriceMin, &p.PriceMax, &p.InStock); err != nil {
			log.Printf("CatalogHandler scan: %v", err)
			continue
		}
		p.Img = img.String
		products = append(products, p)
	}

	c.JSON(http.StatusOK, gin.H{"products": products})
}
