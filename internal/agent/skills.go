package agent

import (
	"fmt"
	"strings"

	"github.com/ailelix/AgenTavern/internal/model"
)

// skillCheckLine names the skills FormatSkills injects (non-empty content) for the review/polish instruction.
func skillCheckLine(skills []model.Skill) string {
	var names []string
	for _, sk := range skills {
		if strings.TrimSpace(string(sk.Content)) == "" {
			continue
		}
		names = append(names, sk.Name)
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("另外，请按已启用的技能（%s）逐句检查文风，不符合的地方用 edit_draft 修改", strings.Join(names, "、"))
}

func reviewInstructionFor(skills []model.Skill) string {
	if line := skillCheckLine(skills); line != "" {
		return reviewInstruction + "\n" + line
	}
	return reviewInstruction
}
