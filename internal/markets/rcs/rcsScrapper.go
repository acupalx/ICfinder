package rcs

import (
	"fmt"
	"log"
	"time"

	"ICFinder/internal"
)

type RcsScraper struct{}

func init() {
	internal.Register("RCS Components", &RcsScraper{})
}

func (s *RcsScraper) GetName() string {
	return "rcs"
}

func (s *RcsScraper) ScrapAll() ([]internal.ParsedCategory, []internal.Product) {
	api := NewRcsAPI(30 * time.Second)

	var rawCatalog []interface{}
	err := api.GetJSON("https://www.rcscomponents.kiev.ua/content.php", &rawCatalog)
	if err != nil {
		log.Println("RCS catalog error:", err)
		return nil, nil
	}

	entries := ParseCatalog(rawCatalog)
	fmt.Printf("RCS: found %d leaf categories\n", len(entries))

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	for i, entry := range entries {
		fmt.Printf("[%d/%d] %s (g=%d)\n", i+1, len(entries), entry.Path, entry.G)

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        entry.Path,
			Normalized: entry.Path,
		})

		url := fmt.Sprintf(
			"https://www.rcscomponents.kiev.ua/modules.php?name=Asers_Shop&s_op=productlist_json&group_id=%d",
			entry.G,
		)

		var resp map[string]interface{}
		err := api.GetJSON(url, &resp)
		if err != nil {
			log.Printf("RCS products error (g=%d): %v", entry.G, err)
			continue
		}

		items, _ := resp["items"].([]interface{})
		if len(items) == 0 {
			continue
		}

		products := ParseProducts(resp, entry.Path)
		allProducts = append(allProducts, products...)

		time.Sleep(200 * time.Millisecond)
	}

	fmt.Printf("RCS finished! Scraped %d products across %d categories\n", len(allProducts), len(allCategories))
	return allCategories, allProducts
}
