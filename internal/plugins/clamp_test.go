package plugins

import (
	"os"
	"strings"
	"testing"
)

// 任意工具返回超大文本都要被兜底截断（bash/read/grep 之外的插件工具也一样），
// 完整内容落盘，结果里带路径。历史教训：一条 3.4MB 的工具结果进了会话，
// 既让每轮请求都贵，也让压缩压不下去。
func TestCallClampsHugeToolOutput(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	huge := strings.Repeat("a", 500*1024)
	m.RegisterBuiltin(Tool{Name: "huge", Description: "huge", Run: func(string) (string, error) {
		return huge, nil
	}})
	out, err := m.Call("huge", "{}")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > maxToolOutputBytes+1024 {
		t.Fatalf("输出应被截断到 %d 字节附近，实际 %d", maxToolOutputBytes, len(out))
	}
	if !strings.Contains(out, "完整输出已落盘") {
		t.Fatalf("应提示落盘路径: %q", out[len(out)-200:])
	}
	idx := strings.Index(out, "完整输出已落盘: ")
	tail := out[idx+len("完整输出已落盘: "):]
	path := tail[:strings.Index(tail, " ——")]
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("落盘文件读不到 %s: %v", path, err)
	}
	if len(data) != len(huge) {
		t.Fatalf("落盘内容应是完整输出: %d vs %d", len(data), len(huge))
	}
	os.Remove(path)
}

// 小输出不受影响（不截断、不落盘）。
func TestCallKeepsSmallToolOutput(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	m.RegisterBuiltin(Tool{Name: "small", Description: "small", Run: func(string) (string, error) {
		return "ok", nil
	}})
	out, err := m.Call("small", "{}")
	if err != nil || out != "ok" {
		t.Fatalf("小输出应原样返回: %q err=%v", out, err)
	}
}
