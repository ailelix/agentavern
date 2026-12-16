package userprofile

import (
	"strings"
	"testing"
)

func TestRenderInjectsFourSections(t *testing.T) {
	doc := `## 用户自述
喜欢冷色调叙事

## 性格画像
主导 Ni，辅助 Fe（置信度：中）

## 理解提示
- 他常轻描淡写，要读出言外之意

## 偏好
- 慢热推进 〔依据：放弃 3 次〕
- 对话克制〔依据：修改 2 次〕

## 雷点
- 强行降智 〔依据：/fix 2 次〕
`
	got := Render(doc)
	if strings.Contains(got, "Ni") || strings.Contains(got, "性格画像") {
		t.Fatalf("Render must exclude 性格画像, got:\n%s", got)
	}
	if strings.Contains(got, "依据：") || strings.Contains(got, "〔") {
		t.Fatalf("Render must strip evidence annotations, got:\n%s", got)
	}
	for _, want := range []string{
		"<user_profile>",
		"</user_profile>",
		"以下是屏幕前用户的阅读偏好，只影响写法，不改变角色设定和剧情事实；与角色卡或预设冲突时，以角色卡和预设为准",
		"### 用户自述",
		"喜欢冷色调叙事",
		"### 理解提示",
		"他常轻描淡写，要读出言外之意",
		"### 偏好",
		"- 慢热推进",
		"- 对话克制",
		"### 雷点",
		"- 强行降智",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Render missing %q in:\n%s", want, got)
		}
	}
}

func TestRenderEmpty(t *testing.T) {
	if got := Render(Template); got != "" {
		t.Fatalf("Render(Template) = %q, want empty", got)
	}
	if got := Render(""); got != "" {
		t.Fatalf("Render(\"\") = %q, want empty", got)
	}
	// Only 性格画像 populated should still render empty.
	onlyPersona := "## 性格画像\n主导 Ti\n"
	if got := Render(onlyPersona); got != "" {
		t.Fatalf("Render(only 性格画像) = %q, want empty", got)
	}
}

func TestRenderMissingHeadings(t *testing.T) {
	doc := "## 偏好\n慢热"
	secs := Sections(doc)
	if secs["偏好"] != "慢热" {
		t.Fatalf("Sections[偏好] = %q, want 慢热", secs["偏好"])
	}
	if secs["用户自述"] != "" || secs["雷点"] != "" {
		t.Fatalf("missing sections should be empty, got %+v", secs)
	}

	got := Render(doc)
	if !strings.Contains(got, "### 偏好\n慢热") {
		t.Fatalf("Render missing 偏好 section:\n%s", got)
	}
	for _, absent := range []string{"### 用户自述", "### 理解提示", "### 雷点", "### 性格画像"} {
		if strings.Contains(got, absent) {
			t.Errorf("Render should not contain empty section %q:\n%s", absent, got)
		}
	}
}

func TestGuardEditUserSection(t *testing.T) {
	doc := `## 用户自述
保持冷色调

## 性格画像
主导 Ni

## 偏好
- 慢热
- 慢热
`
	// Edit inside 用户自述 must fail.
	if err := GuardEdit(doc, "保持冷色调", "改成暖色调"); err == nil || !strings.Contains(err.Error(), "「用户自述」只能由用户修改") {
		t.Fatalf("expected user section rejection, got %v", err)
	}

	// Edit spanning 用户自述 and 性格画像 boundary must fail.
	if err := GuardEdit(doc, "保持冷色调\n\n## 性格画像\n主导 Ni", "保持冷色调\n\n## 性格画像\n主导 Ti"); err == nil || !strings.Contains(err.Error(), "「用户自述」只能由用户修改") {
		t.Fatalf("expected boundary-spanning rejection, got %v", err)
	}

	// Edit in 性格画像 must pass.
	if err := GuardEdit(doc, "主导 Ni", "主导 Ti"); err != nil {
		t.Fatalf("expected edit in 性格画像 to pass, got %v", err)
	}

	// Edit in 偏好 with unique match must pass.
	if err := GuardEdit(doc, "## 偏好\n- 慢热\n- 慢热", "## 偏好\n- 慢热\n- 克制"); err != nil {
		t.Fatalf("expected unique edit in 偏好 to pass, got %v", err)
	}

	// Duplicate old must fail.
	if err := GuardEdit(doc, "- 慢热", "- 快节奏"); err == nil {
		t.Fatal("expected duplicate old to fail, got nil")
	}

	// Missing old must fail.
	if err := GuardEdit(doc, "不存在的文本", "新文本"); err == nil {
		t.Fatal("expected missing old to fail, got nil")
	}
}

func TestEffective(t *testing.T) {
	cases := []struct {
		name        string
		master      bool
		cardEnabled bool
		chatMode    string
		want        bool
	}{
		{"master off card on", false, true, "", false},
		{"master off chat on", false, false, "on", false},
		{"master on card on inherit", true, true, "", true},
		{"master on card on chat off", true, true, "off", false},
		{"master on card off chat on", true, false, "on", true},
		{"master on card off inherit", true, false, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Effective(tc.master, tc.cardEnabled, tc.chatMode); got != tc.want {
				t.Fatalf("Effective(%v, %v, %q) = %v, want %v", tc.master, tc.cardEnabled, tc.chatMode, got, tc.want)
			}
		})
	}
}
