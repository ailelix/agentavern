package llm

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// geminiSkipThoughtSignatureValidator is Google's documented fallback sentinel for
// Gemini 3+ functionCall parts whose original thoughtSignature is unavailable
// (synthetic/replayed tool calls, cross-model history, or streaming chunks where
// Gemini omitted the signature on a functionCall part).
const geminiSkipThoughtSignatureValidator = "skip_thought_signature_validator"

type geminiThoughtSignatureTransport struct {
	base http.RoundTripper
}

func newGeminiHTTPClient() *http.Client {
	return &http.Client{
		Transport: &geminiThoughtSignatureTransport{base: http.DefaultTransport},
	}
}

func (t *geminiThoughtSignatureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if req.Method != http.MethodPost || req.Body == nil {
		return base.RoundTrip(req)
	}
	ct := strings.ToLower(req.Header.Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "json") {
		return base.RoundTrip(req)
	}

	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}

	outBody := raw
	patched, inherited, fallback, changed := patchGeminiFunctionCallSignatures(raw)
	if changed {
		outBody = patched
		if fallback > 0 {
			slog.Warn("gemini request missing thoughtSignature on functionCall; injected fallback",
				"inherited", inherited,
				"fallback", fallback,
			)
		} else if inherited > 0 {
			slog.Debug("gemini request inherited thoughtSignature from sibling part",
				"inherited", inherited,
			)
		}
	}

	cloned := req.Clone(req.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(outBody))
	cloned.ContentLength = int64(len(outBody))
	cloned.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(outBody)), nil
	}
	return base.RoundTrip(cloned)
}

// patchGeminiFunctionCallSignatures ensures the first functionCall part in every
// model turn of a Gemini generateContent/streamGenerateContent request carries a
// thoughtSignature. When missing, it first inherits a real thoughtSignature from
// another part in the same model turn (e.g. a preceding thought part); only when
// no real signature exists in that turn does it fall back to Google's documented
// skip_thought_signature_validator sentinel.
func patchGeminiFunctionCallSignatures(raw []byte) (patched []byte, inherited int, fallback int, changed bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return raw, 0, 0, false
	}

	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return raw, 0, 0, false
	}
	contents, ok := doc["contents"].([]any)
	if !ok || len(contents) == 0 {
		return raw, 0, 0, false
	}

	for _, item := range contents {
		turn, ok := item.(map[string]any)
		if !ok || turn["role"] != "model" {
			continue
		}
		parts, ok := turn["parts"].([]any)
		if !ok || len(parts) == 0 {
			continue
		}

		firstFCIdx := -1
		siblingSig := ""
		for i, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			if firstFCIdx < 0 && part["functionCall"] != nil {
				firstFCIdx = i
			}
			if siblingSig == "" {
				if sig := extractPartThoughtSignature(part); sig != "" {
					siblingSig = sig
				}
			}
		}
		if firstFCIdx < 0 {
			continue
		}

		firstFC, _ := parts[firstFCIdx].(map[string]any)
		if extractPartThoughtSignature(firstFC) != "" {
			continue
		}

		if siblingSig != "" {
			firstFC["thoughtSignature"] = siblingSig
			inherited++
		} else {
			firstFC["thoughtSignature"] = geminiSkipThoughtSignatureValidator
			fallback++
		}
		changed = true
	}

	if !changed {
		return raw, 0, 0, false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return raw, 0, 0, false
	}
	return encoded, inherited, fallback, true
}

func extractPartThoughtSignature(part map[string]any) string {
	if sig, ok := part["thoughtSignature"].(string); ok && sig != "" {
		return sig
	}
	if sig, ok := part["thought_signature"].(string); ok && sig != "" {
		return sig
	}
	return ""
}
