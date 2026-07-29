package rcs

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type RcsAPI struct {
	client *http.Client
}

func NewRcsAPI(timeout time.Duration) *RcsAPI {
	return &RcsAPI{
		client: &http.Client{Timeout: timeout},
	}
}

func (api *RcsAPI) GetJSON(url string, target interface{}) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/127.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "uk-UA,uk;q=0.9,en;q=0.8")
	req.Header.Set("Referer", "https://www.rcscomponents.kiev.ua/")

	resp, err := api.client.Do(req)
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
		fmt.Printf("RCS error %d: %s\n", resp.StatusCode, preview)
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return json.Unmarshal(bodyBytes, target)
}
