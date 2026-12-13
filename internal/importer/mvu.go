package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

var (
	reUpdateVarBlock = regexp.MustCompile(`(?is)<UpdateVariable>([\s\S]*?)</UpdateVariable>`)
	reSelfClosingTag = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9_:-]*)(?:\\s\*|\s*)\\?/>$`)
	rePairedTagEnds  = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9_:-]*)>[\s\S]*?<\\?/([A-Za-z][A-Za-z0-9_:-]*)>$`)
	reJSRegexLiteral = regexp.MustCompile(`(?s)^/(.*)/([a-zA-Z]*)$`)
)

type rawTavernHelper struct {
	Scripts []rawCardScript `json:"scripts"`
}

type rawCardScript struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Content string          `json:"content"`
	Enabled *bool           `json:"enabled"`
	Buttons json.RawMessage `json:"buttons"`
}

// mvuResult holds all MVU-related outputs extracted from a card.
type mvuResult struct {
	CardScripts   []model.CardScript
	StateTemplate *model.StateTemplate
	FooterWidget  string
	MVUReport     *model.MVUReport
	Warnings      []string
}

func processCardMVU(card *st.Card, entries []model.LoreEntry, regexes []model.RegexScript) mvuResult {
	var res mvuResult
	res.CardScripts = extractCardScripts(card.Extensions)

	signals := detectMVUSignals(card, entries, res.CardScripts)
	res.FooterWidget = detectFooterWidget(card, entries, regexes)

	if len(signals) == 0 {
		return res
	}

	report := &model.MVUReport{
		Signals: signals,
	}

	var hasZod bool
	for i := range res.CardScripts {
		sc := &res.CardScripts[i]
		content := string(sc.Content)
		// A schema script registers a zod schema; authors often chain across
		// lines (`z\n  .object(`), so don't require a literal "z.object". Check
		// this first: such scripts import from URLs like ".../mvu_zod.js".
		if strings.Contains(content, "registerMvuSchema") || strings.Contains(content, "registerVariableSchema") {
			sc.IsMVUZod = true
			hasZod = true
			report.ZodScripts = append(report.ZodScripts, sc.Name)
			continue
		}
		// Only the MVU bundle itself is replaced by our Mvu object. Scripts that
		// merely use Mvu (e.g. Mvu.getMvuData) are ordinary card scripts and run.
		if strings.Contains(content, "MagVarUpdate") {
			sc.IsMVUBundle = true
			report.BundleScripts = append(report.BundleScripts, sc.Name)
		}
	}

	// Step 1: Parse and merge all [InitVar] lore entries (enabled or disabled).
	var merged *state.OrderedValue
	for i := range entries {
		if !strings.Contains(strings.ToLower(entries[i].Title), "[initvar]") {
			continue
		}
		entries[i].MVURole = "initvar"
		entries[i].Enabled = false
		report.InitVarEntries = append(report.InitVarEntries, entries[i].Title)

		parsed, err := state.ParseMVUData(entries[i].Content)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("解析 [InitVar] 条目 %q 失败: %v", entries[i].Title, err))
			continue
		}
		merged = state.MergeOrdered(merged, parsed)
	}

	var schema state.Schema
	var initialJSON string
	if merged != nil {
		clean, s, err := state.FromMVU(merged)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("转换 MVU 状态失败: %v", err))
		} else {
			schema = s
			b, err := json.Marshal(clean)
			if err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("序列化 MVU 初始数据失败: %v", err))
			} else {
				initialJSON = string(b)
			}
		}
	}

	if hasZod {
		res.Warnings = append(res.Warnings, "zod schema 会在导入后由浏览器解析；在此之前状态字段只有推断出的类型")
		if schema.Root == nil {
			schema = state.Schema{Root: &state.Node{Type: "object"}}
			initialJSON = "{}"
		}
	}

	// Step 2: Classify rule and output_format lore entries.
	schemaKeys := collectSchemaPaths(schema.Root)
	for i := range entries {
		if entries[i].MVURole == "initvar" {
			continue
		}
		content := entries[i].Content
		isOutputFmt := looksLikeOutputFormat(content)
		isRule := looksLikeRule(entries[i].Title, content, schemaKeys)

		switch {
		case isOutputFmt && isRule:
			entries[i].MVURole = "output_format"
			entries[i].Enabled = false
			report.OutputFormatEntries = append(report.OutputFormatEntries, entries[i].Title)
			res.Warnings = append(res.Warnings, fmt.Sprintf("条目 %q 同时包含更新规则与输出格式要求，已归类为 output_format 并禁用", entries[i].Title))
		case isOutputFmt:
			entries[i].MVURole = "output_format"
			entries[i].Enabled = false
			report.OutputFormatEntries = append(report.OutputFormatEntries, entries[i].Title)
		case isRule:
			entries[i].MVURole = "rule"
			entries[i].Enabled = false
			report.RuleEntries = append(report.RuleEntries, entries[i].Title)
			if schema.Root != nil {
				appendNodeRule(schema.Root, content)
				applyRuleToMatchingNodes(schema.Root, "", content)
			}
		}
	}

	// Step 3: Extract greeting <UpdateVariable> blocks into GreetingOverrides and strip them.
	overrides := make(map[int][]state.PatchOp)
	var warn []string
	card.FirstMes, warn = extractGreetingOverrides(0, card.FirstMes, overrides)
	res.Warnings = append(res.Warnings, warn...)
	for i := range card.AltGreetings {
		card.AltGreetings[i], warn = extractGreetingOverrides(i+1, card.AltGreetings[i], overrides)
		res.Warnings = append(res.Warnings, warn...)
	}

	if schema.Root != nil || len(overrides) > 0 {
		if schema.Root == nil {
			schema = state.Schema{Root: &state.Node{Type: "object"}}
		}
		if initialJSON == "" {
			initialJSON = "{}"
		}
		res.StateTemplate = &model.StateTemplate{
			Schema:            schema,
			Initial:           model.LongText(initialJSON),
			GreetingOverrides: overrides,
		}
	}

	res.MVUReport = report
	return res
}

func extractCardScripts(exts map[string]json.RawMessage) []model.CardScript {
	if len(exts) == 0 {
		return nil
	}
	var rawScripts []json.RawMessage

	if rawTH, ok := exts["tavern_helper"]; ok && len(bytes.TrimSpace(rawTH)) > 0 {
		var th struct {
			Scripts []json.RawMessage `json:"scripts"`
		}
		if err := json.Unmarshal(rawTH, &th); err == nil {
			rawScripts = append(rawScripts, th.Scripts...)
		}
	}
	if rawLegacy, ok := exts["TavernHelper_scripts"]; ok && len(bytes.TrimSpace(rawLegacy)) > 0 {
		var arr []json.RawMessage
		if err := json.Unmarshal(rawLegacy, &arr); err == nil {
			rawScripts = append(rawScripts, arr...)
		}
	}

	if len(rawScripts) == 0 {
		return nil
	}

	out := make([]model.CardScript, 0, len(rawScripts))
	for _, rawObj := range rawScripts {
		var s rawCardScript
		if err := json.Unmarshal(rawObj, &s); err != nil {
			continue
		}
		enabled := true
		if s.Enabled != nil {
			enabled = *s.Enabled
		}
		var buttons json.RawMessage
		if trimmed := bytes.TrimSpace(s.Buttons); len(trimmed) > 0 && string(trimmed) != "null" {
			buttons = trimmed
		}
		out = append(out, model.CardScript{
			Name:    s.Name,
			Content: model.LongText(s.Content),
			Enabled: enabled,
			Buttons: buttons,
			Raw:     bytes.TrimSpace(rawObj),
		})
	}
	return out
}

func detectMVUSignals(card *st.Card, entries []model.LoreEntry, scripts []model.CardScript) []string {
	var signals []string
	seen := make(map[string]bool)
	addSignal := func(s string) {
		if !seen[s] {
			seen[s] = true
			signals = append(signals, s)
		}
	}

	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Title), "[initvar]") {
			addSignal("lore_initvar_title")
			break
		}
	}

	checkUpdateText := func(txt string) bool {
		return strings.Contains(txt, "<UpdateVariable>") ||
			strings.Contains(txt, "<JSONPatch>") ||
			strings.Contains(txt, "_.set(") ||
			strings.Contains(txt, "_.add(") ||
			strings.Contains(txt, "_.assign(") ||
			strings.Contains(txt, "_.remove(")
	}
	if checkUpdateText(card.FirstMes) {
		addSignal("update_variable_syntax")
	} else {
		for _, g := range card.AltGreetings {
			if checkUpdateText(g) {
				addSignal("update_variable_syntax")
				break
			}
		}
		if !seen["update_variable_syntax"] {
			for _, e := range entries {
				if checkUpdateText(e.Content) {
					addSignal("update_variable_syntax")
					break
				}
			}
		}
	}

	if cardContainsText(card, entries, "stat_data") {
		addSignal("stat_data_reference")
	}

	for _, sc := range scripts {
		c := string(sc.Content)
		lower := strings.ToLower(c)
		if strings.Contains(c, "MagicalAstrogy/MagVarUpdate") ||
			strings.Contains(c, "MagVarUpdate") ||
			strings.Contains(lower, "mvu") ||
			strings.Contains(c, "registerMvuSchema") ||
			strings.Contains(c, "Mvu.") {
			addSignal("mvu_script_reference")
			break
		}
	}

	return signals
}

func cardContainsText(card *st.Card, entries []model.LoreEntry, needle string) bool {
	texts := []string{
		card.Description,
		card.Personality,
		card.Scenario,
		card.FirstMes,
		card.MesExample,
		card.SystemPrompt,
		card.PostHistoryInstructions,
	}
	texts = append(texts, card.AltGreetings...)
	for _, t := range texts {
		if strings.Contains(t, needle) {
			return true
		}
	}
	for _, e := range entries {
		if strings.Contains(e.Title, needle) || strings.Contains(e.Content, needle) {
			return true
		}
	}
	return false
}

func looksLikeOutputFormat(content string) bool {
	return strings.Contains(content, "<UpdateVariable>") ||
		strings.Contains(content, "<JSONPatch>") ||
		strings.Contains(content, "_.set(") ||
		strings.Contains(content, "_.add(") ||
		strings.Contains(content, "_.assign(") ||
		strings.Contains(content, "_.remove(")
}

// looksLikeRule is deliberately conservative: a rule entry gets disabled, so a
// false positive silently removes world-building or persona text from the
// prompt. Persona/world entries routinely mention character names and words
// like 变化/范围, so require an explicit rule-ish title, skip EJS templates
// (they read variables to adapt prose), and only accept dotted state paths.
func looksLikeRule(title, content string, schemaPaths []string) bool {
	if strings.Contains(content, "<%") {
		return false
	}
	lowerTitle := strings.ToLower(title)
	titleMarked := false
	for _, w := range []string{"mvu", "变量", "规则", "update", "rule"} {
		if strings.Contains(lowerTitle, w) {
			titleMarked = true
			break
		}
	}
	if !titleMarked {
		return false
	}
	hasRuleWord := false
	for _, w := range []string{"更新", "变化", "规则", "范围", "每次", "增减", "上限", "下限"} {
		if strings.Contains(content, w) {
			hasRuleWord = true
			break
		}
	}
	if !hasRuleWord {
		return false
	}
	if strings.Contains(content, "stat_data") {
		return true
	}
	for _, p := range schemaPaths {
		if strings.Contains(p, ".") && strings.Contains(content, p) {
			return true
		}
	}
	// A rule-titled entry with rule words but no explicit path (e.g. "好感度每次互动变化 -5~+8")
	// is still a rule entry when it names a top-level state key.
	for _, p := range schemaPaths {
		if p != "" && !strings.Contains(p, ".") && strings.Contains(content, p) {
			return true
		}
	}
	return false
}

func collectSchemaPaths(n *state.Node) []string {
	if n == nil || n.Type != "object" {
		return nil
	}
	var out []string
	var walk func(prefix string, cur *state.Node)
	walk = func(prefix string, cur *state.Node) {
		if cur == nil || cur.Type != "object" {
			return
		}
		for _, k := range cur.Order {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			out = append(out, k, full)
			walk(full, cur.Properties[k])
		}
	}
	walk("", n)
	return out
}

func appendNodeRule(n *state.Node, rule string) {
	if n.Rule == "" {
		n.Rule = rule
	} else {
		n.Rule += "\n\n" + rule
	}
}

func applyRuleToMatchingNodes(n *state.Node, prefix string, content string) {
	if n == nil || n.Type != "object" {
		return
	}
	lines := strings.Split(content, "\n")
	for _, k := range n.Order {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		child := n.Properties[k]
		if child == nil {
			continue
		}
		// Match per line first for finer granularity; fallback to whole block if key appears.
		var matchedLines []string
		for _, line := range lines {
			if strings.Contains(line, full) || strings.Contains(line, k) {
				matchedLines = append(matchedLines, strings.TrimSpace(line))
			}
		}
		if len(matchedLines) > 0 {
			appendNodeRule(child, strings.Join(matchedLines, "\n"))
		}
		applyRuleToMatchingNodes(child, full, content)
	}
}

func extractGreetingOverrides(idx int, text string, overrides map[int][]state.PatchOp) (string, []string) {
	var warnings []string
	var ops []state.PatchOp

	cleaned := reUpdateVarBlock.ReplaceAllStringFunc(text, func(block string) string {
		sub := reUpdateVarBlock.FindStringSubmatch(block)
		if len(sub) != 2 {
			return ""
		}
		blockOps, blockWarns := parseUpdateVarStatements(sub[1])
		ops = append(ops, blockOps...)
		for _, w := range blockWarns {
			warnings = append(warnings, fmt.Sprintf("开场白[%d]: %s", idx, w))
		}
		return ""
	})

	if len(ops) > 0 {
		overrides[idx] = ops
	}
	if cleaned != text {
		cleaned = strings.TrimRight(cleaned, "\r\n \t")
	}
	return cleaned, warnings
}

func parseUpdateVarStatements(body string) ([]state.PatchOp, []string) {
	stmts := splitJSStatements(body)
	var ops []state.PatchOp
	var warnings []string

	for _, stmt := range stmts {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		op, err := parseOneMVUCall(stmt)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("无法解析语句 %q: %v", stmt, err))
			continue
		}
		ops = append(ops, op)
	}
	return ops, warnings
}

func splitJSStatements(src string) []string {
	var stmts []string
	var cur strings.Builder
	depth := 0
	var quote byte
	escaped := false

	for i := 0; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			cur.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}

		if c == '\'' || c == '"' || c == '`' {
			quote = c
			cur.WriteByte(c)
			continue
		}

		// Strip // and /* */ comments outside strings.
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if depth == 0 && strings.TrimSpace(cur.String()) != "" {
					stmts = append(stmts, cur.String())
					cur.Reset()
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				i++ // skip '/'
				continue
			}
		}

		switch c {
		case '(', '[', '{':
			depth++
			cur.WriteByte(c)
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case ';', '\n', '\r':
			if depth == 0 {
				if s := strings.TrimSpace(cur.String()); s != "" {
					stmts = append(stmts, s)
				}
				cur.Reset()
			} else {
				cur.WriteByte(c)
			}
		default:
			cur.WriteByte(c)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

func parseOneMVUCall(stmt string) (state.PatchOp, error) {
	var opName string
	for _, candidate := range []string{"set", "add", "assign", "remove"} {
		prefix := "_." + candidate + "("
		if strings.HasPrefix(stmt, prefix) && strings.HasSuffix(stmt, ")") {
			opName = candidate
			stmt = stmt[len(prefix) : len(stmt)-1]
			break
		}
	}
	if opName == "" {
		return state.PatchOp{}, fmt.Errorf("unsupported MVU call")
	}

	args := splitCallArgs(stmt)
	if len(args) == 0 {
		return state.PatchOp{}, fmt.Errorf("missing path argument")
	}
	pathVal, err := state.ParseLoose(args[0])
	if err != nil || pathVal.Kind != state.KindString {
		return state.PatchOp{}, fmt.Errorf("invalid path argument %q", args[0])
	}

	op := state.PatchOp{
		Op:   opName,
		Path: pathVal.Str,
	}

	switch opName {
	case "set":
		// _.set(path, oldVal, newVal) or _.set(path, newVal)
		var valArg string
		switch len(args) {
		case 2:
			valArg = args[1]
		case 3:
			valArg = args[2]
		default:
			return state.PatchOp{}, fmt.Errorf("_.set expects 2 or 3 args, got %d", len(args))
		}
		raw, err := argToRawJSON(valArg)
		if err != nil {
			return state.PatchOp{}, err
		}
		op.Value = raw

	case "add":
		if len(args) != 2 {
			return state.PatchOp{}, fmt.Errorf("_.add expects 2 args, got %d", len(args))
		}
		raw, err := argToRawJSON(args[1])
		if err != nil {
			return state.PatchOp{}, err
		}
		op.Value = raw

	case "assign":
		switch len(args) {
		case 2:
			raw, err := argToRawJSON(args[1])
			if err != nil {
				return state.PatchOp{}, err
			}
			op.Value = raw
		case 3:
			keyRaw, err := argToRawJSON(args[1])
			if err != nil {
				return state.PatchOp{}, err
			}
			valRaw, err := argToRawJSON(args[2])
			if err != nil {
				return state.PatchOp{}, err
			}
			op.Key = keyRaw
			op.Value = valRaw
		default:
			return state.PatchOp{}, fmt.Errorf("_.assign expects 2 or 3 args, got %d", len(args))
		}

	case "remove":
		if len(args) >= 2 {
			keyRaw, err := argToRawJSON(args[1])
			if err != nil {
				return state.PatchOp{}, err
			}
			op.Key = keyRaw
		}
	}
	return op, nil
}

func splitCallArgs(src string) []string {
	var args []string
	var cur strings.Builder
	depth := 0
	var quote byte
	escaped := false

	for i := 0; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			cur.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '(', '[', '{':
			depth++
			cur.WriteByte(c)
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(cur.String()))
				cur.Reset()
			} else {
				cur.WriteByte(c)
			}
		default:
			cur.WriteByte(c)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		args = append(args, s)
	}
	return args
}

func argToRawJSON(arg string) (json.RawMessage, error) {
	v, err := state.ParseLoose(arg)
	if err != nil {
		return nil, fmt.Errorf("parse arg %q: %w", arg, err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func detectFooterWidget(card *st.Card, entries []model.LoreEntry, regexes []model.RegexScript) string {
	for _, r := range regexes {
		if r.Disabled || !r.DisplayOnly || !slices.Contains(r.Placement, 2) {
			continue
		}
		tag := extractLiteralTagFromRegex(r.FindRegex)
		if tag == "" {
			continue
		}
		if cardContainsText(card, entries, tag) {
			return tag
		}
	}
	return ""
}

func extractLiteralTagFromRegex(findRegex string) string {
	pattern := strings.TrimSpace(findRegex)
	if m := reJSRegexLiteral.FindStringSubmatch(pattern); len(m) == 3 {
		pattern = m[1]
	}
	pattern = strings.ReplaceAll(pattern, `\/`, `/`)

	if m := reSelfClosingTag.FindStringSubmatch(pattern); len(m) == 2 {
		return "<" + m[1] + "/>"
	}
	if m := rePairedTagEnds.FindStringSubmatch(pattern); len(m) == 3 && m[1] == m[2] {
		return "<" + m[1] + "></" + m[1] + ">"
	}
	return ""
}

// ExtractScripts returns the 酒馆助手 scripts stored in a card's or preset's `extensions`
// (`tavern_helper.scripts`, or the legacy `TavernHelper_scripts` array).
func ExtractScripts(exts map[string]json.RawMessage) []model.CardScript {
	return extractCardScripts(exts)
}
