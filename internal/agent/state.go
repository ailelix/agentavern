package agent

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/state"
)

// WorkingState holds the isolated, mutable state copy for a single Agent turn or extraction run.
type WorkingState struct {
	mu             sync.Mutex
	InitialData    *state.OrderedValue
	Data           *state.OrderedValue
	Schema         state.Schema
	BaseSnapshotID *uint64
	Dirty          bool
	SchemaChanged  bool
	AppliedPatches []state.PatchOp
}

// NewWorkingState constructs an isolated WorkingState by cloning data and schema.
func NewWorkingState(data *state.OrderedValue, schema state.Schema, baseSnapID *uint64) *WorkingState {
	var initCopy, curCopy *state.OrderedValue
	if data != nil {
		initCopy = data.Clone()
		curCopy = data.Clone()
	} else {
		initCopy = &state.OrderedValue{Kind: state.KindObject}
		curCopy = &state.OrderedValue{Kind: state.KindObject}
	}
	return &WorkingState{
		InitialData:    initCopy,
		Data:           curCopy,
		Schema:         schema.Clone(),
		BaseSnapshotID: baseSnapID,
	}
}

// HasState reports whether the chat has structured state tracking active.
func (ws *WorkingState) HasState() bool {
	return ws != nil && ws.Schema.Root != nil
}

// Apply executes ops on the working state copy and updates Dirty / SchemaChanged flags.
func (ws *WorkingState) Apply(ops []state.PatchOp) []state.OpResult {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	beforeData, _ := json.Marshal(ws.Data)
	beforeSchema, _ := json.Marshal(ws.Schema)

	nextData, nextSchema, results := state.Apply(ws.Data, ws.Schema, ops)
	ws.Data = nextData
	ws.Schema = nextSchema

	for i, r := range results {
		if r.OK && i < len(ops) {
			ws.AppliedPatches = append(ws.AppliedPatches, ops[i])
		}
	}

	afterData, _ := json.Marshal(ws.Data)
	afterSchema, _ := json.Marshal(ws.Schema)
	if !bytes.Equal(beforeData, afterData) {
		ws.Dirty = true
	}
	if !bytes.Equal(beforeSchema, afterSchema) {
		ws.SchemaChanged = true
	}
	return results
}

// Get inspects the value and schema metadata at path in the current working copy.
func (ws *WorkingState) Get(path string) (*state.OrderedValue, *state.Node, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return state.GetAt(ws.Data, ws.Schema, path)
}

// View renders the current working state up to maxChars runes (<=0 means unlimited).
func (ws *WorkingState) View(maxChars int) string {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return state.View(ws.Data, ws.Schema, maxChars)
}

// InitialView renders the turn-start snapshot up to maxChars runes (<=0 means unlimited).
func (ws *WorkingState) InitialView(maxChars int) string {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return state.View(ws.InitialData, ws.Schema, maxChars)
}

// MarshalData serializes the current working state value to ordered JSON.
func (ws *WorkingState) MarshalData() ([]byte, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return json.Marshal(ws.Data)
}

// FormatStatePrompt builds the initial-state tail section injected at the start of ④.
// Returns an empty string when ws has no state schema.
func FormatStatePrompt(ws *WorkingState) string {
	return FormatStatePromptWithLore(ws, nil)
}

// CombineStateRules combines any static schema root rule with currently enabled MVU rule lore entries.
func CombineStateRules(ws *WorkingState, lore []model.LoreEntry) string {
	var parts []string
	var schemaRule string
	if ws != nil && ws.Schema.Root != nil {
		schemaRule = strings.TrimSpace(ws.Schema.Root.Rule)
	}
	liveRules := strings.TrimSpace(model.CollectActiveMVURules(lore))
	if schemaRule != "" && (liveRules == "" || !strings.Contains(liveRules, schemaRule)) {
		parts = append(parts, schemaRule)
	}
	if liveRules != "" {
		parts = append(parts, liveRules)
	}
	return strings.Join(parts, "\n\n")
}

// FormatStatePromptWithLore builds the initial-state tail section injected at the start of ④,
// dynamically projecting currently enabled MVU rule lore entries into 【状态更新规则】.
func FormatStatePromptWithLore(ws *WorkingState, lore []model.LoreEntry) string {
	if !ws.HasState() {
		return ""
	}
	view := ws.InitialView(4000)
	if view == "" {
		view = "（空）"
	}
	var parts []string
	parts = append(parts, "【当前状态】\n"+view)
	if rule := CombineStateRules(ws, lore); rule != "" {
		parts = append(parts, "【状态更新规则】\n"+rule)
	}
	parts = append(parts, "本轮如有状态变化，先调用 state_patch 再写正文")
	return strings.Join(parts, "\n\n")
}
