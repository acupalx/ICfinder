package justas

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

const baseURL = "https://justas-electronics.com.ua"

type JustasScraper struct{}

func init() {
	internal.Register("Justas", &JustasScraper{})
}

func (s *JustasScraper) GetName() string {
	return "justas"
}

func (s *JustasScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("Justas: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("Justas: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("Justas: %d consecutive failures — stopping. Scraped %d products.", failures, len(allProducts))
			break
		}

		products, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("Justas: error %s: %v", cat.path, err)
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

	log.Printf("Justas finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type category struct {
	path string
	name string
}

func fetchCategories(client *http.Client) ([]category, error) {
	resp, err := client.Get(baseURL + "/sitemap-shop-1.xml")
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

	doc.Find("loc").Each(func(_ int, s *goquery.Selection) {
		u := strings.TrimSpace(s.Text())
		if !strings.Contains(u, "/category/") {
			return
		}
		path := strings.TrimPrefix(u, baseURL)
		if seen[path] {
			return
		}
		seen[path] = true

		name := strings.TrimPrefix(path, "/category/")
		name = strings.TrimRight(name, "/")
		name = strings.ReplaceAll(name, "/", " / ")

		cats = append(cats, category{path: path, name: name})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d]+(?:\.[\d]+)?)\s*грн`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, error) {
	var allProducts []internal.Product

	for page := 1; ; page++ {
		url := baseURL + cat.path
		if page > 1 {
			url = fmt.Sprintf("%s?page=%d", baseURL+cat.path, page)
		}

		products, hasNext, err := scrapePage(client, url, cat.name)
		if err != nil {
			return allProducts, err
		}
		allProducts = append(allProducts, products...)

		if !hasNext || len(products) == 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}

	return allProducts, nil
}

func scrapePage(client *http.Client, url, catName string) ([]internal.Product, bool, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, false, err
	}

	var products []internal.Product

	doc.Find("ul.product-items li[itemtype='http://schema.org/Product']").Each(func(_ int, card *goquery.Selection) {
		nameEl := card.Find("div[itemprop='name']").First()
		name := strings.TrimSpace(nameEl.Text())
		if name == "" {
			return
		}

		href, _ := card.Find("a.product-img").First().Attr("href")
		productURL := href
		if strings.HasPrefix(href, "/") {
			productURL = baseURL + href
		}

		imgSrc, _ := card.Find("img[itemprop='image']").First().Attr("src")
		if imgSrc != "" && strings.HasPrefix(imgSrc, "/") {
			imgSrc = baseURL + imgSrc
		}

		var price sql.NullString
		priceMeta, exists := card.Find("meta[itemprop='price']").First().Attr("content")
		if exists && priceMeta != "" {
			price = sql.NullString{String: priceMeta, Valid: true}
		}

		avail, _ := card.Find("link[itemprop='availability']").First().Attr("href")

		desc := strings.TrimSpace(card.Find("div[itemprop='description']").First().Text())

		product := internal.Product{
			Category:            catName,
			Normalized_category: catName,
			Name:                name,
			URL:                 productURL,
			Img:                 imgSrc,
			Price:               price,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            map[string]string{},
		}

		if desc != "" {
			product.RawSpecs["Опис"] = desc
		}
		if strings.Contains(avail, "OutOfStock") {
			product.RawSpecs["Наявність"] = "Немає в наявності"
		}

		products = append(products, product)
	})

	// Check pagination: if there's a next page link (angle-right icon)
	hasNext := doc.Find("ul.pagination a .fa-angle-right").Length() > 0

	return products, hasNext, nil
}
