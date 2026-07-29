package kosmodrom

import (
	"log"
	"math/rand"
	"time"

	"ICFinder/internal"
)

const maxWorkers = 1

type KosmodromScraper struct{}

func init() {
	internal.Register("Kosmodrom", &KosmodromScraper{})
}

func (s *KosmodromScraper) GetName() string {
	return "kosmodrom"
}

type categoryResult struct {
	category internal.ParsedCategory
	products []internal.Product
}

func (s *KosmodromScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	limiter := make(chan struct{}, 1)
	api := NewKosmodromAPI(30*time.Second, limiter)

	entries := fetchCatalog(api)
	if len(entries) == 0 {
		log.Println("Kosmodrom: no categories found")
		return nil, nil
	}
	log.Printf("Kosmodrom: found %d leaf categories", len(entries))

	categories, products := scrapWithBanDetection(api, entries)

	log.Printf("Kosmodrom finished! Scraped %d products across %d categories",
		len(products), len(categories))
	return categories, products
}

func fetchCatalog(api *KosmodromAPI) []CatalogEntry {
	var catalog []CategoryNode
	err := api.GetJSON("https://kosmodrom.ua/api/categories", &catalog)
	if err != nil {
		log.Printf("Kosmodrom: catalog API failed: %v", err)
		return nil
	}
	entries := ParseCatalog(catalog)
	log.Printf("Kosmodrom: catalog loaded via API (%d categories)", len(entries))
	return entries
}

func scrapeCategory(api *KosmodromAPI, entry CatalogEntry) []internal.Product {
	var allProducts []internal.Product

	page := 1
	for {
		url := CategoryPageURL(entry.URL, page)

		products, lastPage := scrapeCategoryPage(api, url, entry.Path)
		if len(products) == 0 {
			break
		}
		allProducts = append(allProducts, products...)

		if lastPage > 0 && page >= lastPage {
			break
		}
		if lastPage == 0 {
			break
		}
		page++
		time.Sleep(time.Duration(800+rand.Intn(700)) * time.Millisecond)
	}

	return allProducts
}

const banPauseSeconds = 60

func scrapWithBanDetection(api *KosmodromAPI, entries []CatalogEntry) ([]internal.ParsedCategory, []internal.Product) {
	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	emptyStreak := 0

	for i, entry := range entries {
		if emptyStreak >= 3 {
			log.Printf("Kosmodrom: %d consecutive empty categories — likely banned, pausing %ds…", emptyStreak, banPauseSeconds)
			time.Sleep(time.Duration(banPauseSeconds) * time.Second)
			emptyStreak = 0
		}

		products := scrapeCategory(api, entry)
		log.Printf("[%d/%d] %s — %d products", i+1, len(entries), entry.Path, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        entry.Path,
			Normalized: entry.Path,
		})
		allProducts = append(allProducts, products...)

		if len(products) == 0 {
			emptyStreak++
		} else {
			emptyStreak = 0
		}

		time.Sleep(time.Duration(2000+rand.Intn(2000)) * time.Millisecond)
	}

	return allCategories, allProducts
}

func scrapeCategoryPage(api *KosmodromAPI, url, categoryPath string) ([]internal.Product, int) {
	var resp ProductListResponse
	err := api.GetJSON(url, &resp)
	if err != nil {
		return nil, 0
	}
	if len(resp.Items) == 0 {
		return nil, 0
	}
	products := ParseProducts(&resp, categoryPath)
	return products, resp.Paginator.LastPage
}
