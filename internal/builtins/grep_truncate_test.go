package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 超大匹配行（二进制文件被当文本读、整文件一行）不能被原样塞进上下文：
// 与 bash 同一套 50KB 双限截断 + 完整输出落盘。
func TestGrepTruncatesHugeMatchOutput(t *testing.T) {
	dir := t.TempDir()
	// 一行 300KB 的「匹配行」（模拟二进制内容被当文本读）
	huge := "TODO " + strings.Repeat("x", 300*1024)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(huge+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, "grep", `{"pattern":"TODO","path":"`+dir+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 70*1024 {
		t.Fatalf("grep 输出应被截断，实际 %d 字节", len(out))
	}
	if !strings.Contains(out, "truncated") || !strings.Contains(out, "Full output:") {
		t.Fatalf("应给出截断提示与落盘路径: %q", out[:minIntHelper(len(out), 200)])
	}
}

// context 会把同一行重复 7 遍：同样要走截断，不能按匹配数×行数放大。
func TestGrepTruncatesWithContext(t *testing.T) {
	dir := t.TempDir()
	huge := "TODO " + strings.Repeat("y", 200*1024)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(huge+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, "grep", `{"pattern":"TODO","path":"`+dir+`","context":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 70*1024 {
		t.Fatalf("带 context 的 grep 输出也应截断，实际 %d 字节", len(out))
	}
	if !strings.Contains(out, "truncated") {
		t.Fatalf("应有截断提示: %q", out[:minIntHelper(len(out), 200)])
	}
}

func minIntHelper(a, b int) int {
	if a < b {
		return a
	}
	return b
}
