package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ailelix/AgenTavern/internal/era"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

var (
	reERABundle         = regexp.MustCompile(`(?i)ERA-Heron|ERA变量框架|ERA-EfficientRollbackArchitecture|Bailuci/ERA|RockingSisyphus/ERA`)
	reERAGreetingInsert = regexp.MustCompile(`(?i)<VariableInsert(?:\s|>|/)`)
	reERALoreMacro      = regexp.MustCompile(`(?i)\{\{\s*era(-withmeta)?\s*:`)
	reERACmdMention     = regexp.MustCompile(`(?i)VariableInsert|VariableEdit|VariableDelete|VariablePatch|VariableThink`)
	reERAOutputReq      = regexp.MustCompile(`输出|格式|必须|指令块|生成`)
	reERACmdStrip       = []*regexp.Regexp{
		regexp.MustCompile(`(?is)<VariableInsert(?:\s[^>]*)?>[\s\S]*?</VariableInsert>`),
		regexp.MustCompile(`(?is)<VariableEdit(?:\s[^>]*)?>[\s\S]*?</VariableEdit>`),
		regexp.MustCompile(`(?is)<VariableDelete(?:\s[^>]*)?>[\s\S]*?</VariableDelete>`),
		regexp.MustCompile(`(?is)<VariablePatch(?:\s[^>]*)?>[\s\S]*?</VariablePatch>`),
		regexp.MustCompile(`(?is)<VariableThink(?:\s[^>]*)?>[\s\S]*?</VariableThink>`),
		regexp.MustCompile(`(?is)<era_data(?:\s[^>]*)?>[\s\S]*?</era_data>`),
	}
)

// eraResult holds all ERA-related outputs extracted from a card.
type eraResult struct {
	CardScripts   []model.CardScript
	StateTemplate *model.StateTemplate
	FooterWidget  string
	ERAReport     *model.ERAReport
	Warnings      []string
}

func detectERASignals(card *st.Card, entries []model.LoreEntry, scripts []model.CardScript) []string {
	var signals []string
	seen := make(map[string]bool)
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			signals = append(signals, s)
		}
	}

	for _, sc := range scripts {
		if reERABundle.MatchString(sc.Name) || reERABundle.MatchString(string(sc.Content)) {
			add("era_bundle_script")
			break
		}
	}
	if reERAGreetingInsert.MatchString(card.FirstMes) {
		add("greeting_variable_insert")
	} else {
		for _, g := range card.AltGreetings {
			if reERAGreetingInsert.MatchString(g) {
				add("greeting_variable_insert")
				break
			}
		}
	}
	for _, e := range entries {
		if reERALoreMacro.MatchString(e.Content) {
			add("lore_era_macro")
			break
		}
	}
	return signals
}

func processCardERA(card *st.Card, entries []model.LoreEntry, scripts []model.CardScript, regexes []model.RegexScript) eraResult {
	res := eraResult{
		CardScripts: slices.Clone(scripts),
	}
	signals := detectERASignals(card, entries, res.CardScripts)
	if len(signals) == 0 {
		return res
	}

	report := &model.ERAReport{
		Signals: signals,
	}
	unsupportedSeen := make(map[string]bool)
	addUnsupported := func(s string) {
		if !unsupportedSeen[s] {
			unsupportedSeen[s] = true
			report.Unsupported = append(report.Unsupported, s)
		}
	}

	for i := range res.CardScripts {
		sc := &res.CardScripts[i]
		if reERABundle.MatchString(sc.Name) || reERABundle.MatchString(string(sc.Content)) {
			sc.IsERABundle = true
			report.BundleScripts = append(report.BundleScripts, sc.Name)
		}
	}

	// Build initial state from <VariableInsert> blocks in first_mes.
	initData := state.NewObject()
	initSchema := state.Schema{Root: &state.Node{Type: "object", Extensible: true}}
	if cmds, issues := era.ParseCommands(card.FirstMes); len(cmds) > 0 || len(issues) > 0 {
		var inserts []era.Command
		for _, c := range cmds {
			if c.Kind == "insert" {
				inserts = append(inserts, c)
			}
		}
		for _, iss := range issues {
			res.Warnings = append(res.Warnings, fmt.Sprintf("开场白 ERA 指令解析问题: %s", iss.Reason))
		}
		if len(inserts) > 0 {
			var applyIssues []era.Issue
			initData, initSchema, _, applyIssues = era.Apply(initData, initSchema, inserts)
			for _, iss := range applyIssues {
				res.Warnings = append(res.Warnings, fmt.Sprintf("开场白 ERA 初始化问题(%s): %s", iss.Path, iss.Reason))
			}
		}
	}

	// Build GreetingOverrides[i+1] for alternate greetings from empty objects.
	overrides := make(map[int][]state.PatchOp)
	for i, g := range card.AltGreetings {
		cmds, _ := era.ParseCommands(g)
		var inserts []era.Command
		for _, c := range cmds {
			if c.Kind == "insert" {
				inserts = append(inserts, c)
			}
		}
		if len(inserts) == 0 {
			continue
		}
		altData, _, _, _ := era.Apply(state.NewObject(), state.Schema{Root: &state.Node{Type: "object", Extensible: true}}, inserts)
		ops := diffTopLevelOps(initData, altData)
		if len(ops) > 0 {
			overrides[i+1] = ops
		}
	}

	// Scan unsupported features before stripping commands from greetings.
	scanUnsupported := func(text string) {
		if strings.Contains(text, "$expr") {
			addUnsupported("$expr")
		}
		if strings.Contains(text, "<EraFCall") {
			addUnsupported("<EraFCall>")
		}
		if strings.Contains(text, "registerSchema") {
			addUnsupported("registerSchema")
		}
		if strings.Contains(text, "onBeforeApply") {
			addUnsupported("onBeforeApply")
		}
		if strings.Contains(text, "registerTool") {
			addUnsupported("registerTool")
		}
	}
	for _, s := range []string{card.Description, card.Personality, card.Scenario, card.FirstMes, card.MesExample, card.SystemPrompt, card.PostHistoryInstructions, card.CreatorNotes} {
		scanUnsupported(s)
	}
	for _, g := range card.AltGreetings {
		scanUnsupported(g)
	}
	for _, e := range entries {
		scanUnsupported(e.Title + "\n" + e.Content)
	}
	for _, sc := range res.CardScripts {
		scanUnsupported(sc.Name + "\n" + string(sc.Content))
	}

	// Strip ERA command blocks / <VariableThink> / <era_data> from greetings.
	card.FirstMes = stripERABlocks(card.FirstMes)
	for i := range card.AltGreetings {
		card.AltGreetings[i] = stripERABlocks(card.AltGreetings[i])
	}

	// Categorize lorebook entries.
	for i := range entries {
		titleLower := strings.ToLower(entries[i].Title)
		if strings.Contains(titleLower, "[era_update]") {
			entries[i].Enabled = false
			report.DisabledEntries = append(report.DisabledEntries, entries[i].Title)
			addUnsupported("分步更新")
			continue
		}
		if strings.Contains(titleLower, "[era_plan]") {
			entries[i].Enabled = false
			report.DisabledEntries = append(report.DisabledEntries, entries[i].Title)
			addUnsupported("正文前规划")
			continue
		}
		if reERACmdMention.MatchString(entries[i].Content) && reERAOutputReq.MatchString(entries[i].Content) {
			entries[i].Enabled = false
			report.OutputFormatEntries = append(report.OutputFormatEntries, entries[i].Title)
		}
	}

	initJSON := "{}"
	if b, err := initData.MarshalJSON(); err == nil {
		initJSON = string(b)
	}
	res.FooterWidget = detectFooterWidget(card, entries, regexes, true)
	res.StateTemplate = &model.StateTemplate{
		Initial:           model.LongText(initJSON),
		Schema:            initSchema,
		GreetingOverrides: overrides,
	}
	res.ERAReport = report
	return res
}

func diffTopLevelOps(initial, alt *state.OrderedValue) []state.PatchOp {
	var ops []state.PatchOp
	if alt != nil && alt.Kind == state.KindObject {
		for _, f := range alt.Fields {
			altJSON, err := f.Value.MarshalJSON()
			if err != nil {
				continue
			}
			if initial != nil {
				if cur, ok := initial.Get(f.Key); ok {
					curJSON, err := cur.MarshalJSON()
					if err == nil && bytes.Equal(curJSON, altJSON) {
						continue
					}
				}
			}
			ops = append(ops, state.PatchOp{
				Op:    "set",
				Path:  formatERATopKey(f.Key),
				Value: json.RawMessage(altJSON),
			})
		}
	}
	if initial != nil && initial.Kind == state.KindObject {
		for _, f := range initial.Fields {
			if alt == nil {
				ops = append(ops, state.PatchOp{Op: "remove", Path: formatERATopKey(f.Key)})
				continue
			}
			if _, ok := alt.Get(f.Key); !ok {
				ops = append(ops, state.PatchOp{Op: "remove", Path: formatERATopKey(f.Key)})
			}
		}
	}
	return ops
}

func formatERATopKey(k string) string {
	if strings.ContainsAny(k, ".[]\"'") || k == "" {
		return `["` + k + `"]`
	}
	return k
}

func stripERABlocks(text string) string {
	cleaned := text
	for _, re := range reERACmdStrip {
		cleaned = re.ReplaceAllString(cleaned, "")
	}
	if cleaned != text {
		cleaned = strings.TrimRight(cleaned, "\r\n \t")
	}
	return cleaned
}
