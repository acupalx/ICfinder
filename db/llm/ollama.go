package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type ollama struct {
	cfg Config
}

func newOllama(cfg Config) *ollama {
	return &ollama{cfg: cfg}
}

func (o *ollama) Chat(system, user string, jsonSchema map[string]interface{}) (string, error) {
	messages := []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	}

	body := map[string]interface{}{
		"model":    o.cfg.Model,
		"stream":   false,
		"messages": messages,
		"options": map[string]interface{}{
			"temperature": o.cfg.Temperature,
			"num_ctx":     o.cfg.CtxSize,
			"num_predict": o.cfg.MaxTokens,
		},
	}
	if jsonSchema != nil {
		body["format"] = jsonSchema
	}

	reqBody, _ := json.Marshal(body)

	resp, err := http.Post(o.cfg.URL+"/api/chat", "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("ollama http: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var chat struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &chat); err != nil {
		return "", fmt.Errorf("ollama unmarshal: %w (raw: %.200s)", err, string(raw))
	}
	if chat.Error != "" {
		return "", fmt.Errorf("ollama error: %s", chat.Error)
	}

	return chat.Message.Content, nil
}

func (o *ollama) Embed(texts []string) ([][]float64, error) {
	reqBody, _ := json.Marshal(map[string]interface{}{
		"model": o.cfg.EmbeddingModel,
		"input": texts,
	})

	resp, err := http.Post(o.cfg.URL+"/api/embed", "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, fmt.Errorf("ollama embed request: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 200 {
		preview := string(raw)
		if len(preview) > 300 {
			preview = preview[:300]
		}
		return nil, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, preview)
	}

	var result struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	if len(result.Embeddings) == 0 {
		return nil, fmt.Errorf("ollama returned 0 embeddings for %d inputs", len(texts))
	}

	return result.Embeddings, nil
}
