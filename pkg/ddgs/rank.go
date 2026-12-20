// Ported from github.com/deedy5/ddgs (MIT License, Copyright (c) deedy5).
package ddgs

import (
	"strings"
	"unicode"
)

const minTokenLength = 3

func rankResults(docs []Result, query string) []Result {
	tokens := extractQueryTokens(query)

	var wikiHits, both, titleOnly, bodyOnly, neither []Result
	for _, doc := range docs {
		if strings.Contains(doc.Title, "Category:") && strings.Contains(doc.Title, "Wikimedia") {
			continue
		}
		if strings.Contains(doc.Href, "wikipedia.org") {
			wikiHits = append(wikiHits, doc)
			continue
		}

		hitTitle := hasAnyToken(doc.Title, tokens)
		hitBody := hasAnyToken(doc.Body, tokens)

		switch {
		case hitTitle && hitBody:
			both = append(both, doc)
		case hitTitle:
			titleOnly = append(titleOnly, doc)
		case hitBody:
			bodyOnly = append(bodyOnly, doc)
		default:
			neither = append(neither, doc)
		}
	}

	out := make([]Result, 0, len(docs))
	out = append(out, wikiHits...)
	out = append(out, both...)
	out = append(out, titleOnly...)
	out = append(out, bodyOnly...)
	out = append(out, neither...)
	return out
}

func extractQueryTokens(query string) []string {
	lower := strings.ToLower(query)
	seen := make(map[string]struct{})
	var tokens []string
	add := func(tok string) {
		if tok == "" {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		tokens = append(tokens, tok)
	}

	var wordBuf []rune
	var cjkBuf []rune
	flushWord := func() {
		if len([]rune(string(wordBuf))) >= minTokenLength {
			add(string(wordBuf))
		}
		wordBuf = wordBuf[:0]
	}
	flushCJK := func() {
		if len(cjkBuf) > 0 {
			add(string(cjkBuf))
		}
		cjkBuf = cjkBuf[:0]
	}

	for _, r := range lower {
		switch {
		case isCJK(r):
			flushWord()
			cjkBuf = append(cjkBuf, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			flushCJK()
			wordBuf = append(wordBuf, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func hasAnyToken(text string, tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	lower := strings.ToLower(text)
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}
