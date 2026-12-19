package server

import (
	"bytes"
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

func buildPresetScriptDTOs(p *model.Preset) []presetScriptDTO {
	out := []presetScriptDTO{}
	if p == nil {
		return out
	}
	for i, sc := range importer.ExtractScripts(presetExtensions(p)) {
		if strings.Contains(string(sc.Content), presetRegexBindingMarker) {
			continue
		}
		out = append(out, presetScriptDTO{
			Key:     fmt.Sprintf("preset-%d-%d", p.ID, i),
			Name:    sc.Name,
			Content: string(sc.Content),
			Enabled: sc.Enabled,
			Buttons: sc.Buttons,
		})
	}
	return out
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
	c.JSON(http.StatusOK, buildPresetScriptDTOs(p))
}

type presetScriptInput struct {
	Key     string          `json:"key"`
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Content string          `json:"content"`
	Enabled *bool           `json:"enabled"`
	Buttons json.RawMessage `json:"buttons"`
	Raw     json.RawMessage `json:"raw"`
}

func (s *Server) putPresetScripts(c *gin.Context) {
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	var req []presetScriptInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "请求体必须是脚本数组")
		return
	}

	ctx := c.Request.Context()
	p, err := s.store.GetPreset(ctx, id)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	if p.Builtin {
		writeErr(c, http.StatusBadRequest, CodeBadRequest, "内置预设不能修改")
		return
	}

	rawObj := make(map[string]json.RawMessage)
	if trimmed := bytes.TrimSpace([]byte(p.RawJSON)); len(trimmed) > 0 && trimmed[0] == '{' {
		_ = json.Unmarshal(trimmed, &rawObj)
	}
	exts := make(map[string]json.RawMessage)
	if extRaw, ok := rawObj["extensions"]; ok && len(bytes.TrimSpace(extRaw)) > 0 {
		_ = json.Unmarshal(extRaw, &exts)
	}
	th := make(map[string]json.RawMessage)
	if thRaw, ok := exts["tavern_helper"]; ok && len(bytes.TrimSpace(thRaw)) > 0 {
		_ = json.Unmarshal(thRaw, &th)
	}

	scriptItems := make([]json.RawMessage, len(req))
	for i, in := range req {
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		var buttons json.RawMessage
		if trimmed := bytes.TrimSpace(in.Buttons); len(trimmed) > 0 && string(trimmed) != "null" {
			if trimmed[0] != '[' || !json.Valid(trimmed) {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "脚本 buttons 必须是 JSON 数组")
				return
			}
			buttons = json.RawMessage(trimmed)
		}

		obj := make(map[string]any)
		if trimmed := bytes.TrimSpace(in.Raw); len(trimmed) > 0 && string(trimmed) != "null" {
			if trimmed[0] != '{' || json.Unmarshal(trimmed, &obj) != nil {
				writeErr(c, http.StatusBadRequest, CodeBadRequest, "脚本 raw 必须是 JSON 对象")
				return
			}
		}
		scriptID := strings.TrimSpace(in.ID)
		if scriptID == "" {
			scriptID = strings.TrimSpace(in.Key)
		}
		if scriptID == "" {
			if existing, ok := obj["id"].(string); ok && existing != "" {
				scriptID = existing
			} else {
				scriptID = fmt.Sprintf("preset-%d-%d", p.ID, i)
			}
		}
		obj["id"] = scriptID
		obj["name"] = in.Name
		obj["content"] = in.Content
		obj["enabled"] = enabled
		if len(buttons) > 0 {
			var parsedBtns any
			_ = json.Unmarshal(buttons, &parsedBtns)
			obj["button"] = map[string]any{
				"enabled": true,
				"buttons": parsedBtns,
			}
		}
		b, err := json.Marshal(obj)
		if err != nil {
			s.mapAndWriteErr(c, err)
			return
		}
		scriptItems[i] = b
	}

	scriptsBytes, err := json.Marshal(scriptItems)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	th["scripts"] = scriptsBytes
	thBytes, err := json.Marshal(th)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	exts["tavern_helper"] = thBytes
	// Clear legacy TavernHelper_scripts so GET /api/presets/:id/scripts reflects exact replacement.
	delete(exts, "TavernHelper_scripts")
	extsBytes, err := json.Marshal(exts)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	rawObj["extensions"] = extsBytes
	updatedRaw, err := json.Marshal(rawObj)
	if err != nil {
		s.mapAndWriteErr(c, err)
		return
	}

	if err := s.store.UpdatePresetRaw(ctx, id, model.LongText(updatedRaw)); err != nil {
		s.mapAndWriteErr(c, err)
		return
	}
	p.RawJSON = model.LongText(updatedRaw)
	c.JSON(http.StatusOK, buildPresetScriptDTOs(p))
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
