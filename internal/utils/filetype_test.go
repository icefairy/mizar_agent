package utils

import "testing"

func TestSniffKindByMagic(t *testing.T) {
	cases := []struct {
		head []byte
		want string
		bin  bool
	}{
		{[]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00}, "PNG 图片", true},
		{[]byte{0xFF, 0xD8, 0xFF, 0xE0}, "JPEG 图片", true},
		{[]byte("GIF89a"), "GIF 图片", true},
		{[]byte("%PDF-1.7"), "PDF 文档", true},
		{[]byte{'P', 'K', 0x03, 0x04}, "ZIP 压缩包 / Office 文档（docx/xlsx/pptx）", true},
		{[]byte{0x7F, 'E', 'L', 'F'}, "ELF 可执行文件", true},
		{[]byte("RIFF____WEBP"), "WebP 图片", true},
	}
	for _, c := range cases {
		got, ok := SniffKind(c.head)
		if !ok || got != c.want {
			t.Errorf("SniffKind(% x) = %q,%v，期望 %q", c.head, got, ok, c.want)
		}
		if !IsBinary(c.head, "") {
			t.Errorf("IsBinary 应为 true: %x", c.head)
		}
	}
}

// 文本文件不能被误判成二进制（否则 grep 会把正常代码文件全跳过）。
func TestIsBinaryKeepsText(t *testing.T) {
	texts := []struct {
		body []byte
		name string
	}{
		{[]byte("package main\n\nfunc main() {}\n"), "main.go"},
		{[]byte("# 标题\n中文内容\n"), "README.md"},
		{[]byte("{\"a\":1}\n"), "data.json"},
		{[]byte("MZ就是两个字母开头的普通文本，没有 NUL\n"), "note.txt"}, // "MZ" 但没有 NUL
	}
	for _, c := range texts {
		if IsBinary(c.body, c.name) {
			t.Errorf("文本被误判为二进制: %s %q", c.name, c.body)
		}
	}
}

// 认不出魔数但有 NUL 字节 → 仍是二进制（传统启发式）。
func TestIsBinaryByNUL(t *testing.T) {
	body := append([]byte("abc"), 0x00, 0x01, 0x02)
	if !IsBinary(body, "unknown.bin") {
		t.Fatal("含 NUL 的内容应判为二进制")
	}
}

// 扩展名兜底：魔数认不出但扩展名是二进制、且内容有控制字符 → 判二进制。
func TestIsBinaryByExtensionFallback(t *testing.T) {
	body := []byte("not-a-real-png-but-controls:\x01\x02\x03\x04")
	if !IsBinary(body, "fake.png") {
		t.Fatal("扩展名 + 控制字符应判为二进制")
	}
	// 纯文本带 .png 名字（没有控制字符）→ 不误判，让 grep 照常搜
	if IsBinary([]byte("just some text with a png name"), "notes.png") {
		t.Fatal("纯文本不该因扩展名被误判")
	}
}

func TestKindName(t *testing.T) {
	if got := KindName([]byte("%PDF-1.7"), "x.pdf"); got != "PDF 文档" {
		t.Fatalf("KindName = %q", got)
	}
	if got := KindName([]byte("hello"), "a.exe"); got != "Windows 可执行文件" {
		t.Fatalf("扩展名兜底应生效: %q", got)
	}
	if got := KindName([]byte("hello"), "a.txt"); got != "未知类型" {
		t.Fatalf("认不出应是未知类型: %q", got)
	}
}
