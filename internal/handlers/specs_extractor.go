package handlers

import (
	"ICFinder/db"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

const specsModel = "qwen:14b"

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Format   string        `json:"format"`
	Stream   bool          `json:"stream"`
}

type chatResponse struct {
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
}

type extractedSpecs struct {
	Manufacturer string   `json:"manufacturer"`
	PartFamily   string   `json:"part_family"`
	Package      string   `json:"package"`
	VoltageMin   *float64 `json:"voltage_min"`
	VoltageMax   *float64 `json:"voltage_max"`
	CurrentMax   *float64 `json:"current_max"`
	PowerMax     *float64 `json:"power_max"`
	PinCount     *int     `json:"pin_count"`
	TempMin      *int     `json:"temp_min"`
	TempMax      *int     `json:"temp_max"`
	Frequency    *float64 `json:"frequency"`
	Capacitance  string   `json:"capacitance"`
	Resistance   string   `json:"resistance"`
	Tolerance    string   `json:"tolerance"`
	Dielectric   string   `json:"dielectric"`
	FormFactor   string   `json:"form_factor"`
	Series       string   `json:"series"`
}

const specsSystemPrompt = `You extract structured specs from electronics component data. Input is JSON with product specifications, often in Ukrainian.

Return ONLY a JSON object with these fields:
- "manufacturer": string — company name (e.g. "Texas Instruments", "Samsung", "STMicroelectronics")
- "part_family": string — component family base (e.g. "STM32" from "STM32H523CET6", "ATmega" from "ATmega328P")
- "package": string — package type (e.g. "MSOP-8", "SOT-23-3", "DIP-8", "0402", "QFP-48")
- "voltage_min": number or null — minimum voltage in Volts
- "voltage_max": number or null — maximum voltage in Volts
- "current_max": number or null — maximum current in Amperes (convert mA to A: 500mA = 0.5)
- "power_max": number or null — maximum power in Watts (convert mW to W)
- "pin_count": integer or null
- "temp_min": integer or null — min operating temperature °C
- "temp_max": integer or null — max operating temperature °C
- "frequency": number or null — in Hz (1kHz=1000, 1MHz=1000000, 1GHz=1000000000)
- "capacitance": string with units (e.g. "10nF", "100µF") or "-"
- "resistance": string with units (e.g. "10kΩ", "4.7MΩ") or "-"
- "tolerance": string (e.g. "±10%") or "-"
- "dielectric": string (e.g. "X7R", "C0G") or "-"
- "form_factor": string or "-"
- "series": string or "-"

Use "-" for unknown string fields, null for unknown numeric fields.
Common Ukrainian keys: Виробник=manufacturer, Корпус/Тип корпусу=package, Ємність=capacitance, Напруга=voltage, Допуск/Точність=tolerance, Діелектрик=dielectric, Температура=temperature range, Серія=series, Живлення=supply voltage.`

func callOllamaChat(rawJSON string) (*extractedSpecs, error) {
	req := chatRequest{
		Model: specsModel,
		Messages: []chatMessage{
			{Role: "system", Content: specsSystemPrompt},
			{Role: "user", Content: rawJSON},
		},
		Format: "json",
		Stream: false,
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Post("http://localhost:11434/api/chat", "application/json", bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("ollama request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != 200 {
		preview := string(respBody)
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return nil, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, preview)
	}

	var chatResp chatResponse
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return nil, fmt.Errorf("parse chat response: %w", err)
	}

	var specs extractedSpecs
	if err := json.Unmarshal([]byte(chatResp.Message.Content), &specs); err != nil {
		return nil, fmt.Errorf("parse specs JSON: %w (raw: %s)", err, chatResp.Message.Content[:min(len(chatResp.Message.Content), 200)])
	}

	return &specs, nil
}

func dash(s string) sql.NullString {
	if s == "" || s == "-" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func ExtractSpecsAI(sse *sseWriter) (int, error) {
	rows, err := db.DB.Query(`
		SELECT ups.unified_id, ups.raw_merged
		FROM unified_product_specs ups
		WHERE ups.raw_merged IS NOT NULL
		  AND ups.manufacturer IS NULL
		ORDER BY ups.unified_id
	`)
	if err != nil {
		return 0, fmt.Errorf("query specs: %w", err)
	}
	defer rows.Close()

	type row struct {
		id  int
		raw string
	}
	var items []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.raw); err != nil {
			continue
		}
		items = append(items, r)
	}

	if len(items) == 0 {
		sse.log("No specs to extract (all already processed)")
		return 0, nil
	}

	sse.log(fmt.Sprintf("Extracting specs for %d unified groups via %s…", len(items), specsModel))

	// Test Ollama connectivity
	_, testErr := callOllamaChat(`{"test": "value"}`)
	if testErr != nil {
		return 0, fmt.Errorf("ollama test failed (is %s pulled?): %w", specsModel, testErr)
	}

	extracted := 0
	errors := 0

	for i, item := range items {
		specs, err := callOllamaChat(item.raw)
		if err != nil {
			log.Printf("Extract specs error for unified_id %d: %v", item.id, err)
			errors++
			continue
		}

		_, err = db.DB.Exec(`
			UPDATE unified_product_specs SET
				manufacturer = $2,
				part_family  = $3,
				package      = $4,
				voltage_min  = $5,
				voltage_max  = $6,
				current_max  = $7,
				power_max    = $8,
				pin_count    = $9,
				temp_min     = $10,
				temp_max     = $11,
				frequency    = $12,
				capacitance  = $13,
				resistance   = $14,
				tolerance    = $15,
				dielectric   = $16,
				form_factor  = $17,
				series       = $18
			WHERE unified_id = $1
		`, item.id,
			dash(specs.Manufacturer),
			dash(specs.PartFamily),
			dash(specs.Package),
			specs.VoltageMin,
			specs.VoltageMax,
			specs.CurrentMax,
			specs.PowerMax,
			specs.PinCount,
			specs.TempMin,
			specs.TempMax,
			specs.Frequency,
			dash(specs.Capacitance),
			dash(specs.Resistance),
			dash(specs.Tolerance),
			dash(specs.Dielectric),
			dash(specs.FormFactor),
			dash(specs.Series),
		)
		if err != nil {
			log.Printf("Update specs error for unified_id %d: %v", item.id, err)
			errors++
			continue
		}

		extracted++
		if (i+1)%25 == 0 || i+1 == len(items) {
			sse.log(fmt.Sprintf("Specs extraction: %d/%d done (%d errors)", extracted, len(items), errors))
		}
	}

	sse.log(fmt.Sprintf("Specs extraction complete: %d extracted, %d errors", extracted, errors))
	return extracted, nil
}
