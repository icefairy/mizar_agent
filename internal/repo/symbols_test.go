package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goSample = `package demo

import "fmt"

// Foo 是个类型
type Foo struct {
	Bar string
}

type Iface interface {
	Do() error
}

// NewFoo 构造
func NewFoo(name string) *Foo {
	return &Foo{Bar: name}
}

func (f *Foo) Do() error {
	fmt.Println(f.Bar)
	return nil
}

const MaxRetry = 3

var globalCount int
`

const tsSample = `export interface Options {
  tokens: number;
}

export class Indexer {
  run() {}
}

export async function buildIndex(opts: Options): Promise<void> {
}

export const defaultTokens = 1500;

const helper = (a: number) => a + 1;

function inner() {
  function nested() {}
}
`

const pySample = `import os


class Builder:
    def build(self):
        pass


def run_query(q: str) -> str:
    return q


async def fetch_all(items):
    return items
`

func TestGoSymbols(t *testing.T) {
	syms := SymbolsForFile("demo.go", ".go", []byte(goSample))
	want := map[string]string{
		"Foo":         "type",
		"NewFoo":      "func",
		"Foo.Do":      "method",
		"MaxRetry":    "const",
		"globalCount": "var",
	}
	got := map[string]string{}
	for _, s := range syms {
		got[s.Name] = s.Kind
		if s.Line <= 0 || s.End < s.Line {
			t.Errorf("%s 行号区间不合法: %d-%d", s.Name, s.Line, s.End)
		}
		if s.Sig == "" {
			t.Errorf("%s 缺签名", s.Name)
		}
	}
	for name, kind := range want {
		if got[name] != kind {
			t.Errorf("符号 %s 应为 %s，实际 %q（全部：%v）", name, kind, got[name], got)
		}
	}
	// 签名要带参数（不然模型看不出怎么用）
	for _, s := range syms {
		if s.Name == "NewFoo" && !strings.Contains(s.Sig, "func NewFoo(name string)") {
			t.Errorf("NewFoo 签名不对: %q", s.Sig)
		}
	}
}

func TestTSSymbols(t *testing.T) {
	syms := SymbolsForFile("index.ts", ".ts", []byte(tsSample))
	got := map[string]Symbol{}
	for _, s := range syms {
		got[s.Name] = s
	}
	for name, kind := range map[string]string{
		"Options":       "interface",
		"Indexer":       "class",
		"buildIndex":    "func",
		"defaultTokens": "const",
		"helper":        "const",
	} {
		if got[name].Kind != kind {
			t.Errorf("%s 应为 %s，实际 %q", name, kind, got[name].Kind)
		}
	}
	// 嵌套函数（缩进）不算顶层符号
	if _, ok := got["nested"]; ok {
		t.Error("嵌套函数不该被抽成顶层符号")
	}
	// 区间尾部要覆盖到下一个符号之前
	if got["Indexer"].End < got["Indexer"].Line+2 {
		t.Errorf("Indexer 区间太短: %d-%d", got["Indexer"].Line, got["Indexer"].End)
	}
}

func TestPySymbols(t *testing.T) {
	syms := SymbolsForFile("b.py", ".py", []byte(pySample))
	got := map[string]string{}
	for _, s := range syms {
		got[s.Name] = s.Kind
	}
	if got["Builder"] != "class" || got["run_query"] != "def" || got["fetch_all"] != "def" {
		t.Fatalf("Python 符号不对: %v", got)
	}
	if _, ok := got["build"]; ok {
		t.Error("方法（缩进）不该当顶层符号")
	}
}

func TestSymbolsUnsupportedExt(t *testing.T) {
	if s := SymbolsForFile("a.md", ".md", []byte("# 标题")); s != nil {
		t.Fatalf("不支持的语言应返回 nil，得到 %v", s)
	}
	if s := SymbolsForFile("a.go", ".go", nil); s != nil {
		t.Fatalf("空文件应返回 nil")
	}
}

func TestIsTestFile(t *testing.T) {
	yes := []string{"internal/repo/repo_map_test.go", "tests/foo.py", "src/__tests__/a.ts",
		"web/app.spec.ts", "test_helper.py", "testdata/a.go"}
	no := []string{"internal/repo/repo_map.go", "cmd/mizar/main.go", "docs/test.md",
		"internal/agent/loop.go"}
	for _, p := range yes {
		if !IsTestFile(p) {
			t.Errorf("%s 应识别为测试文件", p)
		}
	}
	for _, p := range no {
		if IsTestFile(p) {
			t.Errorf("%s 不该识别为测试文件", p)
		}
	}
}

// TestLoadSymbolsFillsMaps 符号要挂到 FileInfo 上，并给出行数。
func TestLoadSymbolsFillsMaps(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.go", goSample)
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	rm.LoadSymbols(false)
	if len(rm.Files) != 1 {
		t.Fatalf("应有 1 个文件，实际 %d", len(rm.Files))
	}
	f := rm.Files[0]
	if len(f.Symbols) == 0 {
		t.Fatal("LoadSymbols 后应有符号")
	}
	if f.Lines <= 0 {
		t.Errorf("应填充行数，实际 %d", f.Lines)
	}
}

// TestCacheReusesUnchanged 第二次 LoadSymbols(true) 命中缓存；改过的文件重算。
func TestCacheReusesUnchanged(t *testing.T) {
	t.Setenv("MIZAR_HOME", t.TempDir())
	dir := t.TempDir()
	writeFile(t, dir, "a.go", goSample)
	writeFile(t, dir, "b.ts", tsSample)

	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hits := rm.LoadSymbols(true); hits != 0 {
		t.Fatalf("首次不该命中缓存，实际命中 %d", hits)
	}
	rm2, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hits := rm2.LoadSymbols(true); hits != 2 {
		t.Fatalf("第二次应全部命中缓存，实际 %d", hits)
	}
	if len(rm2.Files[0].Symbols) == 0 {
		t.Fatal("缓存里的符号没被还原")
	}

	// 改一个文件（size 变化）→ 只重算它
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(goSample+"\nfunc Extra() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rm3, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hits := rm3.LoadSymbols(true); hits != 1 {
		t.Fatalf("只有未改的文件该命中缓存，实际 %d", hits)
	}
	found := false
	for _, f := range rm3.Files {
		for _, s := range f.Symbols {
			if s.Name == "Extra" {
				found = true
			}
		}
	}
	if !found {
		t.Error("改过的文件应重新抽到新符号 Extra")
	}
}

// TestCacheBrokenFileIsIgnored 缓存损坏要当没有缓存，不能报错。
func TestCacheBrokenFileIsIgnored(t *testing.T) {
	t.Setenv("MIZAR_HOME", t.TempDir())
	dir := t.TempDir()
	writeFile(t, dir, "a.go", goSample)
	rm, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := cachePath(rm.Root); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rm2, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hits := rm2.LoadSymbols(true); hits != 0 {
		t.Fatalf("坏缓存不该命中，实际 %d", hits)
	}
	if len(rm2.Files[0].Symbols) == 0 {
		t.Fatal("坏缓存后仍应重新解析出符号")
	}
}
