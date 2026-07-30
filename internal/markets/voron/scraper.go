package voron

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"ICFinder/internal"
)

const baseURL = "https://voron.ua"

type VoronScraper struct{}

func init() {
	internal.Register("Voron", &VoronScraper{})
}

func (s *VoronScraper) GetName() string {
	return "voron"
}

func (s *VoronScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("Voron: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("Voron: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("Voron: %d consecutive failures — stopping. Scraped %d products so far.", failures, len(allProducts))
			break
		}

		products, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("Voron: error %s: %v", cat.path, err)
			failures++
			continue
		}
		failures = 0

		if len(products) == 0 {
			continue
		}

		log.Printf("[%d/%d] %s — %d products", i+1, len(categories), cat.name, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        cat.name,
			Normalized: cat.name,
		})
		allProducts = append(allProducts, products...)

		time.Sleep(300 * time.Millisecond)
	}

	log.Printf("Voron finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type category struct {
	path string
	name string
}

func fetchCategories(client *http.Client) ([]category, error) {
	req, _ := http.NewRequest("GET", baseURL+"/uk/catalog", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	var cats []category
	seen := map[string]bool{}

	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		if !strings.HasPrefix(href, "/uk/catalog/") {
			return
		}
		path := strings.TrimPrefix(href, "/uk/catalog/")
		path = strings.TrimRight(path, "/")
		if path == "" || seen[path] {
			return
		}
		// Skip product links (contain -- separator like "015986--rezistor_smd")
		if strings.Contains(path, "--") {
			return
		}
		// Skip archive
		if strings.HasPrefix(path, "archive") {
			return
		}
		seen[path] = true

		name := strings.TrimSpace(s.Text())
		if name == "" {
			return
		}

		cats = append(cats, category{path: path, name: name})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d]+[,.][\d]+)`)
var stockRe = regexp.MustCompile(`([\d]+)\s*шт`)
var totalRe = regexp.MustCompile(`\((\d+)\s+всього\)`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, error) {
	var allProducts []internal.Product

	for page := 1; ; page++ {
		url := fmt.Sprintf("%s/uk/catalog/%s", baseURL, cat.path)
		if page > 1 {
			url = fmt.Sprintf("%s?id=%s&lang=uk&page=%d", baseURL, strings.ReplaceAll(cat.path, "/", "%2F"), page)
		}

		products, totalPages, err := scrapePage(client, url, cat.name)
		if err != nil {
			return allProducts, err
		}
		allProducts = append(allProducts, products...)

		if page >= totalPages || len(products) == 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}

	return allProducts, nil
}

func scrapePage(client *http.Client, url, catName string) ([]internal.Product, int, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, 0, err
	}

	totalPages := 1
	doc.Find("#page_nav a").Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		var n int
		if _, err := fmt.Sscanf(text, "%d", &n); err == nil && n > totalPages {
			totalPages = n
		}
	})

	var products []internal.Product

	doc.Find("tr[id^='product_line_']").Each(func(_ int, row *goquery.Selection) {
		cells := row.Find("td")
		if cells.Length() < 5 {
			return
		}

		code := strings.TrimSpace(cells.Eq(0).Text())

		imgSrc, _ := cells.Eq(1).Find("img").First().Attr("src")
		if imgSrc != "" && strings.HasPrefix(imgSrc, "/") {
			imgSrc = baseURL + imgSrc
		}

		nameLink := cells.Eq(2).Find("a").First()
		name := strings.TrimSpace(nameLink.Text())
		name = cleanTranslateTags(name)
		if name == "" {
			return
		}

		href, _ := nameLink.Attr("href")
		productURL := href
		if strings.HasPrefix(href, "/") {
			productURL = baseURL + href
		}

		stockText := strings.TrimSpace(cells.Eq(3).Text())
		var stockQty sql.NullInt64
		if m := stockRe.FindStringSubmatch(stockText); m != nil {
			var n int64
			fmt.Sscanf(m[1], "%d", &n)
			stockQty = sql.NullInt64{Int64: n, Valid: true}
		}

		var price sql.NullString
		priceCell := cells.Eq(4)
		priceSpans := priceCell.Find("span.nobr")
		if priceSpans.Length() > 0 {
			firstPrice := strings.TrimSpace(priceSpans.First().Text())
			firstPrice = strings.ReplaceAll(firstPrice, ",", ".")
			if firstPrice != "" {
				price = sql.NullString{String: firstPrice, Valid: true}
			}
		}

		product := internal.Product{
			Category:            catName,
			Normalized_category: catName,
			Name:                name,
			URL:                 productURL,
			Img:                 imgSrc,
			Price:               price,
			Currency:            "UAH",
			MinQuantity:         1,
			StockQuantity:       stockQty,
			RawSpecs:            map[string]string{},
		}

		if code != "" {
			product.RawSpecs["Код"] = code
		}

		// Extra columns after the cart button (index 5) contain specs
		// They vary by category, so we just grab them generically
		if cells.Length() > 6 {
			for j := 6; j < cells.Length(); j++ {
				val := strings.TrimSpace(cells.Eq(j).Text())
				if val != "" && val != "000" {
					product.RawSpecs[fmt.Sprintf("spec_%d", j-6)] = val
				}
			}
		}

		products = append(products, product)
	})

	return products, totalPages, nil
}

func cleanTranslateTags(s string) string {
	s = strings.ReplaceAll(s, "<gtran/>", "")
	s = strings.ReplaceAll(s, "<draft/>", "")
	return strings.TrimSpace(s)
}
