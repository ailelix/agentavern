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
	"github.com/ailelix/AgenTavern/internal/state"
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
	Results          []PTRenderItemResult `json:"results"`
	EvalResult       string               `json:"eval_result,omitempty"`
	Error            string               `json:"error,omitempty"`
	HasRenderEntries bool                 `json:"has_render_entries"`
}

type ptRenderCacheKey struct {
	chatID            uint64
	messageID         uint64
	contentHash       string
	chatVarRevision   int64
	charVarRevision   int64
	globalVarRevision int64
	stateSnapshotID   uint64
	compatVarsHash    string
	isLast            bool
	extraContextHash  string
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

// InvalidateAll removes all cached render entries across all chats.
func (c *PTRenderCache) InvalidateAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	clear(c.items)
}

var defaultPTRenderCache = NewPTRenderCache(defaultPTRenderCacheSize)

// InvalidatePTRenderCache removes all cached PT render entries belonging to chatID.
func InvalidatePTRenderCache(chatID uint64) {
	defaultPTRenderCache.InvalidateChat(chatID)
}

// InvalidateAllPTRenderCache removes all cached PT render entries across all chats.
func InvalidateAllPTRenderCache() {
	defaultPTRenderCache.InvalidateAll()
}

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

type ptFloorInfo struct {
	idx int
	msg model.Message
}

type ptFloorMeta struct {
	msg            *model.Message
	branch         []model.Message
	floorIdx       int
	isUser         bool
	isSystem       bool
	isLast         bool
	depth          int
	swipeID        int
	snapID         uint64
	compatRaw      json.RawMessage
	compatVarsHash string
}

type floorRenderStateKey struct {
	snapID     uint64
	compatHash string
}

func effectiveFloorSnapshotID(branch []model.Message, upToIdx int) uint64 {
	if upToIdx < 0 || upToIdx >= len(branch) {
		return 0
	}
	if id := latestSnapshotID(branch[:upToIdx+1]); id != nil {
		return *id
	}
	return 0
}

// effectiveFloorCompatVars walks backwards along branch[:upToIdx+1] following chat.go semantics:
// an empty column ("") inherits from ancestors, while an explicit "{}" stops traversal.
func effectiveFloorCompatVars(branch []model.Message, upToIdx int) (json.RawMessage, string) {
	if upToIdx < 0 || upToIdx >= len(branch) {
		return nil, ""
	}
	for i := upToIdx; i >= 0; i-- {
		if branch[i].ID == 0 {
			continue
		}
		cached := strings.TrimSpace(string(branch[i].CompatVars))
		if cached == "{}" {
			return nil, ""
		}
		if cached != "" {
			return json.RawMessage(cached), sha256Hex(cached)
		}
	}
	return nil, ""
}

func buildFloorMessageEnv(snapID uint64, snapshots map[uint64]model.StateSnapshot, compatRaw json.RawMessage) (map[string]any, error) {
	msgEnv := make(map[string]any)
	var stateData *state.OrderedValue
	if snapID > 0 {
		if snap, ok := snapshots[snapID]; ok && strings.TrimSpace(string(snap.Data)) != "" {
			parsed, err := state.ParseJSON([]byte(snap.Data))
			if err != nil {
				return nil, fmt.Errorf("parse state snapshot %d: %w", snapID, err)
			}
			stateData = parsed
			msgEnv["stat_data"] = stateData
		}
	}
	if len(compatRaw) > 0 {
		var compatMap map[string]any
		if err := json.Unmarshal(compatRaw, &compatMap); err == nil {
			for k, v := range compatMap {
				if k == "stat_data" && stateData != nil {
					continue
				}
				msgEnv[k] = v
			}
		}
	}
	return msgEnv, nil
}

func hashExtraContext(extra map[string]any) string {
	if len(extra) == 0 {
		return ""
	}
	b, err := json.Marshal(extra)
	if err != nil {
		return "err:" + err.Error()
	}
	return sha256Hex(string(b))
}

func parseExtraMessageID(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x, true
	case uint:
		return uint64(x), true
	case int:
		if x < 0 {
			return 0, false
		}
		return uint64(x), true
	case int64:
		if x < 0 {
			return 0, false
		}
		return uint64(x), true
	case float64:
		if x < 0 || x != float64(uint64(x)) {
			return 0, false
		}
		return uint64(x), true
	case json.Number:
		if u, err := strconv.ParseUint(x.String(), 10, 64); err == nil {
			return u, true
		}
		return 0, false
	case string:
		if u, err := strconv.ParseUint(strings.TrimSpace(x), 10, 64); err == nil {
			return u, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func parentKeyOf(m *model.Message) uint64 {
	if m == nil || m.ParentID == nil {
		return 0
	}
	return *m.ParentID
}

func swipeIndexFor(msg *model.Message, childrenByParent map[uint64][]model.Message) int {
	if msg == nil {
		return 0
	}
	siblings := childrenByParent[parentKeyOf(msg)]
	for i, sib := range siblings {
		if sib.ID == msg.ID {
			return i
		}
	}
	return 0
}

// RenderPT executes Option 3 batch PT rendering for card-author [RENDER:*]/@@render_* entries
// and/or direct eval_code evaluation (for EjsTemplate.evalTemplate and /ejs).
//
// Security and idempotency guarantees:
//   - Batch items ONLY evaluate card-author worldbook render entries (never LLM message content).
//   - Batch items ALWAYS execute with Env.DryRun = true and never persist variable writes.
//   - Batch items isolate per-floor StateSnapshot/CompatVars via one Goja VM per distinct state
//     and isolate macro state via a fresh macro.Engine per floor.
//   - eval_code defaults to dry_run = !Save when DryRun is omitted and persists DirtyVars only
//     when Save=true and DryRun=false.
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
	var charID uint64
	var charName string
	if char != nil {
		charID = char.ID
		charName = char.Name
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
	charVars, charVarRev, err := s.loadVarsMapWithRevision(ctx, "character", charID)
	if err != nil {
		return resp, err
	}
	globalVars, globalVarRev, err := s.loadVarsMapWithRevision(ctx, "global", 0)
	if err != nil {
		return resp, err
	}

	renderEntries, renderEntriesHash := extractActiveRenderEntries(lore)
	resp.HasRenderEntries = len(renderEntries) > 0

	// Load branch messages when available for floor metadata (message_id/is_user/is_system/is_last),
	// per-floor StateSnapshot/CompatVars inheritance, and Env.Messages.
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
	byMsgID := make(map[uint64]ptFloorInfo, len(branch))
	for i := range branch {
		byMsgID[branch[i].ID] = ptFloorInfo{idx: i, msg: branch[i]}
	}

	extraCtxHash := hashExtraContext(req.ExtraContext)

	// Resolve per-item floor metadata (including effective snapshot ID & compat vars hash)
	// before cache lookup so the LRU key accurately captures floor state changes.
	floorMetas := make([]ptFloorMeta, len(req.Items))
	cacheKeys := make([]ptRenderCacheKey, len(req.Items))
	for i, item := range req.Items {
		var fm ptFloorMeta
		if fi, ok := byMsgID[item.MessageID]; ok {
			msgCopy := branch[fi.idx]
			fm = ptFloorMeta{
				msg:      &msgCopy,
				branch:   branch,
				floorIdx: fi.idx,
				isUser:   msgCopy.Role == "user",
				isSystem: msgCopy.Role == "system",
				isLast:   fi.idx == len(branch)-1,
				depth:    len(branch) - 1 - fi.idx,
				snapID:   effectiveFloorSnapshotID(branch, fi.idx),
			}
			fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(branch, fi.idx)
		} else {
			fm.floorIdx = int(item.MessageID)
			fm.branch = branch
			if item.MessageID > 0 {
				if altBranch, bErr := s.store.Branch(ctx, item.MessageID); bErr == nil && len(altBranch) > 0 && altBranch[len(altBranch)-1].ChatID == chatID {
					idx := len(altBranch) - 1
					msgCopy := altBranch[idx]
					fm = ptFloorMeta{
						msg:      &msgCopy,
						branch:   altBranch,
						floorIdx: idx,
						isUser:   msgCopy.Role == "user",
						isSystem: msgCopy.Role == "system",
						isLast:   msgCopy.ID == leafID,
						depth:    0,
						snapID:   effectiveFloorSnapshotID(altBranch, idx),
					}
					fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(altBranch, idx)
				}
			}
		}
		floorMetas[i] = fm
		cacheKeys[i] = ptRenderCacheKey{
			chatID:            chatID,
			messageID:         item.MessageID,
			contentHash:       item.ContentHash,
			chatVarRevision:   chatVarRev,
			charVarRevision:   charVarRev,
			globalVarRevision: globalVarRev,
			stateSnapshotID:   fm.snapID,
			compatVarsHash:    fm.compatVarsHash,
			isLast:            fm.isLast,
			extraContextHash:  extraCtxHash,
			renderEntriesHash: renderEntriesHash,
		}
	}

	// Check LRU cache for every requested item before constructing any Goja VM.
	results := make([]PTRenderItemResult, len(req.Items))
	var misses []int
	for i, item := range req.Items {
		if cached, ok := cache.get(cacheKeys[i]); ok {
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

	var evalTarget ptFloorMeta
	var hasEvalTarget bool
	if needEvalVM {
		evalTarget, hasEvalTarget = s.resolveEvalTargetFloor(ctx, chatID, leafID, branch, byMsgID, req.ExtraContext)
	}

	var initialVars map[string]any
	var envMsgs []ejs.EnvMessage
	snapshots := map[uint64]model.StateSnapshot{}
	childrenByParent := map[uint64][]model.Message{}

	if needBatchVM || needEvalVM {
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

		// Batch-load all required StateSnapshots and sibling groups in two queries.
		snapIDSet := map[uint64]struct{}{}
		var snapIDs []uint64
		addSnapID := func(id uint64) {
			if id == 0 {
				return
			}
			if _, seen := snapIDSet[id]; seen {
				return
			}
			snapIDSet[id] = struct{}{}
			snapIDs = append(snapIDs, id)
		}

		parentSeen := map[uint64]bool{}
		var parentIDs []*uint64
		addParent := func(m *model.Message) {
			if m == nil {
				return
			}
			pk := parentKeyOf(m)
			if parentSeen[pk] {
				return
			}
			parentSeen[pk] = true
			if m.ParentID == nil {
				parentIDs = append(parentIDs, nil)
			} else {
				pid := *m.ParentID
				parentIDs = append(parentIDs, &pid)
			}
		}

		if needBatchVM {
			for _, idx := range misses {
				addSnapID(floorMetas[idx].snapID)
				addParent(floorMetas[idx].msg)
			}
		}
		if needEvalVM && hasEvalTarget {
			addSnapID(evalTarget.snapID)
			addParent(evalTarget.msg)
		}

		if len(snapIDs) > 0 {
			loadedSnaps, sErr := s.store.GetSnapshotsByIDs(ctx, snapIDs)
			if sErr != nil {
				return resp, fmt.Errorf("load state snapshots: %w", sErr)
			}
			snapshots = loadedSnaps
		}
		if len(parentIDs) > 0 {
			if loadedChildren, cErr := s.store.ChildrenByParents(ctx, chatID, parentIDs); cErr == nil {
				childrenByParent = loadedChildren
			}
		}
		if needBatchVM {
			for _, idx := range misses {
				floorMetas[idx].swipeID = swipeIndexFor(floorMetas[idx].msg, childrenByParent)
			}
		}
		if needEvalVM && hasEvalTarget {
			evalTarget.swipeID = swipeIndexFor(evalTarget.msg, childrenByParent)
		}
	}

	staticMacros := prompt.StaticMacrosFrom(char, persona, "")
	envPreset := envPresetFrom(preset)
	envChar := envCharDataFrom(char)

	if len(misses) > 0 {
		if len(renderEntries) == 0 {
			for _, idx := range misses {
				cache.set(cacheKeys[idx], results[idx])
			}
		} else {
			type floorVM struct {
				renderer *ejs.Renderer
				rt       *prompt.PTRuntime
			}
			vms := make(map[floorRenderStateKey]*floorVM)
			getVM := func(fm ptFloorMeta) (*floorVM, error) {
				vkey := floorRenderStateKey{snapID: fm.snapID, compatHash: fm.compatVarsHash}
				if fvm, ok := vms[vkey]; ok {
					return fvm, nil
				}
				msgEnv, mErr := buildFloorMessageEnv(fm.snapID, snapshots, fm.compatRaw)
				if mErr != nil {
					return nil, mErr
				}
				// Batch render ALWAYS runs with DryRun=true (Option 3 invariant).
				renderer, rErr := ejs.NewRenderer(ejs.Env{
					Message:   msgEnv,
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
					return nil, fmt.Errorf("init batch pt renderer: %w", rErr)
				}
				preloadEng := macro.New(prompt.MacroEnvFrom(staticMacros, fm.branch, renderer))
				rt := prompt.NewPTRuntime(renderer, lorebooks, lore, staticMacros)
				rt.SetPreset(preset)
				rt.SetMacroEngine(preloadEng)
				rt.RunPreload()

				fvm := &floorVM{renderer: renderer, rt: rt}
				vms[vkey] = fvm
				return fvm, nil
			}

			for _, idx := range misses {
				item := req.Items[idx]
				fm := floorMetas[idx]
				res := PTRenderItemResult{
					MessageID:   item.MessageID,
					ContentHash: item.ContentHash,
				}

				fvm, vmErr := getVM(fm)
				if vmErr != nil {
					res.Error = vmErr.Error()
					results[idx] = res
					continue
				}

				// Fresh macro.Engine per floor so {{setvar}} never leaks across floors.
				eng := macro.New(prompt.MacroEnvFrom(staticMacros, fm.branch, fvm.renderer))
				fvm.rt.SetMacroEngine(eng)

				locals := make(map[string]any, len(req.ExtraContext)+7)
				maps.Copy(locals, req.ExtraContext)
				locals["message_id"] = fm.floorIdx
				locals["swipe_id"] = fm.swipeID
				locals["is_user"] = fm.isUser
				locals["is_system"] = fm.isSystem
				locals["is_last"] = fm.isLast
				locals["runType"] = "render"
				locals["dryRun"] = true

				var beforeParts, afterParts []string
				var firstErr string
				for _, re := range renderEntries {
					if re.meta.IfExpr != "" {
						condOut, condErr := fvm.renderer.RenderWithLocals("<% if ("+re.meta.IfExpr+") { %>1<% } %>", locals)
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
						out, renderErr := fvm.renderer.RenderWithLocals(expanded, locals)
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

				res.Before = fvm.rt.ApplyRenderRegexes(strings.Join(beforeParts, "\n"), fm.depth)
				res.After = fvm.rt.ApplyRenderRegexes(strings.Join(afterParts, "\n"), fm.depth)
				if firstErr != "" {
					res.Error = firstErr
				}
				results[idx] = res

				if firstErr == "" {
					cache.set(cacheKeys[idx], res)
				}
			}
		}
	}
	resp.Results = results

	if needEvalVM {
		// Frozen contract (compat-contracts.md §2.5): when dry_run is omitted, default to !save.
		dryRun := !req.Save
		if req.DryRun != nil {
			dryRun = *req.DryRun
		}
		var evalMsgEnv map[string]any
		if hasEvalTarget {
			evalMsgEnv, err = buildFloorMessageEnv(evalTarget.snapID, snapshots, evalTarget.compatRaw)
			if err != nil {
				resp.Error = err.Error()
				return resp, nil
			}
		} else {
			evalMsgEnv = map[string]any{}
		}
		evalEnv := ejs.Env{
			Message:   evalMsgEnv,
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
		}
		if hasEvalTarget {
			evalEnv.MessageID = evalTarget.floorIdx
			evalEnv.SwipeID = evalTarget.swipeID
			evalEnv.IsUser = evalTarget.isUser
			evalEnv.IsSystem = evalTarget.isSystem
			evalEnv.IsLast = evalTarget.isLast
		}
		evalRenderer, rErr := ejs.NewRenderer(evalEnv)
		if rErr != nil {
			return resp, fmt.Errorf("init eval pt renderer: %w", rErr)
		}
		evalBranch := branch
		if hasEvalTarget && len(evalTarget.branch) > 0 {
			evalBranch = evalTarget.branch
		}
		mEnv := prompt.MacroEnvFrom(staticMacros, evalBranch, evalRenderer)
		eng := macro.New(mEnv)
		rt := prompt.NewPTRuntime(evalRenderer, lorebooks, lore, staticMacros)
		rt.SetPreset(preset)
		rt.SetMacroEngine(eng)
		rt.RunPreload()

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
				var targetMsg *model.Message
				if hasEvalTarget {
					targetMsg = evalTarget.msg
				}
				s.persistDirtyVars(ctx, chatID, targetMsg, dirty)
				if dirty.ChatDirty || dirty.MessageDirty || dirty.GlobalDirty {
					cache.InvalidateChat(chatID)
				}
			}
		}
	}

	return resp, nil
}

func (s *Service) resolveEvalTargetFloor(
	ctx context.Context,
	chatID uint64,
	leafID uint64,
	branch []model.Message,
	byMsgID map[uint64]ptFloorInfo,
	extraContext map[string]any,
) (ptFloorMeta, bool) {
	if extraContext != nil {
		if rawID, ok := extraContext["message_id"]; ok {
			if msgID, valid := parseExtraMessageID(rawID); valid {
				if fi, found := byMsgID[msgID]; found {
					msgCopy := branch[fi.idx]
					fm := ptFloorMeta{
						msg:      &msgCopy,
						branch:   branch,
						floorIdx: fi.idx,
						isUser:   msgCopy.Role == "user",
						isSystem: msgCopy.Role == "system",
						isLast:   fi.idx == len(branch)-1,
						depth:    len(branch) - 1 - fi.idx,
						snapID:   effectiveFloorSnapshotID(branch, fi.idx),
					}
					fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(branch, fi.idx)
					return fm, true
				}
				if msgID > 0 {
					if altBranch, bErr := s.store.Branch(ctx, msgID); bErr == nil && len(altBranch) > 0 && altBranch[len(altBranch)-1].ChatID == chatID {
						idx := len(altBranch) - 1
						msgCopy := altBranch[idx]
						fm := ptFloorMeta{
							msg:      &msgCopy,
							branch:   altBranch,
							floorIdx: idx,
							isUser:   msgCopy.Role == "user",
							isSystem: msgCopy.Role == "system",
							isLast:   msgCopy.ID == leafID,
							depth:    0,
							snapID:   effectiveFloorSnapshotID(altBranch, idx),
						}
						fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(altBranch, idx)
						return fm, true
					}
				}
				if msgID < uint64(len(branch)) {
					idx := int(msgID)
					msgCopy := branch[idx]
					fm := ptFloorMeta{
						msg:      &msgCopy,
						branch:   branch,
						floorIdx: idx,
						isUser:   msgCopy.Role == "user",
						isSystem: msgCopy.Role == "system",
						isLast:   idx == len(branch)-1,
						depth:    len(branch) - 1 - idx,
						snapID:   effectiveFloorSnapshotID(branch, idx),
					}
					fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(branch, idx)
					return fm, true
				}
			}
		}
	}

	if len(branch) == 0 {
		return ptFloorMeta{}, false
	}
	targetIdx := len(branch) - 1
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Role != "system" {
			targetIdx = i
			break
		}
	}
	msgCopy := branch[targetIdx]
	fm := ptFloorMeta{
		msg:      &msgCopy,
		branch:   branch,
		floorIdx: targetIdx,
		isUser:   msgCopy.Role == "user",
		isSystem: msgCopy.Role == "system",
		isLast:   targetIdx == len(branch)-1,
		depth:    len(branch) - 1 - targetIdx,
		snapID:   effectiveFloorSnapshotID(branch, targetIdx),
	}
	fm.compatRaw, fm.compatVarsHash = effectiveFloorCompatVars(branch, targetIdx)
	return fm, true
}
