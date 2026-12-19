package importer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/assets"
	"github.com/ailelix/AgenTavern/internal/importer/st"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

func setupTestImporter(t *testing.T) (*Importer, *store.Store, *assets.Store, *gorm.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "importer.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := model.Migrate(db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	stStore := store.New(db)
	assetStore, err := assets.New(filepath.Join(t.TempDir(), "assets"))
	if err != nil {
		t.Fatalf("assets.New: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(stStore, assetStore, log), stStore, assetStore, db
}

func buildPNGWithCard(t *testing.T, keyword string, cardJSON []byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var rawBuf bytes.Buffer
	if err := png.Encode(&rawBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	raw := rawBuf.Bytes()
	head, iend := raw[:len(raw)-12], raw[len(raw)-12:]

	var payload bytes.Buffer
	payload.WriteString(keyword)
	payload.WriteByte(0)
	payload.WriteString(base64.StdEncoding.EncodeToString(cardJSON))

	var out bytes.Buffer
	out.Write(head)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(payload.Len()))
	out.Write(lenBuf[:])
	out.WriteString("tEXt")
	out.Write(payload.Bytes())
	sum := crc32.NewIEEE()
	_, _ = sum.Write([]byte("tEXt"))
	_, _ = sum.Write(payload.Bytes())
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], sum.Sum32())
	out.Write(crcBuf[:])
	out.Write(iend)
	return out.Bytes()
}

func TestImportCleanMVUCardAndCascadeDelete(t *testing.T) {
	ctx := context.Background()
	im, stStore, _, db := setupTestImporter(t)

	data, err := os.ReadFile(filepath.Join("testdata", "mvu_card.json"))
	if err != nil {
		t.Fatalf("read mvu_card.json: %v", err)
	}
	res, err := im.ImportFile(ctx, "mvu_card.json", data)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if res.Kind != KindCard || res.ID == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	ch, err := stStore.GetCharacter(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.FooterWidget != "<StatusPlaceHolderImpl/>" {
		t.Fatalf("FooterWidget = %q, want <StatusPlaceHolderImpl/>", ch.FooterWidget)
	}
	if ch.LorebookID == nil {
		t.Fatalf("expected embedded LorebookID")
	}
	if ch.Report.MVU == nil || len(ch.Report.MVU.Signals) < 3 {
		t.Fatalf("expected MVU report signals, got %+v", ch.Report.MVU)
	}

	entries, err := stStore.ListLoreEntries(ctx, *ch.LorebookID)
	if err != nil {
		t.Fatalf("ListLoreEntries: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 lore entries, got %d", len(entries))
	}

	tpl, err := stStore.GetStateTemplate(ctx, ch.ID)
	if err != nil {
		t.Fatalf("GetStateTemplate: %v", err)
	}
	if len(tpl.GreetingOverrides[1]) != 2 {
		t.Fatalf("expected 2 greeting overrides on greeting 1, got %+v", tpl.GreetingOverrides)
	}

	var scriptCount int64
	db.Model(&model.CardScript{}).Where("character_id = ?", ch.ID).Count(&scriptCount)
	if scriptCount != 1 {
		t.Fatalf("expected 1 CardScript, got %d", scriptCount)
	}

	// Verify cascade deletion with an active chat + message.
	chat := &model.Chat{CharacterID: ch.ID, Title: "MVU Chat"}
	if err := stStore.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	if err := stStore.AppendMessage(ctx, &model.Message{ChatID: chat.ID, Role: "user", Content: "hi", Status: "committed"}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if err := stStore.DeleteCharacter(ctx, ch.ID); err != nil {
		t.Fatalf("DeleteCharacter: %v", err)
	}
	for _, tbl := range []any{&model.Character{}, &model.Lorebook{}, &model.LoreEntry{}, &model.RegexScript{}, &model.CardScript{}, &model.StateTemplate{}, &model.Chat{}, &model.Message{}} {
		var cnt int64
		db.Model(tbl).Count(&cnt)
		if cnt != 0 {
			t.Fatalf("expected 0 rows in %T after DeleteCharacter, got %d", tbl, cnt)
		}
	}
}

func TestImportCleanPreset(t *testing.T) {
	ctx := context.Background()
	im, stStore, _, _ := setupTestImporter(t)

	data, err := os.ReadFile(filepath.Join("testdata", "preset.json"))
	if err != nil {
		t.Fatalf("read preset.json: %v", err)
	}
	res, err := im.ImportFile(ctx, "preset.json", data)
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if res.Kind != KindPreset || res.ID == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	p, err := stStore.GetPreset(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetPreset: %v", err)
	}
	if p.Name != "Clean Sample Preset" {
		t.Fatalf("Preset.Name = %q", p.Name)
	}
	if !slices.Equal(p.Report.AssistantEntries, []string{"Assistant Prefill"}) {
		t.Fatalf("AssistantEntries = %v", p.Report.AssistantEntries)
	}
	if !slices.Equal(p.Report.DroppedRegex, []string{"TrimOldFloors"}) {
		t.Fatalf("DroppedRegex = %v, want [TrimOldFloors]", p.Report.DroppedRegex)
	}
	if !slices.Equal(p.Report.SkippedMarkers, []string{"agentTask"}) {
		t.Fatalf("SkippedMarkers = %v, want [agentTask]", p.Report.SkippedMarkers)
	}

	entries, err := stStore.ListPresetEntries(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries: %v", err)
	}
	byID := map[string]model.PresetEntry{}
	for _, e := range entries {
		byID[e.Identifier] = e
	}
	if !byID["charDescription"].Marker || !byID["chatHistory"].Marker || !byID["agentTask"].Marker {
		t.Fatalf("expected marker entries preserved in preset_entries")
	}
	if byID["cfg-vars"].Zone != "before" || !strings.Contains(byID["cfg-vars"].Content, "{{setvar::tone::warm\nand steady}}") || !strings.Contains(byID["cfg-vars"].Content, "{{// setup config variables") || !strings.Contains(byID["cfg-vars"].Content, "{{trim}}") {
		t.Fatalf("expected cfg-vars raw macros preserved: %+v", byID["cfg-vars"])
	}
	if byID["sys-before"].Zone != "before" || !strings.Contains(byID["sys-before"].Content, "Tone: {{getvar::tone}}.") {
		t.Fatalf("unexpected sys-before entry: %+v", byID["sys-before"])
	}
	if byID["inj-depth"].Zone != "after" {
		t.Fatalf("expected inj-depth in after zone: %+v", byID["inj-depth"])
	}
	if byID["disabled-before"].HasEJS || !strings.Contains(byID["disabled-before"].Content, "style={{getvar::style}} dynamic={{getvar::mood}}") {
		t.Fatalf("expected disabled-before raw macros preserved with HasEJS=false: %+v", byID["disabled-before"])
	}

	regexes, err := stStore.ListRegexScripts(ctx, "preset", p.ID)
	if err != nil {
		t.Fatalf("ListRegexScripts: %v", err)
	}
	if len(regexes) != 1 || regexes[0].Name != "FormatDialogue" {
		t.Fatalf("unexpected preset regexes: %+v", regexes)
	}
}

func TestImportPNGCardAvatarSaved(t *testing.T) {
	ctx := context.Background()
	im, stStore, assetStore, _ := setupTestImporter(t)

	cardJSON := []byte(`{"spec":"chara_card_v3","spec_version":"3.0","data":{"name":"PNGChar","first_mes":"Hello PNG"}}`)
	pngBytes := buildPNGWithCard(t, "ccv3", cardJSON)

	res, err := im.ImportFile(ctx, "avatar.png", pngBytes)
	if err != nil {
		t.Fatalf("ImportFile PNG: %v", err)
	}
	ch, err := stStore.GetCharacter(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.SourceFormat != "png_v3" || ch.AvatarPath == "" {
		t.Fatalf("unexpected character metadata: format=%q avatarPath=%q", ch.SourceFormat, ch.AvatarPath)
	}

	rc, err := assetStore.Open(ch.AvatarPath)
	if err != nil {
		t.Fatalf("assets.Open(%q): %v", ch.AvatarPath, err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll avatar: %v", err)
	}
	if !bytes.Equal(got, pngBytes) {
		t.Fatalf("saved avatar bytes mismatch")
	}
}

func TestImportGoldenCard(t *testing.T) {
	samplePath := filepath.Join("..", "..", ".temp", "testdata", "异星创生.json")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("golden sample missing: %s", samplePath)
	}

	data, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatalf("read golden card: %v", err)
	}

	ctx := context.Background()
	im, stStore, _, db := setupTestImporter(t)
	res, err := im.ImportFile(ctx, filepath.Base(samplePath), data)
	if err != nil {
		t.Fatalf("ImportFile golden card: %v", err)
	}
	if res.Kind != KindCard {
		t.Fatalf("Kind = %q, want card", res.Kind)
	}

	ch, err := stStore.GetCharacter(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.SourceFormat != "json_v3" {
		t.Errorf("SourceFormat = %q, want json_v3", ch.SourceFormat)
	}
	if ch.Name != "异星创生" {
		t.Errorf("Name = %q, want 异星创生", ch.Name)
	}
	if ch.FirstMes != "【【超天酱】】" {
		t.Errorf("FirstMes = %q, want 【【超天酱】】", ch.FirstMes)
	}
	if len(ch.AltGreetings) != 0 {
		t.Errorf("AltGreetings len = %d, want 0", len(ch.AltGreetings))
	}
	if ch.AvatarPath != "" {
		t.Errorf("AvatarPath = %q, want empty", ch.AvatarPath)
	}
	if ch.FooterWidget != "" {
		t.Errorf("FooterWidget = %q, want empty", ch.FooterWidget)
	}
	if ch.Report.MVU != nil {
		t.Errorf("expected Report.MVU == nil, got %+v", ch.Report.MVU)
	}
	if len(ch.Report.UnsupportedMacros) != 0 {
		t.Errorf("expected empty UnsupportedMacros, got %+v", ch.Report.UnsupportedMacros)
	}

	if ch.LorebookID == nil {
		t.Fatalf("expected embedded LorebookID")
	}
	lb, err := stStore.GetLorebook(ctx, *ch.LorebookID)
	if err != nil {
		t.Fatalf("GetLorebook: %v", err)
	}
	if lb.Name != "H_异星创生 (发布版)" {
		t.Errorf("Lorebook.Name = %q, want H_异星创生 (发布版)", lb.Name)
	}

	entries, err := stStore.ListLoreEntries(ctx, lb.ID)
	if err != nil {
		t.Fatalf("ListLoreEntries: %v", err)
	}
	if len(entries) != 10 {
		t.Fatalf("expected 10 lore entries, got %d", len(entries))
	}
	wantZones := map[int]struct {
		zone     string
		position int
		enabled  bool
	}{
		0:      {"prefix", 0, true},
		1:      {"prefix", 0, true},
		2:      {"prefix", 0, true},
		3:      {"prefix", 0, true},
		8:      {"prefix", 0, false},
		6:      {"tail", 4, true},
		7:      {"tail", 4, true},
		815533: {"tail", 4, true},
		4:      {"search", 0, true},
		5:      {"search", 1, true},
	}
	for _, e := range entries {
		if e.HasEJS {
			t.Errorf("entry %d unexpectedly HasEJS=true", e.SourceUID)
		}
		w, ok := wantZones[e.SourceUID]
		if !ok {
			t.Errorf("unexpected SourceUID %d", e.SourceUID)
			continue
		}
		if e.Zone != w.zone || e.Position != w.position || e.Enabled != w.enabled {
			t.Errorf("entry %d: got (zone=%q, position=%d, enabled=%v), want (zone=%q, position=%d, enabled=%v)",
				e.SourceUID, e.Zone, e.Position, e.Enabled, w.zone, w.position, w.enabled)
		}
	}

	regexes, err := stStore.ListRegexScripts(ctx, "character", ch.ID)
	if err != nil {
		t.Fatalf("ListRegexScripts: %v", err)
	}
	if len(regexes) != 8 {
		t.Fatalf("expected 8 character regexes, got %d", len(regexes))
	}
	disabledCnt := 0
	for _, r := range regexes {
		if r.Disabled {
			disabledCnt++
		}
		if !r.DisplayOnly {
			t.Errorf("regex %q DisplayOnly=false, want true", r.Name)
		}
		if !slices.Equal(r.Placement, []int{2}) {
			t.Errorf("regex %q Placement=%v, want [2]", r.Name, r.Placement)
		}
	}
	if disabledCnt != 1 {
		t.Errorf("disabled character regex count = %d, want 1", disabledCnt)
	}

	var tplCount, scriptCount int64
	db.Model(&model.StateTemplate{}).Where("character_id = ?", ch.ID).Count(&tplCount)
	db.Model(&model.CardScript{}).Where("character_id = ?", ch.ID).Count(&scriptCount)
	if tplCount != 0 || scriptCount != 0 {
		t.Errorf("expected 0 StateTemplate and 0 CardScript, got tpl=%d script=%d", tplCount, scriptCount)
	}
}

func TestImportGoldenPreset(t *testing.T) {
	samplePath := filepath.Join("..", "..", ".temp", "testdata", "夏瑾 天琴座 Beta 3.4.json")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("golden sample missing: %s", samplePath)
	}

	data, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatalf("read golden preset: %v", err)
	}

	ctx := context.Background()
	im, stStore, _, _ := setupTestImporter(t)
	res, err := im.ImportFile(ctx, filepath.Base(samplePath), data)
	if err != nil {
		t.Fatalf("ImportFile golden preset: %v", err)
	}
	if res.Kind != KindPreset {
		t.Fatalf("Kind = %q, want preset", res.Kind)
	}

	p, err := stStore.GetPreset(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetPreset: %v", err)
	}
	if p.Name != "夏瑾 天琴座 Beta 3.4" {
		t.Errorf("Preset.Name = %q", p.Name)
	}

	wantMarkers := []string{"agentTask", "agentSystemPrompt", "agentResults"}
	if !slices.Equal(p.Report.SkippedMarkers, wantMarkers) {
		t.Errorf("SkippedMarkers = %v, want %v", p.Report.SkippedMarkers, wantMarkers)
	}

	entries, err := stStore.ListPresetEntries(ctx, p.ID)
	if err != nil {
		t.Fatalf("ListPresetEntries: %v", err)
	}
	if len(entries) != 62 {
		t.Fatalf("expected 62 preset entries (51 regular + 11 markers), got %d", len(entries))
	}

	var markerCnt, beforeTotal, beforeEnabled, afterTotal, afterEnabled int
	var foundRuleEnd, foundVarEntry bool
	for _, e := range entries {
		if e.Marker {
			markerCnt++
			if e.Content != "" {
				t.Errorf("marker entry %q should have empty Content, got len=%d", e.Identifier, len(e.Content))
			}
			continue
		}
		switch e.Zone {
		case "before":
			beforeTotal++
			if e.Enabled {
				beforeEnabled++
			}
		case "after":
			afterTotal++
			if e.Enabled {
				afterEnabled++
			}
		default:
			t.Errorf("unexpected zone %q on %q", e.Zone, e.Name)
		}

		if e.Name == "🛡️准则结束" {
			foundRuleEnd = true
			if !strings.Contains(e.Content, "{{getvar") {
				t.Errorf("🛡️准则结束 should preserve raw {{getvar")
			}
			if strings.Contains(e.Content, "不少于1200") {
				t.Errorf("🛡️准则结束 should not be statically folded with 不少于1200")
			}
		}
		if e.Name == "🛡️ 变量（别动）" {
			foundVarEntry = true
			if !strings.Contains(e.Content, "{{setvar") {
				t.Errorf("🛡️ 变量（别动） should preserve raw {{setvar macros, got len=%d", len(e.Content))
			}
		}
	}
	if markerCnt != 11 {
		t.Errorf("marker count = %d, want 11", markerCnt)
	}
	if beforeTotal != 10 || beforeEnabled != 8 || afterTotal != 41 || afterEnabled != 15 {
		t.Errorf("zone counts = before(%d/%d) after(%d/%d), want before(10/8) after(41/15)",
			beforeTotal, beforeEnabled, afterTotal, afterEnabled)
	}
	if !foundRuleEnd || !foundVarEntry {
		t.Errorf("missing expected entries: foundRuleEnd=%v foundVarEntry=%v", foundRuleEnd, foundVarEntry)
	}

	if !slices.Equal(p.Report.AssistantEntries, []string{"📘强破限"}) {
		t.Errorf("AssistantEntries = %v, want [📘强破限]", p.Report.AssistantEntries)
	}

	if len(p.Report.UnsupportedMacros) != 0 {
		t.Errorf("expected empty UnsupportedMacros, got %+v", p.Report.UnsupportedMacros)
	}

	if len(p.Report.DroppedRegex) != 1 || !strings.Contains(p.Report.DroppedRegex[0], "切除10楼以上") {
		t.Errorf("DroppedRegex = %v", p.Report.DroppedRegex)
	}
	regexes, err := stStore.ListRegexScripts(ctx, "preset", p.ID)
	if err != nil {
		t.Fatalf("ListRegexScripts: %v", err)
	}
	if len(regexes) != 8 {
		t.Fatalf("expected 8 preset regexes, got %d", len(regexes))
	}
	disabledCnt := 0
	for _, r := range regexes {
		if r.Disabled {
			disabledCnt++
		}
	}
	if disabledCnt != 1 {
		t.Errorf("disabled preset regex count = %d, want 1", disabledCnt)
	}
}

func TestImportLorebookRegexAndUnknown(t *testing.T) {
	ctx := context.Background()
	im, stStore, _, _ := setupTestImporter(t)

	lbJSON := []byte(`{"name":"StandaloneLB","entries":{"0":{"uid":0,"key":["dragon"],"comment":"Dragon","content":"Hi {{user}} {{getvar::gold}}","constant":false,"disable":false,"order":10,"position":0}}}`)
	resLB, err := im.ImportFile(ctx, "lb.json", lbJSON)
	if err != nil {
		t.Fatalf("ImportFile lorebook: %v", err)
	}
	if resLB.Kind != KindLorebook || resLB.ID == 0 {
		t.Fatalf("unexpected lorebook result: %+v", resLB)
	}
	entries, err := stStore.ListLoreEntries(ctx, resLB.ID)
	if err != nil || len(entries) != 1 || entries[0].HasEJS || entries[0].Zone != "search" || entries[0].Content != "Hi {{user}} {{getvar::gold}}" {
		t.Fatalf("unexpected standalone lore entries: %+v err=%v", entries, err)
	}

	rxJSON := []byte(`[
		{"scriptName":"GlobalRule","findRegex":"/foo/g","replaceString":"bar","placement":[2],"markdownOnly":true,"promptOnly":false,"minDepth":2},
		{"scriptName":"DropPromptDepth","findRegex":"/.*/s","replaceString":"","placement":[2],"markdownOnly":false,"promptOnly":true,"minDepth":5}
	]`)
	resRX, err := im.ImportFile(ctx, "rx.json", rxJSON)
	if err != nil {
		t.Fatalf("ImportFile regex: %v", err)
	}
	if resRX.Kind != KindRegex || resRX.ID != 0 {
		t.Fatalf("unexpected regex result: %+v", resRX)
	}
	if !slices.Equal(resRX.Report.DroppedRegex, []string{"DropPromptDepth"}) {
		t.Fatalf("DroppedRegex = %v, want [DropPromptDepth]", resRX.Report.DroppedRegex)
	}
	if len(resRX.Report.Warnings) == 0 {
		t.Fatalf("expected warning for dropped prompt-side minDepth regex")
	}
	rxs, err := stStore.ListRegexScripts(ctx, "global", 0)
	if err != nil || len(rxs) != 1 || rxs[0].Name != "GlobalRule" || rxs[0].MinDepth == nil || *rxs[0].MinDepth != 2 {
		t.Fatalf("unexpected global regex scripts: %+v err=%v", rxs, err)
	}

	if _, err := im.ImportFile(ctx, "unknown.json", []byte(`{"hello":"world"}`)); err != ErrUnknownFormat {
		t.Fatalf("expected ErrUnknownFormat, got %v", err)
	}
	if _, err := im.ImportFile(ctx, "unknown_arr.json", []byte(`{"entries":["a","b"]}`)); err != ErrUnknownFormat {
		t.Fatalf("expected ErrUnknownFormat for string entries array, got %v", err)
	}
	if _, err := im.ImportFile(ctx, "unknown_obj_arr.json", []byte(`{"entries":[{"foo":"bar"}]}`)); err != ErrUnknownFormat {
		t.Fatalf("expected ErrUnknownFormat for unrelated entries array, got %v", err)
	}
}

func TestImportStandaloneArrayAndLorebookV3(t *testing.T) {
	ctx := context.Background()
	im, stStore, _, _ := setupTestImporter(t)

	arrLB := []byte(`{"name":"ArrayLB","entries":[{"uid":1,"key":["hero"],"keysecondary":["sword"],"comment":"Hero","content":"A brave hero.","constant":false,"disable":false,"order":5,"position":0}]}`)
	resArr, err := im.ImportFile(ctx, "arr_lb.json", arrLB)
	if err != nil {
		t.Fatalf("ImportFile array lorebook: %v", err)
	}
	if resArr.Kind != KindLorebook || resArr.ID == 0 {
		t.Fatalf("unexpected array lorebook result: %+v", resArr)
	}
	arrEntries, err := stStore.ListLoreEntries(ctx, resArr.ID)
	if err != nil || len(arrEntries) != 1 || arrEntries[0].Title != "Hero" || !slices.Equal(arrEntries[0].Keys, []string{"hero"}) {
		t.Fatalf("unexpected array lorebook entries: %+v err=%v", arrEntries, err)
	}

	v3LB := []byte(`{"spec":"lorebook_v3","data":{"name":"V3LB","entries":[{"id":42,"keys":["crystal"],"secondary_keys":["cave"],"comment":"Crystal Cave","content":"Glowing crystals.","constant":true,"enabled":true,"insertion_order":12,"position":"after_char","extensions":{"position":1,"depth":2}}]}}`)
	resV3, err := im.ImportFile(ctx, "v3_lb.json", v3LB)
	if err != nil {
		t.Fatalf("ImportFile lorebook_v3: %v", err)
	}
	if resV3.Kind != KindLorebook || resV3.ID == 0 {
		t.Fatalf("unexpected lorebook_v3 result: %+v", resV3)
	}
	lb, err := stStore.GetLorebook(ctx, resV3.ID)
	if err != nil || lb.Name != "V3LB" {
		t.Fatalf("unexpected lorebook_v3 metadata: %+v err=%v", lb, err)
	}
	v3Entries, err := stStore.ListLoreEntries(ctx, resV3.ID)
	if err != nil || len(v3Entries) != 1 || v3Entries[0].SourceUID != 42 || v3Entries[0].Title != "Crystal Cave" || v3Entries[0].Zone != "prefix" || v3Entries[0].Position != 1 || v3Entries[0].Order != 12 {
		t.Fatalf("unexpected lorebook_v3 entries: %+v err=%v", v3Entries, err)
	}
}

func TestImportPTReportHonesty(t *testing.T) {
	ctx := context.Background()
	im, _, _, _ := setupTestImporter(t)

	findFeature := func(rep model.ImportReport, name string) (model.PTFeature, bool) {
		if rep.PromptTemplate == nil {
			return model.PTFeature{}, false
		}
		for _, f := range rep.PromptTemplate.Features {
			if f.Feature == name {
				return f, true
			}
		}
		return model.PTFeature{}, false
	}

	// 1. Standalone lorebook with [InitialVariables] must NOT claim "已转换".
	lbJSON := []byte(`{"name":"PTStandalone","entries":[{"uid":0,"comment":"[InitialVariables]","content":"{\"hp\":100}","constant":false,"disable":false,"order":1,"position":0},{"uid":1,"comment":"@INJECT pos=1,role=system","content":"<%- 'hi' %>","constant":false,"disable":false,"order":2,"position":0}]}`)
	resLB, err := im.ImportFile(ctx, "pt_lb.json", lbJSON)
	if err != nil {
		t.Fatalf("ImportFile pt lorebook: %v", err)
	}
	initFeat, ok := findFeature(resLB.Report, "[InitialVariables] / @@initial_variables")
	if !ok || initFeat.Handling != "仅识别（未转换）" {
		t.Fatalf("standalone [InitialVariables] handling = %+v (ok=%v), want 仅识别（未转换）", initFeat, ok)
	}
	if !slices.ContainsFunc(resLB.Report.Warnings, func(w string) bool {
		return strings.Contains(w, "独立世界书") && strings.Contains(w, "[InitialVariables]")
	}) {
		t.Fatalf("expected warning about standalone [InitialVariables], got %v", resLB.Report.Warnings)
	}
	if ejsFeat, ok := findFeature(resLB.Report, "EJS 模板"); !ok || ejsFeat.Handling != "部分支持" {
		t.Fatalf("EJS handling = %+v (ok=%v), want 部分支持", ejsFeat, ok)
	}
	if injFeat, ok := findFeature(resLB.Report, "@INJECT"); !ok || injFeat.Handling != "部分支持" {
		t.Fatalf("@INJECT handling = %+v (ok=%v), want 部分支持", injFeat, ok)
	}

	// 2. MVU card with [InitialVariables] must NOT claim "已转换".
	mvuWithPT := []byte(`{
		"spec": "chara_card_v3",
		"spec_version": "3.0",
		"data": {
			"name": "MVUWithPTInit",
			"first_mes": "Hi",
			"character_book": {
				"name": "Book",
				"entries": [
					{"id":1,"comment":"[InitVar]","content":"{\"gold\":10}","enabled":true},
					{"id":2,"comment":"[InitialVariables]","content":"{\"hp\":99}","enabled":true}
				]
			}
		}
	}`)
	resMVU, err := im.ImportFile(ctx, "mvu_pt.json", mvuWithPT)
	if err != nil {
		t.Fatalf("ImportFile mvu+pt card: %v", err)
	}
	if resMVU.Report.MVU == nil {
		t.Fatalf("expected MVU report")
	}
	mvuInitFeat, ok := findFeature(resMVU.Report, "[InitialVariables] / @@initial_variables")
	if !ok || mvuInitFeat.Handling != "仅识别（未转换）" {
		t.Fatalf("MVU [InitialVariables] handling = %+v (ok=%v), want 仅识别（未转换）", mvuInitFeat, ok)
	}
	if !slices.ContainsFunc(resMVU.Report.Warnings, func(w string) bool { return strings.Contains(w, "MVU") && strings.Contains(w, "[InitialVariables]") }) {
		t.Fatalf("expected warning about MVU skipping [InitialVariables], got %v", resMVU.Report.Warnings)
	}

	// 3. Non-MVU card with valid [InitialVariables] SHOULD claim "已转换".
	ptCard := []byte(`{
		"spec": "chara_card_v3",
		"spec_version": "3.0",
		"data": {
			"name": "PTCard",
			"first_mes": "Hi",
			"character_book": {
				"name": "Book",
				"entries": [
					{"id":1,"comment":"[InitialVariables]","content":"{\"hp\":50}","enabled":true}
				]
			}
		}
	}`)
	resPT, err := im.ImportFile(ctx, "pt_card.json", ptCard)
	if err != nil {
		t.Fatalf("ImportFile pt card: %v", err)
	}
	ptInitFeat, ok := findFeature(resPT.Report, "[InitialVariables] / @@initial_variables")
	if !ok || ptInitFeat.Handling != "已转换" {
		t.Fatalf("non-MVU [InitialVariables] handling = %+v (ok=%v), want 已转换", ptInitFeat, ok)
	}
}

func buildCHARX(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %q: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func fieldStatusMap(fields []model.FieldImportStatus) map[string]string {
	m := make(map[string]string, len(fields))
	for _, f := range fields {
		m[f.Field] = f.Status
	}
	return m
}

func TestImportCHARXMetadataDecoratorsAndFields(t *testing.T) {
	ctx := context.Background()
	im, stStore, assetStore, _ := setupTestImporter(t)

	iconMain := []byte("MAIN-ICON-PNG")
	bgImg := []byte("BG-IMAGE-PNG")
	rawContent := "@@activate\n@@depth 2\n@@@depth 4\nBody text"
	cardJSON, err := json.Marshal(map[string]any{
		"spec":         "chara_card_v3",
		"spec_version": "3.0",
		"data": map[string]any{
			"name":                 "CHARXCard",
			"first_mes":            "Welcome",
			"nickname":             "CX",
			"creator":              "Maker",
			"character_version":    "2.1",
			"group_only_greetings": []string{"Group hi"},
			"source":               []string{"https://example.com/c"},
			"creation_date":        int64(1735689600000),
			"modification_date":    int64(1735776000),
			"assets": []map[string]any{
				{"type": "icon", "uri": "embeded://assets/icon.png", "name": "main", "ext": "png"},
				{"type": "background", "uri": "embeded://assets/bg.png", "name": "bg", "ext": "png"},
			},
			"character_book": map[string]any{
				"name": "CXBook",
				"entries": []map[string]any{
					{"id": 1, "comment": "Dec", "content": rawContent, "enabled": true},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	charx := buildCHARX(t, map[string][]byte{
		"card.json":       cardJSON,
		"assets/icon.png": iconMain,
		"assets/bg.png":   bgImg,
	})

	res, err := im.ImportFile(ctx, "hero.charx", charx)
	if err != nil {
		t.Fatalf("ImportFile charx: %v", err)
	}
	if res.Kind != KindCard {
		t.Fatalf("Kind = %q, want card", res.Kind)
	}

	ch, err := stStore.GetCharacter(ctx, res.ID)
	if err != nil {
		t.Fatalf("GetCharacter: %v", err)
	}
	if ch.SourceFormat != "charx_v3" || ch.SpecVersion != "3.0" ||
		ch.Nickname != "CX" || ch.Creator != "Maker" || ch.CharacterVersion != "2.1" ||
		!slices.Equal(ch.GroupOnlyGreetings, []string{"Group hi"}) ||
		!slices.Equal(ch.SourceURLs, []string{"https://example.com/c"}) ||
		ch.CreationDate == nil || *ch.CreationDate != 1735689600 ||
		ch.ModificationDate == nil || *ch.ModificationDate != 1735776000 {
		t.Fatalf("unexpected V3 metadata on Character: %+v", ch)
	}
	rc, err := assetStore.Open(ch.AvatarPath)
	if err != nil {
		t.Fatalf("open avatar %q: %v", ch.AvatarPath, err)
	}
	gotAvatar, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(gotAvatar, iconMain) {
		t.Fatalf("avatar bytes mismatch")
	}
	var manifest []persistedCardAsset
	if err := json.Unmarshal([]byte(ch.AssetsJSON), &manifest); err != nil {
		t.Fatalf("unmarshal AssetsJSON: %v", err)
	}
	if len(manifest) != 2 || manifest[0].LocalPath != ch.AvatarPath || !strings.HasPrefix(manifest[1].LocalPath, "card_assets/") {
		t.Fatalf("unexpected AssetsJSON manifest: %+v", manifest)
	}

	// Verify CCV3 decorators preserved without stripping Content.
	entries, err := stStore.ListLoreEntries(ctx, *ch.LorebookID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListLoreEntries: %+v err=%v", entries, err)
	}
	if entries[0].Content != rawContent {
		t.Fatalf("LoreEntry.Content was stripped: got %q want %q", entries[0].Content, rawContent)
	}
	if entries[0].STConfig == nil || entries[0].STConfig.Extra["ccv3_decorators"] == nil {
		t.Fatalf("expected ccv3_decorators in STConfig.Extra, got %+v", entries[0].STConfig)
	}

	// Verify Report.Fields grading for card.
	fs := fieldStatusMap(res.Report.Fields)
	if fs["nickname"] != "imported" || fs["assets"] != "imported" || fs["lorebook.ccv3_decorators"] != "unsupported" {
		t.Fatalf("unexpected card Report.Fields: %+v", fs)
	}

	// Zip Slip archive must be rejected via ImportFile.
	slipZIP := buildCHARX(t, map[string][]byte{"card.json": cardJSON, "../escape.txt": []byte("nope")})
	if _, err := im.ImportFile(ctx, "slip.charx", slipZIP); !errors.Is(err, ErrUnknownFormat) && !errors.Is(err, st.ErrUnsafeCHARX) {
		t.Fatalf("expected Zip Slip rejection, got %v", err)
	}
}

func TestImportReportFieldsPresetLorebookRegex(t *testing.T) {
	ctx := context.Background()
	im, stStore, _, _ := setupTestImporter(t)

	// Preset extended fields + sampling/utility reporting.
	presetJSON := []byte(`{
		"name": "FieldsPreset",
		"temperature": 0.7,
		"top_p": 0.9,
		"new_chat_prompt": "[Start]",
		"prompts": [
			{
				"identifier": "p-ext",
				"name": "Ext",
				"role": "system",
				"content": "hello",
				"injection_position": 1,
				"injection_depth": 3,
				"injection_order": 50,
				"injection_trigger": ["normal"],
				"forbid_overrides": true
			},
			{"identifier": "chatHistory", "name": "Chat History", "marker": true}
		],
		"prompt_order": [{"character_id": 100001, "order": [{"identifier": "p-ext", "enabled": true}, {"identifier": "chatHistory", "enabled": true}]}]
	}`)
	resP, err := im.ImportFile(ctx, "p.json", presetJSON)
	if err != nil {
		t.Fatalf("ImportFile preset: %v", err)
	}
	pEntries, err := stStore.ListPresetEntries(ctx, resP.ID)
	if err != nil || len(pEntries) != 2 {
		t.Fatalf("ListPresetEntries: %+v err=%v", pEntries, err)
	}
	if pEntries[0].InjectionDepth == nil || *pEntries[0].InjectionDepth != 3 ||
		pEntries[0].InjectionOrder == nil || *pEntries[0].InjectionOrder != 50 ||
		!slices.Equal(pEntries[0].InjectionTriggers, []string{"normal"}) ||
		!pEntries[0].ForbidOverrides {
		t.Fatalf("unexpected persisted preset entry fields: %+v", pEntries[0])
	}
	pFields := fieldStatusMap(resP.Report.Fields)
	if pFields["prompts"] != "imported" ||
		pFields["raw_json"] != "imported" ||
		pFields["temperature"] != "transformed" ||
		pFields["top_p"] != "transformed" ||
		pFields["new_chat_prompt"] != "unsupported" ||
		pFields["prompts.injection_depth"] != "runtime-partial" ||
		pFields["prompts.injection_trigger"] != "runtime-partial" ||
		pFields["prompts.forbid_overrides"] != "imported" {
		t.Fatalf("unexpected preset Report.Fields: %+v", pFields)
	}

	// Lorebook fields.
	lbJSON := []byte(`{"spec":"lorebook_v3","data":{"name":"LBFields","entries":[{"id":1,"comment":"D","content":"@@depth 1\nHi","enabled":true}]}}`)
	resLB, err := im.ImportFile(ctx, "lb.json", lbJSON)
	if err != nil {
		t.Fatalf("ImportFile lorebook: %v", err)
	}
	lbFields := fieldStatusMap(resLB.Report.Fields)
	if lbFields["name"] != "imported" || lbFields["entries.ccv3_decorators"] != "unsupported" || lbFields["entries.st_config"] != "unsupported" {
		t.Fatalf("unexpected lorebook Report.Fields: %+v", lbFields)
	}

	// Regex fields (preserves ADR-0003 minDepth drop).
	rxJSON := []byte(`[
		{"scriptName":"EditRule","findRegex":"/a/","replaceString":"b","placement":[2],"markdownOnly":true,"runOnEdit":true},
		{"scriptName":"DropRule","findRegex":"/x/","replaceString":"","placement":[2],"promptOnly":true,"minDepth":3}
	]`)
	resRX, err := im.ImportFile(ctx, "rx.json", rxJSON)
	if err != nil {
		t.Fatalf("ImportFile regex: %v", err)
	}
	rxFields := fieldStatusMap(resRX.Report.Fields)
	if rxFields["scripts"] != "runtime-partial" || rxFields["minDepth"] != "unsupported" || rxFields["runOnEdit"] != "runtime-partial" {
		t.Fatalf("unexpected regex Report.Fields: %+v", rxFields)
	}
}
