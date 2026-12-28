package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakePNG 一段带 PNG 魔数、里面还嵌了「TODO」文本的假图片（模拟二进制被当文本读的场景）。
func fakePNG() []byte {
	return append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
		[]byte("\x00\x00\x00 TODO inside binary \x00\x01\x02")...)
}

// grep 应跳过二进制文件（按魔数识别），只搜文本文件，并把跳过的文件报出来。
func TestGrepSkipsBinaryFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "logo.png"), fakePNG(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("TODO here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, "grep", `{"pattern":"TODO","path":"`+dir+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt") {
		t.Fatalf("文本文件应命中: %s", out)
	}
	if strings.Contains(out, "logo.png:") {
		t.Fatalf("二进制文件不该出现在匹配结果里: %s", out)
	}
	if !strings.Contains(out, "跳过 1 个二进制文件") {
		t.Fatalf("应说明跳过了二进制文件: %s", out)
	}
}

// 只有二进制文件命中时：既要报 no matches，也要说明是「跳过了二进制」而不是真的没有。
func TestGrepBinaryOnlyReportsSkipped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "logo.png"), fakePNG(), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, "grep", `{"pattern":"TODO","path":"`+dir+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no matches") || !strings.Contains(out, "跳过 1 个二进制文件") {
		t.Fatalf("应报 no matches + 跳过二进制说明: %s", out)
	}
}

// read 遇到二进制文件直接拒绝并给出下一步工具，而不是吐几 MB 乱码。
func TestReadRefusesBinary(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "logo.png")
	if err := os.WriteFile(p, fakePNG(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, "read", `{"path":"`+p+`"}`); err == nil {
		t.Fatal("read 二进制文件应报错")
	} else {
		msg := err.Error()
		if !strings.Contains(msg, "二进制文件") || !strings.Contains(msg, "PNG 图片") {
			t.Fatalf("错误信息应说明是二进制及类型: %v", msg)
		}
		if !strings.Contains(msg, "image_describe") {
			t.Fatalf("图片应提示用 image_describe: %v", msg)
		}
	}
}

// 文本文件照常能读（别因为加了二进制检查误伤）。
func TestReadStillReadsText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(t, "read", `{"path":"`+p+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "line1") || !strings.Contains(out, "line2") {
		t.Fatalf("文本文件应正常返回: %q", out)
	}
}
