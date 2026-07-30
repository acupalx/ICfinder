package kosmodrom

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
	utls "github.com/refraction-networking/utls"

	"ICFinder/internal"
)

var productsAttrRe = regexp.MustCompile(`:products="([^"]+)"`)
var paginatorAttrRe = regexp.MustCompile(`:paginator="([^"]+)"`)

var errBanned = errors.New("banned (403)")

type htmlPaginator struct {
	LastPage int `json:"lastPage"`
}

var userAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
}

var acceptLanguages = []string{
	"uk-UA,uk;q=0.9,en-US;q=0.8,en;q=0.7",
	"uk,en-US;q=0.9,en;q=0.8",
	"ru-UA,ru;q=0.9,uk;q=0.8,en;q=0.7",
	"uk-UA,uk;q=0.9,ru;q=0.8,en-US;q=0.7,en;q=0.6",
	"en-US,en;q=0.9,uk;q=0.8",
}

type browserProfile struct {
	ua   string
	lang string
}

func pickProfile() browserProfile {
	return browserProfile{
		ua:   userAgents[rand.Intn(len(userAgents))],
		lang: acceptLanguages[rand.Intn(len(acceptLanguages))],
	}
}

func newUtlsTransport() *http.Transport {
	return &http.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				host = addr
			}

			tcpConn, err := net.DialTimeout(network, addr, 15*time.Second)
			if err != nil {
				return nil, err
			}

			config := &utls.Config{
				ServerName: host,
				MinVersion: tls.VersionTLS12,
			}
			tlsConn := utls.UClient(tcpConn, config, utls.HelloCustom)

			spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
			if err != nil {
				tcpConn.Close()
				return nil, err
			}
			for _, ext := range spec.Extensions {
				if alpn, ok := ext.(*utls.ALPNExtension); ok {
					alpn.AlpnProtocols = []string{"http/1.1"}
				}
			}
			if err := tlsConn.ApplyPreset(&spec); err != nil {
				tcpConn.Close()
				return nil, err
			}

			if err := tlsConn.HandshakeContext(ctx); err != nil {
				tcpConn.Close()
				return nil, err
			}
			return tlsConn, nil
		},
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func fetchCategoryHTML(client *http.Client, url string, profile browserProfile, referer string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", profile.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", profile.lang)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	req.Header.Set("Referer", referer)
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Cache-Control", "max-age=0")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == 403 {
		return nil, errBanned
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var reader io.Reader = resp.Body
	switch resp.Header.Get("Content-Encoding") {
	case "br":
		reader = brotli.NewReader(resp.Body)
	case "gzip":
		gr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gr.Close()
		reader = gr
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}

	return body, nil
}

func extractProductsFromHTML(body []byte) ([]ProductItem, int) {
	content := string(body)

	match := productsAttrRe.FindStringSubmatch(content)
	if match == nil {
		return nil, 0
	}

	decoded := html.UnescapeString(match[1])
	var items []ProductItem
	if err := json.Unmarshal([]byte(decoded), &items); err != nil {
		log.Printf("Kosmodrom HTML: parse products error: %v", err)
		return nil, 0
	}

	lastPage := 1
	pagMatch := paginatorAttrRe.FindStringSubmatch(content)
	if pagMatch != nil {
		pagDecoded := html.UnescapeString(pagMatch[1])
		var pag htmlPaginator
		if json.Unmarshal([]byte(pagDecoded), &pag) == nil && pag.LastPage > 0 {
			lastPage = pag.LastPage
		}
	}

	return items, lastPage
}

func scrapeCategoryHTML(client *http.Client, entry CatalogEntry, profile browserProfile) ([]internal.Product, error) {
	var allProducts []internal.Product

	referer := "https://kosmodrom.ua/"
	body, err := fetchCategoryHTML(client, entry.URL, profile, referer)
	if err != nil {
		return nil, err
	}

	items, lastPage := extractProductsFromHTML(body)
	if len(items) > 0 {
		resp := &ProductListResponse{Items: items}
		allProducts = append(allProducts, ParseProducts(resp, entry.Path)...)
	}

	nextPause := 500
	for page := 2; page <= lastPage; page++ {
		if len(allProducts) >= nextPause {
			cooldown := 50 + rand.Intn(20)
			log.Printf("Kosmodrom HTML: %d products in %s — cooling down %ds…", len(allProducts), entry.Path, cooldown)
			time.Sleep(time.Duration(cooldown) * time.Second)
			nextPause += 500
		}

		pageURL := fmt.Sprintf("%s?page=%d", entry.URL, page)
		referer = entry.URL
		if page > 2 {
			referer = fmt.Sprintf("%s?page=%d", entry.URL, page-1)
		}

		body, err = fetchCategoryHTML(client, pageURL, profile, referer)
		if err != nil {
			if errors.Is(err, errBanned) {
				return allProducts, errBanned
			}
			log.Printf("Kosmodrom HTML page %d error %s: %v", page, entry.Path, err)
			break
		}

		items, _ := extractProductsFromHTML(body)
		if len(items) == 0 {
			break
		}
		resp := &ProductListResponse{Items: items}
		allProducts = append(allProducts, ParseProducts(resp, entry.Path)...)

		time.Sleep(time.Duration(2000+rand.Intn(2000)) * time.Millisecond)
	}

	return allProducts, nil
}

func ScrapAllHTML(entries []CatalogEntry) ([]internal.ParsedCategory, []internal.Product) {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Timeout:   30 * time.Second,
		Jar:       jar,
		Transport: newUtlsTransport(),
	}

	rand.Shuffle(len(entries), func(i, j int) {
		entries[i], entries[j] = entries[j], entries[i]
	})

	profile := pickProfile()
	log.Printf("Kosmodrom HTML: using UA=%s", profile.ua[:40]+"…")

	var allCategories []internal.ParsedCategory
	var allProducts []internal.Product

	for i, entry := range entries {
		if strings.TrimSpace(entry.URL) == "" {
			continue
		}

		products, err := scrapeCategoryHTML(client, entry, profile)
		log.Printf("[%d/%d] %s — %d products", i+1, len(entries), entry.Path, len(products))

		allCategories = append(allCategories, internal.ParsedCategory{
			URL:        entry.Path,
			Normalized: entry.Path,
		})
		allProducts = append(allProducts, products...)

		if errors.Is(err, errBanned) {
			log.Printf("Kosmodrom HTML: got 403 — banned, stopping. Scraped %d products so far.", len(allProducts))
			break
		}

		time.Sleep(time.Duration(3000+rand.Intn(4000)) * time.Millisecond)
	}

	return allCategories, allProducts
}
