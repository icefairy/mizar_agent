package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEditCRLF 模拟 Windows 场景：CRLF 文件，模型从 read 复制 oldText 时
// 跨行换行常丢失 \r（传成 LF）。精确匹配与模糊匹配都应成功，且写回保持 CRLF。
func TestEditCRLF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "crlf.txt")
	orig := "line one\r\nline two\r\nline three\r\n"
	if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	// 跨行 oldText 用 LF（模型常见传法）
	out, err := call(t, "edit", `{"path":"`+p+`","oldText":"line one\nline two","newText":"LINE1\nLINE2"}`)
	if err != nil {
		t.Fatalf("CRLF 跨行 LF oldText 应匹配成功: %v (out=%q)", err, out)
	}

	b, _ := os.ReadFile(p)
	got := string(b)
	want := "LINE1\r\nLINE2\r\nline three\r\n"
	if got != want {
		t.Fatalf("替换内容不符或未保持 CRLF:\n got=%q\nwant=%q", got, want)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatalf("写回后出现裸 LF: %q", got)
	}
}

// TestEditCRLFWithCRInOldText oldText 自带 CRLF 时也应成功（不回归既有行为）。
func TestEditCRLFWithCRInOldText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "crlf2.txt")
	if err := os.WriteFile(p, []byte("alpha\r\nbeta\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := call(t, "edit", `{"path":"`+p+`","oldText":"alpha\r\nbeta","newText":"A\r\nB"}`)
	if err != nil {
		t.Fatalf("oldText 自带 CRLF 应成功: %v", err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "A\r\nB\r\n" {
		t.Fatalf("内容不符: %q", string(b))
	}
}

// TestEditBOMCRLF Windows 记事本常见：UTF-8 BOM + CRLF，BOM 必须保真。
func TestEditBOMCRLF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bom.txt")
	orig := "\xef\xbb\xbf" + "hello\r\nworld\r\n"
	if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := call(t, "edit", `{"path":"`+p+`","oldText":"world","newText":"WORLD"}`)
	if err != nil {
		t.Fatalf("BOM+CRLF 文件编辑应成功: %v", err)
	}
	b, _ := os.ReadFile(p)
	want := "\xef\xbb\xbf" + "hello\r\nWORLD\r\n"
	if string(b) != want {
		t.Fatalf("BOM/CRLF 未保真:\n got=%q\nwant=%q", string(b), want)
	}
}
