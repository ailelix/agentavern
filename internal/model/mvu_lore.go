package model

import (
	"regexp"
	"strings"
)

// MVURulePromptNote reminds the Agent that state mutations happen via state_patch rather than
// SillyTavern's inline <UpdateVariable> / <JSONPatch> tags when rendering MVU rule lore entries.
const MVURulePromptNote = "变量改动一律调用 state_patch 工具完成，正文里不写 <UpdateVariable> / <JSONPatch> 等变量指令块。"

var (
	reMVUInlineTags    = regexp.MustCompile(`(?i)[ \t]*(?:<UpdateVariable>[ \t]*<JSONPatch>|<UpdateVariable>|<JSONPatch>)[ \t]*`)
	reMVUCloseTag      = regexp.MustCompile(`(?i)</(?:UpdateVariable|JSONPatch)>`)
	reMVUTagMention    = regexp.MustCompile(`(?i)<(?:UpdateVariable|JSONPatch)>|_\s*\.\s*(?:set|add|assign|remove|insert|delete|move|unset)\s*\(`)
	reMVUPatchTrailing = regexp.MustCompile("(?m) state_patch (\\p{P}|`|$)")
	reMVUPatchLeading  = regexp.MustCompile("(?m)(^|[（(「“`]) state_patch")
)

// MVULoreSuppressed reports whether a lore entry's MVU role means it is handled by AgenTavern's
// state subsystem rather than injected raw through ordinary worldbook prompt sections, keyword
// activation, or lore_search.
func MVULoreSuppressed(role string) bool {
	return role == "initvar" || role == "output_format" || role == "rule"
}

// ClassifyMVULoreEntry classifies a lore entry belonging to an MVU card into
// "initvar", "output_format", "rule", or "" (ordinary lore entry).
//
// Classification is deliberately conservative so gameplay rules, worldviews, and optional DLC
// entries that happen to mention <UpdateVariable> in passing stay ordinary lore entries ("").
func ClassifyMVULoreEntry(title, content string) string {
	lowerTitle := strings.ToLower(title)
	if strings.Contains(lowerTitle, "[initvar]") {
		return "initvar"
	}

	lowerContent := strings.ToLower(content)
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "---"))

	if strings.Contains(title, "输出格式") ||
		strings.Contains(lowerTitle, "output format") ||
		strings.Contains(lowerTitle, "output_format") {
		if strings.Contains(title, "变量") ||
			strings.Contains(lowerTitle, "mvu") ||
			reMVUTagMention.MatchString(content) ||
			strings.Contains(lowerContent, "<update_variable_rules>") ||
			strings.Contains(lowerContent, "you must output the update analysis") ||
			strings.HasPrefix(trimmed, "变量输出格式:") ||
			strings.HasPrefix(trimmed, "变量输出格式强调:") {
			return "output_format"
		}
	}

	// EJS templates dynamically read state to adapt prose; never suppress them as static MVU rules.
	if strings.Contains(content, "<%") {
		return ""
	}

	if strings.Contains(lowerTitle, "[mvu_update]") {
		return "rule"
	}
	if strings.Contains(lowerTitle, "mvu") &&
		(strings.Contains(title, "规则") || strings.Contains(lowerTitle, "rule") || strings.Contains(lowerTitle, "update")) {
		return "rule"
	}
	if strings.Contains(title, "变量") &&
		(strings.Contains(title, "规则") || strings.Contains(title, "更新") || strings.Contains(lowerTitle, "rule") || strings.Contains(lowerTitle, "update")) {
		return "rule"
	}

	if strings.Contains(lowerContent, "<update_variable_rules>") ||
		strings.Contains(lowerContent, "you must output the update analysis") {
		return "output_format"
	}

	if strings.HasPrefix(trimmed, "变量输出格式:") || strings.HasPrefix(trimmed, "变量输出格式强调:") {
		return "output_format"
	}
	if strings.HasPrefix(trimmed, "变量更新规则:") {
		return "rule"
	}

	return ""
}

// RewriteMVURuleForPrompt prepares an MVU rule entry for LLM prompt injection without mutating
// the stored lore entry. When the rule mentions SillyTavern's inline MVU tags, it redirects them
// to the state_patch tool and prepends MVURulePromptNote.
func RewriteMVURuleForPrompt(content string) string {
	out := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	if out == "" {
		return ""
	}
	if !reMVUTagMention.MatchString(out) {
		return out
	}
	if !reMVUCloseTag.MatchString(out) {
		out = reMVUInlineTags.ReplaceAllString(out, " state_patch ")
		out = reMVUPatchTrailing.ReplaceAllString(out, " state_patch$1")
		out = reMVUPatchLeading.ReplaceAllString(out, "${1}state_patch")
	}
	return MVURulePromptNote + "\n\n" + out
}

// CollectActiveMVURules joins all enabled MVU rule lore entries in deterministic order,
// rewriting inline MVU command mentions to state_patch for prompt consumption.
func CollectActiveMVURules(lore []LoreEntry) string {
	var parts []string
	for _, e := range lore {
		if e.MVURole != "rule" || !e.Enabled {
			continue
		}
		if text := RewriteMVURuleForPrompt(e.Content); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}
