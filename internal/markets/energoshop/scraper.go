package energoshop

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"ICFinder/internal"
)

const baseURL = "https://energo-shop.com"

var challengeHashRe = regexp.MustCompile(`defaultHash\s*=\s*"([a-f0-9]{64})"`)

type EnergoShopScraper struct {
	challengeCookie string
}

func init() {
	internal.Register("EnergoShop", &EnergoShopScraper{})
}

func (s *EnergoShopScraper) GetName() string {
	return "energoshop"
}

func (s *EnergoShopScraper) solveChallenge(client *http.Client) error {
	req, _ := http.NewRequest("GET", baseURL+"/", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("challenge fetch: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("challenge read: %w", err)
	}

	m := challengeHashRe.FindSubmatch(body)
	if m == nil {
		if strings.Contains(string(body), "catalogCard") || strings.Contains(string(body), "<title>") {
			s.challengeCookie = ""
			return nil
		}
		return fmt.Errorf("could not find challenge hash in response")
	}

	s.challengeCookie = "challenge_passed=" + string(m[1])
	log.Printf("EnergoShop: solved challenge cookie: %s", s.challengeCookie)
	return nil
}

func (s *EnergoShopScraper) doGet(client *http.Client, url string) (*http.Response, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	if s.challengeCookie != "" {
		req.Header.Set("Cookie", s.challengeCookie)
	}
	return client.Do(req)
}

func (s *EnergoShopScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	if err := s.solveChallenge(client); err != nil {
		log.Printf("EnergoShop: challenge error: %v", err)
		return nil, nil
	}

	categories, err := fetchCategories(client, s)
	if err != nil {
		log.Printf("EnergoShop: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("EnergoShop: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("EnergoShop: %d consecutive failures — stopping. Scraped %d products.", failures, len(allProducts))
			break
		}

		products, err := s.scrapeCategory(client, cat)
		if err != nil {
			log.Printf("EnergoShop: error %s: %v", cat.url, err)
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

	log.Printf("EnergoShop finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type catInfo struct {
	url  string
	name string
}

func fetchCategories(client *http.Client, s *EnergoShopScraper) ([]catInfo, error) {
	resp, err := s.doGet(client, baseURL+"/content/export/energo-shop.com/pages-sitemap.xml")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	var cats []catInfo
	seen := map[string]bool{}

	doc.Find("loc").Each(func(_ int, s *goquery.Selection) {
		u := strings.TrimSpace(s.Text())
		if !strings.Contains(u, "/catalog/") || strings.Contains(u, "/ru/") {
			return
		}
		path := strings.TrimPrefix(u, baseURL)
		if path == "/catalog/" || seen[path] {
			return
		}
		seen[path] = true

		name := strings.TrimPrefix(path, "/catalog/")
		name = strings.TrimRight(name, "/")
		name = strings.ReplaceAll(name, "/", " / ")

		cats = append(cats, catInfo{url: path, name: name})
	})

	return cats, nil
}

type inlineProduct struct {
	ID        int    `json:"id"`
	Article   string `json:"article"`
	Brand     string `json:"brand_title"`
	Title     string `json:"title"`
	Price     int    `json:"price"`
	URL       string `json:"url"`
	Category  string `json:"category_string"`
	ArticleD  string `json:"article_for_display"`
	InStock   bool   `json:"in_stock"`
}

var productsRe = regexp.MustCompile(`products\s*=\s*(\[.*?\])\s*;`)

func (s *EnergoShopScraper) scrapeCategory(client *http.Client, cat catInfo) ([]internal.Product, error) {
	var allProducts []internal.Product

	for page := 1; ; page++ {
		url := baseURL + cat.url
		if page > 1 {
			url = baseURL + cat.url + fmt.Sprintf("filter/page=%d/", page)
		}

		products, hasNext, err := s.scrapePage(client, url, cat.name)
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

func (s *EnergoShopScraper) scrapePage(client *http.Client, url, catName string) ([]internal.Product, bool, error) {
	resp, err := s.doGet(client, url)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, false, err
	}

	// Check if we got the challenge page instead of real content
	html, _ := doc.Html()
	if strings.Contains(html, "challenge_passed") && !strings.Contains(html, "catalogCard") {
		return nil, false, fmt.Errorf("got challenge page, cookie may have expired")
	}

	// Extract images from HTML cards
	var images []string
	doc.Find("img.catalogCard-img").Each(func(_ int, s *goquery.Selection) {
		src, _ := s.Attr("src")
		if src != "" && strings.HasPrefix(src, "/") {
			src = baseURL + src
		}
		images = append(images, src)
	})

	// Extract inline JSON products
	scriptContent := ""
	doc.Find("script").Each(func(_ int, s *goquery.Selection) {
		text := s.Text()
		if strings.Contains(text, "products = [") {
			scriptContent = text
		}
	})

	var products []internal.Product

	if m := productsRe.FindStringSubmatch(scriptContent); m != nil {
		var items []inlineProduct
		if err := json.Unmarshal([]byte(m[1]), &items); err == nil {
			for idx, item := range items {
				var price sql.NullString
				if item.Price > 0 {
					price = sql.NullString{String: fmt.Sprintf("%d.00", item.Price), Valid: true}
				}

				img := ""
				if idx < len(images) {
					img = images[idx]
				}

				product := internal.Product{
					Category:            catName,
					Normalized_category: catName,
					Name:                item.Title,
					URL:                 item.URL,
					Img:                 img,
					Price:               price,
					Currency:            "UAH",
					MinQuantity:         1,
					RawSpecs:            map[string]string{},
				}

				if item.ArticleD != "" {
					product.RawSpecs["Артикул"] = item.ArticleD
				}
				if item.Brand != "" {
					product.RawSpecs["Виробник"] = item.Brand
				}
				if !item.InStock {
					product.RawSpecs["Наявність"] = "Немає в наявності"
				}

				products = append(products, product)
			}
		}
	}

	hasNext := doc.Find("link[rel='next']").Length() > 0

	return products, hasNext, nil
}
