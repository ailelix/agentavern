package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

const maxWritingPresetsRawBytes = 2 * 1024 * 1024

var embeddedURLRe = regexp.MustCompile(
	`(?i)(?:https?|wss?|ftp)://[^\s"'<>` + "`" + `\\\[\]{}]+` +
		`|(?:^|[\s"'(=<\[\{,])(//(?:[^\s/@"'<>` + "`" + `\\]+@)?(?:localhost|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+)(?::\d{1,5})?(?:/[^\s"'<>` + "`" + `\\\[\]{}?#]*)?(?:\?[^\s"'<>` + "`" + `\\\[\]{}#]*)?(?:#[^\s"'<>` + "`" + `\\\[\]{}]*)?)`,
)

type compatBootstrapPersona struct {
	ID          uint64 `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	AvatarURL   string `json:"avatar_url"`
}

type compatBootstrapPreset struct {
	ID      uint64 `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Builtin bool   `json:"builtin"`
	HasRaw  bool   `json:"has_raw"`
}

type compatBootstrapCharacter struct {
	ID     uint64 `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar"`
}

type compatBootstrapScriptTrees struct {
	Character []cardScriptFullDTO `json:"character"`
	Preset    []presetScriptDTO   `json:"preset"`
}

type compatBootstrapDTO struct {
	Personas          []compatBootstrapPersona   `json:"personas"`
	CurrentPersonaID  *uint64                    `json:"current_persona_id"`
	Presets           []compatBootstrapPreset    `json:"presets"`
	InUsePresetID     *uint64                    `json:"in_use_preset_id"`
	InUsePresetRaw    json.RawMessage            `json:"in_use_preset_raw"`
	WritingPresetsRaw map[string]json.RawMessage `json:"writing_presets_raw"`
	Profiles          []string                   `json:"profiles"`
	BackgroundProfile string                     `json:"background_profile"`
	Characters        []compatBootstrapCharacter `json:"characters"`
	ScriptTrees       compatBootstrapScriptTrees `json:"script_trees"`
	ERA               bool                       `json:"era"`
}

func (s *Server) getCompatBootstrap(c *gin.Context) {
	chatID, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	personas, err := s.store.ListPersonas(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	personaDTOs := make([]compatBootstrapPersona, len(personas))
	for i, p := range personas {
		personaDTOs[i] = compatBootstrapPersona{
			ID:          p.ID,
			Name:        p.Name,
			Description: sanitizeCompatText(p.Description),
			AvatarURL:   sanitizeCompatURL(assetURL(p.AvatarPath)),
		}
	}

	chars, err := s.store.ListCharacters(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	charDTOs := make([]compatBootstrapCharacter, len(chars))
	for i, chItem := range chars {
		charDTOs[i] = compatBootstrapCharacter{
			ID:     chItem.ID,
			Name:   chItem.Name,
			Avatar: sanitizeCompatURL(assetURL(chItem.AvatarPath)),
		}
	}

	allPresets, err := s.store.ListPresets(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	presetKindByID := make(map[uint64]string, len(allPresets))
	writingPresetMeta := make([]model.Preset, 0, len(allPresets))
	for _, p := range allPresets {
		kind := p.Kind
		if kind == "" {
			kind = "writing"
		}
		presetKindByID[p.ID] = kind
		if kind == "background" {
			continue
		}
		p.Kind = kind
		writingPresetMeta = append(writingPresetMeta, p)
	}

	profiles, err := s.store.ListProfiles(ctx)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	var bgProfileID uint64
	if bgStr, gErr := s.store.GetSetting(ctx, store.SettingBackgroundProfile); gErr == nil {
		bgProfileID, _ = strconv.ParseUint(strings.TrimSpace(bgStr), 10, 64)
	}
	var defProfileID uint64
	if defStr, gErr := s.store.GetSetting(ctx, store.SettingDefaultProfile); gErr == nil {
		defProfileID, _ = strconv.ParseUint(strings.TrimSpace(defStr), 10, 64)
	}

	profileNames := make([]string, 0, len(profiles))
	bgProfileName := ""
	var activeProfile *model.ModelProfile
	for i := range profiles {
		prof := &profiles[i]
		isBG := prof.PresetID != nil && presetKindByID[*prof.PresetID] == "background"
		if prof.ID == bgProfileID && bgProfileID > 0 {
			bgProfileName = prof.Name
		}
		if !isBG {
			profileNames = append(profileNames, prof.Name)
		}
		if ch.ProfileID != nil && *ch.ProfileID == prof.ID {
			activeProfile = prof
		} else if activeProfile == nil && ch.ProfileID == nil && defProfileID > 0 && prof.ID == defProfileID {
			activeProfile = prof
		}
	}

	var inUsePresetID *uint64
	if activeProfile != nil && activeProfile.PresetID != nil && *activeProfile.PresetID > 0 {
		pid := *activeProfile.PresetID
		if presetKindByID[pid] != "background" {
			inUsePresetID = &pid
		}
	}

	presetDTOs := make([]compatBootstrapPreset, 0, len(writingPresetMeta))
	rawByID := make(map[uint64]json.RawMessage, len(writingPresetMeta))
	var inUsePresetObj *model.Preset
	for _, meta := range writingPresetMeta {
		full, pErr := s.store.GetPreset(ctx, meta.ID)
		if pErr != nil {
			s.mapAndWriteErr(c, pErr)
			return
		}
		sanitized, hasRaw := sanitizePresetRawJSON(full.RawJSON)
		presetDTOs = append(presetDTOs, compatBootstrapPreset{
			ID:      meta.ID,
			Name:    meta.Name,
			Kind:    meta.Kind,
			Builtin: meta.Builtin,
			HasRaw:  hasRaw,
		})
		if hasRaw {
			rawByID[meta.ID] = sanitized
		}
		if inUsePresetID != nil && meta.ID == *inUsePresetID {
			cp := *full
			if hasRaw {
				cp.RawJSON = model.LongText(sanitized)
			} else {
				cp.RawJSON = ""
			}
			inUsePresetObj = &cp
		}
	}

	inUsePresetRaw := json.RawMessage("null")
	if inUsePresetID != nil {
		if r, ok := rawByID[*inUsePresetID]; ok {
			inUsePresetRaw = r
		}
	}

	writingPresetsRaw := make(map[string]json.RawMessage, len(writingPresetMeta))
	totalBytes := 0
	addWritingRaw := func(name string, raw json.RawMessage) {
		if _, exists := writingPresetsRaw[name]; exists {
			return
		}
		// Account for JSON object key framing overhead conservatively.
		entrySize := len(name) + len(raw) + 8
		if totalBytes+entrySize > maxWritingPresetsRawBytes {
			return
		}
		writingPresetsRaw[name] = raw
		totalBytes += entrySize
	}
	if inUsePresetID != nil {
		for _, meta := range writingPresetMeta {
			if meta.ID == *inUsePresetID {
				if r, ok := rawByID[meta.ID]; ok {
					addWritingRaw(meta.Name, r)
				}
				break
			}
		}
	}
	for _, meta := range writingPresetMeta {
		if r, ok := rawByID[meta.ID]; ok {
			addWritingRaw(meta.Name, r)
		}
	}

	charScripts, err := s.loadCardScriptDTOs(ctx, ch.CharacterID)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if charScripts == nil {
		charScripts = []cardScriptFullDTO{}
	} else {
		for i := range charScripts {
			charScripts[i].Name = sanitizeCompatText(charScripts[i].Name)
			charScripts[i].Content = sanitizeCompatText(charScripts[i].Content)
			charScripts[i].Buttons = sanitizeCompatJSON(charScripts[i].Buttons)
		}
	}
	presetScripts := buildPresetScriptDTOs(inUsePresetObj)
	var isERA bool
	if charObj, cErr := s.store.GetCharacter(ctx, ch.CharacterID); cErr == nil && charObj != nil {
		isERA = charObj.Report.ERA != nil
	}

	c.JSON(http.StatusOK, compatBootstrapDTO{
		Personas:          personaDTOs,
		CurrentPersonaID:  ch.PersonaID,
		Presets:           presetDTOs,
		InUsePresetID:     inUsePresetID,
		InUsePresetRaw:    inUsePresetRaw,
		WritingPresetsRaw: writingPresetsRaw,
		Profiles:          profileNames,
		BackgroundProfile: bgProfileName,
		Characters:        charDTOs,
		ScriptTrees: compatBootstrapScriptTrees{
			Character: charScripts,
			Preset:    presetScripts,
		},
		ERA: isERA,
	})
}

func sanitizePresetRawJSON(raw model.LongText) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, false
	}
	sanitized := sanitizeCompatValue(v)
	b, err := json.Marshal(sanitized)
	if err != nil {
		return nil, false
	}
	return json.RawMessage(b), true
}

func sanitizeCompatValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveSecretKey(k) {
				continue
			}
			out[k] = sanitizeCompatValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = sanitizeCompatValue(item)
		}
		return out
	case string:
		return sanitizeCompatText(x)
	default:
		return v
	}
}

func sanitizeCompatJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	b, err := json.Marshal(sanitizeCompatValue(v))
	if err != nil {
		return raw
	}
	return json.RawMessage(b)
}

func sanitizeCompatText(s string) string {
	if s == "" || !strings.Contains(s, "//") {
		return s
	}
	return embeddedURLRe.ReplaceAllStringFunc(s, func(match string) string {
		prefix := ""
		candidate := match
		// Protocol-relative branch may capture one leading delimiter character.
		if len(candidate) > 1 && candidate[0] != '/' && !((candidate[0] >= 'a' && candidate[0] <= 'z') || (candidate[0] >= 'A' && candidate[0] <= 'Z')) {
			prefix = candidate[:1]
			candidate = candidate[1:]
		}
		urlPart, suffix := splitTrailingURLPunct(candidate)
		return prefix + sanitizeCompatURL(urlPart) + suffix
	})
}

func splitTrailingURLPunct(s string) (urlPart, suffix string) {
	end := len(s)
	for end > 0 {
		ch := s[end-1]
		switch ch {
		case '.', ',', ';':
			end--
		case ')':
			if strings.Count(s[:end], "(") < strings.Count(s[:end], ")") {
				end--
				continue
			}
			return s[:end], s[end:]
		default:
			return s[:end], s[end:]
		}
	}
	return s[:end], s[end:]
}

func isSensitiveSecretKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "hotkey", "primary_key", "secondary_key", "keysecondary", "keys",
		"max_tokens", "token_budget", "prompt_tokens", "completion_tokens", "total_tokens":
		return false
	case "key", "token",
		"api_key", "apikey", "api-key", "x-api-key", "x_api_key",
		"openai_key", "claude_key", "anthropic_key", "google_key", "gemini_key",
		"custom_key", "vertexai_key", "aws_secret_access_key", "aws_access_key_id",
		"proxy_password", "reverse_proxy_password", "password", "secret",
		"access_token", "refresh_token", "auth_token", "bearer", "authorization",
		"credential", "credentials", "client_secret":
		return true
	}
	for _, suffix := range []string{
		"_key", "_token", "apikey", "secret", "password", "authorization", "bearer", "credential", "credentials",
	} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

func sanitizeCompatURL(raw string) string {
	return store.SanitizeURL(raw)
}
