package builtins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestToolRepoMapDefault 默认参数（cwd + maxFiles=50）。
func TestToolRepoMapDefault(t *testing.T) {
	cwd, _ := os.Getwd()
	t.Setenv("CWD", cwd)

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte("package main"), 0644)
	os.Mkdir(filepath.Join(tmpDir, "sub"), 0755)
	os.WriteFile(filepath.Join(tmpDir, "sub", "foo.ts"), []byte("const x=1;"), 0644)

	tool := toolRepoMap()
	raw, _ := json.Marshal(map[string]interface{}{"path": tmpDir})
	out, err := tool.Run(string(raw))
	if err != nil {
		t.Fatalf("repo_map: %v", err)
	}
	// 应包含文件名和路径
	if out == "" {
		t.Fatal("empty output")
	}
}

// TestToolRepoMapNoArgs 空 args 使用 cwd。
func TestToolRepoMapNoArgs(t *testing.T) {
	tool := toolRepoMap()
	// 空字符串 → 用 cwd
	out, err := tool.Run(``)
	if err != nil {
		t.Fatalf("repo_map empty: %v", err)
	}
	if out == "" {
		t.Fatal("empty output")
	}
}

// TestToolRepoMapQuery 带 query → 符号级相关度地图（不是目录结构视图）。
func TestToolRepoMapQuery(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package pkg\n\n// Indexer 建索引\nfunc Indexer() error { return nil }\n\nfunc Other() {}\n"
	if err := os.WriteFile(filepath.Join(tmpDir, "pkg", "indexer.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "pkg", "noise.go"), []byte("package pkg\n\nfunc Noise() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := toolRepoMap()
	raw, _ := json.Marshal(map[string]interface{}{"path": tmpDir, "query": "indexer", "tokens": 500})
	out, err := tool.Run(string(raw))
	if err != nil {
		t.Fatalf("repo_map query: %v", err)
	}
	if !strings.Contains(out, "Repo Map · query") {
		t.Fatalf("应输出符号级地图:\n%s", out)
	}
	if !strings.Contains(out, "func Indexer() error") {
		t.Errorf("应命中 Indexer 的签名:\n%s", out)
	}
	if strings.Contains(out, "Noise") {
		t.Errorf("不相关符号不该出现:\n%s", out)
	}
}
