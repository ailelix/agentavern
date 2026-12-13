package st

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Book represents a normalized SillyTavern lorebook (embedded or standalone).
type Book struct {
	Name    string
	Entries []BookEntry
}

// BookEntry represents one normalized lorebook entry.
type BookEntry struct {
	SourceUID     int
	Title         string
	Content       string
	Keys          []string
	SecondaryKeys []string
	Constant      bool
	Enabled       bool
	Order         int
	Position      int // 0..7 ST numeric position
	Depth         *int
}

// ZoneOf classifies a lorebook entry into prefix, tail, or search.
func ZoneOf(e BookEntry) string {
	if !e.Constant {
		return "search"
	}
	switch e.Position {
	case 0, 1:
		return "prefix"
	case 2, 3, 4, 5, 6:
		return "tail"
	case 7:
		return "search"
	default:
		return "search"
	}
}

type rawEmbeddedBook struct {
	Name    string             `json:"name"`
	Entries []rawEmbeddedEntry `json:"entries"`
}

type rawEmbeddedEntry struct {
	ID             int             `json:"id"`
	Keys           []string        `json:"keys"`
	SecondaryKeys  []string        `json:"secondary_keys"`
	Comment        string          `json:"comment"`
	Name           string          `json:"name"`
	Content        string          `json:"content"`
	Constant       bool            `json:"constant"`
	Enabled        *bool           `json:"enabled"`
	InsertionOrder int             `json:"insertion_order"`
	Position       json.RawMessage `json:"position"`
	Extensions     struct {
		Position *int `json:"position"`
		Depth    *int `json:"depth"`
	} `json:"extensions"`
}

func parseEmbeddedBook(raw []byte) (*Book, error) {
	var rb rawEmbeddedBook
	if err := json.Unmarshal(raw, &rb); err != nil {
		return nil, err
	}
	book := &Book{
		Name:    rb.Name,
		Entries: make([]BookEntry, 0, len(rb.Entries)),
	}
	for _, e := range rb.Entries {
		enabled := true
		if e.Enabled != nil {
			enabled = *e.Enabled
		}
		title := e.Comment
		if title == "" {
			title = e.Name
		}
		pos := resolveEmbeddedPosition(e.Extensions.Position, e.Position)
		book.Entries = append(book.Entries, BookEntry{
			SourceUID:     e.ID,
			Title:         title,
			Content:       e.Content,
			Keys:          e.Keys,
			SecondaryKeys: e.SecondaryKeys,
			Constant:      e.Constant,
			Enabled:       enabled,
			Order:         e.InsertionOrder,
			Position:      pos,
			Depth:         e.Extensions.Depth,
		})
	}
	return book, nil
}

func resolveEmbeddedPosition(extPos *int, rawPos json.RawMessage) int {
	if extPos != nil {
		return *extPos
	}
	trimmed := strings.TrimSpace(string(rawPos))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var s string
	if err := json.Unmarshal(rawPos, &s); err == nil {
		switch s {
		case "after_char":
			return 1
		case "before_char":
			return 0
		default:
			if n, convErr := strconv.Atoi(s); convErr == nil {
				return n
			}
			return 0
		}
	}
	var n int
	if err := json.Unmarshal(rawPos, &n); err == nil {
		return n
	}
	return 0
}

type rawStandaloneBook struct {
	Name    string          `json:"name"`
	Entries json.RawMessage `json:"entries"`
}

type rawStandaloneStrings []string

func (s *rawStandaloneStrings) UnmarshalJSON(data []byte) error {
	var values []string
	if err := json.Unmarshal(data, &values); err == nil {
		*s = values
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("expected a string or string array: %w", err)
	}
	*s = rawStandaloneStrings{value}
	return nil
}

type rawStandaloneEntry struct {
	UID          int                  `json:"uid"`
	Key          rawStandaloneStrings `json:"key"`
	KeySecondary rawStandaloneStrings `json:"keysecondary"`
	Comment      rawStandaloneStrings `json:"comment"`
	Content      string               `json:"content"`
	Constant     bool                 `json:"constant"`
	Disable      bool                 `json:"disable"`
	Order        int                  `json:"order"`
	Position     int                  `json:"position"`
	Depth        *int                 `json:"depth"`
}

// ParseBook parses a standalone SillyTavern World Info JSON document.
func ParseBook(data []byte) (*Book, error) {
	var rb rawStandaloneBook
	if err := json.Unmarshal(data, &rb); err != nil {
		return nil, fmt.Errorf("decode lorebook: %w", err)
	}
	trimmed := bytes.TrimSpace(rb.Entries)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, fmt.Errorf("lorebook missing entries")
	}

	var entries []rawStandaloneEntry
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("decode lorebook entries array: %w", err)
		}
	} else {
		var entryMap map[string]rawStandaloneEntry
		if err := json.Unmarshal(trimmed, &entryMap); err != nil {
			return nil, fmt.Errorf("decode lorebook entries object: %w", err)
		}
		entries = make([]rawStandaloneEntry, 0, len(entryMap))
		for _, e := range entryMap {
			entries = append(entries, e)
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Order != entries[j].Order {
				return entries[i].Order < entries[j].Order
			}
			return entries[i].UID < entries[j].UID
		})
	}

	book := &Book{
		Name:    rb.Name,
		Entries: make([]BookEntry, 0, len(entries)),
	}
	for _, e := range entries {
		var title string
		for _, comment := range e.Comment {
			if strings.TrimSpace(comment) != "" {
				title = comment
				break
			}
		}
		book.Entries = append(book.Entries, BookEntry{
			SourceUID:     e.UID,
			Title:         title,
			Content:       e.Content,
			Keys:          []string(e.Key),
			SecondaryKeys: []string(e.KeySecondary),
			Constant:      e.Constant,
			Enabled:       !e.Disable,
			Order:         e.Order,
			Position:      e.Position,
			Depth:         e.Depth,
		})
	}
	return book, nil
}
