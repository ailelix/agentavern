package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	defaultOpenAIBaseURL    = "https://api.openai.com/v1"
	defaultAnthropicBaseURL = "https://api.anthropic.com"
	defaultGeminiBaseURL    = "https://generativelanguage.googleapis.com"
)

// ListModels queries the upstream provider's model listing endpoint and returns available model IDs.
// Any returned error has p.APIKey redacted via sanitizeError.
func ListModels(ctx context.Context, p *model.Provider) ([]string, error) {
	if p == nil {
		return nil, errors.New("llm: provider is nil")
	}

	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	var endpoint string
	switch p.Type {
	case "openai_chat", "openai_responses":
		if base == "" {
			base = defaultOpenAIBaseURL
		}
		endpoint = base + "/models"
	case "anthropic":
		if base == "" {
			base = defaultAnthropicBaseURL
		}
		endpoint = base + "/v1/models"
	case "gemini":
		if base == "" {
			base = defaultGeminiBaseURL
		}
		endpoint = base + "/v1beta/models?key=" + url.QueryEscape(p.APIKey)
	default:
		return nil, fmt.Errorf("llm: unsupported provider type %q", p.Type)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, sanitizeError(err, p.APIKey)
	}
	switch p.Type {
	case "openai_chat", "openai_responses":
		if p.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}
	case "anthropic":
		if p.APIKey != "" {
			req.Header.Set("x-api-key", p.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, sanitizeError(err, p.APIKey)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, sanitizeError(err, p.APIKey)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, sanitizeError(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))), p.APIKey)
	}

	if p.Type == "gemini" {
		var res struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, sanitizeError(fmt.Errorf("decode gemini models: %w", err), p.APIKey)
		}
		out := make([]string, 0, len(res.Models))
		seen := make(map[string]struct{}, len(res.Models))
		for _, m := range res.Models {
			id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
		return out, nil
	}

	var res struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, sanitizeError(fmt.Errorf("decode models: %w", err), p.APIKey)
	}
	out := make([]string, 0, len(res.Data))
	seen := make(map[string]struct{}, len(res.Data))
	for _, m := range res.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}
