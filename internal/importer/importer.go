package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/state"
	"github.com/ailelix/AgenTavern/internal/store"
)

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// ErrUnknownFormat is returned when ImportFile cannot identify the input file format.
var ErrUnknownFormat = errors.New("unknown import format")

// Kind identifies the type of imported SillyTavern artifact.
type Kind string

const (
	KindCard     Kind = "card"
	KindLorebook Kind = "lorebook"
	KindPreset   Kind = "preset"
	KindRegex    Kind = "regex"
)

// Result summarizes the newly imported entity and its import report.
type Result struct {
	Kind   Kind
	ID     uint64
	Report model.ImportReport
}

// Importer parses, transforms, and persists SillyTavern cards, lorebooks, presets, and regex scripts.
type Importer struct {
	store  *store.Store
	assets *assets.Store
	log    *slog.Logger
}

// New constructs an Importer.
func New(s *store.Store, a *assets.Store, log *slog.Logger) *Importer {
	if log == nil {
		log = slog.Default()
	}
	return &Importer{store: s, assets: a, log: log}
}

// ImportFile detects the SillyTavern format, transforms the content, and saves it to the store.
func (im *Importer) ImportFile(ctx context.Context, filename string, data []byte) (*Result, error) {
	kind, err := detectKind(data)
	if err != nil {
		return nil, err
	}

	switch kind {
	case KindCard:
		return im.importCard(ctx, filename, data)
	case KindPreset:
		return im.importPreset(ctx, filename, data)
	case KindLorebook:
		return im.importLorebook(ctx, filename, data)
	case KindRegex:
		return im.importRegex(ctx, data)
	default:
		return nil, ErrUnknownFormat
	}
}

func detectKind(data []byte) (Kind, error) {
	if bytes.HasPrefix(data, pngMagic) {
		return KindCard, nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", ErrUnknownFormat
	}

	if trimmed[0] == '[' {
		var arr []map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err == nil && len(arr) > 0 {
			if _, ok := arr[0]["findRegex"]; ok {
				return KindRegex, nil
			}
		}
		return "", ErrUnknownFormat
	}

	if trimmed[0] != '{' {
		return "", ErrUnknownFormat
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", ErrUnknownFormat
	}

	if rawSpec, ok := obj["spec"]; ok {
		var spec string
		if err := json.Unmarshal(rawSpec, &spec); err == nil && spec == "lorebook_v3" {
			return KindLorebook, nil
		}
		return KindCard, nil
	}
	if _, hasName := obj["name"]; hasName {
		if _, hasFirstMes := obj["first_mes"]; hasFirstMes {
			return KindCard, nil
		}
	}
	if _, hasPrompts := obj["prompts"]; hasPrompts {
		if _, hasOrder := obj["prompt_order"]; hasOrder {
			return KindPreset, nil
		}
	}
	if rawEntries, ok := obj["entries"]; ok {
		et := bytes.TrimSpace(rawEntries)
		if len(et) > 0 && et[0] == '{' {
			return KindLorebook, nil
		}
		if len(et) > 0 && et[0] == '[' && isLorebookEntriesArray(et) {
			return KindLorebook, nil
		}
	}
	if _, ok := obj["findRegex"]; ok {
		return KindRegex, nil
	}

	return "", ErrUnknownFormat
}

func isLorebookEntriesArray(et []byte) bool {
	var arr []json.RawMessage
	if err := json.Unmarshal(et, &arr); err != nil || len(arr) == 0 {
		return false
	}
	var first map[string]json.RawMessage
	if err := json.Unmarshal(arr[0], &first); err != nil {
		return false
	}
	for _, k := range []string{"content", "key", "keys", "comment", "uid", "keysecondary", "secondary_keys", "insertion_order"} {
		if _, ok := first[k]; ok {
			return true
		}
	}
	return false
}

func (im *Importer) importCard(ctx context.Context, filename string, data []byte) (*Result, error) {
	card, err := st.ParseCard(filename, data)
	if err != nil {
		return nil, err
	}

	var rb reportBuilder

	// Build embedded lorebook entries if present.
	var lbModel *model.Lorebook
	var loreEntries []model.LoreEntry
	if card.CharacterBook != nil {
		lbModel = &model.Lorebook{
			Name:    card.CharacterBook.Name,
			RawJSON: model.LongText(card.Raw),
		}
		loreEntries = make([]model.LoreEntry, 0, len(card.CharacterBook.Entries))
		for _, e := range card.CharacterBook.Entries {
			zone := st.ZoneOf(e)
			if e.Constant && e.Position == 7 {
				rb.addWarning(fmt.Sprintf("世界书条目 %q 使用了 outlet 位置 (7)，已归类为 search", e.Title))
			}
			loreEntries = append(loreEntries, model.LoreEntry{
				SourceUID:     e.SourceUID,
				Title:         e.Title,
				Content:       e.Content,
				Keys:          e.Keys,
				SecondaryKeys: e.SecondaryKeys,
				Constant:      e.Constant,
				Enabled:       e.Enabled,
				Zone:          zone,
				Position:      e.Position,
				Order:         e.Order,
				STConfig:      e.STConfig,
			})
		}
	}

	// Optional depth_prompt extension turns into a constant tail lore entry.
	if rawDP, ok := card.Extensions["depth_prompt"]; ok && len(bytes.TrimSpace(rawDP)) > 0 {
		var dp struct {
			Depth  int    `json:"depth"`
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(rawDP, &dp); err == nil && strings.TrimSpace(dp.Prompt) != "" {
			if lbModel == nil {
				lbModel = &model.Lorebook{
					Name:    card.Name,
					RawJSON: model.LongText(card.Raw),
				}
			}
			loreEntries = append(loreEntries, model.LoreEntry{
				Title:    "depth_prompt",
				Content:  dp.Prompt,
				Constant: true,
				Enabled:  true,
				Zone:     "tail",
				Position: 4,
			})
		}
	}

	// Parse character-scoped regex scripts.
	var regexModels []model.RegexScript
	if rawRegex, ok := card.Extensions["regex_scripts"]; ok && len(bytes.TrimSpace(rawRegex)) > 0 && string(bytes.TrimSpace(rawRegex)) != "null" {
		res, err := st.ParseRegexScripts(rawRegex)
		if err != nil {
			return nil, fmt.Errorf("card regex_scripts: %w", err)
		}
		rb.report.DroppedRegex = append(rb.report.DroppedRegex, res.Dropped...)
		rb.addWarnings(res.Warnings...)
		regexModels = toModelRegexScripts("character", 0, res.Scripts)
	}

	// MVU detection and conversion (extracts greeting overrides before macro scan).
	mvuRes := processCardMVU(card, loreEntries, regexModels)
	rb.addWarnings(mvuRes.Warnings...)
	rb.report.MVU = mvuRes.MVUReport
	if len(mvuRes.CardScripts) > 0 {
		rb.addWarning("角色卡包含自定义脚本，运行前端脚本存在同源权限风险")
	}

	// PT [InitialVariables] / @@initial_variables for non-MVU cards.
	initialMode := initialVarNotConverted
	if mvuRes.MVUReport != nil {
		initialMode = initialVarSkippedMVU
	}
	if ptTpl, ptWarns := processPTInitialVariables(loreEntries, mvuRes.MVUReport != nil); len(ptWarns) > 0 || ptTpl != nil {
		rb.addWarnings(ptWarns...)
		if ptTpl != nil {
			initialMode = initialVarConverted
			if mvuRes.StateTemplate == nil {
				mvuRes.StateTemplate = ptTpl
			}
		}
	}

	// Scan card text fields and non-initvar lore entries for macros / EJS.
	scanField := func(loc, val string) string {
		out, _, hits := ProcessTextMacros(loc, val)
		rb.addMacroHits(hits...)
		return out
	}
	card.Description = scanField("角色卡:描述", card.Description)
	card.Personality = scanField("角色卡:性格", card.Personality)
	card.Scenario = scanField("角色卡:场景", card.Scenario)
	card.FirstMes = scanField("角色卡:开场白", card.FirstMes)
	for i := range card.AltGreetings {
		card.AltGreetings[i] = scanField(fmt.Sprintf("角色卡:额外开场白[%d]", i+1), card.AltGreetings[i])
	}
	card.MesExample = scanField("角色卡:对话示例", card.MesExample)
	card.SystemPrompt = scanField("角色卡:系统提示", card.SystemPrompt)
	card.PostHistoryInstructions = scanField("角色卡:历史后指令", card.PostHistoryInstructions)

	for i := range loreEntries {
		if loreEntries[i].MVURole == "initvar" || prompt.ParsePT(loreEntries[i].Title, loreEntries[i].Content).Initial {
			continue
		}
		out, hasEJS, hits := ProcessTextMacros("世界书:"+loreEntries[i].Title, loreEntries[i].Content)
		loreEntries[i].Content = out
		loreEntries[i].HasEJS = hasEJS
		rb.addMacroHits(hits...)
	}

	// Save PNG avatar into assets store.
	var avatarPath string
	if len(card.Avatar) > 0 && im.assets != nil {
		avatarPath, err = im.assets.Save("avatars", card.Avatar, "png")
		if err != nil {
			return nil, fmt.Errorf("save avatar: %w", err)
		}
	}

	if ptRep, ptWarns := buildPTReport(loreEntries, nil, initialMode); ptRep != nil {
		rb.report.PromptTemplate = ptRep
		rb.addWarnings(ptWarns...)
	}

	report := rb.build()
	if lbModel != nil {
		lbModel.Report = report
	}

	charModel := &model.Character{
		Name:                    card.Name,
		Description:             card.Description,
		Personality:             card.Personality,
		Scenario:                card.Scenario,
		FirstMes:                card.FirstMes,
		AltGreetings:            card.AltGreetings,
		MesExample:              card.MesExample,
		SystemPrompt:            card.SystemPrompt,
		PostHistoryInstructions: card.PostHistoryInstructions,
		CreatorNotes:            card.CreatorNotes,
		Tags:                    card.Tags,
		AvatarPath:              avatarPath,
		SourceFormat:            card.SourceFormat,
		RawJSON:                 model.LongText(card.Raw),
		FooterWidget:            mvuRes.FooterWidget,
		Report:                  report,
	}

	graph := &store.CharacterGraph{
		Character:     charModel,
		Lorebook:      lbModel,
		LoreEntries:   loreEntries,
		RegexScripts:  regexModels,
		CardScripts:   mvuRes.CardScripts,
		StateTemplate: mvuRes.StateTemplate,
	}
	if err := im.store.CreateCharacterGraph(ctx, graph); err != nil {
		return nil, fmt.Errorf("persist character graph: %w", err)
	}

	im.log.Info("imported character", "id", charModel.ID, "name", charModel.Name, "mvu", report.MVU != nil)
	return &Result{
		Kind:   KindCard,
		ID:     charModel.ID,
		Report: report,
	}, nil
}

func (im *Importer) importPreset(ctx context.Context, filename string, data []byte) (*Result, error) {
	p, err := st.ParsePreset(data)
	if err != nil {
		return nil, err
	}
	name := p.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}

	folded, unsup := FoldPreset(p.Entries)

	var rb reportBuilder
	rb.report.SkippedMarkers = p.SkippedMarkers
	rb.report.DroppedRegex = p.DroppedRegex
	rb.addWarnings(p.Warnings...)
	rb.addMacroHits(unsup...)

	entryModels := make([]model.PresetEntry, len(folded))
	for i, e := range folded {
		if !e.Marker && e.OriginalRole == "assistant" {
			rb.report.AssistantEntries = append(rb.report.AssistantEntries, e.Name)
			rb.addWarning(fmt.Sprintf("预设条目 %q 原为 assistant 角色（预填充），已保留文本但不作为预填充发送", e.Name))
		}
		entryModels[i] = model.PresetEntry{
			Identifier:   e.Identifier,
			Name:         e.Name,
			Content:      e.Content,
			Enabled:      e.Enabled,
			Marker:       e.Marker,
			Order:        e.Order,
			Zone:         e.Zone,
			OriginalRole: e.OriginalRole,
			HasEJS:       e.HasEJS,
		}
	}

	regexModels := toModelRegexScripts("preset", 0, p.RegexScripts)
	if ptRep, ptWarns := buildPTReport(nil, entryModels, initialVarNotConverted); ptRep != nil {
		rb.report.PromptTemplate = ptRep
		rb.addWarnings(ptWarns...)
	}
	report := rb.build()

	presetModel := &model.Preset{
		Name:    name,
		Kind:    "writing",
		RawJSON: model.LongText(p.Raw),
		Report:  report,
	}
	if err := im.store.CreatePreset(ctx, presetModel, entryModels, regexModels); err != nil {
		return nil, fmt.Errorf("persist preset: %w", err)
	}

	im.log.Info("imported preset", "id", presetModel.ID, "name", presetModel.Name, "entries", len(entryModels))
	return &Result{
		Kind:   KindPreset,
		ID:     presetModel.ID,
		Report: report,
	}, nil
}

func (im *Importer) importLorebook(ctx context.Context, filename string, data []byte) (*Result, error) {
	book, err := st.ParseBook(data)
	if err != nil {
		return nil, err
	}
	name := book.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}

	var rb reportBuilder
	entryModels := make([]model.LoreEntry, len(book.Entries))
	for i, e := range book.Entries {
		zone := st.ZoneOf(e)
		if e.Constant && e.Position == 7 {
			rb.addWarning(fmt.Sprintf("世界书条目 %q 使用了 outlet 位置 (7)，已归类为 search", e.Title))
		}
		out, hasEJS, hits := ProcessTextMacros("世界书:"+e.Title, e.Content)
		rb.addMacroHits(hits...)
		entryModels[i] = model.LoreEntry{
			SourceUID:     e.SourceUID,
			Title:         e.Title,
			Content:       out,
			Keys:          e.Keys,
			SecondaryKeys: e.SecondaryKeys,
			Constant:      e.Constant,
			Enabled:       e.Enabled,
			Zone:          zone,
			Position:      e.Position,
			Order:         e.Order,
			HasEJS:        hasEJS,
			STConfig:      e.STConfig,
		}
	}

	if ptRep, ptWarns := buildPTReport(entryModels, nil, initialVarStandalone); ptRep != nil {
		rb.report.PromptTemplate = ptRep
		rb.addWarnings(ptWarns...)
	}
	report := rb.build()
	lbModel := &model.Lorebook{
		Name:    name,
		RawJSON: model.LongText(data),
		Report:  report,
	}
	if err := im.store.CreateLorebook(ctx, lbModel, entryModels); err != nil {
		return nil, fmt.Errorf("persist lorebook: %w", err)
	}

	im.log.Info("imported lorebook", "id", lbModel.ID, "name", lbModel.Name, "entries", len(entryModels))
	return &Result{
		Kind:   KindLorebook,
		ID:     lbModel.ID,
		Report: report,
	}, nil
}

func (im *Importer) importRegex(ctx context.Context, data []byte) (*Result, error) {
	res, err := st.ParseRegexScripts(data)
	if err != nil {
		return nil, err
	}
	var rb reportBuilder
	rb.report.DroppedRegex = res.Dropped
	rb.addWarnings(res.Warnings...)

	regexModels := toModelRegexScripts("global", 0, res.Scripts)
	if err := im.store.CreateRegexScripts(ctx, regexModels); err != nil {
		return nil, fmt.Errorf("persist global regex scripts: %w", err)
	}

	return &Result{
		Kind:   KindRegex,
		ID:     0,
		Report: rb.build(),
	}, nil
}

func toModelRegexScripts(scope string, ownerID uint64, in []st.RegexScript) []model.RegexScript {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.RegexScript, len(in))
	for i, r := range in {
		out[i] = model.RegexScript{
			Scope:           scope,
			OwnerID:         ownerID,
			Name:            r.Name,
			FindRegex:       r.FindRegex,
			ReplaceString:   r.ReplaceString,
			TrimStrings:     r.TrimStrings,
			Placement:       r.Placement,
			DisplayOnly:     r.DisplayOnly,
			PromptOnly:      r.PromptOnly,
			MinDepth:        r.MinDepth,
			MaxDepth:        r.MaxDepth,
			Disabled:        r.Disabled,
			RunOnEdit:       r.RunOnEdit,
			SubstituteRegex: r.SubstituteRegex,
			Order:           r.Order,
		}
	}
	return out
}

func processPTInitialVariables(entries []model.LoreEntry, isMVU bool) (*model.StateTemplate, []string) {
	var merged *state.OrderedValue
	var warnings []string

	for i := range entries {
		pt := prompt.ParsePT(entries[i].Title, entries[i].Content)
		if !pt.Initial {
			continue
		}
		entries[i].Enabled = false
		if isMVU {
			continue
		}
		parsed, err := state.ParseMVUData(pt.Body)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("解析 [InitialVariables] 条目 %q 失败: %v", entries[i].Title, err))
			continue
		}
		merged = state.MergeOrdered(merged, parsed)
	}
	if isMVU || merged == nil {
		return nil, warnings
	}
	initialBytes, err := json.Marshal(merged)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("序列化 [InitialVariables] 失败: %v", err))
		return nil, warnings
	}
	return &model.StateTemplate{
		Schema:  state.Infer(merged),
		Initial: model.LongText(initialBytes),
	}, warnings
}

type initialVarStatus int

const (
	initialVarNotConverted initialVarStatus = iota
	initialVarConverted
	initialVarSkippedMVU
	initialVarStandalone
)

func buildPTReport(lore []model.LoreEntry, preset []model.PresetEntry, initialStatus initialVarStatus) (*model.PTReport, []string) {
	type bucket struct {
		feature  string
		handling string
		entries  []string
	}
	order := []string{}
	buckets := map[string]*bucket{}
	add := func(feature, handling, entryTitle string) {
		key := handling + ":" + feature
		b, ok := buckets[key]
		if !ok {
			b = &bucket{feature: feature, handling: handling}
			buckets[key] = b
			order = append(order, key)
		}
		if entryTitle != "" {
			b.entries = append(b.entries, entryTitle)
		}
	}

	hiddenRender := 0
	var initialUnconvertedEntries []string
	for _, e := range lore {
		pt := prompt.ParsePT(e.Title, e.Content)
		if e.HasEJS || strings.Contains(pt.Body, "<%") {
			add("EJS 模板", "部分支持", e.Title)
		}
		if pt.Activate {
			add("@@activate", "部分支持", e.Title)
		}
		if pt.DontActivate {
			add("@@dont_activate", "部分支持", e.Title)
		}
		if pt.AlwaysEnabled {
			add("@@always_enabled", "部分支持", e.Title)
		}
		if pt.IfExpr != "" {
			add("@@if", "部分支持", e.Title)
		}
		if pt.Preprocess {
			add("@@preprocessing / [Preprocessing]", "部分支持", e.Title)
		}
		if pt.GenerateBefore {
			add("@@generate_before / [GENERATE:BEFORE]", "部分支持", e.Title)
		}
		if pt.GenerateAfter {
			add("@@generate_after / [GENERATE:AFTER]", "部分支持", e.Title)
		}
		if pt.Preload {
			add("@@preload", "部分支持", e.Title)
		}
		if pt.OnlyPreload {
			add("@@only_preload", "部分支持", e.Title)
		}
		if pt.DontPreload {
			add("@@dont_preload", "部分支持", e.Title)
		}
		if pt.Private {
			add("@@private", "部分支持", e.Title)
		}
		if pt.Initial {
			if initialStatus == initialVarConverted {
				add("[InitialVariables] / @@initial_variables", "已转换", e.Title)
			} else {
				add("[InitialVariables] / @@initial_variables", "仅识别（未转换）", e.Title)
				initialUnconvertedEntries = append(initialUnconvertedEntries, e.Title)
			}
		}
		if pt.Inject != nil {
			add("@INJECT", "部分支持", e.Title)
		}
		if pt.Generate.Mode == "index" {
			add("[GENERATE:{idx}]", "部分支持", e.Title)
		}
		if pt.Generate.Mode == "regex" {
			add("[GENERATE:REGEX]", "部分支持", e.Title)
		}
		if pt.Render {
			hiddenRender++
			add("楼层渲染 ([RENDER]/@@render_*/@@iframe/@@message_formatting)", "暂不显示", e.Title)
		}
	}
	for _, e := range preset {
		if e.HasEJS || strings.Contains(e.Content, "<%") {
			add("预设 EJS 模板", "部分支持", e.Name)
		}
	}

	if len(order) == 0 && hiddenRender == 0 {
		return nil, nil
	}
	rep := &model.PTReport{
		HiddenRenderCount: hiddenRender,
		Features:          make([]model.PTFeature, 0, len(order)),
	}
	for _, k := range order {
		b := buckets[k]
		rep.Features = append(rep.Features, model.PTFeature{
			Feature:  b.feature,
			Handling: b.handling,
			Entries:  b.entries,
		})
	}
	var warns []string
	if len(initialUnconvertedEntries) > 0 {
		switch initialStatus {
		case initialVarSkippedMVU:
			warns = append(warns, fmt.Sprintf("检测到 [InitialVariables] 条目（%d 条），因角色卡为 MVU 卡片，已优先使用 MVU InitVar，未转换 PT 初始变量", len(initialUnconvertedEntries)))
		case initialVarStandalone:
			warns = append(warns, fmt.Sprintf("独立世界书包含 [InitialVariables] 条目（%d 条），导入世界书时不会自动转换为状态模板", len(initialUnconvertedEntries)))
		default:
			warns = append(warns, fmt.Sprintf("检测到 [InitialVariables] 条目（%d 条），但未成功转换为状态模板", len(initialUnconvertedEntries)))
		}
	}
	if hiddenRender > 0 {
		warns = append(warns, fmt.Sprintf("楼层渲染条目暂不显示（%d 条）", hiddenRender))
	}
	return rep, warns
}
