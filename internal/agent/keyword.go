package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2"

	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
)

const (
	maxKeywordHits     = 5
	maxRecursionRounds = 5
	wiRegexTimeout     = 50 * time.Millisecond
)

var reKeySlashLiteral = regexp.MustCompile(`(?s)^/(.+)/([gimsuy]*)$`)

// WIEntryEffect tracks per-entry timed effect expiration floors.
type WIEntryEffect struct {
	Start         int `json:"start,omitempty"`
	StickyUntil   int `json:"sticky_until,omitempty"`
	CooldownUntil int `json:"cooldown_until,omitempty"`
}

// WIEffectsState persists World Info timed effects across turns in scoped variables ("wi_effects").
// Turn records the branch floor count (message count) as of the last scan.
type WIEffectsState struct {
	Turn    int                      `json:"turn"`
	Entries map[uint64]WIEntryEffect `json:"entries,omitempty"`
}

// KeywordScanOptions configures enhanced SillyTavern-compatible World Info scanning.
type KeywordScanOptions struct {
	Branch      []model.Message
	DedupWindow []model.Message
	Lore        []model.LoreEntry
	Macros      prompt.StaticMacros
	Render      func(string) (string, error)
	PTRuntime   *prompt.PTRuntime
	Effects     *WIEffectsState
	RandIntn    func(n int) int // optional injectable RNG returning [0, n); defaults to rand.IntN
}

// KeywordScanResult contains the synthetic lore_read ToolStep and updated timed-effects state.
type KeywordScanResult struct {
	Step         *llm.ToolStep
	NextEffects  WIEffectsState
	ActivatedIDs []uint64
}

type matchedLore struct {
	idx          int
	entry        model.LoreEntry
	wasSticky    bool
	ignoreBudget bool
	fromActiveWI bool
	groups       []string
}

// ScanKeywords scans the latest user message and its immediately preceding assistant message
// against enabled, non-constant, search-zone lore entries without EJS rendering.
func ScanKeywords(branch []model.Message, lore []model.LoreEntry) *llm.ToolStep {
	return ScanKeywordsWithRender(branch, lore, nil)
}

// ScanKeywordsWithRender scans the latest user message and its immediately preceding assistant message
// against enabled, non-constant, search-zone lore entries, skipping entries already loaded
// in Branch via ToolEvents, and rendering EJS templates when render is provided.
func ScanKeywordsWithRender(branch []model.Message, lore []model.LoreEntry, render func(string) (string, error)) *llm.ToolStep {
	return ScanKeywordsWithMacros(branch, lore, prompt.StaticMacros{}, render)
}

// ScanKeywordsWithMacros behaves like ScanKeywordsWithRender and expands static/dynamic macros before EJS rendering.
func ScanKeywordsWithMacros(branch []model.Message, lore []model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error)) *llm.ToolStep {
	return ScanKeywordsWithPT(branch, nil, lore, macros, render, nil)
}

// ScanKeywordsWithPT executes PT preprocessing, scans keywords (including preprocessing output),
// evaluates @@if, and merges activewi activations into a synthetic lore_read ToolStep.
// When dedupWindow is non-nil, only ToolEvents inside dedupWindow count as already loaded; nil defaults to branch.
func ScanKeywordsWithPT(branch, dedupWindow []model.Message, lore []model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), ptRT *prompt.PTRuntime) *llm.ToolStep {
	return ScanKeywordsWithOptions(KeywordScanOptions{
		Branch:      branch,
		DedupWindow: dedupWindow,
		Lore:        lore,
		Macros:      macros,
		Render:      render,
		PTRuntime:   ptRT,
	}).Step
}

// ScanKeywordsWithOptions evaluates World Info entries honoring LoreEntry.STConfig
// (regex keys, case sensitivity, whole-word matching, selective logic, scan depth,
// probability, inclusion groups, recursive scanning, timed effects, and ignore_budget)
// and returns matched entries as a synthetic lore_read ToolStep plus updated WIEffectsState.
func ScanKeywordsWithOptions(opts KeywordScanOptions) KeywordScanResult {
	currentTurn := len(opts.Branch)
	nextEffects := WIEffectsState{
		Turn:    currentTurn,
		Entries: make(map[uint64]WIEntryEffect),
	}
	if opts.Effects != nil {
		for id, eff := range opts.Effects.Entries {
			if id == 0 || eff.Start >= currentTurn {
				continue
			}
			if currentTurn <= eff.StickyUntil || currentTurn <= eff.CooldownUntil {
				nextEffects.Entries[id] = eff
			}
		}
	}

	branch := opts.Branch
	lore := opts.Lore
	if len(branch) == 0 || len(lore) == 0 {
		return KeywordScanResult{NextEffects: nextEffects}
	}

	randIntn := opts.RandIntn
	if randIntn == nil {
		randIntn = rand.IntN
	}

	ptRT := opts.PTRuntime
	var preText string
	if ptRT != nil {
		ptRT.RunPreload()
		preText = ptRT.RunPreprocessing()
	}

	lastMsg := branch[len(branch)-1]
	dedupWindow := opts.DedupWindow
	if dedupWindow == nil {
		dedupWindow = branch
	}
	alreadyLoaded := CollectLoadedLoreIDs(dedupWindow)

	prevAsstIdx := -1
	for i := len(branch) - 2; i >= 0; i-- {
		if branch[i].IsHidden {
			continue
		}
		if branch[i].Role == "assistant" {
			prevAsstIdx = i
		}
		break
	}
	scanCache := make(map[int]string)
	buildScanText := func(cfg *model.LoreSTConfig) string {
		// Key -1 represents the default scan window (previous non-hidden assistant + last msg + preText).
		depthKey := -1
		if cfg != nil && cfg.ScanDepth != nil {
			depthKey = *cfg.ScanDepth
			if depthKey < 0 {
				depthKey = 0
			}
		}
		if cached, ok := scanCache[depthKey]; ok {
			return cached
		}
		var out string
		switch {
		case depthKey == 0:
			out = ""
		case depthKey < 0:
			var buf strings.Builder
			if prevAsstIdx >= 0 {
				buf.WriteString(string(branch[prevAsstIdx].Content))
				buf.WriteByte('\n')
			}
			buf.WriteString(string(lastMsg.Content))
			if strings.TrimSpace(preText) != "" {
				buf.WriteByte('\n')
				buf.WriteString(preText)
			}
			out = buf.String()
		default:
			var selected []string
			for i := len(branch) - 1; i >= 0 && len(selected) < depthKey; i-- {
				if i != len(branch)-1 && branch[i].IsHidden {
					continue
				}
				selected = append(selected, string(branch[i].Content))
			}
			var buf strings.Builder
			for i := len(selected) - 1; i >= 0; i-- {
				if buf.Len() > 0 {
					buf.WriteByte('\n')
				}
				buf.WriteString(selected[i])
			}
			if strings.TrimSpace(preText) != "" {
				if buf.Len() > 0 {
					buf.WriteByte('\n')
				}
				buf.WriteString(preText)
			}
			out = buf.String()
		}
		scanCache[depthKey] = out
		return out
	}

	type scanCandidate struct {
		index   int
		role    string
		content string
	}
	var regexWindow []scanCandidate
	if prevAsstIdx >= 0 {
		regexWindow = append(regexWindow, scanCandidate{
			index:   prevAsstIdx,
			role:    "assistant",
			content: string(branch[prevAsstIdx].Content),
		})
	}
	regexWindow = append(regexWindow, scanCandidate{
		index:   len(branch) - 1,
		role:    lastMsg.Role,
		content: string(lastMsg.Content),
	})

	ptMetas := make([]prompt.PTMeta, len(lore))
	for i, e := range lore {
		ptMetas[i] = ptMetaFor(ptRT, i, e)
	}

	var matched []matchedLore
	matchedIdx := make(map[int]bool)
	matchedIDs := make(map[uint64]bool)
	activatedGroups := make(map[string]bool)
	probFailed := make(map[int]bool)
	regexLocals := make(map[uint64]map[string]any)
	renderedCache := make(map[int]string)

	renderEntryCached := func(idx int, e model.LoreEntry) string {
		if out, ok := renderedCache[idx]; ok {
			return out
		}
		out := renderLoreEntryWithLocals(e, opts.Macros, opts.Render, ptRT, regexLocals[e.ID], false)
		renderedCache[idx] = out
		return out
	}

	isDelayedByTurns := func(cfg *model.LoreSTConfig) bool {
		return cfg != nil && cfg.Delay != nil && *cfg.Delay > 0 && len(branch) < *cfg.Delay
	}

	isStickyNow := func(e model.LoreEntry) bool {
		if e.ID == 0 {
			return false
		}
		eff, ok := nextEffects.Entries[e.ID]
		return ok && currentTurn <= eff.StickyUntil
	}

	isOnCooldownNow := func(e model.LoreEntry) bool {
		if e.ID == 0 {
			return false
		}
		eff, ok := nextEffects.Entries[e.ID]
		if !ok || currentTurn <= eff.StickyUntil {
			return false
		}
		return currentTurn <= eff.CooldownUntil
	}

	groupBlocked := func(groups []string) bool {
		for _, g := range groups {
			if activatedGroups[g] {
				return true
			}
		}
		return false
	}

	// Pre-collect sticky entries that should force-activate on turn start.
	var stickyCandidates []matchedLore
	for i, e := range lore {
		if e.ID == 0 || model.MVULoreSuppressed(e.MVURole) || !isStickyNow(e) {
			continue
		}
		pt := ptMetas[i]
		if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate || pt.Activate || e.Constant {
			continue
		}
		if !(e.Enabled || pt.AlwaysEnabled) {
			continue
		}
		if alreadyLoaded[e.ID] {
			continue
		}
		if isDelayedByTurns(e.STConfig) {
			continue
		}
		if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
			continue
		}
		if pt.GenerateBefore || pt.GenerateAfter {
			continue
		}
		ignoreBudget := e.STConfig != nil && e.STConfig.IgnoreBudget != nil && *e.STConfig.IgnoreBudget
		var groups []string
		if e.STConfig != nil {
			groups = parseInclusionGroups(e.STConfig.Group)
		}
		stickyCandidates = append(stickyCandidates, matchedLore{
			idx:          i,
			entry:        e,
			wasSticky:    true,
			ignoreBudget: ignoreBudget,
			groups:       groups,
		})
	}

	var cumulativeRecurse strings.Builder
	hasPendingDelayUntilRecursion := func(round int) bool {
		for i, e := range lore {
			if model.MVULoreSuppressed(e.MVURole) || matchedIdx[i] || (e.ID > 0 && (matchedIDs[e.ID] || alreadyLoaded[e.ID])) {
				continue
			}
			cfg := e.STConfig
			if cfg == nil || cfg.DelayUntilRecursion == nil || *cfg.DelayUntilRecursion <= round {
				continue
			}
			pt := ptMetas[i]
			if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate || pt.Activate || e.Constant {
				continue
			}
			if !(e.Enabled || pt.AlwaysEnabled) || e.Zone != "search" {
				continue
			}
			if isDelayedByTurns(cfg) || isOnCooldownNow(e) {
				continue
			}
			if groupBlocked(parseInclusionGroups(cfg.Group)) {
				continue
			}
			return true
		}
		return false
	}

	for round := 0; round < maxRecursionRounds; round++ {
		if round > 0 && strings.TrimSpace(cumulativeRecurse.String()) == "" {
			break
		}

		var roundCandidates []matchedLore
		if round == 0 && len(stickyCandidates) > 0 {
			roundCandidates = append(roundCandidates, stickyCandidates...)
		}
		stickyIdxSet := make(map[int]bool, len(stickyCandidates))
		if round == 0 {
			for _, sc := range stickyCandidates {
				stickyIdxSet[sc.idx] = true
			}
		}

		recurseText := cumulativeRecurse.String()
		for i, e := range lore {
			if model.MVULoreSuppressed(e.MVURole) || matchedIdx[i] || stickyIdxSet[i] || probFailed[i] {
				continue
			}
			pt := ptMetas[i]
			if pt.Render || pt.Initial || pt.OnlyPreload || pt.DontActivate || pt.Activate || e.Constant {
				continue
			}
			if !(e.Enabled || pt.AlwaysEnabled) {
				continue
			}
			if alreadyLoaded[e.ID] || (e.ID > 0 && matchedIDs[e.ID]) {
				continue
			}

			cfg := e.STConfig
			if isDelayedByTurns(cfg) || isOnCooldownNow(e) {
				continue
			}

			groups := parseInclusionGroups(groupOf(cfg))
			if groupBlocked(groups) {
				continue
			}

			delayRec := 0
			if cfg != nil && cfg.DelayUntilRecursion != nil && *cfg.DelayUntilRecursion > 0 {
				delayRec = *cfg.DelayUntilRecursion
			}
			if round < delayRec {
				continue
			}
			if round > 0 && cfg != nil && cfg.ExcludeRecursion != nil && *cfg.ExcludeRecursion {
				continue
			}

			// Tier-3 regex triggers: [GENERATE:REGEX:pat] or @INJECT regex=pat (case-insensitive, round 0 only).
			var regexPat string
			if pt.Generate.Mode == "regex" {
				regexPat = pt.Generate.Regex
			} else if pt.Inject != nil && pt.Inject.Mode == "regex" {
				regexPat = pt.Inject.Regex
			}
			if regexPat != "" {
				if round > 0 {
					continue
				}
				re, err := prompt.CompileCaseInsensitiveRegex(regexPat)
				if err != nil {
					slog.Warn("pt invalid trigger regex", "title", e.Title, "pattern", regexPat, "err", err)
					continue
				}
				var hitCand *scanCandidate
				// Prefer latest matching message in scan window.
				for cIdx := len(regexWindow) - 1; cIdx >= 0; cIdx-- {
					cand := regexWindow[cIdx]
					ok, mErr := re.MatchString(cand.content)
					if mErr == nil && ok {
						hitCand = &cand
						break
					}
				}
				if hitCand == nil {
					continue
				}
				if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
					continue
				}
				if !passesProbability(cfg, randIntn) {
					probFailed[i] = true
					continue
				}
				if e.ID > 0 {
					regexLocals[e.ID] = map[string]any{
						"matched_message":       hitCand.content,
						"matched_message_index": hitCand.index,
						"matched_message_role":  hitCand.role,
					}
				}
				ignoreBudget := cfg != nil && cfg.IgnoreBudget != nil && *cfg.IgnoreBudget
				roundCandidates = append(roundCandidates, matchedLore{
					idx:          i,
					entry:        e,
					ignoreBudget: ignoreBudget,
					groups:       groups,
				})
				continue
			}

			if pt.Inject != nil || pt.Generate.Mode == "index" {
				continue
			}
			if e.Zone != "search" {
				continue
			}

			var scanText string
			if round == 0 {
				scanText = buildScanText(cfg)
			} else {
				scanText = recurseText
			}
			if strings.TrimSpace(scanText) == "" {
				continue
			}
			if !matchesPrimaryKeys(scanText, e.Keys, cfg) {
				continue
			}
			if !matchesSecondaryKeys(scanText, e.SecondaryKeys, cfg) {
				continue
			}
			if pt.IfExpr != "" && (ptRT == nil || !ptRT.EvalIf(i)) {
				continue
			}
			if !passesProbability(cfg, randIntn) {
				probFailed[i] = true
				continue
			}
			if pt.GenerateBefore || pt.GenerateAfter {
				if ptRT != nil && e.ID > 0 {
					ptRT.MarkActivated(e.ID)
				}
				continue
			}
			ignoreBudget := cfg != nil && cfg.IgnoreBudget != nil && *cfg.IgnoreBudget
			roundCandidates = append(roundCandidates, matchedLore{
				idx:          i,
				entry:        e,
				ignoreBudget: ignoreBudget,
				groups:       groups,
			})
		}

		if len(roundCandidates) == 0 {
			if round > 0 && hasPendingDelayUntilRecursion(round) {
				continue
			}
			break
		}

		winners := resolveInclusionGroups(roundCandidates, randIntn)
		for _, w := range winners {
			matched = append(matched, w)
			matchedIdx[w.idx] = true
			if w.entry.ID > 0 {
				matchedIDs[w.entry.ID] = true
			}
			for _, g := range w.groups {
				activatedGroups[g] = true
			}
			preventRec := w.entry.STConfig != nil && w.entry.STConfig.PreventRecursion != nil && *w.entry.STConfig.PreventRecursion
			if !preventRec {
				text := renderEntryCached(w.idx, w.entry)
				if strings.TrimSpace(text) != "" {
					if cumulativeRecurse.Len() > 0 {
						cumulativeRecurse.WriteByte('\n')
					}
					cumulativeRecurse.WriteString(text)
				}
			}
		}
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].entry.Order != matched[j].entry.Order {
			return matched[i].entry.Order < matched[j].entry.Order
		}
		return matched[i].entry.ID < matched[j].entry.ID
	})

	// Apply maxKeywordHits cap to ordinary matched entries; IgnoreBudget entries bypass it.
	var capped []matchedLore
	normalCount := 0
	for _, m := range matched {
		if m.ignoreBudget {
			capped = append(capped, m)
			continue
		}
		if normalCount < maxKeywordHits {
			capped = append(capped, m)
			normalCount++
		}
	}
	matched = capped
	matchedIDs = make(map[uint64]bool, len(matched))
	for _, m := range matched {
		if m.entry.ID > 0 {
			matchedIDs[m.entry.ID] = true
			if ptRT != nil {
				ptRT.MarkActivated(m.entry.ID)
			}
		}
	}

	if ptRT != nil {
		for _, id := range ptRT.ActivatedIDs() {
			if alreadyLoaded[id] || matchedIDs[id] {
				continue
			}
			for i, e := range lore {
				if e.ID != id {
					continue
				}
				if model.MVULoreSuppressed(e.MVURole) {
					break
				}
				pt := ptMetas[i]
				if pt.DontActivate || pt.Render || pt.Initial || pt.OnlyPreload || pt.GenerateBefore || pt.GenerateAfter {
					break
				}
				if pt.IfExpr != "" && !ptRT.EvalIf(i) {
					break
				}
				matched = append(matched, matchedLore{
					idx:          i,
					entry:        e,
					fromActiveWI: true,
				})
				matchedIDs[id] = true
				break
			}
		}
	}

	if len(matched) == 0 {
		return KeywordScanResult{NextEffects: nextEffects}
	}

	// Update timed effects for newly activated (non-sticky) entries.
	activatedIDs := make([]uint64, 0, len(matched))
	for _, m := range matched {
		if m.entry.ID == 0 {
			continue
		}
		activatedIDs = append(activatedIDs, m.entry.ID)
		if m.wasSticky {
			continue
		}
		cfg := m.entry.STConfig
		if cfg == nil {
			continue
		}
		stickyDur := 0
		if cfg.Sticky != nil && *cfg.Sticky > 0 {
			stickyDur = *cfg.Sticky
		}
		cooldownDur := 0
		if cfg.Cooldown != nil && *cfg.Cooldown > 0 {
			cooldownDur = *cfg.Cooldown
		}
		if stickyDur == 0 && cooldownDur == 0 {
			continue
		}
		stickyEnd := currentTurn + stickyDur
		eff := WIEntryEffect{Start: currentTurn}
		if stickyDur > 0 {
			eff.StickyUntil = stickyEnd
		}
		if cooldownDur > 0 {
			eff.CooldownUntil = stickyEnd + cooldownDur
		}
		nextEffects.Entries[m.entry.ID] = eff
	}

	step := &llm.ToolStep{
		Calls:   make([]llm.ToolCall, 0, len(matched)),
		Results: make([]llm.ToolResult, 0, len(matched)),
	}
	for _, m := range matched {
		e := m.entry
		callID := fmt.Sprintf("kw_%d_%d", lastMsg.ID, e.ID)
		input, _ := json.Marshal(struct {
			ID uint64 `json:"id"`
		}{ID: e.ID})
		step.Calls = append(step.Calls, llm.ToolCall{
			ID:    callID,
			Name:  "lore_read",
			Input: input,
		})
		step.Results = append(step.Results, llm.ToolResult{
			CallID: callID,
			Name:   "lore_read",
			Output: renderEntryCached(m.idx, e),
		})
	}
	return KeywordScanResult{
		Step:         step,
		NextEffects:  nextEffects,
		ActivatedIDs: activatedIDs,
	}
}

func groupOf(cfg *model.LoreSTConfig) string {
	if cfg == nil {
		return ""
	}
	return cfg.Group
}

func parseInclusionGroups(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(parts) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func entryGroupWeight(e model.LoreEntry) int {
	if e.STConfig != nil && e.STConfig.GroupWeight != nil && *e.STConfig.GroupWeight > 0 {
		return *e.STConfig.GroupWeight
	}
	return 100
}

func entryGroupOverride(e model.LoreEntry) bool {
	return e.STConfig != nil && e.STConfig.GroupOverride != nil && *e.STConfig.GroupOverride
}

func resolveInclusionGroups(candidates []matchedLore, randIntn func(int) int) []matchedLore {
	// Sort deterministically by (Order asc, ID asc) so override tie-breaks and weighted picks are deterministic.
	sorted := make([]matchedLore, len(candidates))
	copy(sorted, candidates)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].entry.Order != sorted[j].entry.Order {
			return sorted[i].entry.Order < sorted[j].entry.Order
		}
		return sorted[i].entry.ID < sorted[j].entry.ID
	})

	eliminated := make([]bool, len(sorted))
	groupSet := make(map[string]bool)
	for _, c := range sorted {
		for _, g := range c.groups {
			groupSet[g] = true
		}
	}
	if len(groupSet) == 0 {
		return sorted
	}
	groupNames := make([]string, 0, len(groupSet))
	for g := range groupSet {
		groupNames = append(groupNames, g)
	}
	sort.Strings(groupNames)

	for _, g := range groupNames {
		var memberIdx []int
		for i, c := range sorted {
			if eliminated[i] {
				continue
			}
			for _, cg := range c.groups {
				if cg == g {
					memberIdx = append(memberIdx, i)
					break
				}
			}
		}
		if len(memberIdx) <= 1 {
			continue
		}

		// Prefer highest-order GroupOverride member (matching upstream SillyTavern); else sticky; else weighted pick.
		winner := -1
		for _, i := range memberIdx {
			if entryGroupOverride(sorted[i].entry) {
				if winner < 0 || sorted[i].entry.Order > sorted[winner].entry.Order {
					winner = i
				}
			}
		}
		if winner < 0 {
			var stickyIdx []int
			for _, i := range memberIdx {
				if sorted[i].wasSticky {
					stickyIdx = append(stickyIdx, i)
				}
			}
			if len(stickyIdx) == 1 {
				winner = stickyIdx[0]
			} else if len(stickyIdx) > 1 {
				memberIdx = stickyIdx
			}
		}
		if winner < 0 {
			total := 0
			for _, i := range memberIdx {
				total += entryGroupWeight(sorted[i].entry)
			}
			pick := randIntn(total)
			cum := 0
			winner = memberIdx[len(memberIdx)-1]
			for _, i := range memberIdx {
				cum += entryGroupWeight(sorted[i].entry)
				if pick < cum {
					winner = i
					break
				}
			}
		}
		for _, i := range memberIdx {
			if i != winner {
				eliminated[i] = true
			}
		}
	}

	out := make([]matchedLore, 0, len(sorted))
	for i, c := range sorted {
		if !eliminated[i] {
			out = append(out, c)
		}
	}
	return out
}

func passesProbability(cfg *model.LoreSTConfig, randIntn func(int) int) bool {
	if cfg == nil {
		return true
	}
	if cfg.UseProbability != nil && !*cfg.UseProbability {
		return true
	}
	if cfg.Probability == nil || *cfg.Probability >= 100 {
		return true
	}
	if *cfg.Probability <= 0 {
		return false
	}
	return randIntn(100) < *cfg.Probability
}

func matchesPrimaryKeys(text string, keys []string, cfg *model.LoreSTConfig) bool {
	for _, k := range keys {
		if matchKey(text, k, cfg) {
			return true
		}
	}
	return false
}

func matchesSecondaryKeys(text string, secondaryKeys []string, cfg *model.LoreSTConfig) bool {
	if cfg != nil && cfg.Selective != nil && !*cfg.Selective {
		return true
	}
	var valid []string
	for _, k := range secondaryKeys {
		if strings.TrimSpace(k) != "" {
			valid = append(valid, k)
		}
	}
	if len(valid) == 0 {
		return true
	}

	logic := 0 // AND_ANY
	if cfg != nil && cfg.SelectiveLogic != nil {
		logic = *cfg.SelectiveLogic
	}

	hits := 0
	for _, k := range valid {
		if matchKey(text, k, cfg) {
			hits++
		}
	}

	switch logic {
	case 0: // AND_ANY: at least one matches
		return hits > 0
	case 1: // NOT_ALL: at least one does NOT match
		return hits < len(valid)
	case 2: // NOT_ANY: NONE match
		return hits == 0
	case 3: // AND_ALL: ALL match
		return hits == len(valid)
	default:
		return hits > 0
	}
}

func matchKey(text, rawKey string, cfg *model.LoreSTConfig) bool {
	key := strings.TrimSpace(rawKey)
	if key == "" {
		return false
	}

	// Slash-literal regex key: /pattern/flags
	if m := reKeySlashLiteral.FindStringSubmatch(key); len(m) == 3 {
		return matchRegexKey(text, m[1], m[2], false, true)
	}

	// Raw regex key when STConfig.UseRegex is true.
	caseSensitive := cfg != nil && cfg.CaseSensitive != nil && *cfg.CaseSensitive
	if cfg != nil && cfg.UseRegex != nil && *cfg.UseRegex {
		return matchRegexKey(text, key, "", !caseSensitive, false)
	}

	matchWholeWords := cfg != nil && cfg.MatchWholeWords != nil && *cfg.MatchWholeWords
	haystack := text
	needle := key
	if !caseSensitive {
		haystack = strings.ToLower(text)
		needle = strings.ToLower(key)
	}
	if !matchWholeWords {
		return strings.Contains(haystack, needle)
	}
	return containsWholeWord(haystack, needle)
}

func matchRegexKey(text, pattern, flags string, ignoreCase, explicitFlags bool) bool {
	var opts regexp2.RegexOptions
	if explicitFlags {
		for i := 0; i < len(flags); i++ {
			switch flags[i] {
			case 'i':
				opts |= regexp2.IgnoreCase
			case 'm':
				opts |= regexp2.Multiline
			case 's':
				opts |= regexp2.Singleline
			case 'g', 'u', 'y':
				// Ignored in regexp2.
			}
		}
	} else if ignoreCase {
		opts |= regexp2.IgnoreCase
	}

	re, err := regexp2.Compile(pattern, opts)
	if err != nil {
		slog.Warn("wi invalid regex key", "pattern", pattern, "err", err)
		return false
	}
	re.MatchTimeout = wiRegexTimeout
	ok, err := re.MatchString(text)
	if err != nil {
		slog.Warn("wi regex key match error", "pattern", pattern, "err", err)
		return false
	}
	return ok
}

func containsWholeWord(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	firstRune, _ := utf8.DecodeRuneInString(needle)
	lastRune, _ := utf8.DecodeLastRuneInString(needle)
	checkLeft := isBoundaryWordRune(firstRune)
	checkRight := isBoundaryWordRune(lastRune)

	offset := 0
	for offset <= len(haystack)-len(needle) {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)

		leftOK := true
		if checkLeft && start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(haystack[:start])
			if isBoundaryWordRune(prev) {
				leftOK = false
			}
		}
		rightOK := true
		if checkRight && end < len(haystack) {
			next, _ := utf8.DecodeRuneInString(haystack[end:])
			if isBoundaryWordRune(next) {
				rightOK = false
			}
		}
		if leftOK && rightOK {
			return true
		}
		// Advance by one rune to inspect overlapping or subsequent occurrences.
		_, size := utf8.DecodeRuneInString(haystack[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return false
}

func isBoundaryWordRune(r rune) bool {
	if r == '_' || unicode.IsDigit(r) {
		return true
	}
	if unicode.IsLetter(r) {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return false
		}
		return true
	}
	return false
}

func ptMetaFor(rt *prompt.PTRuntime, idx int, e model.LoreEntry) prompt.PTMeta {
	if rt != nil {
		return rt.MetaAt(idx)
	}
	return prompt.ParsePT(e.Title, e.Content)
}

func renderLoreEntryWithMacros(e model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), annotateUnrendered bool) string {
	return renderLoreEntryWithLocals(e, macros, render, nil, nil, annotateUnrendered)
}

func renderLoreEntryWithLocals(e model.LoreEntry, macros prompt.StaticMacros, render func(string) (string, error), ptRT *prompt.PTRuntime, locals map[string]any, annotateUnrendered bool) string {
	pt := prompt.ParsePT(e.Title, e.Content)
	var out string
	var isEJS bool
	if ptRT != nil {
		out, _, isEJS = prompt.PrepareLoreTemplateWithEngine(e, pt, ptRT.MacroEngine())
	} else {
		out, isEJS = prompt.PrepareLoreTemplate(e, pt, macros)
	}
	if !isEJS {
		return out
	}
	if len(locals) > 0 && ptRT != nil && ptRT.Renderer != nil {
		rendered, err := ptRT.Renderer.RenderNested(out, locals)
		if err != nil {
			slog.Warn("ejs render failed in lore", "title", e.Title, "entry_id", e.ID, "err", err)
			return ""
		}
		return rendered
	}
	if render == nil {
		if annotateUnrendered {
			return out + "\n\n（含模板，3c 前未渲染）"
		}
		return out
	}
	rendered, err := render(out)
	if err != nil {
		slog.Warn("ejs render failed in lore", "title", e.Title, "entry_id", e.ID, "err", err)
		return ""
	}
	return rendered
}

// CollectLoadedLoreIDs inspects ToolEvents across branch to find all lore_read entry IDs already in context.
func CollectLoadedLoreIDs(branch []model.Message) map[uint64]bool {
	loaded := make(map[uint64]bool)
	for _, m := range branch {
		if m.IsHidden || m.ToolEvents == "" {
			continue
		}
		var te llm.ToolEvents
		if err := json.Unmarshal([]byte(m.ToolEvents), &te); err != nil {
			continue
		}
		for _, step := range te.Steps {
			collectLoreIDsFromStep(step, loaded)
		}
	}
	return loaded
}

// inContextHintRe matches the lore_read reply for entries already in context (see tools.go).
var inContextHintRe = regexp.MustCompile(`#(\d+)「[^」]*」已在上文中`)

func collectLoreIDsFromStep(step llm.ToolStep, loaded map[uint64]bool) {
	if loaded == nil {
		return
	}
	// A lore_read whose result was only the "已在上文" hint (or an error) does not
	// put the entry's text into context; counting it would keep the entry out
	// after compaction drops the message that held the full text.
	notLoaded := make(map[uint64]bool)
	failed := make(map[string]bool)
	for _, r := range step.Results {
		if r.Name != "lore_read" {
			continue
		}
		if r.IsError {
			failed[r.CallID] = true
			continue
		}
		for _, m := range inContextHintRe.FindAllStringSubmatch(r.Output, -1) {
			if id, err := strconv.ParseUint(m[1], 10, 64); err == nil {
				notLoaded[id] = true
			}
		}
	}
	for _, call := range step.Calls {
		if call.Name != "lore_read" || (call.ID != "" && failed[call.ID]) {
			continue
		}
		var args struct {
			ID  uint64   `json:"id"`
			IDS []uint64 `json:"ids"`
		}
		if err := json.Unmarshal(call.Input, &args); err == nil {
			if args.ID > 0 && !notLoaded[args.ID] {
				loaded[args.ID] = true
			}
			for _, id := range args.IDS {
				if id > 0 && !notLoaded[id] {
					loaded[id] = true
				}
			}
		}
	}
}
