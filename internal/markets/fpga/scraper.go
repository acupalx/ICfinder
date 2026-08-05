package fpga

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

const baseURL = "https://fpga.com.ua"

type FpgaScraper struct{}

func init() {
	internal.Register("FPGA", &FpgaScraper{})
}

func (s *FpgaScraper) GetName() string {
	return "fpga"
}

func (s *FpgaScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	client := &http.Client{Timeout: 30 * time.Second}

	categories, err := fetchCategories(client)
	if err != nil {
		log.Printf("FPGA: catalog error: %v", err)
		return nil, nil
	}
	log.Printf("FPGA: found %d categories", len(categories))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	for i, path := range categories {
		name, products, err := scrapeCategory(client, path)
		if err != nil {
			log.Printf("FPGA: error scraping path=%s: %v", path, err)
			continue
		}
		log.Printf("[%d/%d] %s — %d products", i+1, len(categories), name, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        name,
			Normalized: name,
		})
		allProducts = append(allProducts, products...)

		time.Sleep(300 * time.Millisecond)
	}

	log.Printf("FPGA finished! Scraped %d products across %d categories", len(allProducts), len(allCategories))
	return allCategories, allProducts
}

var pathRe = regexp.MustCompile(`path=(\d+(?:_\d+)*)`)

func fetchCategories(client *http.Client) ([]string, error) {
	resp, err := client.Get(baseURL + "/sitemap.xml")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	var paths []string
	seen := map[string]bool{}

	doc.Find("loc").Each(func(_ int, s *goquery.Selection) {
		url := strings.ReplaceAll(s.Text(), "&amp;", "&")
		if !strings.Contains(url, "product/category") {
			return
		}
		m := pathRe.FindStringSubmatch(url)
		if m == nil || seen[m[1]] {
			return
		}
		seen[m[1]] = true
		paths = append(paths, m[1])
	})

	return paths, nil
}

var priceRe = regexp.MustCompile(`([\d\s]+)\s*грн`)

func scrapeCategory(client *http.Client, path string) (string, []internal.Product, error) {
	url := fmt.Sprintf("%s/index.php?route=product/category&path=%s&limit=100", baseURL, path)
	resp, err := client.Get(url)
	if err != nil {
		return path, nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return path, nil, err
	}

	var breadcrumbs []string
	doc.Find("ul.breadcrumb li a").Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		if text != "" {
			breadcrumbs = append(breadcrumbs, text)
		}
	})
	h1 := strings.TrimSpace(doc.Find("h1").First().Text())
	var name string
	if len(breadcrumbs) > 1 {
		name = strings.Join(breadcrumbs[1:], "/")
	} else if h1 != "" {
		name = h1
	}
	if name == "" {
		return "", nil, fmt.Errorf("no category name found for path=%s", path)
	}

	var products []internal.Product

	doc.Find("div.product-layout").Each(func(_ int, s *goquery.Selection) {
		nameEl := s.Find("div.caption h4 a, div.product-details h4 a").First()
		prodName := strings.TrimSpace(nameEl.Text())
		if prodName == "" {
			return
		}

		productURL, _ := nameEl.Attr("href")
		productURL = strings.ReplaceAll(productURL, "&amp;", "&")

		imgSrc, _ := s.Find("img.reg-image").First().Attr("src")

		priceText := strings.TrimSpace(s.Find("p.price").First().Text())
		var price sql.NullString
		if m := priceRe.FindStringSubmatch(priceText); m != nil {
			p := strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "")
			price = sql.NullString{String: p + ".00", Valid: true}
		}

		product := internal.Product{
			Category:            name,
			Normalized_category: name,
			Name:                prodName,
			URL:                 productURL,
			Img:                 imgSrc,
			Price:               price,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            map[string]string{},
		}

		desc := strings.TrimSpace(s.Find("p.desc").First().Text())
		if desc != "" {
			product.RawSpecs["Опис"] = desc
		}

		products = append(products, product)
	})

	return name, products, nil
}
