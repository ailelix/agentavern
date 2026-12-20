// Package prompt builds the four-layer LLM context, performs macro replacement,
// and applies prompt/storage-side regular expression rules.
package prompt

import (
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/ailelix/AgenTavern/internal/model"
)

const regexMatchTimeout = 200 * time.Millisecond

// SillyTavern regex placement identifiers supported by Select.
const (
	PlacementMDDisplay    = 0
	PlacementUserInput    = 1
	PlacementAIOutput     = 2
	PlacementSlashCommand = 3
	PlacementWorldInfo    = 5
	PlacementReasoning    = 6
)

// IsSupportedPlacement reports whether placement is a supported ST regex placement (0,1,2,3,5,6).
func IsSupportedPlacement(placement int) bool {
	switch placement {
	case PlacementMDDisplay,
		PlacementUserInput,
		PlacementAIOutput,
		PlacementSlashCommand,
		PlacementWorldInfo,
		PlacementReasoning:
		return true
	default:
		return false
	}
}

var (
	reMacroChar    = regexp.MustCompile(`(?i)\{\{char\}\}`)
	reMacroUser    = regexp.MustCompile(`(?i)\{\{user\}\}`)
	reMatchMacro   = regexp.MustCompile(`(?i)\{\{match\}\}`)
	reSlashLiteral = regexp.MustCompile(`(?s)^/(.*)/([a-zA-Z]*)$`)
)

// Macros holds character and persona names for {{char}} / {{user}} substitution.
type Macros struct {
	Char string
	User string
}

// ApplyMacros replaces {{char}} and {{user}} (case-insensitive) while preserving all other macros.
func ApplyMacros(text string, m Macros) string {
	if text == "" {
		return ""
	}
	if m.Char != "" {
		text = reMacroChar.ReplaceAllString(text, m.Char)
	}
	if m.User != "" {
		text = reMacroUser.ReplaceAllString(text, m.User)
	}
	return text
}

// Regex is a compiled SillyTavern regex script.
type Regex struct {
	Name            string
	MinDepth        *int
	MaxDepth        *int
	pattern         string
	opts            regexp2.RegexOptions
	global          bool
	replaceString   string
	trimStrings     []string
	substituteRegex int
	compiled        *regexp2.Regexp
	cache           *dynamicRegexCache
}

type dynamicRegexCache struct {
	mu    sync.Mutex
	key   Macros
	regex *regexp2.Regexp
}

// CompileRegex compiles a single model.RegexScript. It returns (Regex, true) on success,
// or logs a warning with the script name (without body content) and returns (_, false) if invalid.
func CompileRegex(script model.RegexScript) (Regex, bool) {
	pattern, flags := parseFindRegex(script.FindRegex)
	var opts regexp2.RegexOptions
	var global bool
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case 'g':
			global = true
		case 'i':
			opts |= regexp2.IgnoreCase
		case 'm':
			opts |= regexp2.Multiline
		case 's':
			opts |= regexp2.Singleline
		case 'u', 'y':
			// Ignored in .NET/regexp2 semantics.
		}
	}

	r := Regex{
		Name:            script.Name,
		MinDepth:        script.MinDepth,
		MaxDepth:        script.MaxDepth,
		pattern:         pattern,
		opts:            opts,
		global:          global,
		replaceString:   script.ReplaceString,
		trimStrings:     slices.Clone(script.TrimStrings),
		substituteRegex: script.SubstituteRegex,
	}

	if r.needsDynamicCompile() {
		// Validate pattern structure up front using placeholder names so invalid syntax is caught early.
		probe := substitutePattern(pattern, opts, Macros{Char: "Char", User: "User"}, script.SubstituteRegex)
		re, err := regexp2.Compile(probe, opts)
		if err != nil {
			slog.Warn("skipping invalid regex script", "name", script.Name, "err", err)
			return Regex{}, false
		}
		re.MatchTimeout = regexMatchTimeout
		r.cache = &dynamicRegexCache{}
		return r, true
	}

	re, err := regexp2.Compile(pattern, opts)
	if err != nil {
		slog.Warn("skipping invalid regex script", "name", script.Name, "err", err)
		return Regex{}, false
	}
	re.MatchTimeout = regexMatchTimeout
	r.compiled = re
	return r, true
}

func (r *Regex) needsDynamicCompile() bool {
	if r.substituteRegex != 1 && r.substituteRegex != 2 {
		return false
	}
	return reMacroChar.MatchString(r.pattern) || reMacroUser.MatchString(r.pattern)
}

func (r *Regex) regexFor(macros Macros) *regexp2.Regexp {
	if r.compiled != nil {
		return r.compiled
	}
	if r.cache == nil {
		return nil
	}
	r.cache.mu.Lock()
	defer r.cache.mu.Unlock()
	if r.cache.regex != nil && r.cache.key == macros {
		return r.cache.regex
	}
	pat := substitutePattern(r.pattern, r.opts, macros, r.substituteRegex)
	re, err := regexp2.Compile(pat, r.opts)
	if err != nil {
		slog.Warn("skipping invalid dynamic regex script", "name", r.Name, "err", err)
		return nil
	}
	re.MatchTimeout = regexMatchTimeout
	r.cache.key = macros
	r.cache.regex = re
	return re
}

func substitutePattern(pattern string, _ regexp2.RegexOptions, macros Macros, mode int) string {
	charVal, userVal := macros.Char, macros.User
	if mode == 2 {
		charVal = regexp2.Escape(charVal)
		userVal = regexp2.Escape(userVal)
	}
	out := reMacroChar.ReplaceAllString(pattern, charVal)
	out = reMacroUser.ReplaceAllString(out, userVal)
	return out
}

func parseFindRegex(raw string) (pattern, flags string) {
	if m := reSlashLiteral.FindStringSubmatch(raw); len(m) == 3 {
		return m[1], m[2]
	}
	return raw, ""
}

// AppliesAtDepth reports whether this rule applies to a message at depth (0 = latest).
func (r *Regex) AppliesAtDepth(depth int) bool {
	if r.MinDepth != nil && depth < *r.MinDepth {
		return false
	}
	if r.MaxDepth != nil && depth > *r.MaxDepth {
		return false
	}
	return true
}

// Apply executes the regex replacement against text using macros for substitution.
func (r *Regex) Apply(text string, macros Macros) string {
	if text == "" {
		return text
	}
	re := r.regexFor(macros)
	if re == nil {
		return text
	}

	count := 1
	if r.global {
		count = -1
	}

	out, err := re.ReplaceFunc(text, func(m regexp2.Match) string {
		trimmedMatch := applyTrims(m.String(), r.trimStrings)
		expanded := expandReplacement(r.replaceString, &m, trimmedMatch, r.trimStrings)
		return ApplyMacros(expanded, macros)
	}, 0, count)
	if err != nil {
		slog.Warn("regex execution failed", "name", r.Name, "err", err)
		return text
	}
	return out
}

func applyTrims(s string, trims []string) string {
	for _, t := range trims {
		if t != "" {
			s = strings.ReplaceAll(s, t, "")
		}
	}
	return s
}

func expandReplacement(tpl string, m *regexp2.Match, trimmedMatch string, trims []string) string {
	// Normalize {{match}} -> $& unless escaped, handled directly in scan below.
	var b strings.Builder
	b.Grow(len(tpl))

	groups := m.Groups()
	for i := 0; i < len(tpl); i++ {
		if tpl[i] == '{' && len(tpl)-i >= 9 && strings.EqualFold(tpl[i:i+9], "{{match}}") {
			b.WriteString(trimmedMatch)
			i += 8
			continue
		}
		if tpl[i] != '$' || i+1 >= len(tpl) {
			b.WriteByte(tpl[i])
			continue
		}

		next := tpl[i+1]
		switch {
		case next == '$':
			b.WriteByte('$')
			i++
		case next == '&':
			b.WriteString(trimmedMatch)
			i++
		case next == '<':
			end := strings.IndexByte(tpl[i+2:], '>')
			if end >= 0 {
				name := tpl[i+2 : i+2+end]
				if g := m.GroupByName(name); g != nil {
					b.WriteString(applyTrims(g.String(), trims))
				}
				i += 2 + end
			} else {
				b.WriteByte('$')
			}
		case next >= '0' && next <= '9':
			// Support $1..$99: prefer two-digit group if it exists, otherwise one-digit.
			if i+2 < len(tpl) && tpl[i+2] >= '0' && tpl[i+2] <= '9' {
				n2, _ := strconv.Atoi(tpl[i+1 : i+3])
				if n2 > 0 && n2 < len(groups) {
					b.WriteString(applyTrims(groups[n2].String(), trims))
					i += 2
					continue
				}
			}
			n1 := int(next - '0')
			if n1 > 0 && n1 < len(groups) {
				b.WriteString(applyTrims(groups[n1].String(), trims))
				i++
			} else if n1 == 0 {
				b.WriteString(trimmedMatch)
				i++
			} else {
				// Out-of-range capture group expands to empty string in JS/ST.
				i++
			}
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}

// Select filters, orders (global -> preset -> character, then Order), and compiles matching scripts.
// Only supported ST placements (0,1,2,3,5,6) are matched. Prompt-side rules with MinDepth > 0
// or MaxDepth != nil are skipped to preserve ADR-0003 prefix/history cache stability.
func Select(all []model.RegexScript, placement int, promptSide bool) []Regex {
	if !IsSupportedPlacement(placement) {
		return nil
	}
	var filtered []model.RegexScript
	for _, r := range all {
		if r.Disabled {
			continue
		}
		if !slices.Contains(r.Placement, placement) {
			continue
		}
		if promptSide {
			if !r.PromptOnly {
				continue
			}
			if (r.MinDepth != nil && *r.MinDepth > 0) || r.MaxDepth != nil {
				continue
			}
		} else {
			if r.PromptOnly || r.DisplayOnly {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		ri, rj := scopeRank(filtered[i].Scope), scopeRank(filtered[j].Scope)
		if ri != rj {
			return ri < rj
		}
		return filtered[i].Order < filtered[j].Order
	})

	out := make([]Regex, 0, len(filtered))
	for _, s := range filtered {
		if compiled, ok := CompileRegex(s); ok {
			out = append(out, compiled)
		}
	}
	return out
}

func scopeRank(scope string) int {
	switch scope {
	case "global":
		return 0
	case "preset":
		return 1
	case "character":
		return 2
	default:
		return 3
	}
}

// ApplyScripts applies all depth-matching compiled regex rules in order to text.
func ApplyScripts(scripts []Regex, text string, depth int, macros Macros) string {
	for i := range scripts {
		if scripts[i].AppliesAtDepth(depth) {
			text = scripts[i].Apply(text, macros)
		}
	}
	return text
}
