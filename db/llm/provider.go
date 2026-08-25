package llm

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

type Provider interface {
	Chat(system, user string, jsonSchema map[string]interface{}) (string, error)
	Embed(texts []string) ([][]float64, error)
}

type Config struct {
	Provider       string  `json:"provider"`
	URL            string  `json:"url"`
	APIKey         string  `json:"api_key"`
	Model          string  `json:"model"`
	EmbeddingModel string  `json:"embedding_model"`
	Temperature    float64 `json:"temperature"`
	CtxSize        int     `json:"ctx_size"`
	MaxTokens      int     `json:"max_tokens"`
}

var LLM Provider
var Normalize Provider

func newProvider(cfg Config) Provider {
	switch cfg.Provider {
	case "openai":
		return newOpenAI(cfg)
	default:
		return newOllama(cfg)
	}
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("LLM_PROVIDER"); v != "" {
		cfg.Provider = v
	}
	if v := os.Getenv("LLM_URL"); v != "" {
		cfg.URL = v
	}
	if v := os.Getenv("LLM_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if v := os.Getenv("LLM_MODEL"); v != "" {
		cfg.Model = v
	}
	if v := os.Getenv("LLM_EMBEDDING_MODEL"); v != "" {
		cfg.EmbeddingModel = v
	}
}

func Init(cfg Config, normalizeCfg *Config) {
	applyEnvOverrides(&cfg)
	LLM = newProvider(cfg)

	if normalizeCfg != nil && normalizeCfg.Model != "" {
		applyEnvOverrides(normalizeCfg)
		Normalize = newProvider(*normalizeCfg)
	} else {
		Normalize = LLM
	}
}

func wrapSchema(fields map[string]interface{}, required []string) map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"results": map[string]interface{}{
				"type":  "array",
				"items": map[string]interface{}{
					"type":       "object",
					"properties": fields,
					"required":   required,
				},
			},
		},
		"required": []string{"results"},
	}
}

func TranslateSchema() map[string]interface{} {
	return wrapSchema(
		map[string]interface{}{
			"i":    map[string]string{"type": "integer"},
			"name": map[string]string{"type": "string"},
		},
		[]string{"i", "name"},
	)
}

func SpecsSchema() map[string]interface{} {
	return wrapSchema(
		map[string]interface{}{
			"i":   map[string]string{"type": "integer"},
			"col": map[string]string{"type": "string"},
		},
		[]string{"i", "col"},
	)
}

var reThinkBlock = regexp.MustCompile(`(?s)<think>.*?</think>`)
var reUnclosedThink = regexp.MustCompile(`(?s)<think>.*`)

func ExtractJSONArray(raw string) string {
	stripped := reThinkBlock.ReplaceAllString(raw, "")
	stripped = reUnclosedThink.ReplaceAllString(stripped, "")
	stripped = strings.TrimSpace(stripped)

	candidates := []string{stripped, raw}
	for _, s := range candidates {
		if s == "" {
			continue
		}

		var wrapper map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(s)), &wrapper) == nil {
			for _, key := range []string{"results", "result", "data", "output"} {
				if v, ok := wrapper[key]; ok && len(v) > 0 && v[0] == '[' {
					return string(v)
				}
			}
			if len(wrapper) == 1 {
				for _, v := range wrapper {
					if len(v) > 0 && v[0] == '[' {
						return string(v)
					}
				}
			}
		}

		trimmed := strings.TrimSpace(s)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			if endIdx := strings.LastIndex(trimmed, "]"); endIdx >= 0 {
				return trimmed[:endIdx+1]
			}
		}

		lastClose := strings.LastIndex(s, "]")
		if lastClose < 0 {
			continue
		}
		depth := 0
		for i := lastClose; i >= 0; i-- {
			if s[i] == ']' {
				depth++
			} else if s[i] == '[' {
				depth--
				if depth == 0 {
					candidate := s[i : lastClose+1]
					var test []json.RawMessage
					if json.Unmarshal([]byte(candidate), &test) == nil {
						return candidate
					}
				}
			}
		}
	}
	return stripped
}
