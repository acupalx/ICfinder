package kosmodrom

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"ICFinder/internal"
)

const maxWorkers = 2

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

	jobs := make(chan int, len(entries))
	results := make(chan categoryResult, len(entries))
	var wg sync.WaitGroup
	var done int32

	for w := 0; w < maxWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			workerAPI := NewKosmodromAPI(30*time.Second, limiter)
			for i := range jobs {
				entry := entries[i]
				products := scrapeCategory(workerAPI, entry)
				n := atomic.AddInt32(&done, 1)
				log.Printf("[%d/%d] %s — %d products", n, len(entries), entry.Path, len(products))

				results <- categoryResult{
					category: internal.ParsedCategory{
						URL:        entry.Path,
						Normalized: entry.Path,
					},
					products: products,
				}
			}
		}()
	}

	for i := range entries {
		jobs <- i
	}
	close(jobs)

	go func() {
		wg.Wait()
		close(results)
	}()

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product
	for r := range results {
		allCategories = append(allCategories, r.category)
		allProducts = append(allProducts, r.products...)
	}

	log.Printf("Kosmodrom finished! Scraped %d products across %d categories",
		len(allProducts), len(allCategories))
	return allCategories, allProducts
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
		time.Sleep(1 * time.Second)
	}

	return allProducts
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
