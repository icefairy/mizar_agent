package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepoMapCommand_Default 默认渲染当前目录地图。
func TestRepoMapCommand_Default(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runRepoMap(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Repo Map") || !strings.Contains(out, "a.go") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

// TestRepoMapCommand_DirAndMax 显式目录 + 文件上限。
func TestRepoMapCommand_DirAndMax(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(sub, n), []byte("package s"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runRepoMap(dir, "sub 2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "total files shown") {
		t.Fatalf("expected truncation with maxFiles=2:\n%s", out)
	}
}

// TestRepoMapCommand_Errors 目录不存在 / 不是目录 都要报错。
func TestRepoMapCommand_Errors(t *testing.T) {
	dir := t.TempDir()
	if _, err := runRepoMap(dir, "no-such-dir"); err == nil {
		t.Fatal("expected error for missing dir")
	}
	f := filepath.Join(dir, "x.go")
	if err := os.WriteFile(f, []byte("package x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runRepoMap(dir, "x.go"); err == nil {
		t.Fatal("expected error for file path")
	}
}

// TestRepoMapCommand_Query 「-- <query>」走符号级相关度地图。
func TestRepoMapCommand_Query(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package pkg\n\nfunc BuildIndex() error { return nil }\n"
	if err := os.WriteFile(filepath.Join(dir, "pkg", "index.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runRepoMap(dir, "-- buildindex")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Repo Map · query") || !strings.Contains(out, "func BuildIndex()") {
		t.Fatalf("没走符号级地图:\n%s", out)
	}
	// 目录 + query 一起给也要认
	out2, err := runRepoMap(dir, "pkg -- buildindex")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out2, "func BuildIndex()") {
		t.Fatalf("dir + query 组合失败:\n%s", out2)
	}
}
