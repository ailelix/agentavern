// Package importer parses and converts SillyTavern assets into AgenTavern models.
package importer

import (
	"strings"

	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

// ScanMacros returns the lowercase names of all macros found in text,
// skipping <% ... %> EJS blocks, {{// ...}} comments, and escaped \{{ / \}}.
func ScanMacros(text string) []string {
	return macro.Scan(text)
}

// HasEJS reports whether text contains an EJS template tag (<%).
func HasEJS(text string) bool {
	return strings.Contains(text, "<%")
}

// FoldPreset preserves raw macro text in non-marker preset entries so macros are evaluated
// dynamically at prompt build time. Marker entries are cleared. Only genuine <% EJS tags
// set HasEJS, and unsupported macro names are collected via macro.Scan.
func FoldPreset(entries []st.PresetEntry) (out []st.PresetEntry, unsupported []model.MacroHit) {
	out = make([]st.PresetEntry, len(entries))
	copy(out, entries)

	for i := range out {
		if out[i].Marker {
			out[i].Content = ""
			out[i].HasEJS = false
			continue
		}
		text := out[i].Content
		out[i].HasEJS = HasEJS(text)

		loc := "预设条目:" + out[i].Name
		for _, name := range macro.Scan(text) {
			if macro.IsSupported(name) {
				continue
			}
			unsupported = append(unsupported, model.MacroHit{
				Location: loc,
				Macro:    name,
			})
		}
	}

	return out, unsupported
}

// ProcessTextMacros leaves text intact, detects genuine <% EJS tags, and reports
// any unsupported macros found by macro.Scan.
func ProcessTextMacros(location, text string) (out string, hasEJS bool, unsupported []model.MacroHit) {
	out = text
	hasEJS = HasEJS(text)
	for _, name := range macro.Scan(text) {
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
