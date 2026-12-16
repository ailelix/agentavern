package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

var (
	reUpdateVarBlock = regexp.MustCompile(`(?is)<UpdateVariable>([\s\S]*?)</UpdateVariable>`)
	reJSONPatchBlock = regexp.MustCompile(`(?is)<JSONPatch>([\s\S]*?)</JSONPatch>`)
	reInitVarBlock   = regexp.MustCompile(`(?is)<initvar>([\s\S]*?)</initvar>`)
	reMVUCommand     = regexp.MustCompile(`(?s)^_\s*\.\s*(?:set|add|assign|remove|insert|delete|move|unset)\s*\(`)
	reSelfClosingTag = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9_:-]*)(?:\\s\*|\s*)\\?/>$`)
	rePairedTagEnds  = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9_:-]*)>[\s\S]*?<\\?/([A-Za-z][A-Za-z0-9_:-]*)>$`)
	reJSRegexLiteral = regexp.MustCompile(`(?s)^/(.*)/([a-zA-Z]*)$`)
)

type rawTavernHelper struct {
	Scripts []rawCardScript `json:"scripts"`
}

type rawCardScript struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Enabled *bool  `json:"enabled"`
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
	res.FooterWidget = detectFooterWidget(card, entries, regexes, len(signals) > 0)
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
	greetingBase := state.NewObject()
	if merged != nil {
		clean, s, err := state.FromMVU(merged)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("转换 MVU 状态失败: %v", err))
		} else {
			schema = s
			greetingBase = clean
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
	card.FirstMes, warn = extractGreetingOverrides(0, card.FirstMes, overrides, greetingBase, &schema)
	res.Warnings = append(res.Warnings, warn...)
	for i := range card.AltGreetings {
		card.AltGreetings[i], warn = extractGreetingOverrides(i+1, card.AltGreetings[i], overrides, greetingBase, &schema)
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
		out = append(out, model.CardScript{
			Name:    s.Name,
			Content: model.LongText(s.Content),
			Enabled: enabled,
			Buttons: ScriptButtons(rawObj),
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
			strings.Contains(txt, "<initvar>") ||
			strings.Contains(txt, "_.set(") ||
			strings.Contains(txt, "_.add(") ||
			strings.Contains(txt, "_.assign(") ||
			strings.Contains(txt, "_.remove(") ||
			strings.Contains(txt, "_.insert(") ||
			strings.Contains(txt, "_.delete(") ||
			strings.Contains(txt, "_.move(")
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

func cardContainsModelOutputText(card *st.Card, entries []model.LoreEntry, needle string) bool {
	texts := []string{
		card.Description,
		card.Personality,
		card.Scenario,
		card.MesExample,
		card.SystemPrompt,
		card.PostHistoryInstructions,
	}
	for _, text := range texts {
		if strings.Contains(text, needle) {
			return true
		}
	}
	for _, entry := range entries {
		if strings.Contains(entry.Title, needle) || strings.Contains(entry.Content, needle) {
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
		strings.Contains(content, "_.remove(") ||
		strings.Contains(content, "_.insert(") ||
		strings.Contains(content, "_.delete(") ||
		strings.Contains(content, "_.move(")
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

type greetingOverrideBuilder struct {
	idx      int
	data     *state.OrderedValue
	schema   state.Schema
	ops      []state.PatchOp
	warnings []string
}

func (b *greetingOverrideBuilder) warn(format string, args ...any) {
	b.warnings = append(b.warnings, fmt.Sprintf("开场白[%d]: %s", b.idx, fmt.Sprintf(format, args...)))
}

func (b *greetingOverrideBuilder) appendOne(op state.PatchOp) bool {
	b.ops = append(b.ops, op)
	data, schema, results := state.Apply(b.data, b.schema, []state.PatchOp{op})
	b.data, b.schema = data, schema
	return results[0].OK
}

func (b *greetingOverrideBuilder) addParsed(ops []state.PatchOp, warnings []string) {
	for _, warning := range warnings {
		b.warn("%s", warning)
	}
	for _, op := range ops {
		if op.Op != "move" {
			b.appendOne(op)
			continue
		}

		var to string
		if err := json.Unmarshal(op.Key, &to); err != nil {
			b.warn("无法解析 _.move 的目标路径: %v", err)
			continue
		}
		moved, _, err := state.GetAt(b.data, b.schema, op.Path)
		if err != nil {
			b.warn("无法转换 _.move(%q, %q): %v", op.Path, to, err)
			continue
		}
		raw, err := moved.MarshalJSON()
		if err != nil {
			b.warn("无法转换 _.move(%q, %q): %v", op.Path, to, err)
			continue
		}
		insert, err := makeInsertPatch(to, raw)
		if err != nil {
			b.warn("无法转换 _.move(%q, %q): %v", op.Path, to, err)
			continue
		}
		if b.appendOne(state.PatchOp{Op: "remove", Path: op.Path}) {
			b.appendOne(insert)
		}
	}
}

func (b *greetingOverrideBuilder) addInitVar(body string) error {
	raw, err := state.ParseMVUData(body)
	if err != nil {
		return err
	}
	clean, overrideSchema, err := state.FromMVU(raw)
	if err != nil {
		return err
	}
	if clean.Kind != state.KindObject || overrideSchema.Root == nil {
		return fmt.Errorf("initvar 根节点必须是对象")
	}

	var mergeValue func(path string, value *state.OrderedValue, valueNode *state.Node) error
	mergeValue = func(path string, value *state.OrderedValue, valueNode *state.Node) error {
		current, currentNode, err := state.GetAt(b.data, b.schema, path)
		if err == nil && value.Kind == state.KindObject && current.Kind == state.KindObject {
			// Mark all missing children before the first Apply clones the schema;
			// otherwise a later sibling would mutate a stale node pointer.
			if currentNode != nil {
				for _, field := range value.Fields {
					if _, exists := current.Get(field.Key); !exists {
						currentNode.Extensible = true
					}
				}
			}
			for _, field := range value.Fields {
				childNode := (*state.Node)(nil)
				if valueNode != nil && valueNode.Properties != nil {
					childNode = valueNode.Properties[field.Key]
				}
				if err := mergeValue(appendStatePath(path, field.Key), field.Value, childNode); err != nil {
					return err
				}
			}
			return nil
		}

		// Replacing a described value follows _.set: update the value, not its
		// description tuple. New described values retain their tuple verbatim.
		if currentNode != nil && currentNode.Described && valueNode != nil && valueNode.Described && value.Kind == state.KindArray && len(value.Array) == 2 {
			value = value.Array[0]
		}
		encoded, err := value.MarshalJSON()
		if err != nil {
			return err
		}
		b.appendOne(state.PatchOp{Op: "set", Path: path, Value: encoded})
		return nil
	}
	return mergeValue("", clean, overrideSchema.Root)
}

func extractGreetingOverrides(idx int, text string, overrides map[int][]state.PatchOp, initial *state.OrderedValue, schema *state.Schema) (string, []string) {
	builder := greetingOverrideBuilder{idx: idx, data: initial.Clone(), schema: schema.Clone()}
	if builder.data == nil {
		builder.data = state.NewObject()
	}
	if builder.schema.Root == nil {
		builder.schema = state.Infer(builder.data)
	}

	// Mask update blocks before looking for standalone initvar blocks so tag
	// text inside JS string literals is never mistaken for an initvar block.
	var updateBodies []string
	cleaned := reUpdateVarBlock.ReplaceAllStringFunc(text, func(block string) string {
		sub := reUpdateVarBlock.FindStringSubmatch(block)
		if len(sub) == 2 {
			updateBodies = append(updateBodies, sub[1])
		}
		return ""
	})
	cleaned = reInitVarBlock.ReplaceAllStringFunc(cleaned, func(block string) string {
		sub := reInitVarBlock.FindStringSubmatch(block)
		if len(sub) == 2 {
			if err := builder.addInitVar(sub[1]); err != nil {
				builder.warn("无法解析 <initvar>: %v", err)
			}
		}
		return ""
	})

	// All initvar overlays precede all update commands, including overlays
	// nested in an UpdateVariable block. This scan is JS-string/comment aware.
	for i, body := range updateBodies {
		updateBodies[i] = transformMVUBlocks(body, func(name, body string) (string, bool) {
			if name != "initvar" {
				return "", false
			}
			if err := builder.addInitVar(body); err != nil {
				builder.warn("无法解析 <initvar>: %v", err)
			}
			return "", true
		})
	}
	for _, body := range updateBodies {
		builder.addParsed(parseUpdateVarStatements(body))
	}

	// Accept a patch block without an UpdateVariable wrapper as well.
	cleaned = reJSONPatchBlock.ReplaceAllStringFunc(cleaned, func(block string) string {
		builder.addParsed(parseUpdateVarStatements(block))
		return ""
	})

	*schema = builder.schema
	if len(builder.ops) > 0 {
		overrides[idx] = builder.ops
	}
	if cleaned != text {
		cleaned = strings.TrimRight(cleaned, "\r\n \t")
	}
	return cleaned, builder.warnings
}

// transformMVUBlocks replaces recognized tags only outside JS strings and
// comments. Returning handled=false preserves the complete block verbatim.
func transformMVUBlocks(src string, transform func(name, body string) (replacement string, handled bool)) string {
	var out strings.Builder
	last := 0
	changed := false

	for i := 0; i < len(src); {
		switch src[i] {
		case '\'', '"', '`':
			quote := src[i]
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				if end := strings.IndexByte(src[i+2:], '\n'); end >= 0 {
					i += 2 + end
				} else {
					i = len(src)
				}
				continue
			}
			if i+1 < len(src) && src[i+1] == '*' {
				if end := strings.Index(src[i+2:], "*/"); end >= 0 {
					i += 2 + end + 2
				} else {
					i = len(src)
				}
				continue
			}
		case '<':
			if name, bodyStart, ok := mvuBlockStart(src, i); ok {
				if bodyEnd, blockEnd, ok := mvuBlockEnd(src, bodyStart, name); ok {
					replacement, handled := transform(name, src[bodyStart:bodyEnd])
					if handled {
						if !changed {
							out.Grow(len(src))
							changed = true
						}
						out.WriteString(src[last:i])
						out.WriteString(replacement)
						last = blockEnd
					}
					i = blockEnd
					continue
				}
			}
		}
		i++
	}

	if !changed {
		return src
	}
	out.WriteString(src[last:])
	return out.String()
}

func mvuBlockStart(src string, start int) (name string, bodyStart int, ok bool) {
	for _, candidate := range [...]string{"Analysis", "Thinking", "Think", "JSONPatch", "initvar"} {
		nameStart := start + 1
		nameEnd := nameStart + len(candidate)
		if nameEnd > len(src) || !strings.EqualFold(src[nameStart:nameEnd], candidate) {
			continue
		}
		if nameEnd < len(src) && src[nameEnd] != '>' && !mvuTagSpace(src[nameEnd]) {
			continue
		}
		end := strings.IndexByte(src[nameEnd:], '>')
		if end < 0 {
			return "", 0, false
		}
		return candidate, nameEnd + end + 1, true
	}
	return "", 0, false
}

func mvuBlockEnd(src string, bodyStart int, name string) (bodyEnd, blockEnd int, ok bool) {
	for search := bodyStart; search < len(src); {
		rel := strings.IndexByte(src[search:], '<')
		if rel < 0 {
			return 0, 0, false
		}
		start := search + rel
		closeName := start + 2
		nameEnd := closeName + len(name)
		if nameEnd <= len(src) && start+1 < len(src) && src[start+1] == '/' && strings.EqualFold(src[closeName:nameEnd], name) {
			end := nameEnd
			for end < len(src) && mvuTagSpace(src[end]) {
				end++
			}
			if end < len(src) && src[end] == '>' {
				return start, end + 1, true
			}
		}
		search = start + 1
	}
	return 0, 0, false
}

func mvuTagSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func parseUpdateVarStatements(body string) ([]state.PatchOp, []string) {
	var patchBodies []string
	body = transformMVUBlocks(body, func(name, body string) (string, bool) {
		switch name {
		case "Analysis", "Think", "Thinking":
			return "", true
		case "JSONPatch":
			patchBodies = append(patchBodies, body)
			return fmt.Sprintf("\n__agentavern_json_patch_%d__\n", len(patchBodies)-1), true
		default:
			return "", false
		}
	})

	stmts := splitJSStatements(body)
	var ops []state.PatchOp
	var warnings []string
	for _, stmt := range stmts {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if strings.HasPrefix(stmt, "__agentavern_json_patch_") && strings.HasSuffix(stmt, "__") {
			indexText := strings.TrimSuffix(strings.TrimPrefix(stmt, "__agentavern_json_patch_"), "__")
			index, err := strconv.Atoi(indexText)
			if err == nil && index >= 0 && index < len(patchBodies) {
				patchOps, err := parseJSONPatch(patchBodies[index])
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("无法解析 <JSONPatch>: %v", err))
				} else {
					ops = append(ops, patchOps...)
				}
				continue
			}
		}

		op, err := parseOneMVUCall(stmt)
		if err != nil {
			if reMVUCommand.MatchString(stmt) {
				warnings = append(warnings, fmt.Sprintf("无法解析语句 %q: %v", stmt, err))
			}
			continue
		}
		ops = append(ops, op)
	}
	return ops, warnings
}

func parseJSONPatch(body string) ([]state.PatchOp, error) {
	var rawOps []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		From  string          `json:"from"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(body), &rawOps); err != nil {
		return nil, err
	}

	ops := make([]state.PatchOp, 0, len(rawOps))
	for i, raw := range rawOps {
		path, segments, err := parseJSONPointer(raw.Path)
		if err != nil {
			return nil, fmt.Errorf("第 %d 项 path: %w", i+1, err)
		}
		requireValue := func() error {
			if len(raw.Value) == 0 {
				return fmt.Errorf("第 %d 项 %q 缺少 value", i+1, raw.Op)
			}
			return nil
		}

		switch raw.Op {
		case "replace":
			if err := requireValue(); err != nil {
				return nil, err
			}
			ops = append(ops, state.PatchOp{Op: "set", Path: path, Value: raw.Value})
		case "delta":
			if err := requireValue(); err != nil {
				return nil, err
			}
			ops = append(ops, state.PatchOp{Op: "add", Path: path, Value: raw.Value})
		case "add", "insert":
			if err := requireValue(); err != nil {
				return nil, err
			}
			op, err := insertPatchFromSegments(segments, raw.Value)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项: %w", i+1, err)
			}
			ops = append(ops, op)
		case "remove":
			ops = append(ops, state.PatchOp{Op: "remove", Path: path})
		case "move":
			from, _, err := parseJSONPointer(raw.From)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项 from: %w", i+1, err)
			}
			encodedTo, _ := json.Marshal(path)
			ops = append(ops, state.PatchOp{Op: "move", Path: from, Key: encodedTo})
		default:
			return nil, fmt.Errorf("第 %d 项不支持操作 %q", i+1, raw.Op)
		}
	}
	return ops, nil
}

func parseJSONPointer(path string) (string, []string, error) {
	if path == "" {
		return "", nil, nil
	}
	if !strings.HasPrefix(path, "/") {
		return "", nil, fmt.Errorf("JSON Pointer %q 必须为空或以 / 开头", path)
	}
	segments := strings.Split(path[1:], "/")
	for i, segment := range segments {
		segments[i] = strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
	}
	return statePathFromSegments(segments), segments, nil
}

func statePathFromSegments(segments []string) string {
	var path strings.Builder
	for _, segment := range segments {
		path.WriteByte('[')
		path.WriteString(strconv.Quote(segment))
		path.WriteByte(']')
	}
	return path.String()
}

func appendStatePath(path, key string) string {
	return path + "[" + strconv.Quote(key) + "]"
}

func insertPatchFromSegments(segments []string, value json.RawMessage) (state.PatchOp, error) {
	if len(segments) == 0 {
		return state.PatchOp{}, fmt.Errorf("add/insert 不支持根路径")
	}
	parent := statePathFromSegments(segments[:len(segments)-1])
	if segments[len(segments)-1] == "-" {
		return state.PatchOp{Op: "assign", Path: parent, Value: value}, nil
	}
	key, err := pointerKeyJSON(segments[len(segments)-1])
	if err != nil {
		return state.PatchOp{}, err
	}
	return state.PatchOp{Op: "assign", Path: parent, Key: key, Value: value}, nil
}

func pointerKeyJSON(key string) (json.RawMessage, error) {
	if key != "-" && key != "" {
		if index, err := strconv.Atoi(key); err == nil && strconv.Itoa(index) == key {
			return json.RawMessage(key), nil
		}
	}
	return json.Marshal(key)
}

func makeInsertPatch(path string, value json.RawMessage) (state.PatchOp, error) {
	parent, key, err := splitMVUPath(path)
	if err != nil {
		return state.PatchOp{}, err
	}
	if string(key) == `"-"` {
		key = nil
	}
	return state.PatchOp{Op: "assign", Path: parent, Key: key, Value: value}, nil
}

func splitMVUPath(path string) (string, json.RawMessage, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil, fmt.Errorf("目标路径不能为空")
	}
	if strings.HasSuffix(path, "]") {
		open := strings.LastIndex(path, "[")
		if open < 0 {
			return "", nil, fmt.Errorf("目标路径 %q 缺少 '['", path)
		}
		key, err := argToRawJSON(path[open+1 : len(path)-1])
		if err != nil {
			return "", nil, err
		}
		return path[:open], key, nil
	}
	if dot := strings.LastIndex(path, "."); dot >= 0 {
		key, _ := json.Marshal(path[dot+1:])
		return path[:dot], key, nil
	}
	key, _ := json.Marshal(path)
	return "", key, nil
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
	for _, candidate := range []string{"set", "add", "assign", "remove", "insert", "delete", "move"} {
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

	case "assign", "insert":
		op.Op = "assign"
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
			return state.PatchOp{}, fmt.Errorf("_.%s expects 2 or 3 args, got %d", opName, len(args))
		}

	case "remove", "delete":
		op.Op = "remove"
		if len(args) > 2 {
			return state.PatchOp{}, fmt.Errorf("_.%s expects 1 or 2 args, got %d", opName, len(args))
		}
		if len(args) == 2 {
			keyRaw, err := argToRawJSON(args[1])
			if err != nil {
				return state.PatchOp{}, err
			}
			op.Key = keyRaw
		}

	case "move":
		if len(args) != 2 {
			return state.PatchOp{}, fmt.Errorf("_.move expects 2 args, got %d", len(args))
		}
		to, err := state.ParseLoose(args[1])
		if err != nil || to.Kind != state.KindString {
			return state.PatchOp{}, fmt.Errorf("invalid destination path argument %q", args[1])
		}
		op.Key, _ = json.Marshal(to.Str)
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

const standardFooterWidget = "<StatusPlaceHolderImpl/>"

// detectFooterWidget finds the per-floor widget tag: a display regex on AI output whose find is a
// literal tag. MVU appends <StatusPlaceHolderImpl/> to AI floors itself, so on MVU cards that tag
// needs no mention in the card; any other tag must appear where the model is told to output it
// (not only in greetings, which are one-off UI).
func detectFooterWidget(card *st.Card, entries []model.LoreEntry, regexes []model.RegexScript, isMVU bool) string {
	var fallback string
	for _, r := range regexes {
		if r.Disabled || r.PromptOnly || !slices.Contains(r.Placement, 2) {
			continue
		}
		tag := extractLiteralTagFromRegex(r.FindRegex)
		if tag == "" {
			continue
		}
		if isMVU && tag == standardFooterWidget {
			return tag
		}
		if fallback == "" && cardContainsModelOutputText(card, entries, tag) {
			fallback = tag
		}
	}
	return fallback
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

// ScriptButtons returns a 酒馆助手 script's buttons as a JSON array (never nil). Current
// scripts keep them under `button: {enabled, buttons}`, where enabled=false hides them all;
// older ones have a top-level `buttons` array.
func ScriptButtons(rawScript json.RawMessage) json.RawMessage {
	var s struct {
		Button *struct {
			Enabled *bool           `json:"enabled"`
			Buttons json.RawMessage `json:"buttons"`
		} `json:"button"`
		Buttons json.RawMessage `json:"buttons"`
	}
	empty := json.RawMessage("[]")
	if err := json.Unmarshal(rawScript, &s); err != nil {
		return empty
	}
	list := s.Buttons
	if s.Button != nil {
		if s.Button.Enabled != nil && !*s.Button.Enabled {
			return empty
		}
		list = s.Button.Buttons
	}
	if trimmed := bytes.TrimSpace(list); len(trimmed) > 0 && trimmed[0] == '[' {
		return trimmed
	}
	return empty
}

// ExtractScripts returns the 酒馆助手 scripts stored in a card's or preset's `extensions`
// (`tavern_helper.scripts`, or the legacy `TavernHelper_scripts` array).
func ExtractScripts(exts map[string]json.RawMessage) []model.CardScript {
	return extractCardScripts(exts)
}
