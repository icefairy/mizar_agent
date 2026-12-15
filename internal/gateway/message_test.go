package gateway

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChunkTextShortUnchanged(t *testing.T) {
	got := chunkText("你好，世界", maxChunkRunes)
	if len(got) != 1 || got[0] != "你好，世界" {
		t.Fatalf("短文本不该被切: %#v", got)
	}
}

func TestChunkTextEmpty(t *testing.T) {
	if got := chunkText("   \n ", 100); len(got) != 0 {
		t.Fatalf("空白文本应返回空: %#v", got)
	}
}

// 段落边界优先：切点落在段落之间，不把一句话劈成两半；拼回去内容不丢。
func TestChunkTextSplitsOnParagraph(t *testing.T) {
	para := strings.Repeat("字", 40)
	var paras []string
	for i := 0; i < 6; i++ {
		paras = append(paras, para+strconv.Itoa(i))
	}
	text := strings.Join(paras, "\n\n")

	got := chunkText(text, 100)
	if len(got) < 2 {
		t.Fatalf("应切成多段, got %d", len(got))
	}
	for i, c := range got {
		if n := utf8.RuneCountInString(c); n > 100 {
			t.Fatalf("第 %d 段超限: %d", i, n)
		}
	}
	// 拼回去内容不丢（只可能少掉段落之间的空行）
	if joined := strings.Join(got, "\n\n"); strings.ReplaceAll(joined, "\n", "") !=
		strings.ReplaceAll(text, "\n", "") {
		t.Fatalf("切分丢内容:\n%q\n---\n%q", text, joined)
	}
	// 每段都应是「完整段落」的组合：段尾必须是某一段的结尾（数字），
	// 出现被截断的段落说明切点没落在段落边界上。
	for i, c := range got {
		last := []rune(c)[len([]rune(c))-1]
		if last < '0' || last > '9' {
			t.Fatalf("第 %d 段不是按段落边界切的，结尾是 %q", i, last)
		}
	}
}

// 单行超限（比如一坨 base64）时按 rune 硬切，不能切断多字节字符。
func TestChunkTextHardSplitRuneSafe(t *testing.T) {
	line := strings.Repeat("汉字a", 100) // 300 rune
	got := chunkText(line, 50)
	if len(got) < 6 {
		t.Fatalf("应硬切成多块, got %d", len(got))
	}
	var total strings.Builder
	for _, c := range got {
		if n := utf8.RuneCountInString(c); n > 50 {
			t.Fatalf("硬切块超限: %d", n)
		}
		if !utf8.ValidString(c) {
			t.Fatalf("硬切破坏了 UTF-8: %q", c)
		}
		total.WriteString(c)
	}
	if total.String() != line {
		t.Fatal("硬切丢内容")
	}
}

// 段落超限但每行都不长：退到按行切，行本身不被劈开。
func TestChunkTextParagraphFallbackToLines(t *testing.T) {
	var b strings.Builder
	var lines []string
	for i := 0; i < 30; i++ {
		l := "第" + strconv.Itoa(i) + "行内容"
		lines = append(lines, l)
		b.WriteString(l + "\n")
	}
	got := chunkText(b.String(), 60)
	if len(got) < 2 {
		t.Fatalf("应按行切开, got %d", len(got))
	}
	for i, c := range got {
		if n := utf8.RuneCountInString(c); n > 60 {
			t.Fatalf("第 %d 块超限: %d", i, n)
		}
	}
	// 每行都完整出现在某一块里（没被拦腰截断）
	joined := strings.Join(got, "\n")
	for _, l := range lines {
		if !strings.Contains(joined, l) {
			t.Fatalf("行被截断: %q", l)
		}
	}
}

// 切分后拼回应覆盖原文全部非空内容（顺序不变）。
func TestChunkTextPreservesOrder(t *testing.T) {
	var parts []string
	for i := 0; i < 20; i++ {
		parts = append(parts, strings.Repeat("x", 200)+strconv.Itoa(i))
	}
	text := strings.Join(parts, "\n\n")
	got := chunkText(text, 450)
	joined := strings.Join(got, "")
	for i, p := range parts {
		idx := strings.Index(joined, p)
		if idx < 0 {
			t.Fatalf("第 %d 段丢失", i)
		}
		if i > 0 {
			prev := strings.Index(joined, parts[i-1])
			if prev > idx {
				t.Fatalf("第 %d 段顺序错乱", i)
			}
		}
	}
}
