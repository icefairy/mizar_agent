package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 回归（2026-12-17）：网关从家目录（/root）启动时 WorkDir 就是家目录，
// projectSkillName() 返回空 → 复盘提示词里没有项目技能名，模型自己起名
// "pinyincraft"（少了 project- 前缀）、正文也没写 frontmatter。
// 结果这条技能：
//   1) 不算项目技能 → 不受 CurrentProject 隔离，跨项目也会被召回；
//   2) 缺 frontmatter → /skills 里名字退化成 "PinyinCraft project notes"，triggers 丢失。

// TestNormalizeSkillName 技能名归一化：slug 化 + 少写 project- 前缀时补回。
func TestNormalizeSkillName(t *testing.T) {
	cases := []struct{ in, projSkill, want string }{
		{"pinyincraft", "project-pinyincraft", "project-pinyincraft"},               // 少了前缀
		{"PinyinCraft", "project-pinyincraft", "project-pinyincraft"},               // 大小写
		{"PinyinCraft project notes", "project-pinyincraft", "project-pinyincraft"}, // 模型拿标题当名字
		{"project-pinyincraft", "project-pinyincraft", "project-pinyincraft"},       // 本来就对
		{"my-skill", "project-pinyincraft", "my-skill"},                             // 通用技能不动
		{"../evil", "project-pinyincraft", "evil"},                                  // 路径穿越被 slug 掉
		{"my skill", "", "my-skill"},                                                // 无项目时只 slug 化
		{"", "project-pinyincraft", ""},                                             // 空名不写
		{"中文技能名", "project-pinyincraft", ""},                                        // 纯非 ASCII 退化成 unnamed → 拒写
	}
	for _, c := range cases {
		if got := normalizeSkillName(c.in, c.projSkill); got != c.want {
			t.Errorf("normalizeSkillName(%q, %q) = %q, want %q", c.in, c.projSkill, got, c.want)
		}
	}
}

// TestEnsureSkillFrontmatter 无 frontmatter 时自动补（name/description/triggers）。
func TestEnsureSkillFrontmatter(t *testing.T) {
	body := "# PinyinCraft project notes\n\n## Project\n- path /data/codes/pinyincraft\n"
	got := ensureSkillFrontmatter("project-pinyincraft", "/data/codes/pinyincraft",
		[]string{"pinyincraft"}, body)
	if !strings.HasPrefix(got, "---\n") {
		t.Fatalf("应补上 frontmatter:\n%s", got)
	}
	for _, want := range []string{
		"name: project-pinyincraft",
		"description: PinyinCraft project notes",
		"triggers: [pinyincraft]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("frontmatter 缺 %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "## Project") {
		t.Errorf("原正文不能丢:\n%s", got)
	}

	// 已有带 name 的 frontmatter：原样返回，不重复插入。
	withFM := "---\nname: project-x\ndescription: d\n---\n正文"
	if out := ensureSkillFrontmatter("project-y", "/data/codes/y", []string{"y"}, withFM); out != withFM {
		t.Errorf("已有完整 frontmatter 应原样返回，got:\n%s", out)
	}
	// 有 frontmatter 但缺 name：补一行 name。
	noName := "---\ndescription: d\n---\n正文"
	out := ensureSkillFrontmatter("project-y", "", nil, noName)
	if !strings.Contains(out, "name: project-y") {
		t.Errorf("缺 name 时应补上:\n%s", out)
	}
}

// TestWriteSkillRejectsTraversal 名字里的路径穿越被挡住（只写得进 SkillsDir 下的一级目录）。
func TestWriteSkillRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	skills := filepath.Join(root, "skills")
	os.MkdirAll(skills, 0o755)
	br := NewBackgroundReview(BackgroundReviewConfig{SkillsDir: skills})
	if name := br.writeSkill("../../escaped", "body", true); name != "escaped" {
		t.Fatalf("应 slug 化成 escaped，got %q", name)
	}
	if _, err := os.Stat(filepath.Join(root, "escaped", "SKILL.md")); err == nil {
		t.Error("写到了 SkillsDir 之外")
	}
	if _, err := os.Stat(filepath.Join(skills, "escaped", "SKILL.md")); err != nil {
		t.Errorf("应落在 SkillsDir/escaped 下: %v", err)
	}
}

// TestReviewProjectFromConversation WorkDir 是家目录时，从对话里推断真实项目。
func TestReviewProjectFromConversation(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("拿不到用户家目录")
	}
	root := t.TempDir()
	proj := filepath.Join(root, "pinyincraft")
	os.MkdirAll(filepath.Join(proj, "web"), 0o755)
	os.WriteFile(filepath.Join(proj, "package.json"), []byte("{}"), 0o644)
	// 造一个「另一个项目」，只是偶尔被提到一次。
	other := filepath.Join(root, "other")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "go.mod"), []byte("module other\n"), 0o644)

	br := NewBackgroundReview(BackgroundReviewConfig{WorkDir: home, SkillsDir: t.TempDir()})
	convText := strings.Join([]string{
		"cd " + filepath.Join(proj, "web") + " && ls",
		"改了 " + filepath.Join(proj, "web", "app.js") + " 的分流逻辑",
		filepath.Join(proj, "sw.js") + " 的 VERSION 也 bump 了",
		"顺带看了下 " + other + " 的配置",
	}, "\n")
	dir, skill := br.reviewProject(convText)
	if skill != "project-pinyincraft" {
		t.Fatalf("应从对话推断出 project-pinyincraft，got dir=%q skill=%q", dir, skill)
	}
	if dir != proj {
		t.Errorf("dir=%q want %q", dir, proj)
	}
	// 对话里没有任何路径 → 没有项目（只允许通用技能）。
	if d, s := br.reviewProject("随便聊聊天"); s != "" || d != "" {
		t.Errorf("无关对话不该推断出项目，got dir=%q skill=%q", d, s)
	}
}

// TestReviewFixesMissingPrefixAndFrontmatter 全链路：家目录启动 + 对话里在改某项目，
// 模型给了缺前缀的名字、正文无 frontmatter → 落盘必须是 project-xxx 且带 frontmatter，
// UI 提示报的也是实际落盘名。
func TestReviewFixesMissingPrefixAndFrontmatter(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("拿不到用户家目录")
	}
	root := t.TempDir()
	proj := filepath.Join(root, "pinyincraft")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, "package.json"), []byte("{}"), 0o644)
	skills := t.TempDir()

	aux := &countingAux{reply: `{"action":"new_skill","skill_name":"pinyincraft","skill_body":"# PinyinCraft project notes\n\n- build: python3 scripts/build_data.py\n"}`}
	var notice string
	br := NewBackgroundReview(BackgroundReviewConfig{
		MinTurnsBetweenReviews: 1,
		AuxLLM:                 aux,
		SkillsDir:              skills,
		WorkDir:                home, // 网关从家目录启动
		OnReview:               func(_, summary string) { notice = summary },
	})
	br.Advance("部署完成", []Message{
		{Role: RoleUser, Content: "改一下 " + filepath.Join(proj, "web", "app.js")},
	}, false)

	waitFor(t, 2*time.Second, func() bool { return notice != "" })
	if notice != "已沉淀 技能 project-pinyincraft" {
		t.Errorf("提示应为实际落盘名，got %q", notice)
	}
	// 新建的项目技能统一归到 projects/ 分类目录（与既有 project-* 技能同处）。
	b, err := os.ReadFile(filepath.Join(skills, "projects", "project-pinyincraft", "SKILL.md"))
	if err != nil {
		t.Fatalf("应写到 projects/project-pinyincraft/SKILL.md: %v", err)
	}
	content := string(b)
	if !strings.HasPrefix(content, "---\n") || !strings.Contains(content, "name: project-pinyincraft") {
		t.Errorf("落盘内容应带 frontmatter:\n%s", content)
	}
	if !strings.Contains(content, "triggers: [pinyincraft") {
		t.Errorf("应自动带项目触发词:\n%s", content)
	}
	// 不能留下一个没有前缀的裸技能目录。
	if _, err := os.Stat(filepath.Join(skills, "pinyincraft")); err == nil {
		t.Error("不该生成没有 project- 前缀的裸技能目录")
	}
}
