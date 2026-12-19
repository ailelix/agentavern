package st

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Preset is the parsed SillyTavern chat-completion preset.
type Preset struct {
	Name           string
	Entries        []PresetEntry
	RegexScripts   []RegexScript
	DroppedRegex   []string
	SkippedMarkers []string
	Warnings       []string
	Raw            []byte
}

// PresetEntry is one ordered prompt entry from a preset.
type PresetEntry struct {
	Identifier        string
	Name              string
	Content           string
	Enabled           bool
	Marker            bool
	Order             int
	Zone              string // before | after
	OriginalRole      string
	HasEJS            bool
	InjectionDepth    *int
	InjectionOrder    *int
	InjectionTriggers []string
	ForbidOverrides   bool
}

var knownMarkers = map[string]bool{
	"chatHistory":        true,
	"worldInfoBefore":    true,
	"worldInfoAfter":     true,
	"charDescription":    true,
	"charPersonality":    true,
	"scenario":           true,
	"personaDescription": true,
	"dialogueExamples":   true,
}

type rawPreset struct {
	Name        string            `json:"name"`
	Prompts     []rawPresetPrompt `json:"prompts"`
	PromptOrder []rawPromptOrder  `json:"prompt_order"`
	Extensions  struct {
		RegexScripts json.RawMessage `json:"regex_scripts"`
	} `json:"extensions"`
}

type rawPresetPrompt struct {
	Identifier        string          `json:"identifier"`
	Name              string          `json:"name"`
	Role              string          `json:"role"`
	Content           string          `json:"content"`
	Marker            bool            `json:"marker"`
	InjectionPosition *int            `json:"injection_position"`
	InjectionDepth    *int            `json:"injection_depth"`
	InjectionOrder    *int            `json:"injection_order"`
	InjectionTriggers json.RawMessage `json:"injection_trigger"`
	ForbidOverrides   bool            `json:"forbid_overrides"`
}

type rawPromptOrder struct {
	CharacterID int64 `json:"character_id"`
	Order       []struct {
		Identifier string `json:"identifier"`
		Enabled    bool   `json:"enabled"`
	} `json:"order"`
}

// ParsePreset parses a SillyTavern chat-completion preset JSON payload.
func ParsePreset(data []byte) (*Preset, error) {
	var rp rawPreset
	if err := json.Unmarshal(data, &rp); err != nil {
		return nil, fmt.Errorf("decode preset: %w", err)
	}
	if rp.Prompts == nil || rp.PromptOrder == nil {
		return nil, fmt.Errorf("preset missing prompts or prompt_order")
	}

	promptMap := make(map[string]rawPresetPrompt, len(rp.Prompts))
	for _, p := range rp.Prompts {
		promptMap[p.Identifier] = p
	}

	orderItems := selectPromptOrder(rp.PromptOrder)

	out := &Preset{
		Name: rp.Name,
		Raw:  bytes.Clone(data),
	}

	seenChatHistory := false
	for idx, item := range orderItems {
		p, ok := promptMap[item.Identifier]
		if !ok {
			if item.Identifier == "chatHistory" {
				out.Entries = append(out.Entries, PresetEntry{
					Identifier: item.Identifier,
					Name:       "Chat History",
					Enabled:    item.Enabled,
					Marker:     true,
					Order:      idx,
					Zone:       "before",
				})
				seenChatHistory = true
				continue
			}
			out.Warnings = append(out.Warnings, fmt.Sprintf("预设排序中引用的条目 %q 不存在，已跳过", item.Identifier))
			continue
		}

		zone := "before"
		if seenChatHistory || (p.InjectionPosition != nil && *p.InjectionPosition == 1) {
			zone = "after"
		}

		isMarker := p.Marker || item.Identifier == "chatHistory"
		injTriggers := decodeStringSliceFlexible(p.InjectionTriggers)
		if isMarker {
			if !knownMarkers[item.Identifier] {
				out.SkippedMarkers = append(out.SkippedMarkers, item.Identifier)
			}
			out.Entries = append(out.Entries, PresetEntry{
				Identifier:        item.Identifier,
				Name:              p.Name,
				Content:           "",
				Enabled:           item.Enabled,
				Marker:            true,
				Order:             idx,
				Zone:              zone,
				OriginalRole:      p.Role,
				InjectionDepth:    cloneIntPtr(p.InjectionDepth),
				InjectionOrder:    cloneIntPtr(p.InjectionOrder),
				InjectionTriggers: injTriggers,
				ForbidOverrides:   p.ForbidOverrides,
			})
			if item.Identifier == "chatHistory" {
				seenChatHistory = true
			}
			continue
		}

		out.Entries = append(out.Entries, PresetEntry{
			Identifier:        item.Identifier,
			Name:              p.Name,
			Content:           p.Content,
			Enabled:           item.Enabled,
			Marker:            false,
			Order:             idx,
			Zone:              zone,
			OriginalRole:      p.Role,
			InjectionDepth:    cloneIntPtr(p.InjectionDepth),
			InjectionOrder:    cloneIntPtr(p.InjectionOrder),
			InjectionTriggers: injTriggers,
			ForbidOverrides:   p.ForbidOverrides,
		})
	}

	if !seenChatHistory {
		out.Warnings = append(out.Warnings, "预设排序中未找到 chatHistory 标记，非绝对注入条目已全部归为 before")
	}

	if len(bytes.TrimSpace(rp.Extensions.RegexScripts)) > 0 && string(bytes.TrimSpace(rp.Extensions.RegexScripts)) != "null" {
		res, err := ParseRegexScripts(rp.Extensions.RegexScripts)
		if err != nil {
			return nil, fmt.Errorf("preset regex_scripts: %w", err)
		}
		out.RegexScripts = res.Scripts
		out.DroppedRegex = append(out.DroppedRegex, res.Dropped...)
		out.Warnings = append(out.Warnings, res.Warnings...)
	}

	return out, nil
}

func selectPromptOrder(orders []rawPromptOrder) []struct {
	Identifier string `json:"identifier"`
	Enabled    bool   `json:"enabled"`
} {
	for _, targetID := range []int64{100001, 100000} {
		for _, o := range orders {
			if o.CharacterID == targetID {
				return o.Order
			}
		}
	}
	if len(orders) > 0 {
		return orders[0].Order
	}
	return nil
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func decodeStringSliceFlexible(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var vals []string
	if err := json.Unmarshal(trimmed, &vals); err == nil {
		if len(vals) == 0 {
			return nil
		}
		return vals
	}
	return nil
}
