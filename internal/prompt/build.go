package prompt

import (
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
)

//go:embed builtin.md
var builtinPrompt string

// StartNewChatPrompt is the fixed user message prepended when a conversation begins with an assistant greeting.
// Changing this constant breaks prompt prefix caching.
const StartNewChatPrompt = "[Start a new chat]"

// Input supplies all persisted entities needed to assemble a four-layer LLM request.
type Input struct {
	Character *model.Character
	Persona   *model.Persona
	Preset    []model.PresetEntry
	Lore      []model.LoreEntry
	Regex     []model.RegexScript
	Branch    []model.Message
	Memory    *model.MemoryVersion
	StateView string
	Render    func(tpl string) (string, error)
}

type dynamicSegment struct {
	label  string
	raw    string
	hasEJS bool
}

// Built holds the assembled LLM request along with rendered Prefix and Tail strings for inspection/testing.
type Built struct {
	Request llm.Request
	Prefix  string
	Tail    string
}

// Build assembles the four-layer prompt:
//
//	① Stable Prefix (system part 0, CacheBreak=true)
//	② Memory Abstract/Summary (system part 1 when non-nil, CacheBreak=true)
//	③ Append-only Conversation History (last user part has CacheBreak=true)
//	④ Volatile Tail (appended as second part on last user message, CacheBreak=false)
func Build(in Input) (Built, error) {
	if in.Character == nil {
		return Built{}, errors.New("prompt: character is nil")
	}

	userName := "User"
	personaDesc := ""
	if in.Persona != nil {
		if in.Persona.Name != "" {
			userName = in.Persona.Name
		}
		personaDesc = in.Persona.Description
	}
	macros := Macros{
		Char: in.Character.Name,
		User: userName,
	}

	prefix, dynamicFromPrefix := buildPrefix(in, personaDesc, macros)
	tail := buildTail(in, dynamicFromPrefix, macros)

	sysParts := make([]llm.Part, 0, 2)
	if prefix != "" {
		sysParts = append(sysParts, llm.Part{Text: prefix, CacheBreak: true})
	}
	if memText := formatMemory(in.Memory); memText != "" {
		sysParts = append(sysParts, llm.Part{Text: memText, CacheBreak: true})
	}

	convMsgs, err := buildHistory(in.Branch, in.Regex, macros)
	if err != nil {
		return Built{}, err
	}

	// Mark breakpoint at the end of ③ (before ④).
	lastIdx := len(convMsgs) - 1
	lastParts := convMsgs[lastIdx].Parts
	lastParts[len(lastParts)-1].CacheBreak = true
	if tail != "" {
		if convMsgs[lastIdx].Role == "user" {
			convMsgs[lastIdx].Parts = append(convMsgs[lastIdx].Parts, llm.Part{
				Text:       tail,
				CacheBreak: false,
			})
		} else {
			// When ③ ends with a synthetic keyword tool-result message, attach ④ as a final user message
			// because OpenAI Chat/Responses ignore text parts on tool-role messages.
			convMsgs = append(convMsgs, llm.Message{
				Role:  "user",
				Parts: []llm.Part{{Text: tail, CacheBreak: false}},
			})
		}
	}

	reqMsgs := make([]llm.Message, 0, 1+len(convMsgs))
	if len(sysParts) > 0 {
		reqMsgs = append(reqMsgs, llm.Message{
			Role:  "system",
			Parts: sysParts,
		})
	}
	reqMsgs = append(reqMsgs, convMsgs...)

	return Built{
		Request: llm.Request{Messages: reqMsgs},
		Prefix:  prefix,
		Tail:    tail,
	}, nil
}

func buildPrefix(in Input, personaDesc string, macros Macros) (string, []dynamicSegment) {
	var segs []string
	var dynamic []dynamicSegment

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		if flaggedEJS || hasEJS(raw) {
			if in.Render == nil {
				slog.Debug("skipping EJS content in prefix", "source", label)
			} else {
				dynamic = append(dynamic, dynamicSegment{label: label, raw: raw, hasEJS: true})
			}
			return
		}
		rendered := ApplyMacros(raw, macros)
		if strings.TrimSpace(rendered) != "" {
			segs = append(segs, rendered)
		}
	}

	appendSeg(strings.TrimSpace(builtinPrompt), "builtin", false)
	appendSeg(in.Character.SystemPrompt, "character.system_prompt", false)

	wiBefore := collectPrefixLore(in.Lore, 0)
	wiAfter := collectPrefixLore(in.Lore, 1)

	if len(in.Preset) > 0 {
		entries := append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].Order < entries[j].Order
		})
		for _, e := range entries {
			if e.Zone != "before" || !e.Enabled {
				continue
			}
			if e.Marker {
				if e.Identifier == "chatHistory" {
					break
				}
				switch e.Identifier {
				case "personaDescription":
					appendSeg(personaDesc, "marker.personaDescription", false)
				case "charDescription":
					appendSeg(in.Character.Description, "marker.charDescription", false)
				case "charPersonality":
					appendSeg(in.Character.Personality, "marker.charPersonality", false)
				case "scenario":
					appendSeg(in.Character.Scenario, "marker.scenario", false)
				case "dialogueExamples":
					appendSeg(in.Character.MesExample, "marker.dialogueExamples", false)
				case "worldInfoBefore":
					for _, le := range wiBefore {
						appendSeg(le.Content, "lore:"+le.Title, le.HasEJS)
					}
				case "worldInfoAfter":
					for _, le := range wiAfter {
						appendSeg(le.Content, "lore:"+le.Title, le.HasEJS)
					}
				}
				continue
			}
			appendSeg(e.Content, "preset:"+e.Name, e.HasEJS)
		}
	} else {
		appendSeg(personaDesc, "persona.description", false)
		appendSeg(in.Character.Description, "character.description", false)
		appendSeg(in.Character.Personality, "character.personality", false)
		appendSeg(in.Character.Scenario, "character.scenario", false)
		for _, le := range wiBefore {
			appendSeg(le.Content, "lore:"+le.Title, le.HasEJS)
		}
		for _, le := range wiAfter {
			appendSeg(le.Content, "lore:"+le.Title, le.HasEJS)
		}
		appendSeg(in.Character.MesExample, "character.mes_example", false)
	}

	return strings.Join(segs, "\n\n"), dynamic
}

func collectPrefixLore(lore []model.LoreEntry, pos int) []model.LoreEntry {
	var out []model.LoreEntry
	for _, e := range lore {
		if !e.Constant || !e.Enabled || e.Zone != "prefix" || e.Position != pos {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func buildTail(in Input, dynamicFromPrefix []dynamicSegment, macros Macros) string {
	var segs []string
	if strings.TrimSpace(in.StateView) != "" {
		segs = append(segs, in.StateView)
	}

	appendSeg := func(raw string, label string, flaggedEJS bool) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		text := raw
		if flaggedEJS || hasEJS(raw) {
			if in.Render == nil {
				slog.Debug("skipping EJS content in tail", "source", label)
				return
			}
			out, err := in.Render(raw)
			if err != nil {
				slog.Warn("ejs render failed in prompt", "source", label, "err", err)
				return
			}
			text = out
		}
		rendered := ApplyMacros(text, macros)
		if strings.TrimSpace(rendered) != "" {
			segs = append(segs, rendered)
		}
	}

	// Dynamic settings relocated from ① in their original ① order.
	for _, d := range dynamicFromPrefix {
		appendSeg(d.raw, d.label, d.hasEJS)
	}

	// 1. Constant, enabled, Zone=tail lore entries ordered by Position then Order.
	var tailLore []model.LoreEntry
	for _, e := range in.Lore {
		if !e.Constant || !e.Enabled || e.Zone != "tail" {
			continue
		}
		tailLore = append(tailLore, e)
	}
	sort.SliceStable(tailLore, func(i, j int) bool {
		if tailLore[i].Position != tailLore[j].Position {
			return tailLore[i].Position < tailLore[j].Position
		}
		if tailLore[i].Order != tailLore[j].Order {
			return tailLore[i].Order < tailLore[j].Order
		}
		return tailLore[i].ID < tailLore[j].ID
	})
	for _, e := range tailLore {
		appendSeg(e.Content, "lore:"+e.Title, e.HasEJS)
	}

	// 2. Enabled non-marker preset entries in after zone.
	if len(in.Preset) > 0 {
		entries := append([]model.PresetEntry(nil), in.Preset...)
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].Order < entries[j].Order
		})
		for _, e := range entries {
			if e.Zone != "after" || !e.Enabled || e.Marker {
				continue
			}
			appendSeg(e.Content, "preset:"+e.Name, e.HasEJS)
		}
	}

	// 3. Character PostHistoryInstructions.
	appendSeg(in.Character.PostHistoryInstructions, "character.post_history_instructions", false)

	return strings.Join(segs, "\n\n")
}

func formatMemory(m *model.MemoryVersion) string {
	if m == nil {
		return ""
	}
	type section struct {
		title string
		body  string
	}
	sections := []section{
		{"Abstract", string(m.Abstract)},
		{"Profiles", string(m.Profiles)},
		{"Relationships", string(m.Relationships)},
		{"Timeline", string(m.Timeline)},
		{"Items", string(m.Items)},
	}
	var out []string
	for _, s := range sections {
		if strings.TrimSpace(s.body) != "" {
			out = append(out, "["+s.title+"]\n"+strings.TrimSpace(s.body))
		}
	}
	return strings.Join(out, "\n\n")
}

func buildHistory(branch []model.Message, regexes []model.RegexScript, macros Macros) ([]llm.Message, error) {
	var turns []model.Message
	for _, m := range branch {
		if m.Role == "system" {
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		turns = append(turns, m)
	}
	if len(turns) == 0 {
		return nil, errors.New("prompt: branch has no user or assistant messages")
	}

	lastTurn := turns[len(turns)-1]
	hasTrailingPlaceholder := lastTurn.Role == "assistant" && lastTurn.Content == "" && lastTurn.ToolEvents != ""
	if lastTurn.Role != "user" && !hasTrailingPlaceholder {
		return nil, errors.New("prompt: last message in branch must be user")
	}
	if hasTrailingPlaceholder && (len(turns) < 2 || turns[len(turns)-2].Role != "user") {
		return nil, errors.New("prompt: placeholder assistant must follow a user message")
	}

	userScripts := Select(regexes, 1, true)
	assistantScripts := Select(regexes, 2, true)

	out := make([]llm.Message, 0, len(turns)+1)
	if turns[0].Role == "assistant" {
		out = append(out, llm.Message{
			Role:  "user",
			Parts: []llm.Part{{Text: StartNewChatPrompt}},
		})
	}

	// Exclude the synthetic trailing placeholder from regex depth calculation so user message stays depth 0.
	realCount := len(turns)
	if hasTrailingPlaceholder {
		realCount--
	}

	for i, m := range turns {
		depth := (realCount - 1) - i
		if depth < 0 {
			depth = 0
		}

		if m.Role == "assistant" && m.ToolEvents != "" {
			out = appendToolEventsReplay(out, string(m.ToolEvents))
			if m.Content == "" {
				continue
			}
		}

		text := string(m.Content)
		if m.Role == "user" {
			text = ApplyScripts(userScripts, text, depth, macros)
		} else {
			text = ApplyScripts(assistantScripts, text, depth, macros)
		}
		text = ApplyMacros(text, macros)
		out = append(out, llm.Message{
			Role:  m.Role,
			Parts: []llm.Part{{Text: text}},
		})
	}
	return out, nil
}

func appendToolEventsReplay(out []llm.Message, raw string) []llm.Message {
	var te llm.ToolEvents
	if err := json.Unmarshal([]byte(raw), &te); err != nil {
		slog.Warn("invalid ToolEvents JSON, skipping replay", "err", err)
		return out
	}
	for _, step := range te.Steps {
		if len(step.Calls) > 0 {
			parts := make([]llm.Part, len(step.Calls))
			for i := range step.Calls {
				c := step.Calls[i]
				parts[i] = llm.Part{ToolCall: &c}
			}
			out = append(out, llm.Message{
				Role:  "assistant",
				Parts: parts,
			})
		}
		if len(step.Results) > 0 {
			parts := make([]llm.Part, len(step.Results))
			for i := range step.Results {
				r := step.Results[i]
				parts[i] = llm.Part{ToolResult: &r}
			}
			out = append(out, llm.Message{
				Role:  "tool",
				Parts: parts,
			})
		}
	}
	return out
}

func hasEJS(s string) bool {
	return strings.Contains(s, "<%")
}
