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
	"path/filepath"
	"strings"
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
	SourceFormat            string // png_v2 | png_v3 | json_v1 | json_v2 | json_v3
	Raw                     []byte // raw card JSON
	Avatar                  []byte // original PNG bytes when imported from PNG
}

// ParseCard parses a SillyTavern character card from PNG or JSON bytes.
func ParseCard(filename string, data []byte) (*Card, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidCard)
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
			if k, v, ok := parsePNGITXt(payload); ok {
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

func parsePNGITXt(payload []byte) (keyword, text string, ok bool) {
	idx := bytes.IndexByte(payload, 0)
	if idx < 0 || idx+3 > len(payload) {
		return "", "", false
	}
	keyword = string(payload[:idx])
	compFlag := payload[idx+1]
	rest := payload[idx+3:] // skip compFlag + compMethod

	// skip language tag and translated keyword (2 null-terminated strings)
	for i := 0; i < 2; i++ {
		n := bytes.IndexByte(rest, 0)
		if n < 0 {
			return "", "", false
		}
		rest = rest[n+1:]
	}
	if compFlag == 1 {
		r, err := zlib.NewReader(bytes.NewReader(rest))
		if err != nil {
			return "", "", false
		}
		defer r.Close()
		out, err := io.ReadAll(r)
		if err != nil {
			return "", "", false
		}
		return keyword, string(out), true
	}
	return keyword, string(rest), true
}

func decodeBase64Flexible(s string) ([]byte, error) {
	clean := strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(clean, "="))
}

type rawCardEnvelope struct {
	Spec string          `json:"spec"`
	Data json.RawMessage `json:"data"`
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
		Raw:                     bytes.Clone(raw),
	}, specVer, nil
}
