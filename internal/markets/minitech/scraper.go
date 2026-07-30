package minitech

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

const baseURL = "https://www.mini-tech.com.ua"

type MiniTechScraper struct{}

func init() {
	internal.Register("MiniTech", &MiniTechScraper{})
}

func (s *MiniTechScraper) GetName() string {
	return "minitech"
}

func (s *MiniTechScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("MiniTech: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("MiniTech: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("MiniTech: %d consecutive failures — stopping. Scraped %d products.", failures, len(allProducts))
			break
		}

		products, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("MiniTech: error %s: %v", cat.path, err)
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

	log.Printf("MiniTech finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type category struct {
	path string
	name string
}

func fetchCategories(client *http.Client) ([]category, error) {
	req, _ := http.NewRequest("GET", baseURL+"/", nil)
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
		if !strings.HasPrefix(href, baseURL+"/ua/") {
			return
		}
		if !strings.HasSuffix(href, "/") {
			return
		}
		path := strings.TrimPrefix(href, baseURL)
		if seen[path] {
			return
		}
		// Skip non-category pages
		for _, skip := range []string{"/contact", "/account", "/cart", "/checkout", "/wishlist", "/login", "/register", "/information", "/search", "/return", "/sitemap", "/special"} {
			if strings.Contains(path, skip) {
				return
			}
		}
		seen[path] = true

		name := strings.TrimPrefix(path, "/ua/")
		name = strings.TrimRight(name, "/")
		name = strings.ReplaceAll(name, "/", " / ")

		cats = append(cats, category{path: path, name: name})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d]+(?:\.[\d]+)?)грн`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, error) {
	var allProducts []internal.Product

	for page := 1; ; page++ {
		url := baseURL + cat.path
		if page == 1 {
			url += "?limit=100"
		} else {
			url += fmt.Sprintf("?limit=100&page=%d", page)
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

	doc.Find("div.product-thumb.transition").Each(func(_ int, card *goquery.Selection) {
		nameLink := card.Find(".caption > a").First()
		name := strings.TrimSpace(nameLink.Text())
		if name == "" {
			return
		}

		href, _ := nameLink.Attr("href")
		productURL := href

		imgSrc, _ := card.Find(".image img").First().Attr("src")

		var price sql.NullString
		priceText := strings.TrimSpace(card.Find("p.price").First().Text())
		if m := priceRe.FindStringSubmatch(priceText); m != nil {
			price = sql.NullString{String: m[1], Valid: true}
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
			RawSpecs:            map[string]string{},
		}

		// Check stock from button
		btn := card.Find("button.add_to_cart").First()
		if btn.HasClass("disabled") || strings.Contains(btn.Text(), "Немає") {
			product.RawSpecs["Наявність"] = "Немає в наявності"
		}

		desc := strings.TrimSpace(card.Find("p.description").First().Text())
		if desc != "" {
			product.RawSpecs["Опис"] = desc
		}

		products = append(products, product)
	})

	// Check pagination
	hasNext := false
	doc.Find("ul.pagination li a").Each(func(_ int, s *goquery.Selection) {
		if strings.Contains(s.Text(), ">") {
			hasNext = true
		}
	})

	return products, hasNext, nil
}
