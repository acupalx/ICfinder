package kosmodrom

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

type KosmodromAPI struct {
	client  *http.Client
	limiter chan struct{}
}

func NewKosmodromAPI(timeout time.Duration, limiter chan struct{}) *KosmodromAPI {
	return &KosmodromAPI{
		client:  &http.Client{Timeout: timeout},
		limiter: limiter,
	}
}

func (api *KosmodromAPI) doRequest(url string, xhr bool) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/127.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "uk-UA,uk;q=0.9,en;q=0.8")
	req.Header.Set("Referer", "https://www.kosmodrom.ua/")

	if xhr {
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	} else {
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	}

	var resp *http.Response
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 5 * time.Second
			log.Printf("Kosmodrom retry %d/3 after %s: %s", attempt, delay, url)
			time.Sleep(delay)
		}
		api.limiter <- struct{}{}
		resp, err = api.client.Do(req)
		time.Sleep(500 * time.Millisecond)
		<-api.limiter
		if err != nil {
			continue
		}
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			resp.Body.Close()
			resp = nil
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("all retries failed for %s", url)
	}
	return resp, nil
}

func (api *KosmodromAPI) GetJSON(url string, target interface{}) error {
	resp, err := api.doRequest(url, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		preview := string(bodyBytes)
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, preview)
	}

	return json.Unmarshal(bodyBytes, target)
}

func (api *KosmodromAPI) GetDoc(url string) (*goquery.Document, error) {
	resp, err := api.doRequest(url, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return goquery.NewDocumentFromReader(resp.Body)
}

func cleanText(s string) string {
	return strings.TrimSpace(s)
}
