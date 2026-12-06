package memory

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ailelix/AgenTavern/internal/model"
)

// Profile describes a single character in structured memory.
type Profile struct {
	Name   string `json:"name"`
	Traits string `json:"traits"`
}

// Relationship describes the relationship between two entities.
type Relationship struct {
	A        string `json:"a"`
	B        string `json:"b"`
	Relation string `json:"relation"`
}

// TimelineEntry describes one story event anchored to floor numbers [From, To].
type TimelineEntry struct {
	Summary string `json:"summary"`
	From    int    `json:"from"`
	To      int    `json:"to"`
}

// TimelineChapter groups chronological TimelineEntry events under a chapter heading.
type TimelineChapter struct {
	Chapter string          `json:"chapter"`
	Entries []TimelineEntry `json:"entries"`
}

// Item describes a tracked inventory or story item.
type Item struct {
	Name   string `json:"name"`
	Holder string `json:"holder"`
	Note   string `json:"note"`
}

// Document represents the complete structured memory payload produced by compaction or memory updates.
type Document struct {
	Abstract      string            `json:"abstract"`
	Profiles      []Profile         `json:"profiles"`
	Relationships []Relationship    `json:"relationships"`
	Timeline      []TimelineChapter `json:"timeline"`
	Items         []Item            `json:"items"`
}

type profilesCol struct {
	Profiles []Profile `json:"profiles"`
}

type relationshipsCol struct {
	Relationships []Relationship `json:"relationships"`
}

type timelineCol struct {
	Timeline []TimelineChapter `json:"timeline"`
}

type itemsCol struct {
	Items []Item `json:"items"`
}

// ParseDocument extracts the structured Document from a stored MemoryVersion.
func ParseDocument(mv *model.MemoryVersion) Document {
	if mv == nil {
		return Document{}
	}
	doc := Document{
		Abstract: strings.TrimSpace(string(mv.Abstract)),
	}
	var pc profilesCol
	if parseColumnJSON(string(mv.Profiles), &pc) {
		doc.Profiles = pc.Profiles
	}
	var rc relationshipsCol
	if parseColumnJSON(string(mv.Relationships), &rc) {
		doc.Relationships = rc.Relationships
	}
	var tc timelineCol
	if parseColumnJSON(string(mv.Timeline), &tc) {
		doc.Timeline = tc.Timeline
	}
	var ic itemsCol
	if parseColumnJSON(string(mv.Items), &ic) {
		doc.Items = ic.Items
	}
	return doc
}

// WriteDocument serializes doc into the five content fields of mv.
func WriteDocument(mv *model.MemoryVersion, doc Document) {
	mv.Abstract = model.LongText(strings.TrimSpace(doc.Abstract))
	mv.Profiles = marshalColumnJSON(profilesCol{Profiles: nonNilSlice(doc.Profiles)})
	mv.Relationships = marshalColumnJSON(relationshipsCol{Relationships: nonNilSlice(doc.Relationships)})
	mv.Timeline = marshalColumnJSON(timelineCol{Timeline: nonNilSlice(doc.Timeline)})
	mv.Items = marshalColumnJSON(itemsCol{Items: nonNilSlice(doc.Items)})
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func marshalColumnJSON(v any) model.LongText {
	b, _ := json.Marshal(v)
	return model.LongText(b)
}

func parseColumnJSON(raw string, dst any) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	return json.Unmarshal([]byte(trimmed), dst) == nil
}

// Format renders a committed (non-Pending) MemoryVersion into compact Chinese prose
// suitable for ② of prompt assembly.
func Format(m *model.MemoryVersion) string {
	if m == nil || m.Pending {
		return ""
	}
	var sections []string

	if abs := strings.TrimSpace(string(m.Abstract)); abs != "" {
		sections = append(sections, "【摘要】\n"+abs)
	}

	if profSec := formatProfilesSection(string(m.Profiles)); profSec != "" {
		sections = append(sections, profSec)
	}
	if relSec := formatRelationshipsSection(string(m.Relationships)); relSec != "" {
		sections = append(sections, relSec)
	}
	if tlSec := formatTimelineSection(string(m.Timeline)); tlSec != "" {
		sections = append(sections, tlSec)
	}
	if itemSec := formatItemsSection(string(m.Items)); itemSec != "" {
		sections = append(sections, itemSec)
	}

	if len(sections) == 0 {
		return ""
	}
	sections = append(sections, "需要细节时用 history_read 读取对应楼层原文")
	return strings.Join(sections, "\n\n")
}

func formatProfilesSection(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var col profilesCol
	if parseColumnJSON(trimmed, &col) {
		if len(col.Profiles) == 0 {
			return ""
		}
		lines := make([]string, 0, len(col.Profiles))
		for _, p := range col.Profiles {
			if p.Traits != "" {
				lines = append(lines, fmt.Sprintf("- %s：%s", p.Name, p.Traits))
			} else {
				lines = append(lines, "- "+p.Name)
			}
		}
		return "【人物档案】\n" + strings.Join(lines, "\n")
	}
	return "【人物档案】\n" + trimmed
}

func formatRelationshipsSection(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var col relationshipsCol
	if parseColumnJSON(trimmed, &col) {
		if len(col.Relationships) == 0 {
			return ""
		}
		lines := make([]string, 0, len(col.Relationships))
		for _, r := range col.Relationships {
			lines = append(lines, fmt.Sprintf("- %s 与 %s：%s", r.A, r.B, r.Relation))
		}
		return "【人物关系】\n" + strings.Join(lines, "\n")
	}
	return "【人物关系】\n" + trimmed
}

func formatTimelineSection(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var col timelineCol
	if parseColumnJSON(trimmed, &col) {
		var lines []string
		for _, ch := range col.Timeline {
			for _, e := range ch.Entries {
				prefix := ""
				if strings.TrimSpace(ch.Chapter) != "" {
					prefix = "[" + ch.Chapter + "] "
				}
				lines = append(lines, fmt.Sprintf("- %s%s（#%d–#%d）", prefix, e.Summary, e.From, e.To))
			}
		}
		if len(lines) == 0 {
			return ""
		}
		return "【时间线大纲】\n" + strings.Join(lines, "\n")
	}
	return "【时间线大纲】\n" + trimmed
}

func formatItemsSection(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var col itemsCol
	if parseColumnJSON(trimmed, &col) {
		if len(col.Items) == 0 {
			return ""
		}
		lines := make([]string, 0, len(col.Items))
		for _, it := range col.Items {
			line := "- " + it.Name
			if it.Holder != "" {
				line += "（持有：" + it.Holder + "）"
			}
			if it.Note != "" {
				line += "：" + it.Note
			}
			lines = append(lines, line)
		}
		return "【道具汇总】\n" + strings.Join(lines, "\n")
	}
	return "【道具汇总】\n" + trimmed
}
