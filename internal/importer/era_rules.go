package importer

import (
	"regexp"
	"strings"
)

// eraRuleNote heads every converted author rule entry: card authors describe updates in terms of
// ERA command blocks, while the Agent updates state through its own tool.
const eraRuleNote = "变量改动一律调用 state_patch 工具完成，正文里不写任何变量指令块"

var (
	// Entries ERA generates itself to teach the command syntax. ERA matches these titles exactly.
	eraSyntaxEntryTitles = map[string]bool{
		"ERA 变量操作规则": true,
		"ERA 表达式规则":  true,
	}
	reERARuleTitle = regexp.MustCompile(`(?i)^ERA 变量意图说明$|\[era_(?:update|both)(?::[^\]]*)?\]`)

	// Macros that dump what the state view already shows, or that have no content here.
	reERADumpMacro = regexp.MustCompile(`(?i)[ \t]*\{\{\s*era(?:(?:-withmeta)?\s*:\s*\$ALLDATA|-(?:schema|issues|tools|toolResults|exprFns))\s*\}\}[ \t]*`)
	reEmptyTagPair = regexp.MustCompile(`<([^<>/\s]+)>\s*</([^<>/\s]+)>`)
	reBlankLines   = regexp.MustCompile(`\n[ \t]*(?:\n[ \t]*)+\n`)

	reERACmdOpen       = regexp.MustCompile(`(?i)[ \t]*<Variable(?:Insert|Edit|Delete|Patch)>[ \t]*`)
	reERACmdClose      = regexp.MustCompile(`(?i)</Variable(?:Insert|Edit|Delete|Patch)>`)
	reToolNameTrailing = regexp.MustCompile("(?m) state_patch (\\p{P}|`|$)")
	reToolNameLeading  = regexp.MustCompile("(?m)(^|[（(「“`]) state_patch")
)

// isERASyntaxEntry reports whether an entry only teaches the ERA command syntax.
func isERASyntaxEntry(title, content string) bool {
	return eraSyntaxEntryTitles[strings.TrimSpace(title)] || strings.Contains(content, "<variable_rule>")
}

// isERARuleEntry reports whether an entry carries the card author's own rules for updating variables.
func isERARuleEntry(title, content string) bool {
	return reERARuleTitle.MatchString(strings.TrimSpace(title)) || reERACmdMention.MatchString(content)
}

// convertERARuleEntry keeps the author's rules but points them at state_patch and drops
// whole-state dumps, which would duplicate the state view on every turn.
func convertERARuleEntry(content string) string {
	out := strings.ReplaceAll(content, "\r\n", "\n")
	if reERADumpMacro.MatchString(out) {
		out = reERADumpMacro.ReplaceAllString(out, "")
		out = reEmptyTagPair.ReplaceAllStringFunc(out, func(pair string) string {
			if m := reEmptyTagPair.FindStringSubmatch(pair); m[1] == m[2] {
				return ""
			}
			return pair
		})
	}
	// Inline mentions read naturally as the tool name; literal example blocks are left alone.
	if !reERACmdClose.MatchString(out) {
		out = reERACmdOpen.ReplaceAllString(out, " state_patch ")
		out = reToolNameTrailing.ReplaceAllString(out, " state_patch$1")
		out = reToolNameLeading.ReplaceAllString(out, "${1}state_patch")
	}
	out = strings.TrimSpace(reBlankLines.ReplaceAllString(out, "\n\n"))
	return eraRuleNote + "\n\n" + out
}
