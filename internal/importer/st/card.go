// Package st parses SillyTavern character cards, lorebooks, presets, and regex scripts
// into normalized intermediate structures without touching the database.
package st

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	msTimestampThreshold    int64 = 1_000_000_000_000 // > 1e12 treated as milliseconds
	maxPNGChunkDecodedBytes int64 = 20 << 20          // 20 MiB cap for decompressed PNG iTXt chunk
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// ErrInvalidCard indicates malformed or unrecognized card input.
var ErrInvalidCard = errors.New("invalid character card")

// Card is the normalized V3 representation of a parsed SillyTavern character card.
type Card struct {
	Name                    string
	Description             string
	Personality             string
	Scenario                string
	FirstMes                string
	AltGreetings            []string
	MesExample              string
	SystemPrompt            string
	PostHistoryInstructions string
	CreatorNotes            string
	Tags                    []string
	CharacterBook           *Book
	Extensions              map[string]json.RawMessage
	SourceFormat            string // png_v2 | png_v3 | json_v1 | json_v2 | json_v3 | charx_v2 | charx_v3
	SpecVersion             string
	Nickname                string
	Creator                 string
	CharacterVersion        string
	GroupOnlyGreetings      []string
	SourceURLs              []string
	Assets                  []CardAsset
	CreationDate            *int64
	ModificationDate        *int64
	Warnings                []string
	Raw                     []byte // raw card JSON
	Avatar                  []byte // original PNG bytes when imported from PNG
}

// ParseCard parses a SillyTavern character card from CHARX (ZIP), PNG, or JSON bytes.
func ParseCard(filename string, data []byte) (*Card, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidCard)
	}

	if bytes.HasPrefix(data, zipMagic) || strings.EqualFold(filepath.Ext(filename), ".charx") {
		return ParseCHARX(data)
	}

	isPNG := bytes.HasPrefix(data, pngSignature) || strings.EqualFold(filepath.Ext(filename), ".png")
	if isPNG {
		rawJSON, versionTag, err := extractCardJSONFromPNG(data)
		if err != nil {
			return nil, err
		}
		card, specVer, err := parseCardJSON(rawJSON)
		if err != nil {
			return nil, err
		}
		if versionTag == "ccv3" || specVer == "v3" {
			card.SourceFormat = "png_v3"
		} else {
			card.SourceFormat = "png_v2"
		}
		card.Avatar = bytes.Clone(data)
		return card, nil
	}

	card, specVer, err := parseCardJSON(data)
	if err != nil {
		return nil, err
	}
	card.SourceFormat = "json_" + specVer
	return card, nil
}

func extractCardJSONFromPNG(data []byte) (rawJSON []byte, tag string, err error) {
	if !bytes.HasPrefix(data, pngSignature) {
		return nil, "", fmt.Errorf("%w: invalid PNG signature", ErrInvalidCard)
	}

	pos := len(pngSignature)
	var seenIHDR, seenIEND bool
	var charaPayload, ccv3Payload string

	for pos < len(data) {
		if pos+8 > len(data) {
			return nil, "", fmt.Errorf("%w: truncated PNG chunk header", ErrInvalidCard)
		}
		length := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		chunkType := string(data[pos+4 : pos+8])
		pos += 8
		if length < 0 || pos+length+4 > len(data) {
			return nil, "", fmt.Errorf("%w: invalid PNG chunk %q length", ErrInvalidCard, chunkType)
		}
		payload := data[pos : pos+length]
		pos += length + 4 // skip payload + CRC

		if chunkType == "IHDR" {
			seenIHDR = true
		}
		if chunkType == "IEND" {
			seenIEND = true
			break
		}
		switch chunkType {
		case "tEXt":
			if k, v, ok := parsePNGText(payload); ok {
				switch strings.ToLower(k) {
				case "ccv3":
					ccv3Payload = v
				case "chara":
					charaPayload = v
				}
			}
		case "iTXt":
			k, v, ok, err := parsePNGITXt(payload)
			if err != nil {
				return nil, "", err
			}
			if ok {
				switch strings.ToLower(k) {
				case "ccv3":
					ccv3Payload = v
				case "chara":
					charaPayload = v
				}
			}
		}
	}

	if !seenIHDR || !seenIEND {
		return nil, "", fmt.Errorf("%w: missing IHDR or IEND chunk", ErrInvalidCard)
	}

	chosen := ccv3Payload
	chosenTag := "ccv3"
	if chosen == "" {
		chosen = charaPayload
		chosenTag = "chara"
	}
	if chosen == "" {
		return nil, "", fmt.Errorf("%w: no chara or ccv3 metadata in PNG", ErrInvalidCard)
	}

	decoded, err := decodeBase64Flexible(chosen)
	if err != nil {
		return nil, "", fmt.Errorf("%w: decode base64 %s: %v", ErrInvalidCard, chosenTag, err)
	}
	return decoded, chosenTag, nil
}

func parsePNGText(payload []byte) (keyword, text string, ok bool) {
	idx := bytes.IndexByte(payload, 0)
	if idx < 0 {
		return "", "", false
	}
	return string(payload[:idx]), string(payload[idx+1:]), true
}

func parsePNGITXt(payload []byte) (keyword, text string, ok bool, err error) {
	idx := bytes.IndexByte(payload, 0)
	if idx < 0 || idx+3 > len(payload) {
		return "", "", false, nil
	}
	keyword = string(payload[:idx])
	compFlag := payload[idx+1]
	rest := payload[idx+3:] // skip compFlag + compMethod

	// skip language tag and translated keyword (2 null-terminated strings)
	for i := 0; i < 2; i++ {
		n := bytes.IndexByte(rest, 0)
		if n < 0 {
			return "", "", false, nil
		}
		rest = rest[n+1:]
	}
	if compFlag == 1 {
		r, err := zlib.NewReader(bytes.NewReader(rest))
		if err != nil {
			return "", "", false, nil
		}
		defer r.Close()
		out, err := io.ReadAll(io.LimitReader(r, maxPNGChunkDecodedBytes+1))
		if err != nil {
			return "", "", false, nil
		}
		if int64(len(out)) > maxPNGChunkDecodedBytes {
			return "", "", false, fmt.Errorf("%w: PNG iTXt chunk %q exceeds %d bytes decompressed limit", ErrInvalidCard, keyword, maxPNGChunkDecodedBytes)
		}
		return keyword, string(out), true, nil
	}
	return keyword, string(rest), true, nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	clean := strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(clean, "="))
}

type rawCardEnvelope struct {
	Spec        string          `json:"spec"`
	SpecVersion string          `json:"spec_version"`
	Data        json.RawMessage `json:"data"`
}

type rawCardFields struct {
	Name                    string                     `json:"name"`
	Description             string                     `json:"description"`
	Personality             string                     `json:"personality"`
	Scenario                string                     `json:"scenario"`
	FirstMes                string                     `json:"first_mes"`
	AltGreetings            []string                   `json:"alternate_greetings"`
	MesExample              string                     `json:"mes_example"`
	SystemPrompt            string                     `json:"system_prompt"`
	PostHistoryInstructions string                     `json:"post_history_instructions"`
	CreatorNotes            string                     `json:"creator_notes"`
	Tags                    []string                   `json:"tags"`
	Nickname                string                     `json:"nickname"`
	Creator                 string                     `json:"creator"`
	CharacterVersion        string                     `json:"character_version"`
	GroupOnlyGreetings      []string                   `json:"group_only_greetings"`
	SourceURLs              []string                   `json:"source"`
	Assets                  []CardAsset                `json:"assets"`
	CreationDate            json.RawMessage            `json:"creation_date"`
	ModificationDate        json.RawMessage            `json:"modification_date"`
	CharacterBook           json.RawMessage            `json:"character_book"`
	Extensions              map[string]json.RawMessage `json:"extensions"`
}

func parseCardJSON(raw []byte) (*Card, string, error) {
	var env rawCardEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidCard, err)
	}

	var specVer string
	var payload []byte
	switch env.Spec {
	case "chara_card_v3":
		specVer = "v3"
		payload = env.Data
	case "chara_card_v2":
		specVer = "v2"
		payload = env.Data
	case "":
		var topKeys map[string]json.RawMessage
		if err := json.Unmarshal(raw, &topKeys); err != nil {
			return nil, "", fmt.Errorf("%w: %v", ErrInvalidCard, err)
		}
		_, hasName := topKeys["name"]
		_, hasFirstMes := topKeys["first_mes"]
		if !hasName || !hasFirstMes {
			return nil, "", fmt.Errorf("%w: missing spec or v1 fields (name, first_mes)", ErrInvalidCard)
		}
		specVer = "v1"
		payload = raw
	default:
		return nil, "", fmt.Errorf("%w: unsupported spec %q", ErrInvalidCard, env.Spec)
	}

	if len(bytes.TrimSpace(payload)) == 0 || string(bytes.TrimSpace(payload)) == "null" {
		return nil, "", fmt.Errorf("%w: missing card data object", ErrInvalidCard)
	}

	var f rawCardFields
	if err := json.Unmarshal(payload, &f); err != nil {
		return nil, "", fmt.Errorf("%w: decode fields: %v", ErrInvalidCard, err)
	}

	var book *Book
	if trimmed := bytes.TrimSpace(f.CharacterBook); len(trimmed) > 0 && string(trimmed) != "null" {
		var err error
		book, err = parseEmbeddedBook(trimmed)
		if err != nil {
			return nil, "", fmt.Errorf("%w: character_book: %v", ErrInvalidCard, err)
		}
	}

	specVersion := strings.TrimSpace(env.SpecVersion)
	if specVersion == "" {
		switch specVer {
		case "v3":
			specVersion = "3.0"
		case "v2":
			specVersion = "2.0"
		case "v1":
			specVersion = "1.0"
		}
	}

	var creationDate *int64
	if ts, ok := normalizeUnixSeconds(f.CreationDate); ok {
		creationDate = &ts
	}
	var modificationDate *int64
	if ts, ok := normalizeUnixSeconds(f.ModificationDate); ok {
		modificationDate = &ts
	}

	return &Card{
		Name:                    f.Name,
		Description:             f.Description,
		Personality:             f.Personality,
		Scenario:                f.Scenario,
		FirstMes:                f.FirstMes,
		AltGreetings:            f.AltGreetings,
		MesExample:              f.MesExample,
		SystemPrompt:            f.SystemPrompt,
		PostHistoryInstructions: f.PostHistoryInstructions,
		CreatorNotes:            f.CreatorNotes,
		Tags:                    f.Tags,
		CharacterBook:           book,
		Extensions:              f.Extensions,
		SpecVersion:             specVersion,
		Nickname:                f.Nickname,
		Creator:                 f.Creator,
		CharacterVersion:        f.CharacterVersion,
		GroupOnlyGreetings:      f.GroupOnlyGreetings,
		SourceURLs:              f.SourceURLs,
		Assets:                  f.Assets,
		CreationDate:            creationDate,
		ModificationDate:        modificationDate,
		Raw:                     bytes.Clone(raw),
	}, specVer, nil
}

func normalizeUnixSeconds(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return 0, false
	}
	normalize := func(v int64) int64 {
		if v > msTimestampThreshold {
			return v / 1000
		}
		return v
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err == nil {
		return normalize(v), true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return normalize(int64(f)), true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normalize(n), true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return normalize(int64(f)), true
		}
	}
	return 0, false
}
