package kosmodrom

import (
	"database/sql"
	"regexp"
	"strconv"
	"strings"

	"ICFinder/internal"

	"github.com/PuerkitoBio/goquery"
)

func ParseCatalogHTML(doc *goquery.Document) []CatalogEntry {
	var entries []CatalogEntry
	seen := map[string]bool{}

	doc.Find(".catalog-item").Each(func(_ int, topItem *goquery.Selection) {
		topName := cleanText(topItem.Find(".item-header a").First().Text())
		if topName == "" {
			return
		}

		topItem.Find("ul.item-list > li").Each(func(_ int, midLi *goquery.Selection) {
			midLink := midLi.Children().Filter("a").First()
			midName := cleanText(midLink.Text())
			if midName == "" {
				return
			}

			subList := midLi.Children().Filter("ul.item-list")
			if subList.Length() > 0 {
				subList.Find("> li > a").Each(func(_ int, leafA *goquery.Selection) {
					href, exists := leafA.Attr("href")
					leafName := cleanText(leafA.Text())
					if !exists || leafName == "" {
						return
					}
					path := topName + "/" + midName + "/" + leafName
					if !seen[href] {
						seen[href] = true
						entries = append(entries, CatalogEntry{URL: href, Path: path})
					}
				})
			} else {
				href, exists := midLink.Attr("href")
				if !exists {
					return
				}
				path := topName + "/" + midName
				if !seen[href] {
					seen[href] = true
					entries = append(entries, CatalogEntry{URL: href, Path: path})
				}
			}
		})
	})

	return entries
}

var htmlPriceRe = regexp.MustCompile(`[\d]+[,.]?\d*`)

func parseHTMLPrice(text string) string {
	text = strings.ReplaceAll(text, " ", "")
	text = strings.ReplaceAll(text, " ", "")
	text = strings.TrimSpace(text)
	m := htmlPriceRe.FindString(text)
	if m == "" {
		return ""
	}
	return strings.ReplaceAll(m, ",", ".")
}

func ParseProductCardsHTML(doc *goquery.Document, categoryPath string) []internal.Product {
	var products []internal.Product

	doc.Find(".product-card-horizontal").Each(func(_ int, card *goquery.Selection) {
		titleLink := card.Find(".top-part a.product-title").First()
		name := cleanText(titleLink.Text())
		if name == "" {
			return
		}

		href, _ := titleLink.Attr("href")

		var imgSrc string
		card.Find("img").Each(func(_ int, img *goquery.Selection) {
			if imgSrc != "" {
				return
			}
			src, exists := img.Attr("src")
			if !exists {
				return
			}
			if strings.Contains(src, "copy.png") || strings.Contains(src, "icon") {
				return
			}
			if strings.HasPrefix(src, "/") {
				src = "https://kosmodrom.ua" + src
			}
			imgSrc = src
		})

		priceText := cleanText(card.Find(".product-prices .other-price .price b").First().Text())
		price := parseHTMLPrice(priceText)
		if price == "" {
			priceText = cleanText(card.Find(".product-prices .main-price .price").First().Text())
			price = parseHTMLPrice(priceText)
		}

		caseType := cleanText(card.Find(".case-type .bold").First().Text())

		specs := map[string]string{}
		if caseType != "" {
			specs["Тип корпусу"] = caseType
		}

		product := internal.Product{
			Category:            categoryPath,
			Normalized_category: categoryPath,
			Name:                name,
			Currency:            "UAH",
			MinQuantity:         1,
			RawSpecs:            specs,
		}

		if href != "" {
			if strings.HasPrefix(href, "/") {
				href = "https://kosmodrom.ua" + href
			}
			product.URL = href
		}
		product.Img = imgSrc

		if price != "" {
			product.Price = sql.NullString{String: price, Valid: true}
		}

		products = append(products, product)
	})

	return products
}

func ParseMaxPageHTML(doc *goquery.Document) int {
	maxPage := 1
	doc.Find(".pagination-wrapper .uk-pagination li").Each(func(_ int, li *goquery.Selection) {
		if li.HasClass("uk-active") {
			if n, err := strconv.Atoi(cleanText(li.Find("span").Text())); err == nil && n > maxPage {
				maxPage = n
			}
			return
		}
		text := cleanText(li.Find("a").Text())
		if n, err := strconv.Atoi(text); err == nil && n > maxPage {
			maxPage = n
		}
	})
	return maxPage
}
