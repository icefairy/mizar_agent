package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepoMapSummary_CodeProject 代码项目应产出摘要（含语言/顶层目录）。
func TestRepoMapSummary_CodeProject(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "main.go", "package main")
	writeTestFile(t, dir, "internal/a.go", "package internal")
	writeTestFile(t, dir, "README.md", "# x")

	s := RepoMapSummary(dir)
	if s == "" {
		t.Fatal("expected non-empty summary for code project")
	}
	if !strings.Contains(s, "仓库地图摘要") || !strings.Contains(s, "Go ×2") {
		t.Fatalf("unexpected summary:\n%s", s)
	}
	if len([]rune(s)) > repoMapSummaryMaxChars+16 {
		t.Fatalf("summary too long: %d runes", len([]rune(s)))
	}
}

// TestRepoMapSummary_NotProject 家目录式目录（无源码、无 .git）不注入。
func TestRepoMapSummary_NotProject(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "notes.txt", "hi")
	if s := RepoMapSummary(dir); s != "" {
		t.Fatalf("expected empty summary, got:\n%s", s)
	}
	if s := RepoMapSummary(""); s != "" {
		t.Fatalf("expected empty summary for empty dir, got:\n%s", s)
	}
}

// TestRepoMapPromptInjected volatile 层应带上摘要段。
func TestRepoMapPromptInjected(t *testing.T) {
	a := &Agent{RepoMapPrompt: "## 仓库地图摘要（/tmp/x）\n语言: Go ×3"}
	if out := a.buildVolatileSection(); !strings.Contains(out, "仓库地图摘要") {
		t.Fatalf("volatile 未注入仓库地图摘要:\n%s", out)
	}
	b := &Agent{}
	if out := b.buildVolatileSection(); strings.Contains(out, "仓库地图摘要") {
		t.Fatalf("空摘要不应注入:\n%s", out)
	}
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
