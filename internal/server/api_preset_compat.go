package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/model"
)

// presetScriptDTO is a 酒馆助手 script carried by a preset. Preset scripts are read from the
// preset's original JSON on demand rather than stored, so they have a string key, not an ID.
type presetScriptDTO struct {
	Key     string          `json:"key"`
	Name    string          `json:"name"`
	Content string          `json:"content"`
	Enabled bool            `json:"enabled"`
	Buttons json.RawMessage `json:"buttons"`
}

// presetRegexBindingMarker identifies the "SPreset" helper script, which loads remote code to
// bind regexes to presets. Presets already own their regexes here, so it is never run.
const presetRegexBindingMarker = "regexBinding_scriptId"

func presetExtensions(p *model.Preset) map[string]json.RawMessage {
	var raw struct {
		Extensions map[string]json.RawMessage `json:"extensions"`
	}
	if strings.TrimSpace(string(p.RawJSON)) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(p.RawJSON), &raw); err != nil {
		return nil
	}
	return raw.Extensions
}

func (s *Server) listPresetScripts(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	p, err := s.store.GetPreset(c.Request.Context(), id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	out := []presetScriptDTO{}
	for i, sc := range importer.ExtractScripts(presetExtensions(p)) {
		if strings.Contains(string(sc.Content), presetRegexBindingMarker) {
			continue
		}
		buttons := sc.Buttons
		if len(buttons) == 0 {
			buttons = json.RawMessage("[]")
		}
		out = append(out, presetScriptDTO{
			Key:     fmt.Sprintf("preset-%d-%d", p.ID, i),
			Name:    sc.Name,
			Content: string(sc.Content),
			Enabled: sc.Enabled,
			Buttons: buttons,
		})
	}
	c.JSON(http.StatusOK, out)
}

// stPrompt mirrors one entry of SillyTavern's chat-completion `prompts` array. EntryID links
// it back to our PresetEntry so script-side toggles can be saved.
type stPrompt struct {
	Identifier        string `json:"identifier"`
	Name              string `json:"name"`
	Content           string `json:"content"`
	Role              string `json:"role"`
	SystemPrompt      bool   `json:"system_prompt"`
	Marker            bool   `json:"marker"`
	InjectionPosition int    `json:"injection_position"`
	InjectionDepth    int    `json:"injection_depth"`
	EntryID           uint64 `json:"at_entry_id"`
}

type stOrderItem struct {
	Identifier string `json:"identifier"`
	Enabled    bool   `json:"enabled"`
}

// presetSTSettings returns the preset in the shape scripts expect from
// SillyTavern.getContext().chatCompletionSettings, built from our stored entries (current
// content and enabled flags) plus the original JSON's injection fields.
func (s *Server) presetSTSettings(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	p, err := s.store.GetPreset(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	entries, err := s.store.ListPresetEntries(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	var raw struct {
		Prompts []struct {
			Identifier        string `json:"identifier"`
			SystemPrompt      bool   `json:"system_prompt"`
			InjectionPosition int    `json:"injection_position"`
			InjectionDepth    int    `json:"injection_depth"`
		} `json:"prompts"`
	}
	_ = json.Unmarshal([]byte(p.RawJSON), &raw)
	extra := make(map[string]int, len(raw.Prompts))
	for i, rp := range raw.Prompts {
		extra[rp.Identifier] = i
	}

	prompts := make([]stPrompt, 0, len(entries))
	order := make([]stOrderItem, 0, len(entries))
	for _, e := range entries {
		role := e.OriginalRole
		if role == "" {
			role = "system"
		}
		sp := stPrompt{
			Identifier: e.Identifier,
			Name:       e.Name,
			Content:    e.Content,
			Role:       role,
			Marker:     e.Marker,
			EntryID:    e.ID,
		}
		if i, ok := extra[e.Identifier]; ok {
			sp.SystemPrompt = raw.Prompts[i].SystemPrompt
			sp.InjectionPosition = raw.Prompts[i].InjectionPosition
			sp.InjectionDepth = raw.Prompts[i].InjectionDepth
		}
		prompts = append(prompts, sp)
		order = append(order, stOrderItem{Identifier: e.Identifier, Enabled: e.Enabled})
	}
	c.JSON(http.StatusOK, gin.H{
		"preset_settings_openai": p.Name,
		"prompts":                prompts,
		// 100001 is the prompt order SillyTavern uses for chat-completion presets.
		"prompt_order": []gin.H{{"character_id": 100001, "order": order}},
	})
}
