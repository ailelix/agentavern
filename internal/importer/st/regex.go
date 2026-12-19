package st

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// RegexScript represents a parsed SillyTavern regex rule.
type RegexScript struct {
	Name            string
	FindRegex       string
	ReplaceString   string
	TrimStrings     []string
	Placement       []int
	DisplayOnly     bool
	PromptOnly      bool
	MinDepth        *int
	MaxDepth        *int
	Disabled        bool
	RunOnEdit       bool
	SubstituteRegex int
	Order           int
}

// RegexParseResult contains imported regex scripts along with dropped entries and warnings.
type RegexParseResult struct {
	Scripts  []RegexScript
	Dropped  []string
	Warnings []string
}

type rawRegexScript struct {
	ScriptName      string          `json:"scriptName"`
	Name            string          `json:"name"`
	FindRegex       string          `json:"findRegex"`
	ReplaceString   string          `json:"replaceString"`
	TrimStrings     []string        `json:"trimStrings"`
	Placement       []int           `json:"placement"`
	MarkdownOnly    bool            `json:"markdownOnly"`
	PromptOnly      bool            `json:"promptOnly"`
	MinDepth        *int            `json:"minDepth"`
	MaxDepth        *int            `json:"maxDepth"`
	Disabled        bool            `json:"disabled"`
	RunOnEdit       bool            `json:"runOnEdit"`
	SubstituteRegex json.RawMessage `json:"substituteRegex"`
}

// ParseRegexScripts parses a single regex script object or an array of regex script objects.
func ParseRegexScripts(raw json.RawMessage) (RegexParseResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return RegexParseResult{}, nil
	}

	var items []rawRegexScript
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return RegexParseResult{}, fmt.Errorf("decode regex scripts array: %w", err)
		}
	} else if trimmed[0] == '{' {
		var single rawRegexScript
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return RegexParseResult{}, fmt.Errorf("decode regex script object: %w", err)
		}
		items = []rawRegexScript{single}
	} else {
		return RegexParseResult{}, fmt.Errorf("unexpected regex scripts JSON")
	}

	var res RegexParseResult
	for idx, r := range items {
		name := r.ScriptName
		if name == "" {
			name = r.Name
		}
		// Prompt-affecting minDepth > 0 mutates historical prompt messages across turns,
		// breaking append-only KV-cache prefix stability (superseded by compaction).
		// Display-only (markdownOnly && !promptOnly) scripts never touch prompt history and are preserved.
		if r.MinDepth != nil && *r.MinDepth > 0 && (r.PromptOnly || !r.MarkdownOnly) {
			res.Dropped = append(res.Dropped, name)
			res.Warnings = append(res.Warnings, fmt.Sprintf("正则 %q 依赖 minDepth（裁剪旧楼层提示词），会破坏上下文缓存前缀并已由压缩取代，已跳过", name))
			continue
		}

		sub := parseSubstituteRegex(r.SubstituteRegex)
		res.Scripts = append(res.Scripts, RegexScript{
			Name:            name,
			FindRegex:       r.FindRegex,
			ReplaceString:   r.ReplaceString,
			TrimStrings:     r.TrimStrings,
			Placement:       r.Placement,
			DisplayOnly:     r.MarkdownOnly,
			PromptOnly:      r.PromptOnly,
			MinDepth:        r.MinDepth,
			MaxDepth:        r.MaxDepth,
			Disabled:        r.Disabled,
			RunOnEdit:       r.RunOnEdit,
			SubstituteRegex: sub,
			Order:           idx,
		})
	}
	return res, nil
}

func parseSubstituteRegex(raw json.RawMessage) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil {
		return n
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil && b {
		return 1
	}
	return 0
}
