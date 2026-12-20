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
	if bytes.HasPrefix(data, pngMagic) || st.IsCHARX(data) {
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
	rb.addWarnings(card.Warnings...)

	// Build embedded lorebook entries if present.
	var lbModel *model.Lorebook
	var loreEntries []model.LoreEntry
	hasOutlet := false
	if card.CharacterBook != nil {
		lbModel = &model.Lorebook{
			Name:    card.CharacterBook.Name,
			RawJSON: model.LongText(card.Raw),
		}
		loreEntries = make([]model.LoreEntry, 0, len(card.CharacterBook.Entries))
		for _, e := range card.CharacterBook.Entries {
			zone := st.ZoneOf(e)
			if e.Constant && e.Position == 7 {
				hasOutlet = true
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
	hasDepthPrompt := false
	if rawDP, ok := card.Extensions["depth_prompt"]; ok && len(bytes.TrimSpace(rawDP)) > 0 {
		var dp struct {
			Depth  int    `json:"depth"`
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(rawDP, &dp); err == nil && strings.TrimSpace(dp.Prompt) != "" {
			hasDepthPrompt = true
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
	hasCardRegex := false
	droppedCardRegex := 0
	if rawRegex, ok := card.Extensions["regex_scripts"]; ok && len(bytes.TrimSpace(rawRegex)) > 0 && string(bytes.TrimSpace(rawRegex)) != "null" {
		hasCardRegex = true
		res, err := st.ParseRegexScripts(rawRegex)
		if err != nil {
			return nil, fmt.Errorf("card regex_scripts: %w", err)
		}
		droppedCardRegex = len(res.Dropped)
		rb.report.DroppedRegex = append(rb.report.DroppedRegex, res.Dropped...)
		rb.addWarnings(res.Warnings...)
		regexModels = toModelRegexScripts("character", 0, res.Scripts)
	}

	// MVU detection and conversion (extracts greeting overrides before macro scan).
	mvuRes := processCardMVU(card, loreEntries, regexModels)
	rb.addWarnings(mvuRes.Warnings...)
	rb.report.MVU = mvuRes.MVUReport

	// ERA detection and conversion (skipped when MVU signals are also present).
	if mvuRes.MVUReport != nil {
		if len(detectERASignals(card, loreEntries, mvuRes.CardScripts)) > 0 {
			rb.addWarning("同时检测到 MVU 和 ERA，按 MVU 处理")
		}
	} else {
		eraRes := processCardERA(card, loreEntries, mvuRes.CardScripts, regexModels)
		if eraRes.ERAReport != nil {
			rb.addWarnings(eraRes.Warnings...)
			rb.report.ERA = eraRes.ERAReport
			mvuRes.CardScripts = eraRes.CardScripts
			if eraRes.StateTemplate != nil {
				mvuRes.StateTemplate = eraRes.StateTemplate
			}
			if eraRes.FooterWidget != "" {
				mvuRes.FooterWidget = eraRes.FooterWidget
			}
		}
	}

	if len(mvuRes.CardScripts) > 0 {
		rb.addWarning("角色卡包含自定义脚本，运行前端脚本存在同源权限风险")
	}

	// PT [InitialVariables] / @@initial_variables for non-MVU cards.
	initialMode := initialVarNotConverted
	if mvuRes.MVUReport != nil {
		initialMode = initialVarSkippedMVU
	}
	if ptTpl, ptWarns := processPTInitialVariables(loreEntries, mvuRes.MVUReport != nil || rb.report.ERA != nil); len(ptWarns) > 0 || ptTpl != nil {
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

	// Save PNG avatar and any extracted CHARX assets into assets store.
	var avatarPath string
	var assetsJSON model.LongText
	savedAssetCount := 0
	missingEmbedCount := 0
	if len(card.Assets) > 0 {
		avatarIdx := pickAvatarAssetIndex(card.Assets)
		manifest := make([]persistedCardAsset, 0, len(card.Assets))
		for i, a := range card.Assets {
			entry := persistedCardAsset{
				Type: a.Type,
				Name: a.Name,
				URI:  a.URI,
				Ext:  a.Ext,
			}
			if len(a.Data) > 0 && im.assets != nil {
				ext := sanitizeAssetExt(a.Ext)
				if i == avatarIdx {
					if ext == "" {
						ext = "png"
					}
					p, saveErr := im.assets.Save("avatars", a.Data, ext)
					if saveErr != nil {
						return nil, fmt.Errorf("save charx avatar: %w", saveErr)
					}
					avatarPath = p
					entry.LocalPath = p
				} else {
					if ext == "" {
						ext = "bin"
					}
					p, saveErr := im.assets.Save("card_assets", a.Data, ext)
					if saveErr != nil {
						return nil, fmt.Errorf("save charx asset %q: %w", a.Name, saveErr)
					}
					entry.LocalPath = p
				}
				savedAssetCount++
			} else if isEmbeddedURI(a.URI) {
				missingEmbedCount++
			}
			manifest = append(manifest, entry)
		}
		if b, marshalErr := json.Marshal(manifest); marshalErr == nil {
			assetsJSON = model.LongText(b)
		}
	}
	if avatarPath == "" && len(card.Avatar) > 0 && im.assets != nil {
		avatarPath, err = im.assets.Save("avatars", card.Avatar, "png")
		if err != nil {
			return nil, fmt.Errorf("save avatar: %w", err)
		}
	}

	if ptRep, ptWarns := buildPTReport(loreEntries, nil, initialMode); ptRep != nil {
		rb.report.PromptTemplate = ptRep
		rb.addWarnings(ptWarns...)
	}

	appendCardFieldStatuses(&rb, card, loreEntries, avatarPath, savedAssetCount, missingEmbedCount, hasOutlet, hasDepthPrompt, hasCardRegex, droppedCardRegex, regexModels)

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
		SpecVersion:             card.SpecVersion,
		Nickname:                card.Nickname,
		Creator:                 card.Creator,
		CharacterVersion:        card.CharacterVersion,
		GroupOnlyGreetings:      card.GroupOnlyGreetings,
		SourceURLs:              card.SourceURLs,
		AssetsJSON:              assetsJSON,
		CreationDate:            card.CreationDate,
		ModificationDate:        card.ModificationDate,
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
			Identifier:        e.Identifier,
			Name:              e.Name,
			Content:           e.Content,
			Enabled:           e.Enabled,
			Marker:            e.Marker,
			Order:             e.Order,
			Zone:              e.Zone,
			OriginalRole:      e.OriginalRole,
			HasEJS:            e.HasEJS,
			InjectionDepth:    e.InjectionDepth,
			InjectionOrder:    e.InjectionOrder,
			InjectionTriggers: e.InjectionTriggers,
			ForbidOverrides:   e.ForbidOverrides,
		}
	}

	regexModels := toModelRegexScripts("preset", 0, p.RegexScripts)
	if ptRep, ptWarns := buildPTReport(nil, entryModels, initialVarNotConverted); ptRep != nil {
		rb.report.PromptTemplate = ptRep
		rb.addWarnings(ptWarns...)
	}
	appendPresetFieldStatuses(&rb, p.Raw, entryModels, regexModels, p.DroppedRegex, p.SkippedMarkers)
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
	hasOutlet := false
	for i, e := range book.Entries {
		zone := st.ZoneOf(e)
		if e.Constant && e.Position == 7 {
			hasOutlet = true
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
	appendLorebookFieldStatuses(&rb, entryModels, hasOutlet)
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

	appendRegexFieldStatuses(&rb, regexModels, res.Dropped)
	return &Result{
		Kind:   KindRegex,
		ID:     0,
		Report: rb.build(),
	}, nil
}

type persistedCardAsset struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	URI       string `json:"uri"`
	Ext       string `json:"ext"`
	LocalPath string `json:"local_path,omitempty"`
}

func pickAvatarAssetIndex(assets []st.CardAsset) int {
	firstIcon := -1
	for i, a := range assets {
		if len(a.Data) == 0 || !strings.EqualFold(a.Type, "icon") {
			continue
		}
		if strings.EqualFold(a.Name, "main") {
			return i
		}
		if firstIcon < 0 {
			firstIcon = i
		}
	}
	return firstIcon
}

func isEmbeddedURI(uri string) bool {
	lower := strings.ToLower(uri)
	return strings.HasPrefix(lower, "embeded://") || strings.HasPrefix(lower, "embedded://")
}

func sanitizeAssetExt(ext string) string {
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	var b strings.Builder
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= 16 {
				break
			}
		}
	}
	return b.String()
}

func addReportField(rb *reportBuilder, field, status, note string) {
	rb.report.Fields = append(rb.report.Fields, model.FieldImportStatus{
		Field:  field,
		Status: status,
		Note:   note,
	})
}

func countLoreFlags(entries []model.LoreEntry) (hasSTConfig, hasCCV3Decorators bool) {
	for _, e := range entries {
		if e.STConfig == nil {
			continue
		}
		hasSTConfig = true
		if e.STConfig.Extra != nil {
			if _, ok := e.STConfig.Extra["ccv3_decorators"]; ok {
				hasCCV3Decorators = true
			}
		}
	}
	return hasSTConfig, hasCCV3Decorators
}

func hasRunOnEdit(scripts []model.RegexScript) bool {
	for _, s := range scripts {
		if s.RunOnEdit {
			return true
		}
	}
	return false
}

func appendCardFieldStatuses(
	rb *reportBuilder,
	card *st.Card,
	loreEntries []model.LoreEntry,
	avatarPath string,
	savedAssets, missingEmbeds int,
	hasOutlet, hasDepthPrompt, hasCardRegex bool,
	droppedRegex int,
	regexModels []model.RegexScript,
) {
	for _, f := range []struct {
		name string
		ok   bool
	}{
		{"name", card.Name != ""},
		{"description", card.Description != ""},
		{"personality", card.Personality != ""},
		{"scenario", card.Scenario != ""},
		{"first_mes", card.FirstMes != ""},
		{"alternate_greetings", len(card.AltGreetings) > 0},
		{"mes_example", card.MesExample != ""},
		{"system_prompt", card.SystemPrompt != ""},
		{"post_history_instructions", card.PostHistoryInstructions != ""},
		{"creator_notes", card.CreatorNotes != ""},
		{"tags", len(card.Tags) > 0},
		{"spec_version", card.SpecVersion != ""},
		{"nickname", card.Nickname != ""},
		{"creator", card.Creator != ""},
		{"character_version", card.CharacterVersion != ""},
		{"group_only_greetings", len(card.GroupOnlyGreetings) > 0},
		{"source", len(card.SourceURLs) > 0},
		{"creation_date", card.CreationDate != nil},
		{"modification_date", card.ModificationDate != nil},
	} {
		if f.ok {
			addReportField(rb, f.name, "imported", "")
		}
	}

	if avatarPath != "" {
		addReportField(rb, "avatar", "imported", "")
	}
	if len(card.Assets) > 0 {
		status := "imported"
		note := fmt.Sprintf("已解包保存 %d/%d 项资产", savedAssets, len(card.Assets))
		if missingEmbeds > 0 || savedAssets < len(card.Assets) {
			status = "runtime-partial"
			if missingEmbeds > 0 {
				note = fmt.Sprintf("已解包保存 %d/%d 项资产，%d 项内嵌资产缺失", savedAssets, len(card.Assets), missingEmbeds)
			} else {
				note = fmt.Sprintf("已保存 %d/%d 项资产（其余为外部/引用 URI，清单已留存）", savedAssets, len(card.Assets))
			}
		}
		addReportField(rb, "assets", status, note)
	}

	if card.CharacterBook != nil {
		addReportField(rb, "character_book", "imported", "")
	}
	hasSTCfg, hasCCV3Dec := countLoreFlags(loreEntries)
	if hasSTCfg {
		addReportField(rb, "lorebook.st_config", "unsupported", "ST 世界书扩展条件已无损保存，P1.2 排除不接入运行时激活")
	}
	if hasCCV3Dec {
		addReportField(rb, "lorebook.ccv3_decorators", "unsupported", "CCV3 @@ 装饰器已无损记录至 STConfig.Extra.ccv3_decorators，正文 @@ 行未剥离且未接入关键词引擎")
	}
	if hasOutlet {
		addReportField(rb, "lorebook.outlet", "transformed", "outlet 位置 (7) 已归类为 search")
	}
	if hasDepthPrompt {
		addReportField(rb, "extensions.depth_prompt", "transformed", "已转换为常驻 tail 世界书条目")
	}
	if hasCardRegex {
		if droppedRegex > 0 {
			addReportField(rb, "extensions.regex_scripts", "runtime-partial", fmt.Sprintf("按 ADR-0003 丢弃 %d 条提示词侧 minDepth > 0 正则", droppedRegex))
		} else {
			addReportField(rb, "extensions.regex_scripts", "imported", "")
		}
		if hasRunOnEdit(regexModels) {
			addReportField(rb, "extensions.regex_scripts.runOnEdit", "runtime-partial", "已保存用于往返，不执行破坏性编辑正则")
		}
	}
	if rb.report.MVU != nil {
		addReportField(rb, "mvu", "transformed", "已转换为状态模板与角色脚本")
	}
	if rb.report.PromptTemplate != nil {
		addReportField(rb, "prompt_template", "runtime-partial", "PT 特性部分支持，详见 prompt_template 报告")
	}
	if len(rb.report.UnsupportedMacros) > 0 {
		addReportField(rb, "unsupported_macros", "unsupported", fmt.Sprintf("检测到 %d 处未支持宏，详见 unsupported_macros", len(rb.report.UnsupportedMacros)))
	}
}

var presetSamplingKeys = []string{
	"temperature",
	"top_p",
	"top_k",
	"min_p",
	"top_a",
	"repetition_penalty",
	"frequency_penalty",
	"presence_penalty",
	"openai_max_context",
	"openai_max_tokens",
	"seed",
	"n",
	"stream_openai",
	"max_context_unlocked",
}

var presetUtilityAndUnsupportedKeys = []string{
	"new_chat_prompt",
	"new_group_chat_prompt",
	"new_example_chat_prompt",
	"continue_nudge_prompt",
	"impersonation_prompt",
	"wi_format",
	"scenario_format",
	"personality_format",
	"group_nudge_prompt",
	"assistant_prefill",
	"assistant_impersonation",
	"wrap_in_quotes",
	"squash_system_messages",
	"names_behavior",
	"continue_prefill",
	"continue_postfix",
}

func appendPresetFieldStatuses(
	rb *reportBuilder,
	raw []byte,
	entries []model.PresetEntry,
	regexModels []model.RegexScript,
	droppedRegex, skippedMarkers []string,
) {
	addReportField(rb, "prompts", "imported", "")
	addReportField(rb, "prompt_order", "imported", "")
	addReportField(rb, "raw_json", "imported", "完整预设 JSON（含采样参数与 utility prompt）已留存至 Preset.RawJSON")

	var hasDepth, hasOrder, hasTriggers, hasForbid bool
	for _, e := range entries {
		if e.InjectionDepth != nil {
			hasDepth = true
		}
		if e.InjectionOrder != nil {
			hasOrder = true
		}
		if len(e.InjectionTriggers) > 0 {
			hasTriggers = true
		}
		if e.ForbidOverrides {
			hasForbid = true
		}
	}
	if hasDepth {
		addReportField(rb, "prompts.injection_depth", "runtime-partial", "已落库；主聊天按 ADR-0003 压平至 Tail，单次 generate 可定位")
	}
	if hasOrder {
		addReportField(rb, "prompts.injection_order", "imported", "")
	}
	if hasTriggers {
		addReportField(rb, "prompts.injection_trigger", "runtime-partial", "已落库；主聊天前缀条目不按 trigger 过滤以保持 KV cache 稳定")
	}
	if hasForbid {
		addReportField(rb, "prompts.forbid_overrides", "imported", "")
	}
	if len(rb.report.AssistantEntries) > 0 {
		addReportField(rb, "prompts.role_assistant", "transformed", "assistant 预填充条目已保留文本，不作为预填充发送")
	}
	if len(skippedMarkers) > 0 {
		addReportField(rb, "skipped_markers", "unsupported", fmt.Sprintf("跳过 %d 个未知标记", len(skippedMarkers)))
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err == nil {
		for _, k := range presetSamplingKeys {
			if v, ok := top[k]; ok && len(bytes.TrimSpace(v)) > 0 && string(bytes.TrimSpace(v)) != "null" {
				addReportField(rb, k, "transformed", "已留存至 Preset.RawJSON；实际采样由 ModelProfile 控制")
			}
		}
		for _, k := range presetUtilityAndUnsupportedKeys {
			if v, ok := top[k]; ok && len(bytes.TrimSpace(v)) > 0 && string(bytes.TrimSpace(v)) != "null" {
				addReportField(rb, k, "unsupported", "已留存至 Preset.RawJSON，提示词构建未自动应用")
			}
		}
	}

	if len(regexModels) > 0 || len(droppedRegex) > 0 {
		if len(droppedRegex) > 0 {
			addReportField(rb, "extensions.regex_scripts", "runtime-partial", fmt.Sprintf("按 ADR-0003 丢弃 %d 条提示词侧 minDepth > 0 正则", len(droppedRegex)))
		} else {
			addReportField(rb, "extensions.regex_scripts", "imported", "")
		}
		if hasRunOnEdit(regexModels) {
			addReportField(rb, "extensions.regex_scripts.runOnEdit", "runtime-partial", "已保存用于往返，不执行破坏性编辑正则")
		}
	}
	if rb.report.PromptTemplate != nil {
		addReportField(rb, "prompt_template", "runtime-partial", "PT 特性部分支持，详见 prompt_template 报告")
	}
	if len(rb.report.UnsupportedMacros) > 0 {
		addReportField(rb, "unsupported_macros", "unsupported", fmt.Sprintf("检测到 %d 处未支持宏", len(rb.report.UnsupportedMacros)))
	}
}

func appendLorebookFieldStatuses(rb *reportBuilder, entries []model.LoreEntry, hasOutlet bool) {
	addReportField(rb, "name", "imported", "")
	addReportField(rb, "entries", "imported", "")
	hasSTCfg, hasCCV3Dec := countLoreFlags(entries)
	if hasSTCfg {
		addReportField(rb, "entries.st_config", "unsupported", "ST 世界书扩展条件已无损保存，P1.2 排除不接入运行时激活")
	}
	if hasCCV3Dec {
		addReportField(rb, "entries.ccv3_decorators", "unsupported", "CCV3 @@ 装饰器已无损记录至 STConfig.Extra.ccv3_decorators，正文 @@ 行未剥离且未接入关键词引擎")
	}
	if hasOutlet {
		addReportField(rb, "entries.outlet", "transformed", "outlet 位置 (7) 已归类为 search")
	}
	if rb.report.PromptTemplate != nil {
		addReportField(rb, "prompt_template", "runtime-partial", "PT 特性部分支持，详见 prompt_template 报告")
	}
	if len(rb.report.UnsupportedMacros) > 0 {
		addReportField(rb, "unsupported_macros", "unsupported", fmt.Sprintf("检测到 %d 处未支持宏", len(rb.report.UnsupportedMacros)))
	}
}

func appendRegexFieldStatuses(rb *reportBuilder, scripts []model.RegexScript, dropped []string) {
	if len(dropped) > 0 {
		addReportField(rb, "scripts", "runtime-partial", fmt.Sprintf("已导入 %d 条，按 ADR-0003 丢弃 %d 条提示词侧 minDepth > 0 正则", len(scripts), len(dropped)))
		addReportField(rb, "minDepth", "unsupported", "提示词侧 minDepth > 0 会破坏 KV cache 前缀，已丢弃")
	} else {
		addReportField(rb, "scripts", "imported", "")
	}
	if hasRunOnEdit(scripts) {
		addReportField(rb, "runOnEdit", "runtime-partial", "已保存用于往返，不执行破坏性编辑正则")
	}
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
