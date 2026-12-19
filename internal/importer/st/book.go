package st

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/ailelix/AgenTavern/internal/model"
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
	STConfig      *model.LoreSTConfig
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

type rawLorebookV3Envelope struct {
	Spec string          `json:"spec"`
	Data json.RawMessage `json:"data"`
}

type rawEmbeddedBook struct {
	Name    string          `json:"name"`
	Entries json.RawMessage `json:"entries"`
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
	Extensions     json.RawMessage `json:"extensions"`
}

func parseEmbeddedBook(raw []byte) (*Book, error) {
	var rb rawEmbeddedBook
	if err := json.Unmarshal(raw, &rb); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(rb.Entries)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return &Book{Name: rb.Name, Entries: []BookEntry{}}, nil
	}
	return buildEmbeddedBook(rb.Name, trimmed)
}

func parseV3Book(raw []byte) (*Book, error) {
	var rb rawEmbeddedBook
	if err := json.Unmarshal(raw, &rb); err != nil {
		return nil, fmt.Errorf("decode lorebook_v3 data: %w", err)
	}
	trimmed := bytes.TrimSpace(rb.Entries)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, fmt.Errorf("lorebook missing entries")
	}
	return buildEmbeddedBook(rb.Name, trimmed)
}

func buildEmbeddedBook(name string, trimmedEntries []byte) (*Book, error) {
	type indexedRawEntry struct {
		entry rawEmbeddedEntry
		raw   json.RawMessage
	}
	var items []indexedRawEntry
	switch trimmedEntries[0] {
	case '[':
		var rawSlice []json.RawMessage
		if err := json.Unmarshal(trimmedEntries, &rawSlice); err != nil {
			return nil, fmt.Errorf("decode lorebook entries array: %w", err)
		}
		items = make([]indexedRawEntry, 0, len(rawSlice))
		for _, r := range rawSlice {
			var e rawEmbeddedEntry
			if err := json.Unmarshal(r, &e); err != nil {
				return nil, fmt.Errorf("decode lorebook entries array: %w", err)
			}
			items = append(items, indexedRawEntry{entry: e, raw: r})
		}
	case '{':
		var entryMap map[string]json.RawMessage
		if err := json.Unmarshal(trimmedEntries, &entryMap); err != nil {
			return nil, fmt.Errorf("decode lorebook entries object: %w", err)
		}
		items = make([]indexedRawEntry, 0, len(entryMap))
		for _, r := range entryMap {
			var e rawEmbeddedEntry
			if err := json.Unmarshal(r, &e); err != nil {
				return nil, fmt.Errorf("decode lorebook entries object: %w", err)
			}
			items = append(items, indexedRawEntry{entry: e, raw: r})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].entry.InsertionOrder != items[j].entry.InsertionOrder {
				return items[i].entry.InsertionOrder < items[j].entry.InsertionOrder
			}
			return items[i].entry.ID < items[j].entry.ID
		})
	default:
		return nil, fmt.Errorf("decode lorebook entries: expected array or object")
	}

	book := &Book{
		Name:    name,
		Entries: make([]BookEntry, 0, len(items)),
	}
	for _, it := range items {
		e := it.entry
		enabled := true
		if e.Enabled != nil {
			enabled = *e.Enabled
		}
		title := e.Comment
		if title == "" {
			title = e.Name
		}
		var extPos *int
		var extDepth *int
		if len(bytes.TrimSpace(e.Extensions)) > 0 && string(bytes.TrimSpace(e.Extensions)) != "null" {
			var extHeader struct {
				Position *int `json:"position"`
				Depth    *int `json:"depth"`
			}
			if err := json.Unmarshal(e.Extensions, &extHeader); err == nil {
				extPos = extHeader.Position
				extDepth = extHeader.Depth
			}
		}
		pos := resolveEmbeddedPosition(extPos, e.Position)
		stCfg := attachCCV3Decorators(parseEntrySTConfig(it.raw), e.Content)
		depth := extDepth
		if depth == nil && stCfg != nil {
			depth = stCfg.Depth
		}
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
			Depth:         depth,
			STConfig:      stCfg,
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
	UID            int                  `json:"uid"`
	ID             *int                 `json:"id"`
	Key            rawStandaloneStrings `json:"key"`
	Keys           rawStandaloneStrings `json:"keys"`
	KeySecondary   rawStandaloneStrings `json:"keysecondary"`
	SecondaryKeys  rawStandaloneStrings `json:"secondary_keys"`
	Comment        rawStandaloneStrings `json:"comment"`
	Name           rawStandaloneStrings `json:"name"`
	Content        string               `json:"content"`
	Constant       bool                 `json:"constant"`
	Disable        *bool                `json:"disable"`
	Enabled        *bool                `json:"enabled"`
	Order          *int                 `json:"order"`
	InsertionOrder *int                 `json:"insertion_order"`
	Position       json.RawMessage      `json:"position"`
	Depth          *int                 `json:"depth"`
	Extensions     struct {
		Position *int `json:"position"`
		Depth    *int `json:"depth"`
	} `json:"extensions"`
}

func (e rawStandaloneEntry) resolvedUID() int {
	if e.ID != nil && e.UID == 0 {
		return *e.ID
	}
	return e.UID
}

func (e rawStandaloneEntry) resolvedOrder() int {
	if e.Order != nil {
		return *e.Order
	}
	if e.InsertionOrder != nil {
		return *e.InsertionOrder
	}
	return 0
}

func (e rawStandaloneEntry) resolvedEnabled() bool {
	if e.Disable != nil {
		return !*e.Disable
	}
	if e.Enabled != nil {
		return *e.Enabled
	}
	return true
}

func (e rawStandaloneEntry) resolvedPosition() int {
	return resolveEmbeddedPosition(e.Extensions.Position, e.Position)
}

func (e rawStandaloneEntry) resolvedKeys() []string {
	if len(e.Key) > 0 {
		return []string(e.Key)
	}
	return []string(e.Keys)
}

func (e rawStandaloneEntry) resolvedSecondaryKeys() []string {
	if len(e.KeySecondary) > 0 {
		return []string(e.KeySecondary)
	}
	return []string(e.SecondaryKeys)
}

func (e rawStandaloneEntry) resolvedTitle() string {
	for _, comment := range e.Comment {
		if strings.TrimSpace(comment) != "" {
			return comment
		}
	}
	for _, name := range e.Name {
		if strings.TrimSpace(name) != "" {
			return name
		}
	}
	return ""
}

// ParseBook parses a standalone SillyTavern World Info JSON document or a lorebook_v3 envelope.
func ParseBook(data []byte) (*Book, error) {
	var env rawLorebookV3Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("decode lorebook: %w", err)
	}
	if env.Spec == "lorebook_v3" {
		trimmedData := bytes.TrimSpace(env.Data)
		if len(trimmedData) == 0 || string(trimmedData) == "null" {
			return nil, fmt.Errorf("lorebook_v3 missing data object")
		}
		return parseV3Book(trimmedData)
	}

	var rb rawStandaloneBook
	if err := json.Unmarshal(data, &rb); err != nil {
		return nil, fmt.Errorf("decode lorebook: %w", err)
	}
	trimmed := bytes.TrimSpace(rb.Entries)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, fmt.Errorf("lorebook missing entries")
	}

	type indexedStandalone struct {
		entry rawStandaloneEntry
		raw   json.RawMessage
	}
	var items []indexedStandalone
	if trimmed[0] == '[' {
		var rawSlice []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawSlice); err != nil {
			return nil, fmt.Errorf("decode lorebook entries array: %w", err)
		}
		items = make([]indexedStandalone, 0, len(rawSlice))
		for _, r := range rawSlice {
			var e rawStandaloneEntry
			if err := json.Unmarshal(r, &e); err != nil {
				return nil, fmt.Errorf("decode lorebook entries array: %w", err)
			}
			items = append(items, indexedStandalone{entry: e, raw: r})
		}
	} else {
		var entryMap map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &entryMap); err != nil {
			return nil, fmt.Errorf("decode lorebook entries object: %w", err)
		}
		items = make([]indexedStandalone, 0, len(entryMap))
		for _, r := range entryMap {
			var e rawStandaloneEntry
			if err := json.Unmarshal(r, &e); err != nil {
				return nil, fmt.Errorf("decode lorebook entries object: %w", err)
			}
			items = append(items, indexedStandalone{entry: e, raw: r})
		}
		sort.Slice(items, func(i, j int) bool {
			oi, oj := items[i].entry.resolvedOrder(), items[j].entry.resolvedOrder()
			if oi != oj {
				return oi < oj
			}
			return items[i].entry.resolvedUID() < items[j].entry.resolvedUID()
		})
	}

	book := &Book{
		Name:    rb.Name,
		Entries: make([]BookEntry, 0, len(items)),
	}
	for _, it := range items {
		e := it.entry
		stCfg := attachCCV3Decorators(parseEntrySTConfig(it.raw), e.Content)
		depth := e.Depth
		if depth == nil {
			depth = e.Extensions.Depth
		}
		if depth == nil && stCfg != nil {
			depth = stCfg.Depth
		}
		book.Entries = append(book.Entries, BookEntry{
			SourceUID:     e.resolvedUID(),
			Title:         e.resolvedTitle(),
			Content:       e.Content,
			Keys:          e.resolvedKeys(),
			SecondaryKeys: e.resolvedSecondaryKeys(),
			Constant:      e.Constant,
			Enabled:       e.resolvedEnabled(),
			Order:         e.resolvedOrder(),
			Position:      e.resolvedPosition(),
			Depth:         depth,
			STConfig:      stCfg,
		})
	}
	return book, nil
}

func parseEntrySTConfig(rawEntry json.RawMessage) *model.LoreSTConfig {
	var item map[string]json.RawMessage
	if err := json.Unmarshal(rawEntry, &item); err != nil || len(item) == 0 {
		return nil
	}

	var cfg model.LoreSTConfig
	hasAny := false

	applyField := func(src map[string]json.RawMessage, key string, fn func(json.RawMessage) bool) {
		raw, ok := src[key]
		if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
			return
		}
		if fn(raw) {
			hasAny = true
		}
	}
	applyFirst := func(src map[string]json.RawMessage, keys []string, fn func(json.RawMessage) bool) {
		for _, k := range keys {
			raw, ok := src[k]
			if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
				continue
			}
			if fn(raw) {
				hasAny = true
				return
			}
		}
	}

	parseFrom := func(src map[string]json.RawMessage) {
		applyField(src, "depth", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Depth = &v
				return true
			}
			return false
		})
		applyField(src, "role", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Role = &v
				return true
			}
			return false
		})
		applyField(src, "selective", func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.Selective = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"selectiveLogic", "selective_logic"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.SelectiveLogic = &v
				return true
			}
			return false
		})
		applyField(src, "probability", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Probability = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"useProbability", "use_probability"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.UseProbability = &v
				return true
			}
			return false
		})
		applyField(src, "group", func(r json.RawMessage) bool {
			if v, ok := decodeSTString(r); ok && v != "" {
				cfg.Group = v
				return true
			}
			return false
		})
		applyFirst(src, []string{"groupOverride", "group_override"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.GroupOverride = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"groupWeight", "group_weight"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.GroupWeight = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"scanDepth", "scan_depth"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.ScanDepth = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"caseSensitive", "case_sensitive"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.CaseSensitive = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"matchWholeWords", "match_whole_words"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.MatchWholeWords = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"use_regex", "useRegex"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.UseRegex = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"excludeRecursion", "exclude_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.ExcludeRecursion = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"preventRecursion", "prevent_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.PreventRecursion = &v
				return true
			}
			return false
		})
		applyFirst(src, []string{"delayUntilRecursion", "delay_until_recursion"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTDelayUntilRecursion(r); ok {
				cfg.DelayUntilRecursion = &v
				return true
			}
			return false
		})
		applyField(src, "sticky", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Sticky = &v
				return true
			}
			return false
		})
		applyField(src, "cooldown", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Cooldown = &v
				return true
			}
			return false
		})
		applyField(src, "delay", func(r json.RawMessage) bool {
			if v, ok := decodeSTInt(r); ok {
				cfg.Delay = &v
				return true
			}
			return false
		})
		applyField(src, "triggers", func(r json.RawMessage) bool {
			var vals []string
			if err := json.Unmarshal(r, &vals); err == nil && len(vals) > 0 {
				cfg.Triggers = vals
				return true
			}
			return false
		})
		applyFirst(src, []string{"outletName", "outlet_name"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTString(r); ok && v != "" {
				cfg.OutletName = v
				return true
			}
			return false
		})
		applyFirst(src, []string{"ignoreBudget", "ignore_budget"}, func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.IgnoreBudget = &v
				return true
			}
			return false
		})
		applyField(src, "vectorized", func(r json.RawMessage) bool {
			if v, ok := decodeSTBool(r); ok {
				cfg.Vectorized = &v
				return true
			}
			return false
		})
	}

	parseFrom(item)

	if extRaw, ok := item["extensions"]; ok {
		var ext map[string]json.RawMessage
		if err := json.Unmarshal(extRaw, &ext); err == nil && len(ext) > 0 {
			parseFrom(ext)
			known := map[string]struct{}{
				"position": {}, "depth": {}, "role": {}, "selective": {},
				"selectiveLogic": {}, "selective_logic": {},
				"probability": {}, "useProbability": {}, "use_probability": {},
				"group": {}, "groupOverride": {}, "group_override": {},
				"groupWeight": {}, "group_weight": {},
				"scanDepth": {}, "scan_depth": {},
				"caseSensitive": {}, "case_sensitive": {},
				"matchWholeWords": {}, "match_whole_words": {},
				"use_regex": {}, "useRegex": {},
				"excludeRecursion": {}, "exclude_recursion": {},
				"preventRecursion": {}, "prevent_recursion": {},
				"delayUntilRecursion": {}, "delay_until_recursion": {},
				"sticky": {}, "cooldown": {}, "delay": {}, "triggers": {},
				"outletName": {}, "outlet_name": {},
				"ignoreBudget": {}, "ignore_budget": {}, "vectorized": {},
			}
			for k, rawVal := range ext {
				if _, isKnown := known[k]; isKnown {
					continue
				}
				var v any
				if err := json.Unmarshal(rawVal, &v); err == nil {
					if cfg.Extra == nil {
						cfg.Extra = make(map[string]any)
					}
					cfg.Extra[k] = v
					hasAny = true
				}
			}
		}
	}

	if !hasAny {
		return nil
	}
	return &cfg
}

func decodeSTInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0, false
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil {
		return n, true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int(f), true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func decodeSTBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return false, false
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return b, true
	}
	return false, false
}

func decodeSTString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s, true
	}
	return "", false
}

func decodeSTDelayUntilRecursion(raw json.RawMessage) (int, bool) {
	if b, ok := decodeSTBool(raw); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	return decodeSTInt(raw)
}

// ccv3OnlyDecorators lists Character Card V3 decorators that ST-Prompt-Template does NOT recognize.
// @@activate and @@dont_activate are intentionally excluded here because they share spelling with PT
// and are parsed at runtime from LoreEntry.Content by prompt.ParsePT.
var ccv3OnlyDecorators = map[string]struct{}{
	"depth":                     {},
	"role":                      {},
	"scan_depth":                {},
	"position":                  {},
	"additional_keys":           {},
	"exclude_keys":              {},
	"activate_only_after":       {},
	"activate_only_every":       {},
	"keep_activate_after_match": {},
	"ignore_on_max_context":     {},
	"instruct_depth":            {},
	"reverse_depth":             {},
	"is_greeting":               {},
	"dont_activate_after_match": {},
}

// extractCCV3Decorators inspects leading @@ / @@@ lines without mutating content
// and returns CCV3-specific decorators (including @@@ fallback lines) unrecognized by PT.
func extractCCV3Decorators(content string) []string {
	var found []string
	pos := 0
	n := len(content)
	for pos < n {
		nl := strings.IndexByte(content[pos:], '\n')
		var line string
		if nl >= 0 {
			line = content[pos : pos+nl]
			pos = pos + nl + 1
		} else {
			line = content[pos:]
			pos = n
		}
		trimmed := strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(trimmed, "@@") {
			break
		}
		if strings.HasPrefix(trimmed, "@@@") {
			found = append(found, trimmed)
			continue
		}
		rest := trimmed[2:]
		name := rest
		if idx := strings.IndexAny(rest, " \t"); idx >= 0 {
			name = rest[:idx]
		}
		if _, isCCV3Only := ccv3OnlyDecorators[strings.ToLower(name)]; isCCV3Only {
			found = append(found, trimmed)
		}
	}
	return found
}

func attachCCV3Decorators(cfg *model.LoreSTConfig, content string) *model.LoreSTConfig {
	decs := extractCCV3Decorators(content)
	if len(decs) == 0 {
		return cfg
	}
	if cfg == nil {
		cfg = &model.LoreSTConfig{}
	}
	if cfg.Extra == nil {
		cfg.Extra = make(map[string]any)
	}
	cfg.Extra["ccv3_decorators"] = decs
	return cfg
}
