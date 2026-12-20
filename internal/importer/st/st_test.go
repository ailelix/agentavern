package st

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func buildTestPNG(t *testing.T, chunks map[string]string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var rawBuf bytes.Buffer
	if err := png.Encode(&rawBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	raw := rawBuf.Bytes()
	// Insert tEXt chunks right before the trailing IEND chunk (last 12 bytes).
	if len(raw) < 12 {
		t.Fatalf("encoded png too short: %d", len(raw))
	}
	head := raw[:len(raw)-12]
	iend := raw[len(raw)-12:]

	var out bytes.Buffer
	out.Write(head)
	for k, v := range chunks {
		var payload bytes.Buffer
		payload.WriteString(k)
		payload.WriteByte(0)
		payload.WriteString(v)
		writePNGChunk(&out, "tEXt", payload.Bytes())
	}
	out.Write(iend)
	return out.Bytes()
}

func writePNGChunk(out *bytes.Buffer, typ string, payload []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	out.Write(lenBuf[:])
	out.WriteString(typ)
	out.Write(payload)
	sum := crc32.NewIEEE()
	_, _ = sum.Write([]byte(typ))
	_, _ = sum.Write(payload)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], sum.Sum32())
	out.Write(crcBuf[:])
}

func TestParseCardFormats(t *testing.T) {
	v1 := []byte(`{"name":"AliceV1","description":"desc1","first_mes":"Hi v1"}`)
	c1, err := ParseCard("alice.json", v1)
	if err != nil {
		t.Fatalf("ParseCard V1: %v", err)
	}
	if c1.SourceFormat != "json_v1" || c1.Name != "AliceV1" || c1.FirstMes != "Hi v1" {
		t.Fatalf("unexpected V1 card: %+v", c1)
	}

	v2 := []byte(`{"spec":"chara_card_v2","spec_version":"2.0","name":"TopName","data":{"name":"AliceV2","first_mes":"Hi v2","tags":["t1"]}}`)
	c2, err := ParseCard("alice.json", v2)
	if err != nil {
		t.Fatalf("ParseCard V2: %v", err)
	}
	if c2.SourceFormat != "json_v2" || c2.Name != "AliceV2" || c2.FirstMes != "Hi v2" {
		t.Fatalf("unexpected V2 card: %+v", c2)
	}

	v3 := []byte(`{"spec":"chara_card_v3","spec_version":"3.0","name":"MirrorName","data":{"name":"AliceV3","first_mes":"Hi v3","system_prompt":"sys"}}`)
	c3, err := ParseCard("alice.json", v3)
	if err != nil {
		t.Fatalf("ParseCard V3: %v", err)
	}
	if c3.SourceFormat != "json_v3" || c3.Name != "AliceV3" || c3.SystemPrompt != "sys" {
		t.Fatalf("unexpected V3 card: %+v", c3)
	}

	// PNG with only chara (V2)
	pngV2 := buildTestPNG(t, map[string]string{
		"chara": base64.StdEncoding.EncodeToString(v2),
	})
	cp2, err := ParseCard("card.png", pngV2)
	if err != nil {
		t.Fatalf("ParseCard PNG chara: %v", err)
	}
	if cp2.SourceFormat != "png_v2" || cp2.Name != "AliceV2" || len(cp2.Avatar) != len(pngV2) {
		t.Fatalf("unexpected PNG V2 card: format=%s name=%s avatarLen=%d", cp2.SourceFormat, cp2.Name, len(cp2.Avatar))
	}

	// PNG with both chara and ccv3 -> must prefer ccv3
	pngBoth := buildTestPNG(t, map[string]string{
		"chara": base64.StdEncoding.EncodeToString(v2),
		"ccv3":  base64.StdEncoding.EncodeToString(v3),
	})
	cp3, err := ParseCard("card.png", pngBoth)
	if err != nil {
		t.Fatalf("ParseCard PNG both: %v", err)
	}
	if cp3.SourceFormat != "png_v3" || cp3.Name != "AliceV3" {
		t.Fatalf("expected ccv3 to win over chara, got format=%s name=%s", cp3.SourceFormat, cp3.Name)
	}

	// Corrupted PNG
	if _, err := ParseCard("bad.png", []byte("not a png")); err == nil {
		t.Fatalf("expected error for invalid PNG signature")
	}
	if _, err := ParseCard("trunc.png", pngV2[:20]); err == nil {
		t.Fatalf("expected error for truncated PNG")
	}
}

func TestParseBookStandaloneFlexibleStrings(t *testing.T) {
	data := []byte(`{
		"name":"Neutral book",
		"entries":{
			"10":{
				"uid":10,
				"comment":["", " \t ", "First title", "Ignored title"],
				"key":"alpha",
				"keysecondary":"beta",
				"content":"First content",
				"order":1
			},
			"20":{
				"uid":20,
				"comment":"Plain title",
				"key":["gamma", "delta"],
				"keysecondary":["epsilon"],
				"content":"Second content",
				"order":2
			}
		}
	}`)

	book, err := ParseBook(data)
	if err != nil {
		t.Fatalf("ParseBook: %v", err)
	}
	if book.Name != "Neutral book" {
		t.Fatalf("Name = %q, want Neutral book", book.Name)
	}
	want := []struct {
		title     string
		keys      []string
		secondary []string
	}{
		{title: "First title", keys: []string{"alpha"}, secondary: []string{"beta"}},
		{title: "Plain title", keys: []string{"gamma", "delta"}, secondary: []string{"epsilon"}},
	}
	if len(book.Entries) != len(want) {
		t.Fatalf("len(Entries) = %d, want %d", len(book.Entries), len(want))
	}
	for i, w := range want {
		entry := book.Entries[i]
		if entry.Title != w.title || !slices.Equal(entry.Keys, w.keys) || !slices.Equal(entry.SecondaryKeys, w.secondary) {
			t.Errorf("Entries[%d] = title %q, keys %v, secondary %v; want %q, %v, %v", i, entry.Title, entry.Keys, entry.SecondaryKeys, w.title, w.keys, w.secondary)
		}
	}

	for _, tc := range []struct {
		name  string
		field string
	}{
		{name: "comment", field: `"comment":42`},
		{name: "key", field: `"key":42`},
		{name: "keysecondary", field: `"keysecondary":false`},
	} {
		t.Run("rejects_"+tc.name, func(t *testing.T) {
			invalid := []byte(`{"entries":[{` + tc.field + `}]}`)
			if _, err := ParseBook(invalid); err == nil {
				t.Fatalf("ParseBook accepted non-string %s", tc.name)
			}
		})
	}
}

func TestZoneOf(t *testing.T) {
	cases := []struct {
		name     string
		constant bool
		pos      int
		want     string
	}{
		{"const_pos0", true, 0, "prefix"},
		{"const_pos1", true, 1, "prefix"},
		{"const_pos2", true, 2, "tail"},
		{"const_pos3", true, 3, "tail"},
		{"const_pos4", true, 4, "tail"},
		{"const_pos5", true, 5, "tail"},
		{"const_pos6", true, 6, "tail"},
		{"const_pos7_outlet", true, 7, "search"},
		{"nonconst_pos0", false, 0, "search"},
		{"nonconst_pos1", false, 1, "search"},
		{"nonconst_pos4", false, 4, "search"},
		{"nonconst_pos7", false, 7, "search"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ZoneOf(BookEntry{Constant: tc.constant, Position: tc.pos})
			if got != tc.want {
				t.Fatalf("ZoneOf(constant=%v, pos=%d) = %q, want %q", tc.constant, tc.pos, got, tc.want)
			}
		})
	}
}

func TestParsePresetCleanSample(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "preset.json"))
	if err != nil {
		t.Fatalf("read sample preset: %v", err)
	}
	p, err := ParsePreset(data)
	if err != nil {
		t.Fatalf("ParsePreset: %v", err)
	}

	wantSkipped := []string{"agentTask"}
	if !slices.Equal(p.SkippedMarkers, wantSkipped) {
		t.Fatalf("SkippedMarkers = %v, want %v", p.SkippedMarkers, wantSkipped)
	}

	zones := map[string]string{}
	roles := map[string]string{}
	markers := map[string]bool{}
	for _, e := range p.Entries {
		zones[e.Identifier] = e.Zone
		roles[e.Identifier] = e.OriginalRole
		markers[e.Identifier] = e.Marker
	}
	if !markers["charDescription"] || !markers["agentTask"] || !markers["chatHistory"] {
		t.Fatalf("expected all marker entries retained with Marker=true, got %v", markers)
	}
	if markers["sys-before"] || markers["after-1"] {
		t.Fatalf("expected non-marker entries to have Marker=false")
	}
	if zones["cfg-vars"] != "before" || zones["sys-before"] != "before" || zones["disabled-before"] != "before" {
		t.Fatalf("expected pre-history entries in before zone, got %v", zones)
	}
	if zones["inj-depth"] != "after" {
		t.Fatalf("expected injection_position=1 entry in after zone, got %q", zones["inj-depth"])
	}
	if zones["after-1"] != "after" || zones["prefill-assistant"] != "after" {
		t.Fatalf("expected post-history entries in after zone, got %v", zones)
	}
	if roles["prefill-assistant"] != "assistant" {
		t.Fatalf("expected assistant role preserved, got %q", roles["prefill-assistant"])
	}

	if len(p.RegexScripts) != 1 || p.RegexScripts[0].Name != "FormatDialogue" {
		t.Fatalf("expected 1 surviving regex script FormatDialogue, got %+v", p.RegexScripts)
	}
	if !slices.Equal(p.DroppedRegex, []string{"TrimOldFloors"}) {
		t.Fatalf("DroppedRegex = %v, want [TrimOldFloors]", p.DroppedRegex)
	}
}

func TestParseBookLorebookV3Envelope(t *testing.T) {
	arrayJSON := []byte(`{
		"spec": "lorebook_v3",
		"data": {
			"name": "V3 Array Book",
			"entries": [
				{
					"id": 7,
					"keys": ["star"],
					"secondary_keys": ["sky"],
					"comment": "Star Entry",
					"name": "Fallback",
					"content": "Stars shine.",
					"constant": true,
					"enabled": false,
					"insertion_order": 20,
					"position": "after_char",
					"extensions": { "position": 4, "depth": 3 }
				},
				{
					"id": 3,
					"keys": ["moon"],
					"name": "Moon Name",
					"content": "Moon glows.",
					"insertion_order": 5,
					"position": "after_char"
				}
			]
		}
	}`)
	b, err := ParseBook(arrayJSON)
	if err != nil {
		t.Fatalf("ParseBook lorebook_v3 array: %v", err)
	}
	if b.Name != "V3 Array Book" || len(b.Entries) != 2 {
		t.Fatalf("unexpected v3 array book: %+v", b)
	}
	e0 := b.Entries[0]
	if e0.SourceUID != 7 || e0.Title != "Star Entry" || !slices.Equal(e0.Keys, []string{"star"}) || !slices.Equal(e0.SecondaryKeys, []string{"sky"}) || e0.Content != "Stars shine." || !e0.Constant || e0.Enabled || e0.Order != 20 || e0.Position != 4 || e0.Depth == nil || *e0.Depth != 3 {
		t.Fatalf("unexpected v3 array entry[0]: %+v", e0)
	}
	e1 := b.Entries[1]
	if e1.SourceUID != 3 || e1.Title != "Moon Name" || !e1.Enabled || e1.Order != 5 || e1.Position != 1 || e1.Depth != nil {
		t.Fatalf("unexpected v3 array entry[1]: %+v", e1)
	}

	mapJSON := []byte(`{
		"spec": "lorebook_v3",
		"data": {
			"name": "V3 Map Book",
			"entries": {
				"b": { "id": 2, "keys": ["b"], "name": "Second", "content": "B", "insertion_order": 20, "position": "before_char" },
				"a": { "id": 1, "keys": ["a"], "comment": "First", "content": "A", "insertion_order": 10, "position": "after_char" }
			}
		}
	}`)
	bm, err := ParseBook(mapJSON)
	if err != nil {
		t.Fatalf("ParseBook lorebook_v3 map: %v", err)
	}
	if bm.Name != "V3 Map Book" || len(bm.Entries) != 2 {
		t.Fatalf("unexpected v3 map book: %+v", bm)
	}
	if bm.Entries[0].Title != "First" || bm.Entries[0].Position != 1 || bm.Entries[1].Title != "Second" || bm.Entries[1].Position != 0 {
		t.Fatalf("unexpected v3 map entry order/fields: %+v", bm.Entries)
	}
}

func TestParseRegexScriptsMinDepthPolicy(t *testing.T) {
	raw := []byte(`[
		{"scriptName":"DisplayOnlyDepth","findRegex":"/abc/g","replaceString":"xyz","minDepth":2,"maxDepth":10,"placement":[2],"markdownOnly":true,"promptOnly":false},
		{"scriptName":"PromptOnlyDepth","findRegex":"/.*/s","replaceString":"","minDepth":5,"maxDepth":null,"placement":[2],"markdownOnly":false,"promptOnly":true},
		{"scriptName":"BothFlagsDepth","findRegex":"/foo/g","replaceString":"bar","minDepth":1,"placement":[2],"markdownOnly":true,"promptOnly":true},
		{"scriptName":"NeitherFlagDepth","findRegex":"/baz/g","replaceString":"","minDepth":1,"placement":[2],"markdownOnly":false,"promptOnly":false}
	]`)
	res, err := ParseRegexScripts(raw)
	if err != nil {
		t.Fatalf("ParseRegexScripts: %v", err)
	}
	if len(res.Scripts) != 1 || res.Scripts[0].Name != "DisplayOnlyDepth" || !res.Scripts[0].DisplayOnly || res.Scripts[0].PromptOnly || res.Scripts[0].MinDepth == nil || *res.Scripts[0].MinDepth != 2 || res.Scripts[0].MaxDepth == nil || *res.Scripts[0].MaxDepth != 10 {
		t.Fatalf("expected only DisplayOnlyDepth preserved with MinDepth=2, got %+v", res.Scripts)
	}
	wantDropped := []string{"PromptOnlyDepth", "BothFlagsDepth", "NeitherFlagDepth"}
	if !slices.Equal(res.Dropped, wantDropped) {
		t.Fatalf("Dropped = %v, want %v", res.Dropped, wantDropped)
	}
	if len(res.Warnings) != 3 {
		t.Fatalf("expected 3 warnings for dropped prompt-affecting minDepth scripts, got %v", res.Warnings)
	}
}

func buildTestZIP(t *testing.T, files map[string][]byte) []byte {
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

func TestParseCHARXAndSafety(t *testing.T) {
	iconBytes := []byte("PNG-ICON-BYTES")
	bgBytes := []byte("WEBP-BG-BYTES")
	cardJSON := []byte(`{
		"spec": "chara_card_v3",
		"spec_version": "3.0",
		"data": {
			"name": "CharxHero",
			"first_mes": "Hello CHARX",
			"assets": [
				{"type":"icon","uri":"embeded://assets/icon.png","name":"main","ext":"png"},
				{"type":"background","uri":"embedded://assets/bg.webp","name":"tavern","ext":""},
				{"type":"emotion","uri":"https://example.com/smile.png","name":"smile","ext":"png"},
				{"type":"icon","uri":"embeded://assets/missing.png","name":"alt","ext":"png"}
			]
		}
	}`)
	validZIP := buildTestZIP(t, map[string][]byte{
		"card.json":       cardJSON,
		"assets/icon.png": iconBytes,
		"assets/bg.webp":  bgBytes,
	})

	if !IsCHARX(validZIP) {
		t.Fatalf("expected IsCHARX=true for valid charx")
	}
	if IsCHARX([]byte(`{"spec":"chara_card_v3"}`)) {
		t.Fatalf("expected IsCHARX=false for plain JSON")
	}
	noCardZIP := buildTestZIP(t, map[string][]byte{"assets/icon.png": iconBytes})
	if IsCHARX(noCardZIP) {
		t.Fatalf("expected IsCHARX=false when root card.json is missing")
	}

	card, err := ParseCHARX(validZIP)
	if err != nil {
		t.Fatalf("ParseCHARX: %v", err)
	}
	if card.SourceFormat != "charx_v3" || card.SpecVersion != "3.0" || card.Name != "CharxHero" {
		t.Fatalf("unexpected charx card meta: format=%q spec=%q name=%q", card.SourceFormat, card.SpecVersion, card.Name)
	}
	if len(card.Assets) != 4 {
		t.Fatalf("len(Assets) = %d, want 4", len(card.Assets))
	}
	if !bytes.Equal(card.Assets[0].Data, iconBytes) || card.Assets[0].Ext != "png" {
		t.Fatalf("unexpected icon asset: ext=%q len=%d", card.Assets[0].Ext, len(card.Assets[0].Data))
	}
	if !bytes.Equal(card.Assets[1].Data, bgBytes) || card.Assets[1].Ext != "webp" {
		t.Fatalf("unexpected bg asset: ext=%q len=%d", card.Assets[1].Ext, len(card.Assets[1].Data))
	}
	if len(card.Assets[2].Data) != 0 || len(card.Assets[3].Data) != 0 {
		t.Fatalf("expected remote and missing assets to have empty Data")
	}
	if len(card.Warnings) != 1 || !strings.Contains(card.Warnings[0], "missing.png") {
		t.Fatalf("expected missing asset warning, got %v", card.Warnings)
	}

	// Table-driven safety rejections.
	tooMany := make(map[string][]byte, MaxCHARXEntries+2)
	tooMany["card.json"] = cardJSON
	for i := 0; i < MaxCHARXEntries+1; i++ {
		tooMany[fmt.Sprintf("f/%d.txt", i)] = []byte("x")
	}
	cases := []struct {
		name string
		data []byte
	}{
		{"zip_slip_dotdot", buildTestZIP(t, map[string][]byte{"card.json": cardJSON, "../evil.txt": []byte("x")})},
		{"zip_slip_nested", buildTestZIP(t, map[string][]byte{"card.json": cardJSON, "a/../../evil.txt": []byte("x")})},
		{"zip_slip_abs", buildTestZIP(t, map[string][]byte{"card.json": cardJSON, "/etc/passwd": []byte("x")})},
		{"zip_slip_backslash", buildTestZIP(t, map[string][]byte{"card.json": cardJSON, `..\evil.txt`: []byte("x")})},
		{"zip_slip_uri", buildTestZIP(t, map[string][]byte{"card.json": []byte(`{"spec":"chara_card_v3","data":{"name":"Bad","first_mes":"x","assets":[{"type":"icon","uri":"embeded://../secret.txt","name":"main","ext":"txt"}]}}`)})},
		{"too_many_entries", buildTestZIP(t, tooMany)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseCHARX(tc.data); !errors.Is(err, ErrUnsafeCHARX) {
				t.Fatalf("ParseCHARX(%s) err = %v, want ErrUnsafeCHARX", tc.name, err)
			}
		})
	}
}

func TestParseCardV3MetadataAndTimestamps(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		wantSpec     string
		wantNick     string
		wantCreator  string
		wantVer      string
		wantGroup    []string
		wantSources  []string
		wantCreated  *int64
		wantModified *int64
	}{
		{
			name: "v3_ms_and_full_meta",
			raw: `{
				"spec":"chara_card_v3",
				"data":{
					"name":"Nova",
					"first_mes":"Hi",
					"nickname":"Nov",
					"creator":"Alice",
					"character_version":"1.2.3",
					"group_only_greetings":["Group hi"],
					"source":["https://example.com/card"],
					"creation_date":1735689600000,
					"modification_date":"1735776000000"
				}
			}`,
			wantSpec:     "3.0",
			wantNick:     "Nov",
			wantCreator:  "Alice",
			wantVer:      "1.2.3",
			wantGroup:    []string{"Group hi"},
			wantSources:  []string{"https://example.com/card"},
			wantCreated:  ptrInt64(1735689600),
			wantModified: ptrInt64(1735776000),
		},
		{
			name: "v2_seconds_and_default_spec",
			raw: `{
				"spec":"chara_card_v2",
				"data":{
					"name":"Echo",
					"first_mes":"Hello",
					"creator":"Bob",
					"character_version":"2",
					"creation_date":1700000000,
					"modification_date":null
				}
			}`,
			wantSpec:     "2.0",
			wantCreator:  "Bob",
			wantVer:      "2",
			wantCreated:  ptrInt64(1700000000),
			wantModified: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseCard("card.json", []byte(tc.raw))
			if err != nil {
				t.Fatalf("ParseCard: %v", err)
			}
			if c.SpecVersion != tc.wantSpec || c.Nickname != tc.wantNick || c.Creator != tc.wantCreator || c.CharacterVersion != tc.wantVer {
				t.Fatalf("meta mismatch: got spec=%q nick=%q creator=%q ver=%q", c.SpecVersion, c.Nickname, c.Creator, c.CharacterVersion)
			}
			if !slices.Equal(c.GroupOnlyGreetings, tc.wantGroup) || !slices.Equal(c.SourceURLs, tc.wantSources) {
				t.Fatalf("slice meta mismatch: group=%v source=%v", c.GroupOnlyGreetings, c.SourceURLs)
			}
			if (c.CreationDate == nil) != (tc.wantCreated == nil) || (c.CreationDate != nil && *c.CreationDate != *tc.wantCreated) {
				t.Fatalf("CreationDate = %v, want %v", c.CreationDate, tc.wantCreated)
			}
			if (c.ModificationDate == nil) != (tc.wantModified == nil) || (c.ModificationDate != nil && *c.ModificationDate != *tc.wantModified) {
				t.Fatalf("ModificationDate = %v, want %v", c.ModificationDate, tc.wantModified)
			}
		})
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestParseBookCCV3DecoratorsPreserved(t *testing.T) {
	content := strings.Join([]string{
		"@@activate",
		"@@dont_activate",
		"@@depth 2",
		"@@@depth 4",
		"@@role system",
		"@@scan_depth 5",
		"@@position after_char",
		"@@additional_keys foo,bar",
		"@@exclude_keys baz",
		"@@activate_only_after 3",
		"@@activate_only_every 2",
		"@@keep_activate_after_match",
		"@@ignore_on_max_context",
		"@@instruct_depth 1",
		"@@reverse_depth 2",
		"@@is_greeting 0",
		"@@dont_activate_after_match",
		"Body stays intact.",
	}, "\n")
	wantDecs := []string{
		"@@depth 2",
		"@@@depth 4",
		"@@role system",
		"@@scan_depth 5",
		"@@position after_char",
		"@@additional_keys foo,bar",
		"@@exclude_keys baz",
		"@@activate_only_after 3",
		"@@activate_only_every 2",
		"@@keep_activate_after_match",
		"@@ignore_on_max_context",
		"@@instruct_depth 1",
		"@@reverse_depth 2",
		"@@is_greeting 0",
		"@@dont_activate_after_match",
	}

	raw, err := json.Marshal(map[string]any{
		"spec": "lorebook_v3",
		"data": map[string]any{
			"name": "DecBook",
			"entries": []map[string]any{
				{"id": 1, "comment": "Dec", "content": content, "enabled": true},
				{"id": 2, "comment": "PTOnly", "content": "@@activate\n@@if true\nHello", "enabled": true},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	book, err := ParseBook(raw)
	if err != nil {
		t.Fatalf("ParseBook: %v", err)
	}
	if book.Entries[0].Content != content {
		t.Fatalf("Content must not be stripped!\ngot:  %q\nwant: %q", book.Entries[0].Content, content)
	}
	if book.Entries[0].STConfig == nil || book.Entries[0].STConfig.Extra == nil {
		t.Fatalf("expected STConfig.Extra.ccv3_decorators")
	}
	gotDecs, ok := book.Entries[0].STConfig.Extra["ccv3_decorators"].([]string)
	if !ok || !slices.Equal(gotDecs, wantDecs) {
		t.Fatalf("ccv3_decorators = %#v\nwant %#v", book.Entries[0].STConfig.Extra["ccv3_decorators"], wantDecs)
	}
	if book.Entries[1].STConfig != nil && book.Entries[1].STConfig.Extra != nil {
		if _, leaked := book.Entries[1].STConfig.Extra["ccv3_decorators"]; leaked {
			t.Fatalf("PT-only decorators must not be classified as ccv3_decorators: %#v", book.Entries[1].STConfig.Extra)
		}
	}
}

func TestParsePresetExtendedFields(t *testing.T) {
	raw := []byte(`{
		"name": "ExtPreset",
		"temperature": 0.8,
		"prompts": [
			{
				"identifier": "p1",
				"name": "DepthPrompt",
				"role": "system",
				"content": "hello",
				"injection_position": 1,
				"injection_depth": 4,
				"injection_order": 100,
				"injection_trigger": ["normal", "continue"],
				"forbid_overrides": true
			},
			{"identifier": "chatHistory", "name": "Chat History", "marker": true}
		],
		"prompt_order": [
			{"character_id": 100001, "order": [{"identifier": "p1", "enabled": true}, {"identifier": "chatHistory", "enabled": true}]}
		]
	}`)
	p, err := ParsePreset(raw)
	if err != nil {
		t.Fatalf("ParsePreset: %v", err)
	}
	e := p.Entries[0]
	if e.InjectionDepth == nil || *e.InjectionDepth != 4 ||
		e.InjectionOrder == nil || *e.InjectionOrder != 100 ||
		!slices.Equal(e.InjectionTriggers, []string{"normal", "continue"}) ||
		!e.ForbidOverrides {
		t.Fatalf("unexpected preset extended fields: %+v", e)
	}
}

func TestParseChatImport(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"user_name":"You","character_name":"Bot","create_date":"2026-01-01","chat_metadata":{"note":"x"}}`,
		`{"name":"You","is_user":true,"is_system":false,"mes":"Hi!","send_date":"2026-01-01 12:00","extra":{"k":"v"}}`,
		`{"name":"Bot","is_user":false,"is_system":false,"mes":"Hello there","swipes":["Hello there","Hey!"],"swipe_id":1,"variables":[{"hp":100},{"hp":90}],"extra":{"mvu":{}}}`,
		`{"name":"System","is_user":false,"is_system":true,"mes":"Narration","send_date":1735689600}`,
	}, "\n")

	msgs, err := ParseChatImport([]byte(jsonl))
	if err != nil {
		t.Fatalf("ParseChatImport JSONL: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("len(msgs) = %d, want 3", len(msgs))
	}
	if msgs[0].Role != "user" || !msgs[0].IsUser || msgs[0].Mes != "Hi!" || msgs[0].SendDate != "2026-01-01 12:00" {
		t.Fatalf("unexpected msg[0]: %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || msgs[1].SwipeID != 1 || !slices.Equal(msgs[1].Swipes, []string{"Hello there", "Hey!"}) || len(msgs[1].Variables) == 0 || len(msgs[1].Extra) == 0 {
		t.Fatalf("unexpected msg[1]: %+v", msgs[1])
	}
	if msgs[2].Role != "system" || !msgs[2].IsSystem || msgs[2].SendDate != "1735689600" {
		t.Fatalf("unexpected msg[2]: %+v", msgs[2])
	}

	// JSON array format.
	jsonArr := `[{"name":"You","is_user":true,"mes":"Array hi"},{"name":"Bot","is_user":false,"mes":"Array yo"}]`
	arrMsgs, err := ParseChatImport([]byte(jsonArr))
	if err != nil {
		t.Fatalf("ParseChatImport JSON array: %v", err)
	}
	if len(arrMsgs) != 2 || arrMsgs[0].Role != "user" || arrMsgs[1].Role != "assistant" {
		t.Fatalf("unexpected array msgs: %+v", arrMsgs)
	}

	// Invalid / empty inputs.
	for _, tc := range []struct {
		name string
		data string
	}{
		{"empty", "   \n  "},
		{"bad_jsonl_line", `{"mes":"ok"}` + "\nnot-json"},
		{"bad_json_array", `[{"mes":"unclosed"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseChatImport([]byte(tc.data)); !errors.Is(err, ErrInvalidChatImport) {
				t.Fatalf("ParseChatImport(%s) err = %v, want ErrInvalidChatImport", tc.name, err)
			}
		})
	}
}

func buildTestPNGWithITXt(t *testing.T, keyword string, text []byte, compressed bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var rawBuf bytes.Buffer
	if err := png.Encode(&rawBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	raw := rawBuf.Bytes()
	head := raw[:len(raw)-12]
	iend := raw[len(raw)-12:]

	var payload bytes.Buffer
	payload.WriteString(keyword)
	payload.WriteByte(0) // null terminator
	if compressed {
		payload.WriteByte(1) // compression flag
	} else {
		payload.WriteByte(0)
	}
	payload.WriteByte(0) // compression method (zlib)
	payload.WriteByte(0) // language tag terminator
	payload.WriteByte(0) // translated keyword terminator
	if compressed {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		if _, err := zw.Write(text); err != nil {
			t.Fatalf("zlib write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zlib close: %v", err)
		}
		payload.Write(zbuf.Bytes())
	} else {
		payload.Write(text)
	}

	var out bytes.Buffer
	out.Write(head)
	writePNGChunk(&out, "iTXt", payload.Bytes())
	out.Write(iend)
	return out.Bytes()
}

func TestParsePNGITXtDecompressionBombRejected(t *testing.T) {
	// Valid small compressed iTXt chunk still parses cleanly.
	v3 := []byte(`{"spec":"chara_card_v3","spec_version":"3.0","data":{"name":"ZlibAlice","first_mes":"Hi"}}`)
	validPNG := buildTestPNGWithITXt(t, "ccv3", []byte(base64.StdEncoding.EncodeToString(v3)), true)
	card, err := ParseCard("valid_itxt.png", validPNG)
	if err != nil {
		t.Fatalf("expected valid compressed iTXt PNG to parse, got err: %v", err)
	}
	if card.Name != "ZlibAlice" || card.SourceFormat != "png_v3" {
		t.Fatalf("unexpected card from compressed iTXt: name=%q format=%q", card.Name, card.SourceFormat)
	}

	// Oversized compressed payload (> 20 MiB decompressed) compresses to ~20 KiB on wire
	// but must be cleanly rejected with ErrInvalidCard.
	bombPayload := bytes.Repeat([]byte("A"), int(maxPNGChunkDecodedBytes)+1)
	bombPNG := buildTestPNGWithITXt(t, "chara", bombPayload, true)
	_, err = ParseCard("bomb.png", bombPNG)
	if err == nil {
		t.Fatalf("expected oversized compressed iTXt chunk to be rejected")
	}
	if !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("err = %v, want wrapping ErrInvalidCard", err)
	}
	if !strings.Contains(err.Error(), "decompressed limit") {
		t.Fatalf("expected clear limit error message, got: %v", err)
	}
}
