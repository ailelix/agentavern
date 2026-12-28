package llm

import (
	"errors"
	"testing"
)

func TestIsContextOverflowError(t *testing.T) {
	positives := []string{
		`openai: {"error":{"code":"context_length_exceeded","message":"This model's maximum context length is 128000 tokens."}}`,
		`anthropic: prompt is too long: 210000 tokens > 200000 maximum`,
		`google: The input token count (150000) exceeds the maximum number of tokens allowed (128000)`,
		`openrouter: Requested input length exceeds the context window of this model`,
		`HTTP 400: Request too large for model: too many tokens`,
		`provider: prompt token count exceeds model's max input`,
	}
	for _, msg := range positives {
		if !IsContextOverflowError(errors.New(msg)) {
			t.Fatalf("expected overflow=true for %q", msg)
		}
	}

	negatives := []error{
		nil,
		errors.New("HTTP 429: rate limit exceeded"),
		errors.New("HTTP 401: invalid api key"),
		errors.New("context canceled"),
		errors.New("EOF"),
		errors.New("request too large: image exceeds 5MB"),
	}
	for _, err := range negatives {
		if IsContextOverflowError(err) {
			t.Fatalf("expected overflow=false for %v", err)
		}
	}
}
