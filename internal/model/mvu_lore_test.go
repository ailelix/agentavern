package model

import (
	"strings"
	"testing"
)

func TestMVULoreSuppressed(t *testing.T) {
	cases := []struct {
		role string
		want bool
	}{
		{"initvar", true},
		{"output_format", true},
		{"rule", true},
		{"", false},
		{"other", false},
	}
	for _, tc := range cases {
		if got := MVULoreSuppressed(tc.role); got != tc.want {
			t.Errorf("MVULoreSuppressed(%q) = %v, want %v", tc.role, got, tc.want)
		}
	}
}

func TestClassifyMVULoreEntry(t *testing.T) {
	cases := []struct {
		name    string
		title   string
		content string
		want    string
	}{
		// InitVar entries
		{"initvar bracket", "[InitVar]变量（勿动）", "日期: \"\"", "initvar"},
		{"initvar lowercase", "[initvar]变量初始化勿开", "世界:\n  当前时间: ''", "initvar"},
		{"initvar suffix", "[initvar]2", "备注: []", "initvar"},

		// Output format entries
		{"mvu_update output format", "[mvu_update]变量输出格式", "变量输出格式:\n  rule:\n    - 输出 <UpdateVariable>", "output_format"},
		{"mvu_update output format emphasis", "[mvu_update]变量输出格式强调", "---\n变量输出格式强调:\n  rule: The following must be inserted", "output_format"},
		{"english output format title", "Variable Output Format", "emit <UpdateVariable>", "output_format"},
		{"output_format underscore title", "mvu_output_format", "format", "output_format"},
		{"output format title with lodash", "输出格式", "使用 _.set('hp', 10) 更新", "output_format"},
		{"update_variable_rules tag", "变量格式说明", "---\n<update_variable_rules>\nrule:\n  - test\n</update_variable_rules>", "output_format"},
		{"english update analysis marker", "Format", "you must output the update analysis and the actual update commands", "output_format"},
		{"content prefix output format", "格式说明", "---\n变量输出格式:\n  rule: []", "output_format"},

		// Rule entries (including hybrid rules mentioning <UpdateVariable> / <JSONPatch>)
		{
			"hybrid mvu_update variable rule",
			"[mvu_update]变量更新规则",
			"---\n变量更新规则:\n  神豪资产与财务:\n    type: \"只写 <JSONPatch> 变更，禁止额外 <UpdateVariable>\"",
			"rule",
		},
		{
			"hybrid mvu_update with close tag",
			"[mvu_update]变量更新规则",
			"---\n变量更新规则:\n  通用:\n    check:\n      - 每回复末输出 <UpdateVariable>...</UpdateVariable>",
			"rule",
		},
		{"plain chinese variable rule", "变量更新规则", "好感度每次互动变化 -5~+8，范围 0~100。", "rule"},
		{"mvu rule title", "斗罗 · 玩家修炼MVU更新规则（/斗罗修炼）", "<rule_douluo_mvu_cultivation>\n使用 JsonPatch 更新 /斗罗修炼/...", "rule"},
		{"mvu english rule title", "MVU Update Rules", "Track HP between 0 and 100.", "rule"},
		{"yaml variable update rule prefix", "[玩法规则]宝物效果与事件", "---\n变量更新规则:\n  玩法:\n    宝物事件:\n      type: '[]'", "rule"},

		// Ordinary lore entries that must NOT be suppressed
		{
			"gameplay entry mentioning UpdateVariable",
			"打脸与装逼机制",
			"<rule_打脸与装逼机制>\n核心规则:\n  - 有真实冲突才触发，并在 <UpdateVariable> 中记录名望变化。",
			"",
		},
		{
			"task generation rule",
			"任务生成规则",
			"---\n任务生成规则:\n  总则:\n    - 任务台只是辅助奖励板，不强逼 {{user}} 打工。",
			"",
		},
		{
			"worldview dlc mentioning UpdateVariable",
			"世界观 · 架空古朝 · 皇权江湖",
			"<worldview_dlc id=\"ancient\">\n大晟王朝设定；进入时在 <UpdateVariable> 中更新世界观字段。",
			"",
		},
		{
			"anomaly rule dlc",
			"法则 · 规则怪谈（暗影禁忌）",
			"<worldview_rule id=\"anomaly_rule\">\n随地潜伏的规则死局",
			"",
		},
		{
			"logic check mentioning UpdateVariable",
			"合理性审查（精炼版）",
			"## 合理性审查\n在开头用 <logic_check> 自查 8 项，之后再写正文与 <UpdateVariable>。",
			"",
		},
		{
			"persona rule optional",
			"男user规则（可选开）：青涩主角",
			"规则:\n  名称: 青涩活力",
			"",
		},
		{
			"ejs template reading stat_data",
			"[mvu_update]变量动态提示",
			"<% if (getvar('stat_data.好感度') > 50) { %>态度温柔<% } %>",
			"",
		},
		{
			"ejs template with variable rule title",
			"变量更新规则",
			"<%- getvar('stat_data') %> 每次更新",
			"",
		},
		{
			"prose output format entry",
			"正文输出格式",
			"每段不超过三行，对白单独成行。",
			"",
		},
		{
			"english prose output format entry",
			"Response Output Format",
			"Keep paragraphs short and avoid bullet lists.",
			"",
		},
		{
			"mvu_output_format with variable title marker",
			"mvu_output_format",
			"Always emit the block at the end.",
			"output_format",
		},
		{
			"chinese variable output format title without markers",
			"变量输出格式",
			"每次回复末尾附带变量更新。",
			"output_format",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyMVULoreEntry(tc.title, tc.content); got != tc.want {
				t.Errorf("ClassifyMVULoreEntry(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

func TestRewriteMVURuleForPrompt(t *testing.T) {
	t.Run("empty and whitespace", func(t *testing.T) {
		if got := RewriteMVURuleForPrompt("   \r\n\t  "); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("plain rule unchanged except CRLF normalization", func(t *testing.T) {
		got := RewriteMVURuleForPrompt("  好感度: 每次 +1\r\n  上限: 100  ")
		want := "好感度: 每次 +1\n  上限: 100"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("redirects inline tags without close tag and cleans spacing", func(t *testing.T) {
		src := "请通过 <UpdateVariable><JSONPatch> 提交变更，或在 `<UpdateVariable>`、(<JSONPatch>) 中更新。"
		got := RewriteMVURuleForPrompt(src)
		if !strings.HasPrefix(got, MVURulePromptNote+"\n\n") {
			t.Fatalf("missing prompt note prefix: %q", got)
		}
		if strings.Contains(got[len(MVURulePromptNote):], "<UpdateVariable>") || strings.Contains(got[len(MVURulePromptNote):], "<JSONPatch>") {
			t.Fatalf("inline tags were not redirected: %q", got)
		}
		if !strings.Contains(got, "请通过 state_patch 提交变更") {
			t.Fatalf("expected redirected text in %q", got)
		}
		if !strings.Contains(got, "`state_patch`、(state_patch)") {
			t.Fatalf("expected trimmed punctuation spacing in %q", got)
		}
	})

	t.Run("keeps body tags when closing tag is present", func(t *testing.T) {
		src := "每轮输出 <UpdateVariable><JSONPatch>[]</JSONPatch></UpdateVariable>。"
		got := RewriteMVURuleForPrompt(src)
		if !strings.HasPrefix(got, MVURulePromptNote+"\n\n") {
			t.Fatalf("missing prompt note prefix: %q", got)
		}
		if !strings.HasSuffix(got, src) {
			t.Fatalf("expected body preserved when closing tag present, got %q", got)
		}
	})

	t.Run("prepends note on lodash command mention", func(t *testing.T) {
		src := "使用 _.set('好感度', 10) 更新。"
		got := RewriteMVURuleForPrompt(src)
		if !strings.HasPrefix(got, MVURulePromptNote+"\n\n") {
			t.Fatalf("missing prompt note prefix: %q", got)
		}
		if !strings.HasSuffix(got, src) {
			t.Fatalf("expected _.set body preserved, got %q", got)
		}
	})
}

func TestCollectActiveMVURules(t *testing.T) {
	lore := []LoreEntry{
		{Title: "[InitVar]", MVURole: "initvar", Enabled: true, Content: "a: 1"},
		{Title: "变量输出格式", MVURole: "output_format", Enabled: true, Content: "fmt"},
		{Title: "普通设定", MVURole: "", Enabled: true, Content: "world"},
		{Title: "停用规则", MVURole: "rule", Enabled: false, Content: "disabled rule"},
		{Title: "规则1", MVURole: "rule", Enabled: true, Content: "在 <JSONPatch> 中更新好感度"},
		{Title: "空白规则", MVURole: "rule", Enabled: true, Content: "   "},
		{Title: "规则2", MVURole: "rule", Enabled: true, Content: "金钱不得为负"},
	}

	got := CollectActiveMVURules(lore)
	wantRule1 := RewriteMVURuleForPrompt("在 <JSONPatch> 中更新好感度")
	want := wantRule1 + "\n\n金钱不得为负"
	if got != want {
		t.Fatalf("CollectActiveMVURules() =\n%q\nwant:\n%q", got, want)
	}
}
