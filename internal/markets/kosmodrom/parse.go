package kosmodrom

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"ICFinder/internal"
)

type CatalogEntry struct {
	ID   int
	URL  string
	Path string
}

type CategoryNode struct {
	ID        int              `json:"id"`
	Title     string           `json:"title"`
	Published bool             `json:"published"`
	IsSite    bool             `json:"is_site"`
	URL       string           `json:"url"`
	Children  []CategoryNode   `json:"children"`
	Meta      *CategoryMeta    `json:"meta"`
}

type CategoryMeta struct {
	Slug string `json:"slug"`
}

func ParseCatalog(nodes []CategoryNode) []CatalogEntry {
	var entries []CatalogEntry
	seen := map[int]bool{}
	walkCatalog(nodes, "", &entries, seen)
	return entries
}

func walkCatalog(nodes []CategoryNode, parentPath string, out *[]CatalogEntry, seen map[int]bool) {
	for _, n := range nodes {
		if !n.Published && !n.IsSite {
			continue
		}

		title := cleanText(n.Title)
		if title == "" {
			continue
		}

		path := title
		if parentPath != "" {
			path = parentPath + "/" + title
		}

		if len(n.Children) > 0 {
			walkCatalog(n.Children, path, out, seen)
		} else {
			if !seen[n.ID] {
				seen[n.ID] = true
				url := n.URL
				if url == "" && n.Meta != nil && n.Meta.Slug != "" {
					url = "https://www.kosmodrom.ua/index.php/" + n.Meta.Slug
				}
				*out = append(*out, CatalogEntry{ID: n.ID, URL: url, Path: path})
			}
		}
	}
}

type ProductListResponse struct {
	Items     []ProductItem `json:"items"`
	Paginator Paginator     `json:"paginator"`
}

type Paginator struct {
	Current  int     `json:"current"`
	LastPage int     `json:"lastPage"`
	NextPage *string `json:"nextPage"`
}

type ProductItem struct {
	Title            string          `json:"title"`
	Code             string          `json:"code"`
	URL              string          `json:"url"`
	Image            string          `json:"image"`
	CaseType         string          `json:"case_type"`
	StepQty          int             `json:"step_qty"`
	BaseQty          int             `json:"base_qty"`
	Availability     string          `json:"availability"`
	PricesList       []PriceEntry    `json:"prices_list"`
	Brand            *BrandInfo      `json:"brand"`
	ShortDescription string          `json:"short_description"`
	Description      string          `json:"description"`
	Warehouses       []Warehouse     `json:"warehouses"`
	Attrs            *ProductAttrs   `json:"attrs"`
}

type PriceEntry struct {
	Price   int `json:"price"`
	Qty     int `json:"qty"`
	BaseQty int `json:"base_qty"`
}

type BrandInfo struct {
	Title string `json:"title"`
}

func (b *BrandInfo) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" || string(data) == "true" || string(data) == "false" {
		return nil
	}
	type plain BrandInfo
	return json.Unmarshal(data, (*plain)(b))
}

type Warehouse struct {
	Pivot *WarehousePivot `json:"pivot"`
}

type WarehousePivot struct {
	Qty int `json:"qty"`
}

type ProductAttrs struct {
	Korpusname   string `json:"korpusname"`
	Extendedinfo string `json:"extendedinfo"`
}

var descTableRe = regexp.MustCompile(`(?s)<td[^>]*>\s*(?:<p[^>]*>)?\s*(?:<b>)?\s*(?:<font[^>]*>)?([^<]+)(?:</font>)?\s*(?:</b>)?\s*(?:</p>)?\s*</td>\s*<td[^>]*>\s*(?:<p[^>]*>)?\s*(?:<font[^>]*>)?([^<]+)`)

func ParseProducts(resp *ProductListResponse, categoryPath string) []internal.Product {
	var products []internal.Product

	for _, item := range resp.Items {
		name := cleanText(item.Title)
		if name == "" {
			continue
		}

		product := internal.Product{
			Category:            categoryPath,
			Normalized_category: categoryPath,
			Name:                name,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            map[string]string{},
		}

		if item.URL != "" {
			product.URL = item.URL
		}

		if item.Image != "" {
			img := item.Image
			if strings.HasPrefix(img, "/") {
				img = "https://kosmodrom.ua" + img
			}
			product.Img = img
		}

		if item.StepQty > 1 {
			product.MinQuantity = item.StepQty
		} else if item.BaseQty > 1 {
			product.MinQuantity = item.BaseQty
		}

		price := getUnitPrice(item.PricesList)
		if price != "" {
			product.Price = sql.NullString{String: price, Valid: true}
		}

		stock := getTotalStock(item.Warehouses)
		if stock > 0 {
			product.StockQuantity = sql.NullInt64{Int64: int64(stock), Valid: true}
		}

		if item.CaseType != "" {
			product.RawSpecs["Тип корпусу"] = item.CaseType
		}

		if item.Brand != nil && item.Brand.Title != "" {
			product.RawSpecs["Виробник"] = item.Brand.Title
		}

		if item.ShortDescription != "" {
			product.RawSpecs["Короткий опис"] = cleanText(item.ShortDescription)
		}

		parseDescriptionTable(item.Description, product.RawSpecs)

		products = append(products, product)
	}

	return products
}

func getUnitPrice(prices []PriceEntry) string {
	for _, p := range prices {
		if (p.Qty == 1 || p.BaseQty == 1) && p.Price > 0 {
			return formatKopecks(p.Price)
		}
	}
	if len(prices) > 0 && prices[0].Price > 0 {
		return formatKopecks(prices[0].Price)
	}
	return ""
}

func formatKopecks(kopecks int) string {
	return fmt.Sprintf("%.2f", float64(kopecks)/100.0)
}

func getTotalStock(warehouses []Warehouse) int {
	total := 0
	for _, w := range warehouses {
		if w.Pivot != nil {
			total += w.Pivot.Qty
		}
	}
	return total
}

func parseDescriptionTable(html string, specs map[string]string) {
	if html == "" {
		return
	}

	matches := descTableRe.FindAllStringSubmatch(html, -1)
	for _, m := range matches {
		if len(m) >= 3 {
			key := cleanText(stripHTML(m[1]))
			val := cleanText(stripHTML(m[2]))
			if key != "" && val != "" {
				if _, exists := specs[key]; !exists {
					specs[key] = val
				}
			}
		}
	}
}

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

func stripHTML(s string) string {
	return htmlTagRe.ReplaceAllString(s, "")
}

func CategoryPageURL(baseURL string, page int) string {
	if page <= 1 {
		return baseURL
	}
	return fmt.Sprintf("%s?page=%d", baseURL, page)
}
