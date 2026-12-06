// Package importer parses and converts SillyTavern assets into AgenTavern models.
package importer

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

var (
	reMacroTag     = regexp.MustCompile(`(?s)\{\{(.*?)\}\}`)
	reMacroComment = regexp.MustCompile(`(?s)\{\{//.*?\}\}`)
	reSetVar       = regexp.MustCompile(`(?is)\{\{setvar::([^:}]+)::([\s\S]*?)\}\}`)
	reGetVar       = regexp.MustCompile(`(?is)\{\{getvar::([^}]+)\}\}`)
	reTrim         = regexp.MustCompile(`(?is)\s*\{\{trim\}\}\s*`)
)

// ScanMacros returns the lowercase names of all {{...}} macros found in text.
func ScanMacros(text string) []string {
	matches := reMacroTag.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		if name := macroName(m[1]); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func macroName(inner string) string {
	trimmed := strings.TrimLeftFunc(inner, unicode.IsSpace)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "//") {
		return "//"
	}
	end := len(trimmed)
	if idx := strings.Index(trimmed, "::"); idx >= 0 && idx < end {
		end = idx
	}
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 && idx < end {
		end = idx
	}
	for i, r := range trimmed[:end] {
		if unicode.IsSpace(r) {
			end = i
			break
		}
	}
	return strings.ToLower(trimmed[:end])
}

// HasEJS reports whether text contains an EJS template tag (<%).
func HasEJS(text string) bool {
	return strings.Contains(text, "<%")
}

// FoldPreset performs static macro folding across preset entries:
// enabled entries execute {{setvar}} first, then all entries fold {{getvar}} (falling back
// to EJS when undefined), strip comments/{{trim}}, preserve {{user}}/{{char}}, and report
// remaining unsupported macros.
func FoldPreset(entries []st.PresetEntry) (out []st.PresetEntry, unsupported []model.MacroHit) {
	out = make([]st.PresetEntry, len(entries))
	copy(out, entries)

	enabledVars := make(map[string]string)

	// Pass 1: strip comments and collect {{setvar}} from enabled entries.
	for i := range out {
		if out[i].Marker || !out[i].Enabled {
			continue
		}
		text := reMacroComment.ReplaceAllString(out[i].Content, "")
		text = reSetVar.ReplaceAllStringFunc(text, func(raw string) string {
			sub := reSetVar.FindStringSubmatch(raw)
			if len(sub) == 3 {
				enabledVars[sub[1]] = sub[2]
			}
			return ""
		})
		out[i].Content = text
	}

	// Pass 2: fold disabled setvars into a separate map and resolve getvar across all entries.
	allVars := make(map[string]string, len(enabledVars))
	for k, v := range enabledVars {
		allVars[k] = v
	}

	for i := range out {
		if out[i].Marker {
			out[i].Content = ""
			out[i].HasEJS = false
			continue
		}
		text := out[i].Content
		if !out[i].Enabled {
			text = reMacroComment.ReplaceAllString(text, "")
			text = reSetVar.ReplaceAllStringFunc(text, func(raw string) string {
				sub := reSetVar.FindStringSubmatch(raw)
				if len(sub) == 3 {
					allVars[sub[1]] = sub[2]
				}
				return ""
			})
		}

		vars := enabledVars
		if !out[i].Enabled {
			vars = allVars
		}

		hasEJS := HasEJS(text)
		text = reGetVar.ReplaceAllStringFunc(text, func(raw string) string {
			sub := reGetVar.FindStringSubmatch(raw)
			if len(sub) != 2 {
				return raw
			}
			name := sub[1]
			if val, ok := vars[name]; ok {
				return val
			}
			hasEJS = true
			return fmt.Sprintf("<%%- getvar(%q) %%>", name)
		})

		// Strip any comments or trims introduced by substituted values as well.
		text = reMacroComment.ReplaceAllString(text, "")
		text = reTrim.ReplaceAllString(text, "")

		if HasEJS(text) {
			hasEJS = true
		}

		loc := "预设条目:" + out[i].Name
		for _, name := range ScanMacros(text) {
			if macro.IsSupported(name) {
				continue
			}
			unsupported = append(unsupported, model.MacroHit{
				Location: loc,
				Macro:    name,
			})
		}

		out[i].Content = text
		out[i].HasEJS = hasEJS
	}

	return out, unsupported
}

// ProcessTextMacros converts {{getvar}} to EJS and reports any macros other than {{user}}/{{char}}.
func ProcessTextMacros(location, text string) (out string, hasEJS bool, unsupported []model.MacroHit) {
	hasEJS = HasEJS(text)
	out = reGetVar.ReplaceAllStringFunc(text, func(raw string) string {
		sub := reGetVar.FindStringSubmatch(raw)
		if len(sub) != 2 {
			return raw
		}
		hasEJS = true
		return fmt.Sprintf("<%%- getvar(%q) %%>", sub[1])
	})
	if HasEJS(out) {
		hasEJS = true
	}
	for _, name := range ScanMacros(out) {
		if macro.IsSupported(name) {
			continue
		}
		unsupported = append(unsupported, model.MacroHit{
			Location: location,
			Macro:    name,
		})
	}
	return out, hasEJS, unsupported
}
