package repo

import (
	"strings"
	"testing"
)

// TestRenderQueryFindsSymbol 带 query 时输出符号级地图：命中文件 + 行号 + 签名。
func TestRenderQueryFindsSymbol(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "internal/agent/loop.go", "package agent\n\n// Run 跑主循环\nfunc (a *Agent) Run() error {\n\treturn nil\n}\n\nfunc Helper() {}\n")
	writeFile(t, dir, "internal/server/webui.go", "package server\n\nfunc ServeWeb() {}\n")
	writeFile(t, dir, "docs/notes.md", "# notes")

	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)
	out := rm.RenderQuery("Run 主循环 卡住", 1500)
	for _, want := range []string{"Repo Map · query", "internal/agent/loop.go", "func (a *Agent) Run()"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺 %q:\n%s", want, out)
		}
	}
	// 毫不相关的文件不该出现在前面（这里 webui 完全不匹配 query）
	if strings.Contains(out, "ServeWeb") {
		t.Errorf("不相关符号不该出现:\n%s", out)
	}
}

// TestRenderQueryTestFileDownweighted 同样命中时，测试文件要排在源码后面。
func TestRenderQueryTestFileDownweighted(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "pkg/indexer_test.go", "package pkg\n\nfunc TestIndexer(t *testing.T) {}\n")
	writeFile(t, dir, "pkg/indexer.go", "package pkg\n\nfunc Indexer() {}\n")

	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)
	out := rm.RenderQuery("indexer", 1500)
	iSrc := strings.Index(out, "pkg/indexer.go")
	iTest := strings.Index(out, "pkg/indexer_test.go")
	if iSrc < 0 || iTest < 0 {
		t.Fatalf("两个文件都应命中:\n%s", out)
	}
	if iSrc > iTest {
		t.Errorf("源码应排在测试文件前（测试降权）:\n%s", out)
	}
}

// TestRenderQueryBudget token 预算要真的截断（不是按文件数）。
func TestRenderQueryBudget(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	sb.WriteString("package pkg\n\n")
	for i := 0; i < 60; i++ {
		sb.WriteString("func TargetHandler")
		sb.WriteString(strings.Repeat("X", i%5))
		sb.WriteString(itoa(i))
		sb.WriteString("(a, b, c string, d int, e []byte) (string, error) {\n\treturn \"\", nil\n}\n\n")
	}
	writeFile(t, dir, "pkg/handlers.go", sb.String())

	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)

	small := rm.RenderQuery("TargetHandler", 80)
	big := rm.RenderQuery("TargetHandler", 1500)
	if n, m := strings.Count(small, "TargetHandler"), strings.Count(big, "TargetHandler"); n >= m {
		t.Errorf("小预算应截断：small=%d big=%d", n, m)
	}
	if est := estimateTokens(small); est > 80+30 {
		t.Errorf("小预算输出超预算太多: 估 %d tokens\n%s", est, small)
	}
}

// TestRenderQueryEmptyFallsBack 空 query → 结构视图（老行为）。
func TestRenderQueryEmptyFallsBack(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "main.go", "package main")
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := rm.RenderQuery("", 500)
	if !strings.Contains(out, "## Repo Map (") {
		t.Fatalf("空 query 应退化为结构视图:\n%s", out)
	}
}

// TestRenderQueryNoHit 没命中要给出可操作提示。
func TestRenderQueryNoHit(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "main.go", "package main\n\nfunc Hello() {}\n")
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)
	out := rm.RenderQuery("zzzznotexist", 800)
	if !strings.Contains(out, "没有命中") {
		t.Fatalf("没命中应提示:\n%s", out)
	}
}

// TestRenderQueryPathHitNoSymbol 路径命中但没有符号（Markdown 等）→ 文件级条目。
func TestRenderQueryPathHitNoSymbol(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "docs/changelog.md", "## [未发布]\n- 加了 repomap 符号级地图\n")
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)
	out := rm.RenderQuery("changelog", 800)
	if !strings.Contains(out, "docs/changelog.md") {
		t.Fatalf("路径命中应出现文件级条目:\n%s", out)
	}
}

func TestQueryTokens(t *testing.T) {
	got := queryTokens("Agent.Run 的 repo_map 卡住了 repoMap")
	set := map[string]bool{}
	for _, g := range got {
		set[g] = true
	}
	for _, want := range []string{"agent", "run", "repo", "map", "repomap"} {
		if !set[want] {
			t.Errorf("分词应包含 %q，实际 %v", want, got)
		}
	}
	if set["的"] {
		t.Errorf("停用词应被过滤: %v", got)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
