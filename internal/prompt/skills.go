package prompt

import (
	"fmt"
	"strings"

	"github.com/ailelix/AgenTavern/internal/model"
)

const skillIntro = "以下技能用来约束本轮正文的写法，写作和审稿时都要遵守。其中提到的工具、向用户提问、输出修改说明等流程不适用，非小说文体的段落也可以忽略，只取它对文字本身的要求"

// FormatSkills renders enabled skills into the verbatim tail block.
// Skills with empty trimmed content are skipped.
func FormatSkills(skills []model.Skill) string {
	var blocks []string
	for _, sk := range skills {
		body := strings.TrimSpace(string(sk.Content))
		if body == "" {
			continue
		}
		blocks = append(blocks, fmt.Sprintf("【技能：%s】\n%s\n\n%s", sk.Name, skillIntro, body))
	}
	return strings.Join(blocks, "\n\n")
}
