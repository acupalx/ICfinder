package arduino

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

const baseURL = "https://arduino.ua"

type ArduinoScraper struct{}

func init() {
	internal.Register("Arduino", &ArduinoScraper{})
}

func (s *ArduinoScraper) GetName() string {
	return "arduino"
}

func (s *ArduinoScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("Arduino: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("Arduino: found %d categories from sitemap", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product
	skipped := 0
	failures := 0

	for i, cat := range categories {
		if failures >= 3 {
			log.Printf("Arduino: %d consecutive failures — server likely down, stopping. Scraped %d products so far.", failures, len(allProducts))
			break
		}

		products, isParent, err := scrapeCategory(client, cat)
		if err != nil {
			log.Printf("Arduino: error scraping %s: %v", cat.slug, err)
			failures++
			continue
		}
		failures = 0

		if isParent {
			skipped++
			continue
		}

		name := cat.name
		if name == "" {
			name = cat.slug
		}

		log.Printf("[%d/%d] %s — %d products", i+1-skipped, len(categories)-skipped, name, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        name,
			Normalized: name,
		})
		allProducts = append(allProducts, products...)

		time.Sleep(300 * time.Millisecond)
	}

	log.Printf("Arduino finished! Scraped %d products across %d categories (skipped %d parent categories)",
		len(allProducts), len(allCategories), skipped)
	return allCategories, allProducts
}

type category struct {
	id   string
	slug string
	url  string
	name string
}

var catURLRe = regexp.MustCompile(`/cat(\d+)-(.+)`)

func fetchCategories(client *http.Client) ([]category, error) {
	resp, err := client.Get(baseURL + "/sitemap_categories_0.xml")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	var cats []category
	doc.Find("loc").Each(func(_ int, s *goquery.Selection) {
		url := s.Text()
		m := catURLRe.FindStringSubmatch(url)
		if m == nil {
			return
		}
		cats = append(cats, category{
			id:   m[1],
			slug: m[2],
			url:  url,
		})
	})

	return cats, nil
}

var priceRe = regexp.MustCompile(`([\d\s]+)\s*грн`)

func scrapeCategory(client *http.Client, cat category) ([]internal.Product, bool, error) {
	resp, err := client.Get(cat.url)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, false, err
	}

	if doc.Find("div.cats-wo-photo").Length() > 0 {
		return nil, true, nil
	}

	// Extract category name from breadcrumb
	var breadcrumbs []string
	doc.Find("div.breadcrumb a, div.breadcrumbs a").Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		if text != "" && text != "Головна" && text != "Каталог" {
			breadcrumbs = append(breadcrumbs, text)
		}
	})
	if len(breadcrumbs) > 0 {
		cat.name = strings.Join(breadcrumbs, "/")
	} else {
		h1 := strings.TrimSpace(doc.Find("h1").First().Text())
		if h1 != "" {
			cat.name = h1
		}
	}

	products := parseProductList(doc, cat.name)

	maxOffset := 0
	doc.Find("div.servise a, div.service a").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		m := regexp.MustCompile(`offset=(\d+)`).FindStringSubmatch(href)
		if m != nil {
			var off int
			fmt.Sscanf(m[1], "%d", &off)
			if off > maxOffset {
				maxOffset = off
			}
		}
	})

	for offset := 24; offset <= maxOffset; offset += 24 {
		pageURL := fmt.Sprintf("%s/index.php?categoryID=%s&offset=%d", baseURL, cat.id, offset)
		pageResp, err := client.Get(pageURL)
		if err != nil {
			log.Printf("Arduino: page error offset=%d %s: %v", offset, cat.slug, err)
			break
		}

		pageDoc, err := goquery.NewDocumentFromReader(pageResp.Body)
		pageResp.Body.Close()
		if err != nil {
			break
		}

		pageProducts := parseProductList(pageDoc, cat.name)
		if len(pageProducts) == 0 {
			break
		}
		products = append(products, pageProducts...)

		time.Sleep(300 * time.Millisecond)
	}

	return products, false, nil
}

func parseProductList(doc *goquery.Document, categoryName string) []internal.Product {
	var products []internal.Product

	doc.Find("ul.Categories > li").Each(func(_ int, s *goquery.Selection) {
		nameEl := s.Find("div.Name a").First()
		name := strings.TrimSpace(nameEl.Text())
		if name == "" {
			return
		}

		href, _ := nameEl.Attr("href")
		productURL := href
		if strings.HasPrefix(href, "/") {
			productURL = baseURL + href
		}

		imgEl := s.Find("a.brief-img-border img, img.image").First()
		imgSrc, _ := imgEl.Attr("src")
		if strings.HasPrefix(imgSrc, "/") {
			imgSrc = baseURL + imgSrc
		}

		priceText := strings.TrimSpace(s.Find("div.Price").First().Text())
		var price sql.NullString
		if m := priceRe.FindStringSubmatch(priceText); m != nil {
			p := strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "")
			price = sql.NullString{String: p + ".00", Valid: true}
		}

		product := internal.Product{
			Category:            categoryName,
			Normalized_category: categoryName,
			Name:                name,
			URL:                 productURL,
			Img:                 imgSrc,
			Price:               price,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            map[string]string{},
		}

		sku := strings.TrimSpace(s.Find("div.product-det-service b").First().Text())
		if sku != "" {
			product.RawSpecs["Код"] = sku
		}

		stock := strings.TrimSpace(s.Find("div.sklad b").First().Text())
		if stock != "" {
			product.RawSpecs["Наявність"] = stock
		}

		brand := s.Find("a[href^='/brand/'] img").First()
		if brandName, exists := brand.Attr("alt"); exists && brandName != "" {
			product.RawSpecs["Виробник"] = brandName
		}

		desc := strings.TrimSpace(s.Find("div.product_detailed_description").First().Text())
		if desc != "" && len(desc) > 10 {
			if len(desc) > 500 {
				desc = desc[:500]
			}
			product.RawSpecs["Опис"] = desc
		}

		products = append(products, product)
	})

	return products
}
