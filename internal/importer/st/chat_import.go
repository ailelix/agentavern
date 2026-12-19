package st

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidChatImport indicates malformed or unrecognized chat history import data.
var ErrInvalidChatImport = errors.New("invalid chat import")

// ImportedMessage represents a normalized message parsed from a SillyTavern chat export
// (JSONL with optional metadata header line, or a JSON array of message objects).
type ImportedMessage struct {
	Name      string          `json:"name,omitempty"`
	IsUser    bool            `json:"is_user"`
	IsSystem  bool            `json:"is_system"`
	Role      string          `json:"role"` // "user" | "assistant" | "system"
	Mes       string          `json:"mes"`
	Swipes    []string        `json:"swipes,omitempty"`
	SwipeID   int             `json:"swipe_id,omitempty"`
	Variables json.RawMessage `json:"variables,omitempty"`
	Extra     json.RawMessage `json:"extra,omitempty"`
	SendDate  string          `json:"send_date,omitempty"`
	Raw       json.RawMessage `json:"-"`
}

const maxChatImportLineBytes = 16 << 20 // 16 MiB

// ParseChatImport parses SillyTavern chat history from JSONL or JSON array bytes.
// For JSONL input, an initial metadata header line (without mes/is_user/swipes) is skipped.
func ParseChatImport(data []byte) ([]ImportedMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidChatImport)
	}

	if trimmed[0] == '[' {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, fmt.Errorf("%w: decode JSON array: %v", ErrInvalidChatImport, err)
		}
		out := make([]ImportedMessage, 0, len(rawItems))
		for i, raw := range rawItems {
			msg, err := decodeImportedMessage(raw)
			if err != nil {
				return nil, fmt.Errorf("%w: item %d: %v", ErrInvalidChatImport, i, err)
			}
			out = append(out, msg)
		}
		return out, nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), maxChatImportLineBytes)

	var out []ImportedMessage
	firstNonEmpty := true
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if line[0] != '{' {
			return nil, fmt.Errorf("%w: line %d: expected JSON object", ErrInvalidChatImport, lineNum)
		}
		if firstNonEmpty {
			firstNonEmpty = false
			if isChatMetadataHeader(line) {
				continue
			}
		}
		msg, err := decodeImportedMessage(line)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %v", ErrInvalidChatImport, lineNum, err)
		}
		out = append(out, msg)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: scan JSONL: %v", ErrInvalidChatImport, err)
	}
	return out, nil
}

func isChatMetadataHeader(line []byte) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(line, &obj); err != nil {
		return false
	}
	if _, hasMes := obj["mes"]; hasMes {
		return false
	}
	if _, hasIsUser := obj["is_user"]; hasIsUser {
		return false
	}
	if _, hasSwipes := obj["swipes"]; hasSwipes {
		return false
	}
	for _, key := range []string{"chat_metadata", "user_name", "character_name", "create_date"} {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

func decodeImportedMessage(raw []byte) (ImportedMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ImportedMessage{}, err
	}
	var fields struct {
		Name      string          `json:"name"`
		IsUser    bool            `json:"is_user"`
		IsSystem  bool            `json:"is_system"`
		Mes       string          `json:"mes"`
		Swipes    []string        `json:"swipes"`
		SwipeID   int             `json:"swipe_id"`
		Variables json.RawMessage `json:"variables"`
		Extra     json.RawMessage `json:"extra"`
		SendDate  json.RawMessage `json:"send_date"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ImportedMessage{}, err
	}

	role := "assistant"
	switch {
	case fields.IsSystem:
		role = "system"
	case fields.IsUser:
		role = "user"
	}

	return ImportedMessage{
		Name:      fields.Name,
		IsUser:    fields.IsUser,
		IsSystem:  fields.IsSystem,
		Role:      role,
		Mes:       fields.Mes,
		Swipes:    fields.Swipes,
		SwipeID:   fields.SwipeID,
		Variables: cloneNonNullRaw(fields.Variables),
		Extra:     cloneNonNullRaw(fields.Extra),
		SendDate:  decodeFlexibleSendDate(fields.SendDate),
		Raw:       bytes.Clone(raw),
	}, nil
}

func cloneNonNullRaw(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	return bytes.Clone(trimmed)
}

func decodeFlexibleSendDate(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	return strings.Trim(string(trimmed), `"`)
}
