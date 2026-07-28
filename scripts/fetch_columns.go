package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

func main() {
	client := &http.Client{Timeout: 30 * time.Second}

	// Fetch catalog
	resp, err := client.Get("https://www.rcscomponents.kiev.ua/content.php")
	if err != nil {
		fmt.Fprintf(os.Stderr, "catalog fetch: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	var catalog []interface{}
	json.Unmarshal(body, &catalog)

	// Collect leaf g values
	type entry struct {
		g    int
		path string
	}
	var leaves []entry
	seen := map[int]bool{}

	var walk func(nodes []interface{}, path string)
	walk = func(nodes []interface{}, path string) {
		for _, n := range nodes {
			node, _ := n.(map[string]interface{})
			if node == nil {
				continue
			}
			name, _ := node["t"].(string)
			cur := name
			if path != "" {
				cur = path + "/" + name
			}
			if subs, ok := node["s"].([]interface{}); ok && len(subs) > 0 {
				walk(subs, cur)
			} else if g, ok := node["g"].(float64); ok {
				gi := int(g)
				if !seen[gi] {
					seen[gi] = true
					leaves = append(leaves, entry{gi, cur})
				}
			}
		}
	}
	walk(catalog, "")
	fmt.Fprintf(os.Stderr, "Found %d leaf categories\n", len(leaves))

	// Fetch each category's column_headers.product_descriptions
	allColumns := map[string]int{}
	exclude := map[string]bool{
		"Назва":         true,
		"Короткий опис": true,
	}

	for i, leaf := range leaves {
		url := fmt.Sprintf("https://www.rcscomponents.kiev.ua/modules.php?name=Asers_Shop&s_op=productlist_json&group_id=%d", leaf.g)
		r, err := client.Get(url)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[%d/%d] error %s: %v\n", i+1, len(leaves), leaf.path, err)
			continue
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()

		var data map[string]interface{}
		json.Unmarshal(b, &data)

		ch, _ := data["column_headers"].(map[string]interface{})
		pd, _ := ch["product_descriptions"].(map[string]interface{})
		for _, v := range pd {
			name, ok := v.(string)
			if !ok || name == "" || exclude[name] {
				continue
			}
			allColumns[name]++
		}

		if (i+1)%20 == 0 {
			fmt.Fprintf(os.Stderr, "[%d/%d] %d unique columns so far\n", i+1, len(leaves), len(allColumns))
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Sort by frequency desc
	type col struct {
		name  string
		count int
	}
	var sorted []col
	for name, count := range allColumns {
		sorted = append(sorted, col{name, count})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].count > sorted[j].count
	})

	fmt.Println("\n=== All product_descriptions columns (excluding Назва, Короткий опис) ===")
	fmt.Printf("%-50s %s\n", "Column", "Categories using it")
	fmt.Println(strings.Repeat("-", 70))
	for _, c := range sorted {
		fmt.Printf("%-50s %d\n", c.name, c.count)
	}
	fmt.Printf("\nTotal unique columns: %d\n", len(sorted))
}
