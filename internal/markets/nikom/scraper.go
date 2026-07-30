package nikom

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"ICFinder/internal"
)

const baseURL = "https://www.nikom.biz"

type NikomScraper struct{}

func init() {
	internal.Register("Nikom", &NikomScraper{})
}

func (s *NikomScraper) GetName() string {
	return "nikom"
}

func (s *NikomScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	log.Println("Nikom: discovering categories...")
	var leafURLs []string
	discoverLeaves(client, "/ua/index.php?globo=A", 0, &leafURLs)
	log.Printf("Nikom: found %d leaf categories", len(leafURLs))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product
	seen := map[string]bool{}

	failures := 0
	for i, leafURL := range leafURLs {
		if failures >= 5 {
			log.Printf("Nikom: %d consecutive failures — stopping. Scraped %d products.", failures, len(allProducts))
			break
		}

		catName, products, err := scrapLeaf(client, leafURL)
		if err != nil {
			log.Printf("Nikom: error %s: %v", leafURL, err)
			failures++
			continue
		}
		failures = 0

		if len(products) == 0 {
			continue
		}

		if !seen[catName] {
			seen[catName] = true
			allCategories = append(allCategories, internal.ParsedCategory{
				URL:        catName,
				Normalized: catName,
			})
		}
		allProducts = append(allProducts, products...)

		if (i+1)%50 == 0 || i+1 == len(leafURLs) {
			log.Printf("Nikom: [%d/%d] %d products so far", i+1, len(leafURLs), len(allProducts))
		}

		time.Sleep(200 * time.Millisecond)
	}

	log.Printf("Nikom finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

func fetchDoc(client *http.Client, path string) (*goquery.Document, error) {
	url := baseURL + path
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return goquery.NewDocumentFromReader(resp.Body)
}

func discoverLeaves(client *http.Client, _ string, _ int, out *[]string) {
	seen := map[string]bool{}
	leafSeen := map[string]bool{}

	// BFS: queue holds pages to crawl for subcategory/leaf links
	queue := []string{"/ua/index.php?globo=A"}
	seen[queue[0]] = true

	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]

		doc, err := fetchDoc(client, path)
		if err != nil {
			log.Printf("Nikom: discover error %s: %v", path, err)
			continue
		}

		doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
			href, _ := s.Attr("href")
			if !strings.HasPrefix(href, "/ua/index.php?globo=A") || seen[href] {
				return
			}

			if strings.Contains(href, "kod_tovar=") {
				if !leafSeen[href] {
					leafSeen[href] = true
					*out = append(*out, href)
				}
				seen[href] = true
				return
			}

			if strings.Contains(href, "lk_1=") || strings.Contains(href, "lk_2=") || strings.Contains(href, "lk_3=") {
				seen[href] = true
				queue = append(queue, href)
			}
		})

		if len(queue)%20 == 0 && len(queue) > 0 {
			log.Printf("Nikom: discovery queue=%d, leaves=%d", len(queue), len(*out))
		}
		time.Sleep(150 * time.Millisecond)
	}
}

type breadcrumbItem struct {
	Name string `json:"name"`
}
type breadcrumbList struct {
	Items []breadcrumbItem `json:"itemListElement"`
}

func extractCategoryName(doc *goquery.Document) string {
	var name string
	doc.Find("script[type='application/ld+json']").Each(func(_ int, s *goquery.Selection) {
		text := s.Text()
		if !strings.Contains(text, "BreadcrumbList") {
			return
		}
		var bc breadcrumbList
		if json.Unmarshal([]byte(text), &bc) == nil && len(bc.Items) > 1 {
			var parts []string
			for _, item := range bc.Items[1:] {
				parts = append(parts, item.Name)
			}
			name = strings.Join(parts, "/")
		}
	})
	if name != "" {
		return name
	}
	return strings.TrimSpace(doc.Find("title").First().Text())
}

var priceRe = regexp.MustCompile(`([\d]+(?:\.[\d]+)?)\s*грн`)
var stockRe = regexp.MustCompile(`(\d+)\s*шт`)

func scrapLeaf(client *http.Client, path string) (string, []internal.Product, error) {
	doc, err := fetchDoc(client, path)
	if err != nil {
		return "", nil, err
	}

	catName := extractCategoryName(doc)

	var products []internal.Product

	doc.Find("div.prod_item").Each(func(_ int, card *goquery.Selection) {
		nameEl := card.Find("p.card-text")
		name := strings.TrimSpace(nameEl.Text())
		if name == "" {
			return
		}

		productURL, _ := card.Find("a[href*='/ua/product_']").First().Attr("href")
		if productURL != "" && strings.HasPrefix(productURL, "/") {
			productURL = baseURL + productURL
		}

		imgSrc, _ := card.Find("picture source").First().Attr("srcset")
		if imgSrc == "" {
			imgSrc, _ = card.Find("picture img").First().Attr("src")
		}
		if imgSrc != "" && strings.HasPrefix(imgSrc, "/") {
			imgSrc = baseURL + imgSrc
		}

		var price sql.NullString
		priceText := strings.TrimSpace(card.Find("span.price_line").First().Text())
		if m := priceRe.FindStringSubmatch(priceText); m != nil {
			price = sql.NullString{String: m[1], Valid: true}
		}

		codeText := strings.TrimSpace(card.Find("div.kod_line").First().Text())
		code := strings.TrimPrefix(codeText, "Код: ")
		code = strings.TrimPrefix(code, "Код:")
		code = strings.TrimSpace(code)

		brand := strings.TrimSpace(card.Find("div.mark_brand").First().Text())

		var stockQty sql.NullInt64
		stockText := strings.TrimSpace(card.Find("div.totall_line").First().Text())
		if m := stockRe.FindStringSubmatch(stockText); m != nil {
			var n int64
			fmt.Sscanf(m[1], "%d", &n)
			stockQty = sql.NullInt64{Int64: n, Valid: true}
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
		if brand != "" {
			product.RawSpecs["Виробник"] = brand
		}

		korpus := strings.TrimSpace(card.Find("div.mark_korpus").First().Text())
		if korpus != "" {
			product.RawSpecs["Корпус"] = korpus
		}

		products = append(products, product)
	})

	return catName, products, nil
}
