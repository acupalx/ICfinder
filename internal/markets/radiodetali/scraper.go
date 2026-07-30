package radiodetali

import (
	"crypto/tls"
	"database/sql"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"ICFinder/internal"
)

const baseURL = "https://radiodetali.com.ua"

type RadiodetaliScraper struct{}

func init() {
	internal.Register("Radiodetali", &RadiodetaliScraper{})
}

func (s *RadiodetaliScraper) GetName() string {
	return "radiodetali"
}

func newClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
}

func (s *RadiodetaliScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := newClient()

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("Radiodetali: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("Radiodetali: found %d leaf categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("Radiodetali: %d consecutive failures — stopping. Scraped %d products so far.", failures, len(allProducts))
			break
		}

		products, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("Radiodetali: error %s: %v", cat.path, err)
			failures++
			continue
		}
		failures = 0

		log.Printf("[%d/%d] %s — %d products", i+1, len(categories), cat.name, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        cat.name,
			Normalized: cat.name,
		})
		allProducts = append(allProducts, products...)

		time.Sleep(300 * time.Millisecond)
	}

	log.Printf("Radiodetali finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type category struct {
	path string
	name string
}

func fetchCategories(client *http.Client) ([]category, error) {
	req, _ := http.NewRequest("GET", baseURL+"/ua/catalog", nil)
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

	doc.Find("ul.sidebar-menu a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		if !strings.HasPrefix(href, "/ua/catalog/") {
			return
		}
		path := strings.TrimPrefix(href, "/ua/catalog/")
		if path == "" || seen[path] {
			return
		}
		// Only leaf categories (contain a slash = parent/child)
		if !strings.Contains(path, "/") {
			return
		}
		seen[path] = true

		name := strings.TrimSpace(s.Text())
		parts := strings.SplitN(path, "/", 2)
		if len(parts) == 2 {
			// Try to find parent name from sidebar
			parentName := name
			doc.Find("ul.sidebar-menu a[href='/ua/catalog/" + parts[0] + "']").Each(func(_ int, ps *goquery.Selection) {
				pn := strings.TrimSpace(ps.Text())
				if pn != "" {
					parentName = pn + "/" + name
				}
			})
			name = parentName
		}

		cats = append(cats, category{path: path, name: name})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d]+[.,][\d]+)`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, error) {
	url := baseURL + "/ua/catalog/" + cat.path
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	req.Header.Set("Cookie", "c_size=2000")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	var products []internal.Product

	doc.Find("div.short-item").Each(func(_ int, s *goquery.Selection) {
		nameEl := s.Find("h3.short-title a").First()
		name := strings.TrimSpace(nameEl.Text())
		name = strings.TrimPrefix(name, " ")
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}

		href, _ := nameEl.Attr("href")
		productURL := href
		if strings.HasPrefix(href, "/") {
			productURL = baseURL + href
		}

		imgSrc, _ := s.Find("div.short-img img").First().Attr("src")
		if strings.HasPrefix(imgSrc, "/") {
			imgSrc = baseURL + imgSrc
		}

		var price sql.NullString
		priceRow := s.Find("table:not(.brand) tr").Last()
		if priceRow.Length() > 0 {
			firstPrice := priceRow.Find("td").First()
			priceText := strings.TrimSpace(firstPrice.Text())
			if m := priceRe.FindStringSubmatch(priceText); m != nil {
				p := strings.ReplaceAll(m[1], ",", ".")
				price = sql.NullString{String: p, Valid: true}
			}
		}

		product := internal.Product{
			Category:            cat.name,
			Normalized_category: cat.name,
			Name:                name,
			URL:                 productURL,
			Img:                 imgSrc,
			Price:               price,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            map[string]string{},
		}

		code := strings.TrimSpace(s.Find("div.short-code").First().Text())
		code = strings.TrimPrefix(code, "Код товару:")
		code = strings.TrimSpace(code)
		if code != "" {
			product.RawSpecs["Код"] = code
		}

		brand := strings.TrimSpace(s.Find("table.brand td").First().Text())
		if brand != "" {
			product.RawSpecs["Виробник"] = brand
		}

		specs := strings.TrimSpace(s.Find("table.brand td:nth-child(2)").First().Text())
		if specs != "" {
			product.RawSpecs["Опис"] = specs
		}

		if s.HasClass("not-available") {
			product.RawSpecs["Наявність"] = "Немає в наявності"
		}

		products = append(products, product)
	})

	return products, nil
}
