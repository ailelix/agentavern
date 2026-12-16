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

// ErrRemoteModelListUnsupported indicates that a provider source uses catalog/manual models rather than remote listing.
var ErrRemoteModelListUnsupported = errors.New("llm: provider does not support remote model listing")

// ListModels queries the upstream provider's model listing endpoint and returns available model IDs.
// Any returned error has provider secrets redacted via SanitizeError.
func ListModels(ctx context.Context, p *model.Provider) ([]string, error) {
	if p == nil {
		return nil, errors.New("llm: provider is nil")
	}
	if !model.SourceSupportsRemoteModels(p.Source) {
		return nil, ErrRemoteModelListUnsupported
	}

	secrets := p.Secrets.Values()
	apiKey := p.Secrets.APIKey
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")

	var endpoint string
	switch p.Source {
	case model.SourceCustomOpenAIChat, model.SourceCustomOpenAIResponses,
		model.SourceMistral, model.SourceXAI, model.SourceDeepSeek, model.SourceGroq, model.SourceOpenRouter:
		if base == "" {
			base = model.DefaultBaseURLForSource(p.Source, p.Config)
		}
		endpoint = base + "/models"
	case model.SourceCustomAnthropic:
		if base == "" {
			base = model.DefaultBaseURLForSource(p.Source, p.Config)
		}
		endpoint = base + "/v1/models"
	case model.SourceCustomGemini:
		if base == "" {
			base = model.DefaultBaseURLForSource(p.Source, p.Config)
		}
		endpoint = base + "/v1beta/models?key=" + url.QueryEscape(apiKey)
	case model.SourceCohere:
		if base == "" {
			base = "https://api.cohere.com"
		}
		endpoint = base + "/v1/models?endpoint=chat"
	default:
		return nil, ErrRemoteModelListUnsupported
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}
	switch p.Source {
	case model.SourceCustomAnthropic:
		if apiKey != "" {
			req.Header.Set("x-api-key", apiKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	case model.SourceCustomGemini:
		// Key is passed via query string.
	default:
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, SanitizeError(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))), secrets...)
	}

	if p.Source == model.SourceCustomGemini || p.Source == model.SourceCohere {
		var res struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, SanitizeError(fmt.Errorf("decode %s models: %w", p.Source, err), secrets...)
		}
		out := make([]string, 0, len(res.Models))
		seen := make(map[string]struct{}, len(res.Models))
		for _, m := range res.Models {
			id := strings.TrimSpace(m.Name)
			if p.Source == model.SourceCustomGemini {
				id = strings.TrimPrefix(id, "models/")
			}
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
		return nil, SanitizeError(fmt.Errorf("decode models: %w", err), secrets...)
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
