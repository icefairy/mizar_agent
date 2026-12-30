package main

import (
	"os"
	"strings"
	"testing"
)

// TestRunLocalBashEmitsEcho "!cmd" 本地命令：跑完把裁剪后的回显交给 emit。
func TestRunLocalBashEmitsEcho(t *testing.T) {
	var got string
	runLocalBash("echo hi-mizar", func(echo string) { got = echo })
	if !strings.Contains(got, "hi-mizar") {
		t.Fatalf("回显应包含命令输出，实际 %q", got)
	}
	if !strings.HasPrefix(got, "$ echo hi-mizar\n") {
		t.Fatalf("回显首行应是命令本身，实际 %q", got)
	}
}

// TestLocalBashDoesNotWriteHistory 守卫：! 本地命令的命令与输出**不进对话历史**
// （曾经以 user/assistant 消息写进 agent.Initial 与会话文件，2026-12-30 起改为只展示）。
// runLocalBash 不接收 agent/store，结构上写不了；这里再盯一眼两处调用点，
// 防止有人在分支里又把历史入账加回去。
func TestLocalBashDoesNotWriteHistory(t *testing.T) {
	cases := []struct {
		file   string
		marker string // ! 命令分支的判据
	}{
		{"tui.go", `strings.HasPrefix(s, "!")`},
		{"interactive.go", `strings.HasPrefix(trimmed, "!")`},
	}
	for _, c := range cases {
		src, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", c.file, err)
		}
		lines := strings.Split(string(src), "\n")
		start := -1
		for i, ln := range lines {
			if strings.Contains(ln, c.marker) {
				start = i
				break
			}
		}
		if start < 0 {
			t.Fatalf("%s 找不到 ! 命令分支（%s）", c.file, c.marker)
		}
		end := start + 40
		if end > len(lines) {
			end = len(lines)
		}
		block := strings.Join(lines[start:end], "\n")
		for _, bad := range []string{"agent.RoleUser", "agent.RoleAssistant", "Initial = append", "store.Append"} {
			if strings.Contains(block, bad) {
				t.Errorf("%s 的 ! 命令分支又出现了历史入账（%s）：命令与输出只该展示", c.file, bad)
			}
		}
	}
}
