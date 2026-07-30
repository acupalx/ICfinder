package narazi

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

const baseURL = "https://narazi.com.ua"

type NaraziScraper struct{}

func init() {
	internal.Register("Narazi", &NaraziScraper{})
}

func (s *NaraziScraper) GetName() string {
	return "narazi"
}

func (s *NaraziScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("Narazi: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("Narazi: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	failures := 0
	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("Narazi: %d consecutive failures — stopping. Scraped %d products.", failures, len(allProducts))
			break
		}

		products, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("Narazi: error %s: %v", cat.path, err)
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

	log.Printf("Narazi finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

type category struct {
	path string
	name string
}

func fetchCategories(client *http.Client) ([]category, error) {
	resp, err := client.Get(baseURL + "/product_cat-sitemap.xml")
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
		// Skip Russian versions
		if strings.Contains(u, "/ru/") {
			return
		}
		if !strings.Contains(u, "/product-category/") {
			return
		}
		path := strings.TrimPrefix(u, baseURL)
		if seen[path] {
			return
		}
		seen[path] = true

		name := strings.TrimPrefix(path, "/product-category/")
		name = strings.TrimRight(name, "/")
		name = strings.ReplaceAll(name, "/", " / ")

		cats = append(cats, category{path: path, name: name})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d]+(?:[.,][\d]+)?)\s`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, error) {
	var allProducts []internal.Product

	for page := 1; ; page++ {
		url := baseURL + cat.path
		if page > 1 {
			url = fmt.Sprintf("%spage/%d/", baseURL+cat.path, page)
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

	doc.Find("li.product.type-product").Each(func(_ int, card *goquery.Selection) {
		nameLink := card.Find("h2.woocommerce-loop-product__title a").First()
		name := strings.TrimSpace(nameLink.Text())
		if name == "" {
			return
		}

		href, _ := nameLink.Attr("href")
		productURL := href

		imgSrc, _ := card.Find("img.attachment-woocommerce_thumbnail").First().Attr("src")

		var price sql.NullString
		priceText := card.Find("span.woocommerce-Price-amount bdi").First().Text()
		priceText = strings.ReplaceAll(priceText, " ", " ") // nbsp
		priceText = strings.ReplaceAll(priceText, ",", ".")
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

		// SKU from add to cart button
		sku, exists := card.Find("a.add_to_cart_button").First().Attr("data-product_sku")
		if exists && sku != "" {
			product.RawSpecs["Артикул"] = sku
		}

		// Stock from class
		if card.HasClass("outofstock") {
			product.RawSpecs["Наявність"] = "Немає в наявності"
		}

		desc := strings.TrimSpace(card.Find(".product-excerpt p").First().Text())
		if desc != "" {
			product.RawSpecs["Опис"] = desc
		}

		products = append(products, product)
	})

	// Check for next page
	hasNext := doc.Find("a.next.page-numbers").Length() > 0

	return products, hasNext, nil
}
