package st

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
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
