package rcs

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"ICFinder/internal"
)

var partNumberRe = regexp.MustCompile(`(?i)\b([A-Z]{2,}[0-9]+[A-Z0-9\-]*)\b`)

func extractPartFamily(articul string) string {
	m := partNumberRe.FindString(articul)
	if len(m) >= 4 {
		return strings.ToUpper(m)
	}
	return ""
}

type CatalogEntry struct {
	G    int
	Path string
}

func ParseCatalog(raw []interface{}) []CatalogEntry {
	var entries []CatalogEntry
	seen := map[int]bool{}
	walkCatalog(raw, "", &entries, seen)
	return entries
}

func walkCatalog(nodes []interface{}, parentPath string, out *[]CatalogEntry, seen map[int]bool) {
	for _, n := range nodes {
		node, ok := n.(map[string]interface{})
		if !ok {
			continue
		}

		name, _ := node["t"].(string)
		if name == "" {
			continue
		}

		path := name
		if parentPath != "" {
			path = parentPath + "/" + name
		}

		subs, hasSubs := node["s"].([]interface{})

		if hasSubs && len(subs) > 0 {
			walkCatalog(subs, path, out, seen)
		} else if gRaw, ok := node["g"].(float64); ok {
			g := int(gRaw)
			if !seen[g] {
				seen[g] = true
				*out = append(*out, CatalogEntry{G: g, Path: path})
			}
		}
	}
}

func buildDescTitles(resp map[string]interface{}) map[string]string {
	lookup := map[string]string{}
	dt, ok := resp["descriptions_titles"].(map[string]interface{})
	if !ok {
		return lookup
	}
	for id, v := range dt {
		if obj, ok := v.(map[string]interface{}); ok {
			if val, ok := obj["value"].(string); ok {
				lookup[id] = val
			}
		}
	}
	return lookup
}

func buildColumnHeaders(resp map[string]interface{}) map[int]string {
	headers := map[int]string{}
	ch, ok := resp["column_headers"].(map[string]interface{})
	if !ok {
		return headers
	}
	pd := ch["product_descriptions"]

	switch v := pd.(type) {
	case []interface{}:
		for i, val := range v {
			if name, ok := val.(string); ok && name != "" {
				headers[i] = name
			}
		}
	case map[string]interface{}:
		for key, val := range v {
			if idx, err := strconv.Atoi(key); err == nil {
				if name, ok := val.(string); ok {
					headers[idx] = name
				}
			}
		}
	}
	return headers
}

func resolveDesc(desc []interface{}, index int, titles map[string]string) string {
	if index >= len(desc) {
		return ""
	}
	switch v := desc[index].(type) {
	case float64:
		if v == 0 {
			return ""
		}
		return titles[strconv.Itoa(int(v))]
	case string:
		return v
	}
	return ""
}

func ParseProducts(resp map[string]interface{}, categoryPath string) []internal.Product {
	const baseURL = "https://www.rcscomponents.kiev.ua"
	var products []internal.Product

	titles := buildDescTitles(resp)
	headers := buildColumnHeaders(resp)

	items, _ := resp["items"].([]interface{})

	for _, item := range items {
		p, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		articul, _ := p["articul"].(string)
		if articul == "" {
			continue
		}

		relURL, _ := p["url"].(string)
		img, _ := p["image"].(string)
		moq := 1
		if m, ok := p["moq"].(float64); ok && m > 0 {
			moq = int(m)
		}

		desc, _ := p["description"].([]interface{})

		attrs := map[string]string{}
		for idx, fieldName := range headers {
			val := resolveDesc(desc, idx, titles)
			if val != "" {
				attrs[fieldName] = val
			}
		}

		name := attrs["Назва"]
		if name == "" {
			name = articul
		}

		product := internal.Product{
			Category:            categoryPath,
			Normalized_category: categoryPath,
			Name:                name,
			Currency:            "UAH",
			MinQuantity:         moq,
			RawSpecs:            attrs,
		}

		if relURL != "" {
			product.URL = baseURL + relURL
		}
		if img != "" {
			product.Img = baseURL + img
		}

		if prices, ok := p["prices"].([]interface{}); ok && len(prices) > 0 {
			if first, ok := prices[0].(map[string]interface{}); ok {
				if price, ok := first["p"].(float64); ok && price > 0 {
					product.Price = sql.NullString{
						String: fmt.Sprintf("%.2f", price),
						Valid:  true,
					}
				}
			}
		}

		if stockData, ok := p["stock_data"].(map[string]interface{}); ok {
			if totals, ok := stockData["totals"].(map[string]interface{}); ok {
				if qty, ok := totals["in_stock"].(float64); ok {
					product.StockQuantity = sql.NullInt64{Int64: int64(qty), Valid: true}
				}
			}
		}

		products = append(products, product)
	}

	return products
}
