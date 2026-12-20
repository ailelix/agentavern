package importer

import (
	"regexp"

	"github.com/ailelix/AgenTavern/internal/state"
)

// Matches the same reasoning/thinking tags as internal/chat/generate_compat.go thinkBlockRe,
// including unclosed blocks running to the end of the text.
var reReplyThinkBlock = regexp.MustCompile(`(?is)<(think|thinking|reasoning|thought|analysis)\b[^>]*>(?:.*?</(?:think|thinking|reasoning|thought|analysis)>|.*$)`)

// Matches <UpdateVariable>...</UpdateVariable> or standalone <JSONPatch>...</JSONPatch> in order.
var reReplyMVUBlock = regexp.MustCompile(`(?is)<UpdateVariable>([\s\S]*?)</UpdateVariable>|<JSONPatch>([\s\S]*?)</JSONPatch>`)

// ParseMVUReplyOps strips thinking blocks from an assistant reply, collects all
// <UpdateVariable> bodies and standalone <JSONPatch> blocks in appearance order,
// and parses them with the same statement parser used for card greetings.
// <initvar> blocks are intentionally ignored for replies.
func ParseMVUReplyOps(text string) (ops []state.PatchOp, warnings []string) {
	if text == "" {
		return nil, nil
	}
	stripped := reReplyThinkBlock.ReplaceAllString(text, "")
	matches := reReplyMVUBlock.FindAllStringSubmatch(stripped, -1)
	if len(matches) == 0 {
		return nil, nil
	}
	for _, m := range matches {
		body := m[1]
		if body == "" && m[0] != "" && (len(m[0]) >= 11 && (m[0][1] == 'J' || m[0][1] == 'j')) {
			// Standalone <JSONPatch>...</JSONPatch> block: pass full block so
			// parseUpdateVarStatements extracts it via transformMVUBlocks.
			body = m[0]
		}
		blockOps, blockWarns := parseUpdateVarStatements(body)
		ops = append(ops, blockOps...)
		warnings = append(warnings, blockWarns...)
	}
	return ops, warnings
}
