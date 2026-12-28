// Package model defines all GORM persistence models and schema migration.
package model

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ailelix/AgenTavern/internal/state"
)

// LongText maps to longtext on MySQL (whose text is capped at 64KB) and text elsewhere.
type LongText string

// GormDataType returns the generic GORM data type.
func (LongText) GormDataType() string { return "text" }

// GormDBDataType returns the dialect-specific column type for migrations.
func (LongText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "longtext"
	}
	return "text"
}

// MacroHit records a non-static macro encountered during import.
type MacroHit struct {
	Location string `json:"location"`
	Macro    string `json:"macro"`
}

// FieldImportStatus records the import status of a single card, preset, or lorebook field.
type FieldImportStatus struct {
	Field  string `json:"field"`
	Status string `json:"status"` // "imported" | "transformed" | "runtime-partial" | "unsupported"
	Note   string `json:"note,omitempty"`
}

// ImportReport captures warnings and transformation details produced during import.
type ImportReport struct {
	Warnings          []string            `json:"warnings,omitempty"`
	UnsupportedMacros []MacroHit          `json:"unsupported_macros,omitempty"`
	SkippedMarkers    []string            `json:"skipped_markers,omitempty"`
	AssistantEntries  []string            `json:"assistant_entries,omitempty"`
	DroppedRegex      []string            `json:"dropped_regex,omitempty"`
	MVU               *MVUReport          `json:"mvu,omitempty"`
	ERA               *ERAReport          `json:"era,omitempty"`
	PromptTemplate    *PTReport           `json:"prompt_template,omitempty"`
	Fields            []FieldImportStatus `json:"fields,omitempty"`
}

// PTFeature records a recognized ST-Prompt-Template feature and how AgenTavern handles it.
type PTFeature struct {
	Feature  string   `json:"feature"`
	Handling string   `json:"handling"` // "部分支持" | "已转换" | "仅识别（未转换）" | "未支持" | "暂不显示"
	Entries  []string `json:"entries,omitempty"`
}

// PTReport summarizes Prompt Template features detected during import.
type PTReport struct {
	Features          []PTFeature `json:"features,omitempty"`
	HiddenRenderCount int         `json:"hidden_render_count,omitempty"`
}

// MVUReport summarizes MVU signals and categorized entries/scripts found on a card.
type MVUReport struct {
	Signals             []string `json:"signals,omitempty"`
	InitVarEntries      []string `json:"init_var_entries,omitempty"`
	RuleEntries         []string `json:"rule_entries,omitempty"`
	OutputFormatEntries []string `json:"output_format_entries,omitempty"`
	BundleScripts       []string `json:"bundle_scripts,omitempty"`
	ZodScripts          []string `json:"zod_scripts,omitempty"`
	// ZodApplied is set once the browser-parsed exact schema has been stored.
	ZodApplied bool `json:"zod_applied,omitempty"`
}

// ERAReport summarizes ERA / ERA-Heron signals and categorized entries/scripts found on a card.
type ERAReport struct {
	Signals             []string `json:"signals,omitempty"`
	OutputFormatEntries []string `json:"output_format_entries,omitempty"` // disabled
	RuleEntries         []string `json:"rule_entries,omitempty"`          // author variable rules, kept and pointed at state_patch
	DisabledEntries     []string `json:"disabled_entries,omitempty"`      // [era_plan], disabled
	BundleScripts       []string `json:"bundle_scripts,omitempty"`        // marked as not executed
	Unsupported         []string `json:"unsupported,omitempty"`           // recognized but unsupported features
}

type Character struct {
	ID                      uint64 `gorm:"primaryKey"`
	CreatedAt               time.Time
	UpdatedAt               time.Time
	Name                    string       `gorm:"size:255"`
	Description             string       `gorm:"type:text"`
	Personality             string       `gorm:"type:text"`
	Scenario                string       `gorm:"type:text"`
	FirstMes                string       `gorm:"type:text"`
	AltGreetings            []string     `gorm:"serializer:json;type:text"`
	MesExample              string       `gorm:"type:text"`
	SystemPrompt            string       `gorm:"type:text"`
	PostHistoryInstructions string       `gorm:"type:text"`
	CreatorNotes            string       `gorm:"type:text"`
	Tags                    []string     `gorm:"serializer:json;type:text"`
	AvatarPath              string       `gorm:"size:512"`
	SourceFormat            string       `gorm:"size:32"`
	RawJSON                 LongText     `gorm:"type:text"`
	LorebookID              *uint64      `gorm:"index"`
	FooterWidget            string       `gorm:"size:255"`
	Report                  ImportReport `gorm:"serializer:json;type:text"`
	UserProfileEnabled      bool
	Nickname                string   `gorm:"size:255"`
	Creator                 string   `gorm:"size:255"`
	CharacterVersion        string   `gorm:"size:128"`
	GroupOnlyGreetings      []string `gorm:"serializer:json;type:text"`
	SourceURLs              []string `gorm:"serializer:json;type:text" json:"source,omitempty"`
	AssetsJSON              LongText `gorm:"type:text"`
	CreationDate            *int64
	ModificationDate        *int64
	SpecVersion             string `gorm:"size:32"`
}

type Lorebook struct {
	ID               uint64 `gorm:"primaryKey"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Name             string       `gorm:"size:255"`
	CharacterID      *uint64      `gorm:"index"`
	SourceLorebookID *uint64      `gorm:"index"`
	RawJSON          LongText     `gorm:"type:text"`
	Report           ImportReport `gorm:"serializer:json;type:text"`
}

// LoreSTConfig preserves SillyTavern World Info / V2 / V3 entry metadata.
// Optional scalar fields use pointers so unset values round-trip without false defaults.
type LoreSTConfig struct {
	Depth               *int           `json:"depth,omitempty"`
	Role                *int           `json:"role,omitempty"`
	Selective           *bool          `json:"selective,omitempty"`
	SelectiveLogic      *int           `json:"selective_logic,omitempty"` // 0=AND_ANY, 1=NOT_ALL, 2=NOT_ANY, 3=AND_ALL
	Probability         *int           `json:"probability,omitempty"`
	UseProbability      *bool          `json:"use_probability,omitempty"`
	Group               string         `json:"group,omitempty"`
	GroupOverride       *bool          `json:"group_override,omitempty"`
	GroupWeight         *int           `json:"group_weight,omitempty"`
	ScanDepth           *int           `json:"scan_depth,omitempty"`
	CaseSensitive       *bool          `json:"case_sensitive,omitempty"`
	MatchWholeWords     *bool          `json:"match_whole_words,omitempty"`
	UseRegex            *bool          `json:"use_regex,omitempty"`
	ExcludeRecursion    *bool          `json:"exclude_recursion,omitempty"`
	PreventRecursion    *bool          `json:"prevent_recursion,omitempty"`
	DelayUntilRecursion *int           `json:"delay_until_recursion,omitempty"`
	Sticky              *int           `json:"sticky,omitempty"`
	Cooldown            *int           `json:"cooldown,omitempty"`
	Delay               *int           `json:"delay,omitempty"`
	Triggers            []string       `json:"triggers,omitempty"`
	OutletName          string         `json:"outlet_name,omitempty"`
	IgnoreBudget        *bool          `json:"ignore_budget,omitempty"`
	Vectorized          *bool          `json:"vectorized,omitempty"`
	Extra               map[string]any `json:"extra,omitempty"`
}

type LoreEntry struct {
	ID            uint64 `gorm:"primaryKey"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LorebookID    uint64 `gorm:"index"`
	SourceUID     int
	Title         string   `gorm:"size:512"`
	Content       string   `gorm:"type:text"`
	Keys          []string `gorm:"serializer:json;type:text"`
	SecondaryKeys []string `gorm:"serializer:json;type:text"`
	Constant      bool
	Enabled       bool
	Zone          string `gorm:"size:32"` // prefix | tail | search
	Position      int
	Order         int
	HasEJS        bool
	MVURole       string        `gorm:"size:32"` // "" | initvar | rule | output_format
	STConfig      *LoreSTConfig `gorm:"serializer:json;type:text"`
}

type Preset struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Name      string `gorm:"size:255"`
	Kind      string `gorm:"size:32;default:'writing'"` // writing | background
	Builtin   bool
	RawJSON   LongText     `gorm:"type:text"`
	Report    ImportReport `gorm:"serializer:json;type:text"`
}

type PresetEntry struct {
	ID                uint64 `gorm:"primaryKey"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
	PresetID          uint64 `gorm:"index"`
	Identifier        string `gorm:"size:255"`
	Name              string `gorm:"size:512"`
	Content           string `gorm:"type:text"`
	Enabled           bool
	Marker            bool
	Order             int
	Zone              string `gorm:"size:32"` // before | after
	OriginalRole      string `gorm:"size:32"`
	HasEJS            bool
	InjectionDepth    *int
	InjectionOrder    *int
	InjectionTriggers []string `gorm:"serializer:json;type:text"`
	ForbidOverrides   bool     `gorm:"not null;default:false"`
}

type RegexScript struct {
	ID              uint64 `gorm:"primaryKey"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Scope           string   `gorm:"size:32;index:idx_regex_scope_owner"` // global | preset | character
	OwnerID         uint64   `gorm:"index:idx_regex_scope_owner"`
	Name            string   `gorm:"size:255"`
	FindRegex       string   `gorm:"type:text"`
	ReplaceString   string   `gorm:"type:text"`
	TrimStrings     []string `gorm:"serializer:json;type:text"`
	Placement       []int    `gorm:"serializer:json;type:text"`
	DisplayOnly     bool
	PromptOnly      bool
	MinDepth        *int
	MaxDepth        *int
	Disabled        bool
	RunOnEdit       bool
	SubstituteRegex int
	Order           int
}

type Persona struct {
	ID          uint64 `gorm:"primaryKey"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Name        string `gorm:"size:255"`
	Description string `gorm:"type:text"`
	AvatarPath  string `gorm:"size:512"`
	IsDefault   bool
}

type CardScript struct {
	ID          uint64 `gorm:"primaryKey"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CharacterID uint64   `gorm:"index"`
	Name        string   `gorm:"size:255"`
	Content     LongText `gorm:"type:text"`
	Enabled     bool
	Buttons     json.RawMessage `gorm:"serializer:json;type:text"`
	Raw         json.RawMessage `gorm:"serializer:json;type:text"`
	IsMVUBundle bool
	IsMVUZod    bool
	IsERABundle bool
}

type StateTemplate struct {
	ID                uint64 `gorm:"primaryKey"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
	CharacterID       uint64                  `gorm:"uniqueIndex"`
	Schema            state.Schema            `gorm:"serializer:json;type:text"`
	Initial           LongText                `gorm:"type:text"`
	GreetingOverrides map[int][]state.PatchOp `gorm:"serializer:json;type:text"`
}

type Chat struct {
	ID                  uint64 `gorm:"primaryKey"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
	CharacterID         uint64  `gorm:"index"`
	PersonaID           *uint64 `gorm:"index"`
	ProfileID           *uint64 `gorm:"index"`
	Title               string  `gorm:"size:255"`
	CurrentLeafID       *uint64
	UserProfileMode     string   `gorm:"size:8"`
	UserProfileSnapshot LongText `gorm:"type:text"`
}

type ChatLorebook struct {
	ID         uint64 `gorm:"primaryKey"`
	ChatID     uint64 `gorm:"uniqueIndex:idx_chat_lorebook"`
	LorebookID uint64 `gorm:"uniqueIndex:idx_chat_lorebook;index"`
	Position   int
}

type Skill struct {
	ID          uint64 `gorm:"primaryKey"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Name        string   `gorm:"size:255;uniqueIndex"`
	Description string   `gorm:"type:text"`
	Content     LongText `gorm:"type:text"`
	SourceURL   string   `gorm:"size:1024"`
}

type ChatSkill struct {
	ID       uint64 `gorm:"primaryKey"`
	ChatID   uint64 `gorm:"uniqueIndex:idx_chat_skill"`
	SkillID  uint64 `gorm:"uniqueIndex:idx_chat_skill;index"`
	Position int
}

type Message struct {
	ID              uint64 `gorm:"primaryKey"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	ChatID          uint64   `gorm:"index"`
	ParentID        *uint64  `gorm:"index"`
	Role            string   `gorm:"size:32"` // user | assistant | system
	Content         LongText `gorm:"type:text"`
	Status          string   `gorm:"size:32"` // draft | committed
	Scratch         LongText `gorm:"type:text"`
	ToolEvents      LongText `gorm:"type:text"`
	CompatVars      LongText `gorm:"type:text"`
	StateSnapshotID *uint64
	MemoryVersionID       *uint64
	StatePatchPruneAnchor bool     `gorm:"not null;default:false"`
	IsHidden              bool     `gorm:"not null;default:false"`
	Extra           LongText `gorm:"type:text"`
}

type StateSchema struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	ChatID    uint64       `gorm:"uniqueIndex"`
	Schema    state.Schema `gorm:"serializer:json;type:text"`
}

type StateSnapshot struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	ChatID    uint64   `gorm:"index"`
	MessageID uint64   `gorm:"index"`
	Data      LongText `gorm:"type:text"`
}

type VariableBag struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Scope     string   `gorm:"size:32;uniqueIndex:idx_var_scope_owner"` // global | character | chat
	OwnerID   uint64   `gorm:"uniqueIndex:idx_var_scope_owner"`
	Data      LongText `gorm:"type:text"`
}

// ScopedVariable stores namespaced variables across global, character, chat, preset,
// extension, script, and internal (e.g. wi_effects) scopes with optimistic locking.
type ScopedVariable struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Scope     string   `gorm:"size:32;uniqueIndex:idx_scoped_var_key"`
	OwnerID   uint64   `gorm:"uniqueIndex:idx_scoped_var_key"`
	ScopeKey  string   `gorm:"size:191;uniqueIndex:idx_scoped_var_key"`
	Data      LongText `gorm:"type:text"`
	Revision  int64    `gorm:"default:1"`
}

type MemoryVersion struct {
	ID              uint64 `gorm:"primaryKey"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	ChatID          uint64 `gorm:"index"`
	AnchorMessageID uint64 `gorm:"index"`
	Pending         bool
	Abstract        LongText `gorm:"type:text"`
	Profiles        LongText `gorm:"type:text"`
	Relationships   LongText `gorm:"type:text"`
	Timeline        LongText `gorm:"type:text"`
	Items           LongText `gorm:"type:text"`
}

type Provider struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Name      string          `gorm:"size:255"`
	Source    string          `gorm:"size:64"`
	BaseURL   string          `gorm:"size:512"`
	Config    ProviderConfig  `gorm:"serializer:json;type:text"`
	Secrets   ProviderSecrets `gorm:"serializer:json;type:text" json:"-"`
}

// ProviderModel is one model a provider lists (cached by "refresh"), plus the user's per-model
// overrides. A nil override means "use the models.dev catalog value".
type ProviderModel struct {
	ID             uint64 `gorm:"primaryKey"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ProviderID     uint64 `gorm:"uniqueIndex:idx_provider_model"`
	ModelID        string `gorm:"size:255;uniqueIndex:idx_provider_model"`
	Context        *int
	Output         *int
	CostInput      *float64
	CostOutput     *float64
	CostCacheRead  *float64
	CostCacheWrite *float64
}

// Effective merges pm's overrides over the catalog entry cm (either may be nil) into a new
// CatalogModel for display and context sizing. Without a catalog entry the capability flags
// default to permissive values (temperature and tools allowed).
func (pm *ProviderModel) Effective(cm *CatalogModel, modelID string) *CatalogModel {
	var out CatalogModel
	if cm != nil {
		out = *cm
	} else {
		out = CatalogModel{ModelID: modelID, Temperature: true, ToolCall: true}
	}
	if pm == nil {
		return &out
	}
	if pm.Context != nil {
		out.Context = *pm.Context
	}
	if pm.Output != nil {
		out.Output = *pm.Output
	}
	if pm.CostInput != nil {
		out.CostInput = pm.CostInput
	}
	if pm.CostOutput != nil {
		out.CostOutput = pm.CostOutput
	}
	if pm.CostCacheRead != nil {
		out.CostCacheRead = pm.CostCacheRead
	}
	if pm.CostCacheWrite != nil {
		out.CostCacheWrite = pm.CostCacheWrite
	}
	return &out
}

type ModelProfile struct {
	ID                    uint64 `gorm:"primaryKey"`
	CreatedAt             time.Time
	UpdatedAt             time.Time
	Name                  string  `gorm:"size:255"`
	ProviderID            uint64  `gorm:"index"`
	ModelID               string  `gorm:"size:255"`
	PresetID              *uint64 `gorm:"index"`
	Temperature           *float64
	TopP                  *float64
	MaxOutputTokens       *int
	ReasoningEffort       string `gorm:"size:32"`
	ServiceTier           string `gorm:"size:32"`
	MaxSteps              int
	ReviewEnabled         bool
	StateExtractorEnabled bool
}

type Setting struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Key       string `gorm:"size:191;uniqueIndex"`
	Value     string `gorm:"type:text"`
}

// TokenUsage records token consumption for an AgentRun.
type TokenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning"`
}

type AgentRun struct {
	ID                uint64 `gorm:"primaryKey"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ChatID            uint64     `gorm:"index"`
	MessageID         *uint64    `gorm:"index"`
	Kind              string     `gorm:"size:32"` // turn | polish | fix | compaction | state_extract | memory_update | user_profile
	Status            string     `gorm:"size:32"`
	Error             string     `gorm:"type:text"`
	Steps             LongText   `gorm:"type:text"`
	Usage             TokenUsage `gorm:"serializer:json;type:text"`
	ProfileID         *uint64
	ProfileName       string `gorm:"size:255"`
	Model             string `gorm:"size:255"`
	TTFTMs            *int64
	FirstTokenMs      *int64
	TPS               *float64
	DurationMs        int64
	CostUSD           *float64
	CostSource        string `gorm:"size:16"` // upstream | estimated | mixed (empty on legacy rows -> estimated)
	FirstPromptTokens       int64
	MemoryVersionID         *uint64
	StatePatchPruneAnchorID *uint64
	ContextBreakdown        LongText `gorm:"type:text"`
}

type SchemaVersion struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Version   int
}

// CatalogModel stores a trimmed model entry imported from models.dev.
type CatalogModel struct {
	ID               uint64   `gorm:"primaryKey" json:"-"`
	ProviderID       string   `gorm:"size:128;index" json:"provider_id"`
	ModelID          string   `gorm:"size:255;index" json:"model_id"`
	Name             string   `gorm:"size:255" json:"name"`
	Context          int      `json:"context"`
	Output           int      `json:"output"`
	Reasoning        bool     `json:"reasoning"`
	ReasoningOptions []string `gorm:"serializer:json;type:text" json:"reasoning_options"`
	Temperature      bool     `json:"temperature"`
	ToolCall         bool     `json:"tool_call"`
	InterleavedField string   `gorm:"size:64" json:"interleaved_field,omitempty"`
	CostInput        *float64 `json:"cost_input"`
	CostOutput       *float64 `json:"cost_output"`
	CostReasoning    *float64 `json:"cost_reasoning"`
	CostCacheRead    *float64 `json:"cost_cache_read"`
	CostCacheWrite   *float64 `json:"cost_cache_write"`
}

// UserProfile stores the single global USER.md document maintained for the user.
type UserProfile struct {
	ID        uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Content   LongText `gorm:"type:text"`
	LastRunAt *time.Time
}

// UserSignal records an out-of-story user signal used to incrementally update UserProfile.
type UserSignal struct {
	ID          uint64 `gorm:"primaryKey"`
	CreatedAt   time.Time
	Kind        string   `gorm:"size:32"` // swipe_choice | fix | polish | edit | user_message
	ChatID      uint64   `gorm:"index"`
	CharacterID uint64   `gorm:"index"`
	MessageID   uint64   `gorm:"index"`
	RejectedIDs []uint64 `gorm:"serializer:json;type:text"`
	Text        LongText `gorm:"type:text"`
	Before      LongText `gorm:"type:text"`
	After       LongText `gorm:"type:text"`
	Processed   bool     `gorm:"index"`
}
