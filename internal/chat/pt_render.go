package chat

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/prompt"
	"github.com/ailelix/AgenTavern/internal/store"
)

const defaultPTRenderCacheSize = 256

// PTRenderItemRequest identifies one message floor to render using card-author [RENDER] entries.
type PTRenderItemRequest struct {
	MessageID   uint64 `json:"message_id"`
	ContentHash string `json:"content_hash"`
}

// PTRenderRequest matches POST /api/chats/:id/render (compat-contracts.md §2.5).
type PTRenderRequest struct {
	LeafID           *uint64               `json:"leaf_id,omitempty"`
	Items            []PTRenderItemRequest `json:"items,omitempty"`
	EvalCode         string                `json:"eval_code,omitempty"`
	ExtraContext     map[string]any        `json:"extra_context,omitempty"`
	RefreshWorldInfo bool                  `json:"refresh_world_info,omitempty"`
	DryRun           *bool                 `json:"dry_run,omitempty"`
	Save             bool                  `json:"save,omitempty"`
}

// PTRenderItemResult holds rendered card-author fragments for a single floor.
type PTRenderItemResult struct {
	MessageID         uint64 `json:"message_id"`
	ContentHash       string `json:"content_hash"`
	Before            string `json:"before"`
	After             string `json:"after"`
	MessageFormatting bool   `json:"message_formatting"`
	IsIframe          bool   `json:"is_iframe"`
	Error             string `json:"error,omitempty"`
}

// PTRenderResponse matches POST /api/chats/:id/render response JSON (compat-contracts.md §2.5).
type PTRenderResponse struct {
	Results    []PTRenderItemResult `json:"results"`
	EvalResult string               `json:"eval_result,omitempty"`
	Error      string               `json:"error,omitempty"`
}

type ptRenderCacheKey struct {
	chatID            uint64
	messageID         uint64
	contentHash       string
	chatVarRevision   int64
	renderEntriesHash string
}

type ptRenderCacheEntry struct {
	key ptRenderCacheKey
	val PTRenderItemResult
}

// PTRenderCache is a concurrency-safe bounded LRU cache for batch PT render results.
type PTRenderCache struct {
	mu      sync.Mutex
	maxSize int
	ll      *list.List
	items   map[ptRenderCacheKey]*list.Element
}

// NewPTRenderCache constructs a PTRenderCache retaining at most maxSize entries.
func NewPTRenderCache(maxSize int) *PTRenderCache {
	if maxSize <= 0 {
		maxSize = defaultPTRenderCacheSize
	}
	return &PTRenderCache{
		maxSize: maxSize,
		ll:      list.New(),
		items:   make(map[ptRenderCacheKey]*list.Element, maxSize),
	}
}

func (c *PTRenderCache) get(key ptRenderCacheKey) (PTRenderItemResult, bool) {
	if c == nil {
		return PTRenderItemResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return PTRenderItemResult{}, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(ptRenderCacheEntry).val, true
}

func (c *PTRenderCache) set(key ptRenderCacheKey, val PTRenderItemResult) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		el.Value = ptRenderCacheEntry{key: key, val: val}
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(ptRenderCacheEntry{key: key, val: val})
	c.items[key] = el
	for c.ll.Len() > c.maxSize {
		back := c.ll.Back()
		if back == nil {
			break
		}
		entry := back.Value.(ptRenderCacheEntry)
		delete(c.items, entry.key)
		c.ll.Remove(back)
	}
}

// InvalidateChat removes all cached render entries belonging to chatID.
func (c *PTRenderCache) InvalidateChat(chatID uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.ll.Front(); el != nil; {
		next := el.Next()
		entry := el.Value.(ptRenderCacheEntry)
		if entry.key.chatID == chatID {
			delete(c.items, entry.key)
			c.ll.Remove(el)
		}
		el = next
	}
}

var defaultPTRenderCache = NewPTRenderCache(defaultPTRenderCacheSize)

type ptActiveRenderEntry struct {
	entry model.LoreEntry
	meta  prompt.PTMeta
}

func extractActiveRenderEntries(lore []model.LoreEntry) ([]ptActiveRenderEntry, string) {
	var list []ptActiveRenderEntry
	for _, e := range lore {
		meta := prompt.ParsePT(e.Title, e.Content)
		if !meta.Render {
			continue
		}
		if !meta.IsEnabled(e.Enabled) {
			continue
		}
		list = append(list, ptActiveRenderEntry{entry: e, meta: meta})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].entry.Order != list[j].entry.Order {
			return list[i].entry.Order < list[j].entry.Order
		}
		return list[i].entry.ID < list[j].entry.ID
	})
	h := sha256.New()
	for _, it := range list {
		fmt.Fprintf(h, "%d\x00%d\x00%t\x00%s\x00%s\x00%d\n",
			it.entry.ID,
			it.entry.Order,
			it.entry.Enabled,
			it.entry.Title,
			it.entry.Content,
			it.entry.UpdatedAt.UnixNano(),
		)
	}
	return list, hex.EncodeToString(h.Sum(nil))
}

func (s *Service) loadPresetEntriesForRender(ctx context.Context, ch *model.Chat) []model.PresetEntry {
	var prof *model.ModelProfile
	if ch.ProfileID != nil && *ch.ProfileID > 0 {
		if p, err := s.store.GetProfile(ctx, *ch.ProfileID); err == nil {
			prof = p
		}
	}
	if prof == nil {
		if defStr, err := s.store.GetSetting(ctx, store.SettingDefaultProfile); err == nil && strings.TrimSpace(defStr) != "" {
			if defID, pErr := strconv.ParseUint(strings.TrimSpace(defStr), 10, 64); pErr == nil && defID > 0 {
				if p, gErr := s.store.GetProfile(ctx, defID); gErr == nil {
					prof = p
				}
			}
		}
	}
	if prof == nil || prof.PresetID == nil || *prof.PresetID == 0 {
		return nil
	}
	entries, err := s.store.ListPresetEntries(ctx, *prof.PresetID)
	if err != nil {
		return nil
	}
	return entries
}

func (s *Service) loadVarsMapWithRevision(ctx context.Context, scope string, ownerID uint64) (map[string]any, int64, error) {
	raw, rev, err := s.store.GetScopedVariables(ctx, scope, ownerID, "")
	if err != nil {
		return nil, 0, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, 0, fmt.Errorf("decode %s variables: %w", scope, err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, rev, nil
}

// RenderPT executes Option 3 batch PT rendering for card-author [RENDER:*]/@@render_* entries
// and/or direct eval_code evaluation (for EjsTemplate.evalTemplate and /ejs).
//
// Security and idempotency guarantees:
//   - Batch items ONLY evaluate card-author worldbook render entries (never LLM message content).
//   - Batch items ALWAYS execute with Env.DryRun = true and never persist variable writes.
//   - A single ejs.Renderer (Goja VM) is reused across all cache-miss items in one request.
//   - eval_code defaults to dry_run = true and persists DirtyVars only when Save=true and DryRun=false.
func (s *Service) RenderPT(ctx context.Context, chatID uint64, req PTRenderRequest) (PTRenderResponse, error) {
	return s.RenderPTWithCache(ctx, chatID, req, defaultPTRenderCache)
}

// RenderPTWithCache behaves like RenderPT using an explicit PTRenderCache instance.
func (s *Service) RenderPTWithCache(ctx context.Context, chatID uint64, req PTRenderRequest, cache *PTRenderCache) (PTRenderResponse, error) {
	resp := PTRenderResponse{
		Results: make([]PTRenderItemResult, 0, len(req.Items)),
	}

	ch, err := s.store.GetChat(ctx, chatID)
	if err != nil {
		return resp, fmt.Errorf("load chat: %w", err)
	}

	if req.RefreshWorldInfo {
		cache.InvalidateChat(chatID)
	}

	char, err := s.store.GetCharacter(ctx, ch.CharacterID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return resp, fmt.Errorf("load character: %w", err)
	}

	userName := "User"
	var persona *model.Persona
	if ch.PersonaID != nil && *ch.PersonaID > 0 {
		if p, pErr := s.store.GetPersona(ctx, *ch.PersonaID); pErr == nil {
			persona = p
			if p.Name != "" {
				userName = p.Name
			}
		}
	}

	lore, lorebooks, err := s.store.ChatLoreEntries(ctx, chatID)
	if err != nil {
		return resp, fmt.Errorf("load chat lore entries: %w", err)
	}
	preset := s.loadPresetEntriesForRender(ctx, ch)

	chatVars, chatVarRev, err := s.loadVarsMapWithRevision(ctx, "chat", chatID)
	if err != nil {
		return resp, err
	}

	renderEntries, renderEntriesHash := extractActiveRenderEntries(lore)

	// Load branch messages when available for floor metadata (message_id/is_user/is_system/is_last)
	// and Env.Messages.
	var leafID uint64
	if req.LeafID != nil && *req.LeafID > 0 {
		leafID = *req.LeafID
	} else if ch.CurrentLeafID != nil && *ch.CurrentLeafID > 0 {
		leafID = *ch.CurrentLeafID
	}
	var branch []model.Message
	if leafID > 0 {
		if b, bErr := s.store.Branch(ctx, leafID); bErr == nil {
			branch = b
		} else if !errors.Is(bErr, gorm.ErrRecordNotFound) {
			return resp, fmt.Errorf("load branch: %w", bErr)
		}
	}
	type floorInfo struct {
		idx int
		msg model.Message
	}
	byMsgID := make(map[uint64]floorInfo, len(branch))
	for i, m := range branch {
		byMsgID[m.ID] = floorInfo{idx: i, msg: m}
	}

	// Check LRU cache for every requested item before constructing any Goja VM.
	results := make([]PTRenderItemResult, len(req.Items))
	var misses []int
	for i, item := range req.Items {
		key := ptRenderCacheKey{
			chatID:            chatID,
			messageID:         item.MessageID,
			contentHash:       item.ContentHash,
			chatVarRevision:   chatVarRev,
			renderEntriesHash: renderEntriesHash,
		}
		if cached, ok := cache.get(key); ok {
			results[i] = cached
			continue
		}
		results[i] = PTRenderItemResult{
			MessageID:   item.MessageID,
			ContentHash: item.ContentHash,
		}
		misses = append(misses, i)
	}

	needBatchVM := len(misses) > 0 && len(renderEntries) > 0
	needEvalVM := req.EvalCode != ""

	var charVars, globalVars, initialVars map[string]any
	var envMsgs []ejs.EnvMessage
	var charID uint64
	var charName string
	if char != nil {
		charID = char.ID
		charName = char.Name
	}
	if needBatchVM || needEvalVM {
		charVars, err = s.loadVarsMap(ctx, "character", charID)
		if err != nil {
			return resp, err
		}
		globalVars, err = s.loadVarsMap(ctx, "global", 0)
		if err != nil {
			return resp, err
		}
		if tpl, tplErr := s.store.GetStateTemplate(ctx, charID); tplErr == nil && strings.TrimSpace(string(tpl.Initial)) != "" {
			_ = json.Unmarshal([]byte(tpl.Initial), &initialVars)
		}
		envMsgs = make([]ejs.EnvMessage, 0, len(branch))
		for _, m := range branch {
			if m.Role != "user" && m.Role != "assistant" {
				continue
			}
			envMsgs = append(envMsgs, ejs.EnvMessage{
				Role:    m.Role,
				Content: string(m.Content),
			})
		}
	}

	staticMacros := prompt.StaticMacrosFrom(char, persona, "")
	envPreset := envPresetFrom(preset)
	envChar := envCharDataFrom(char)

	if len(misses) > 0 {
		if len(renderEntries) == 0 {
			for _, idx := range misses {
				item := req.Items[idx]
				key := ptRenderCacheKey{
					chatID:            chatID,
					messageID:         item.MessageID,
					contentHash:       item.ContentHash,
					chatVarRevision:   chatVarRev,
					renderEntriesHash: renderEntriesHash,
				}
				cache.set(key, results[idx])
			}
		} else {
			// Create exactly ONE Goja renderer for the entire batch with DryRun=true (Option 3).
			renderer, rErr := ejs.NewRenderer(ejs.Env{
				Message:   map[string]any{},
				Chat:      chatVars,
				Character: charVars,
				Global:    globalVars,
				Initial:   initialVars,
				Messages:  envMsgs,
				ChatID:    chatID,
				Now:       time.Now(),
				UserName:  userName,
				CharName:  charName,
				CharData:  envChar,
				Preset:    envPreset,
				RunType:   "render",
				DryRun:    true,
			})
			if rErr != nil {
				return resp, fmt.Errorf("init batch pt renderer: %w", rErr)
			}
			mEnv := prompt.MacroEnvFrom(staticMacros, branch, renderer)
			eng := macro.New(mEnv)
			rt := prompt.NewPTRuntime(renderer, lorebooks, lore, staticMacros)
			rt.SetPreset(preset)
			rt.SetMacroEngine(eng)
			rt.RunPreload()

			for _, idx := range misses {
				item := req.Items[idx]
				res := PTRenderItemResult{
					MessageID:   item.MessageID,
					ContentHash: item.ContentHash,
				}

				locals := make(map[string]any, len(req.ExtraContext)+6)
				maps.Copy(locals, req.ExtraContext)

				floorIdx := 0
				isUser := false
				isSystem := false
				isLast := false
				depth := 0
				if fi, ok := byMsgID[item.MessageID]; ok {
					floorIdx = fi.idx
					isUser = fi.msg.Role == "user"
					isSystem = fi.msg.Role == "system"
					isLast = fi.idx == len(branch)-1
					depth = len(branch) - 1 - fi.idx
				} else {
					floorIdx = int(item.MessageID)
				}
				locals["message_id"] = floorIdx
				locals["is_user"] = isUser
				locals["is_system"] = isSystem
				locals["is_last"] = isLast
				locals["runType"] = "render"
				locals["dryRun"] = true

				var beforeParts, afterParts []string
				var firstErr string
				for _, re := range renderEntries {
					if re.meta.IfExpr != "" {
						condOut, condErr := renderer.RenderWithLocals("<% if ("+re.meta.IfExpr+") { %>1<% } %>", locals)
						if condErr != nil {
							if firstErr == "" {
								firstErr = condErr.Error()
							}
							continue
						}
						if condOut != "1" {
							continue
						}
					}

					if re.meta.MessageFormatting {
						res.MessageFormatting = true
					}
					if re.meta.Iframe {
						res.IsIframe = true
					}

					if !re.meta.RenderBefore && !re.meta.RenderAfter {
						continue
					}

					expanded, _, isEJS := prompt.PrepareLoreTemplateWithEngine(re.entry, re.meta, eng)
					rendered := expanded
					if isEJS {
						out, renderErr := renderer.RenderWithLocals(expanded, locals)
						if renderErr != nil {
							if firstErr == "" {
								firstErr = renderErr.Error()
							}
							continue
						}
						rendered = out
					}
					if rendered == "" {
						continue
					}
					if re.meta.RenderBefore {
						beforeParts = append(beforeParts, rendered)
					}
					if re.meta.RenderAfter {
						afterParts = append(afterParts, rendered)
					}
				}

				res.Before = rt.ApplyRenderRegexes(strings.Join(beforeParts, "\n"), depth)
				res.After = rt.ApplyRenderRegexes(strings.Join(afterParts, "\n"), depth)
				if firstErr != "" {
					res.Error = firstErr
				}
				results[idx] = res

				if firstErr == "" {
					key := ptRenderCacheKey{
						chatID:            chatID,
						messageID:         item.MessageID,
						contentHash:       item.ContentHash,
						chatVarRevision:   chatVarRev,
						renderEntriesHash: renderEntriesHash,
					}
					cache.set(key, res)
				}
			}
		}
	}
	resp.Results = results

	if needEvalVM {
		dryRun := true
		if req.DryRun != nil {
			dryRun = *req.DryRun
		}
		evalRenderer, rErr := ejs.NewRenderer(ejs.Env{
			Message:   map[string]any{},
			Chat:      chatVars,
			Character: charVars,
			Global:    globalVars,
			Initial:   initialVars,
			Messages:  envMsgs,
			ChatID:    chatID,
			Now:       time.Now(),
			UserName:  userName,
			CharName:  charName,
			CharData:  envChar,
			Preset:    envPreset,
			RunType:   "render",
			DryRun:    dryRun,
		})
		if rErr != nil {
			return resp, fmt.Errorf("init eval pt renderer: %w", rErr)
		}
		mEnv := prompt.MacroEnvFrom(staticMacros, branch, evalRenderer)
		eng := macro.New(mEnv)
		rt := prompt.NewPTRuntime(evalRenderer, lorebooks, lore, staticMacros)
		rt.SetPreset(preset)
		rt.SetMacroEngine(eng)

		evalLocals := make(map[string]any, len(req.ExtraContext)+2)
		maps.Copy(evalLocals, req.ExtraContext)
		evalLocals["runType"] = "render"
		evalLocals["dryRun"] = dryRun

		out, evalErr := evalRenderer.RenderWithLocals(req.EvalCode, evalLocals)
		if evalErr != nil {
			resp.Error = evalErr.Error()
		} else {
			resp.EvalResult = out
			if req.Save && !dryRun {
				dirty := evalRenderer.DirtyVars()
				s.persistDirtyVars(ctx, chatID, nil, dirty)
				if dirty.ChatDirty {
					cache.InvalidateChat(chatID)
				}
			}
		}
	}

	return resp, nil
}
