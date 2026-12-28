package llm

import "strings"

// IsContextOverflowError reports whether err indicates the upstream model rejected
// a request because its prompt exceeded the context window limit.
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"context_length_exceeded",
		"maximum context length",
		"context window",
		"prompt is too long",
		"input length exceeds",
		"exceeds the maximum number of tokens",
		"exceeds the context",
		"exceeds maximum input",
		"exceeds model's max",
		"too many tokens",
		"token limit exceeded",
		"maximum number of tokens",
		"prompt token count",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	if strings.Contains(msg, "request too large") && (strings.Contains(msg, "token") || strings.Contains(msg, "context")) {
		return true
	}
	return false
}
