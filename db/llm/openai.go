package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type openai struct {
	cfg Config
}

func newOpenAI(cfg Config) *openai {
	return &openai{cfg: cfg}
}

func (o *openai) Chat(system, user string, jsonSchema map[string]interface{}) (string, error) {
	messages := []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	}

	body := map[string]interface{}{
		"model":       o.cfg.Model,
		"messages":    messages,
		"temperature": o.cfg.Temperature,
		"stream":      false,
	}
	if o.cfg.MaxTokens > 0 {
		body["max_tokens"] = o.cfg.MaxTokens
	}
	if jsonSchema != nil {
		body["response_format"] = map[string]interface{}{
			"type": "json_schema",
			"json_schema": map[string]interface{}{
				"name":   "result",
				"schema": jsonSchema,
				"strict": true,
			},
		}
	}

	reqBody, _ := json.Marshal(body)

	req, err := http.NewRequest("POST", o.cfg.URL+"/chat/completions", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("openai http: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 200 {
		preview := string(raw)
		if len(preview) > 500 {
			preview = preview[:500]
		}
		return "", fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, preview)
	}

	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("parse response: %w (raw: %.200s)", err, string(raw))
	}
	if result.Error != nil {
		return "", fmt.Errorf("openai error: %s", result.Error.Message)
	}
	if len(result.Choices) == 0 {
		return "", fmt.Errorf("openai returned 0 choices")
	}

	return result.Choices[0].Message.Content, nil
}

func (o *openai) Embed(texts []string) ([][]float64, error) {
	body := map[string]interface{}{
		"model": o.cfg.EmbeddingModel,
		"input": texts,
	}

	reqBody, _ := json.Marshal(body)

	req, err := http.NewRequest("POST", o.cfg.URL+"/embeddings", bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai embed http: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 200 {
		preview := string(raw)
		if len(preview) > 300 {
			preview = preview[:300]
		}
		return nil, fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, preview)
	}

	var result struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse embed response: %w", err)
	}

	embeddings := make([][]float64, len(result.Data))
	for i, d := range result.Data {
		embeddings[i] = d.Embedding
	}

	if len(embeddings) == 0 {
		return nil, fmt.Errorf("openai returned 0 embeddings for %d inputs", len(texts))
	}

	return embeddings, nil
}
