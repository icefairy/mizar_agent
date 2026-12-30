package repo

import (
	"strings"
	"testing"
)

// TestDescFromText_MizarREADME 真实 README：徽章/标题/口号都跳过，选中「是什么」那句。
func TestDescFromText_MizarREADME(t *testing.T) {
	text := `<p align="center">
  <img src="docs/banner.svg" alt="Mizar" width="100%">
</p>

# Mizar (开阳)

> 北斗第六星 · 双星系统 —— 主星与辅星，互为陪伴，缺一不可

**当前版本：` + "`v1.0.5`" + `**

[![Version](https://img.shields.io/badge/version-v1.0.5-blue.svg)](#版本)

**开阳 (Mizar)** 是一个极简、零依赖、单文件、可自举的 AI Agent 框架。
`
	got := descFromText(text)
	want := "开阳 (Mizar) 是一个极简、零依赖、单文件、可自举的 AI Agent 框架。"
	if got != want {
		t.Fatalf("简介提取不符：got=%q want=%q", got, want)
	}
}

// TestDescFromText_FallbackFirstParagraph 没有「X 是……」句式时退化为第一段。
func TestDescFromText_FallbackFirstParagraph(t *testing.T) {
	got := descFromText("# demo\n\nA tiny redis client for Go.\n")
	if got != "A tiny redis client for Go." {
		t.Fatalf("got=%q", got)
	}
}

// TestDescFromText_NoDesc 只有标题/徽章 → 空串，不瞎猜。
func TestDescFromText_NoDesc(t *testing.T) {
	if got := descFromText("# Hello\n\n[![b](x.svg)](y)\n```\ncode\n```\n"); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

// TestRepoDesc_NoReadme 没有 README → 空串。
func TestRepoDesc_NoReadme(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "main.go", "package main")
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rm.Desc != "" {
		t.Fatalf("expected empty desc, got %q", rm.Desc)
	}
}

// TestRenderAndSummary_IncludeDesc Render/Summary/RenderQuery 都带「简介:」那一行。
func TestRenderAndSummary_IncludeDesc(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "main.go", "package main\nfunc main() {}\n")
	writeFile(t, dir, "README.md", "# demo\n\n**demo** 是一个用 Go 写的演示项目。\n")
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rm.Desc == "" {
		t.Fatal("Desc 未填充")
	}
	for name, out := range map[string]string{
		"Render":      rm.Render(20),
		"Summary":     rm.Summary(800),
		"RenderQuery": rm.RenderQuery("main", 500),
	} {
		if !strings.Contains(out, "简介: "+rm.Desc) {
			t.Errorf("%s 缺简介行：\n%s", name, out)
		}
	}
}

// TestClipDesc 超长简介按 word/句末截断到 descMaxRunes 以内。
func TestClipDesc(t *testing.T) {
	long := strings.Repeat("很长的一句话。", 30)
	got := clipDesc(long)
	if len([]rune(got)) > descMaxRunes {
		t.Fatalf("未截断：%d runes", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "。") {
		t.Fatalf("应在句末截断：%q", got)
	}
}
