// Package userprofile implements USER.md document parsing, prompt rendering, scope resolution, and background profile updates.
package userprofile

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Template is the default empty USER.md document with the five fixed level-2 headings.
const Template = "## 用户自述\n\n## 性格画像\n\n## 理解提示\n\n## 偏好\n\n## 雷点\n"

const (
	userSectionName = "用户自述"
	injectionNotice = "以下是屏幕前用户的阅读偏好，只影响写法，不改变角色设定和剧情事实；与角色卡或预设冲突时，以角色卡和预设为准"
)

// InjectedSections lists the four sections included when rendering USER.md into a chat prompt.
var InjectedSections = []string{"用户自述", "理解提示", "偏好", "雷点"}

var evidenceRe = regexp.MustCompile(`[ \t]*〔依据：[^〕\n]*〕`)

// Sections splits doc by level-2 markdown headings ("## ") at the start of a line.
// Keys are trimmed heading titles; values are trimmed section bodies.
func Sections(doc string) map[string]string {
	out := make(map[string]string)
	normalized := strings.ReplaceAll(doc, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var curName string
	var buf []string
	flush := func() {
		if curName != "" {
			out[curName] = strings.TrimSpace(strings.Join(buf, "\n"))
		}
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			flush()
			curName = strings.TrimSpace(line[len("## "):])
			buf = nil
			continue
		}
		if curName != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return out
}

// Render formats the non-empty injected sections of doc for inclusion in the memory prompt part.
// It omits 「性格画像」 and strips trailing 「〔依据：…〕」 annotations.
// Returns "" if all injected sections are empty.
func Render(doc string) string {
	secs := Sections(doc)
	parts := make([]string, 0, len(InjectedSections))
	for _, name := range InjectedSections {
		body := stripEvidence(secs[name])
		if body == "" {
			continue
		}
		parts = append(parts, "### "+name+"\n"+body)
	}
	if len(parts) == 0 {
		return ""
	}
	return "<user_profile>\n" + injectionNotice + "\n\n" + strings.Join(parts, "\n\n") + "\n</user_profile>"
}

// GuardEdit validates a single-occurrence replacement of old with new in doc.
// It rejects empty, missing, or ambiguous old strings, and rejects any edit that touches or alters 「用户自述」.
func GuardEdit(doc, old, new string) error {
	if old == "" {
		return errors.New("参数 old 不能为空")
	}
	cnt := strings.Count(doc, old)
	if cnt == 0 {
		return errors.New("未在文档中找到目标文本，请确认原文完全一致")
	}
	if cnt > 1 {
		return fmt.Errorf("目标文本在文档中出现了 %d 次，请提供更长上下文使其唯一匹配", cnt)
	}

	idx := strings.Index(doc, old)
	if start, end, ok := sectionByteRange(doc, userSectionName); ok {
		if idx < end && idx+len(old) > start {
			return errors.New("「用户自述」只能由用户修改")
		}
	}

	updated := strings.Replace(doc, old, new, 1)
	if Sections(doc)[userSectionName] != Sections(updated)[userSectionName] {
		return errors.New("「用户自述」只能由用户修改")
	}
	_, _, hadUser := sectionByteRange(doc, userSectionName)
	_, _, hasUser := sectionByteRange(updated, userSectionName)
	if hadUser != hasUser {
		return errors.New("「用户自述」只能由用户修改")
	}
	return nil
}

// Effective reports whether the user profile feature is active for a chat given
// the global master switch, character default, and per-chat override mode ("", "on", "off").
func Effective(master bool, cardEnabled bool, chatMode string) bool {
	return master && (chatMode == "on" || (chatMode == "" && cardEnabled))
}

func stripEvidence(s string) string {
	if s == "" {
		return ""
	}
	cleaned := evidenceRe.ReplaceAllString(s, "")
	lines := strings.Split(cleaned, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// sectionByteRange returns the half-open byte range [start, end) in doc covering the named "## " heading
// and everything up to (but excluding) the next "## " heading or EOF.
func sectionByteRange(doc, name string) (start, end int, ok bool) {
	pos := 0
	for pos <= len(doc) {
		lineEnd := len(doc)
		nextPos := len(doc) + 1
		if nl := strings.IndexByte(doc[pos:], '\n'); nl >= 0 {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		line := strings.TrimSuffix(doc[pos:lineEnd], "\r")
		if strings.HasPrefix(line, "## ") {
			title := strings.TrimSpace(line[len("## "):])
			if ok {
				return start, pos, true
			}
			if title == name {
				start = pos
				ok = true
			}
		}
		if nextPos > len(doc) {
			break
		}
		pos = nextPos
	}
	if ok {
		return start, len(doc), true
	}
	return 0, 0, false
}
