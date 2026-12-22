package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"mizar/internal/agent"
)

// TestRenderAllDirect_UnlimitedHistory 本会话历史不设窗口截断：
// 会话早期消息与最新消息必须同时出现在聊天区，PageUp 才能翻回上一轮。
func TestRenderAllDirect_UnlimitedHistory(t *testing.T) {
	m := newTuiModel(&agent.Agent{}, nil, "test", nil)
	m.lines = m.lines[:0]
	const total = 120
	for i := 0; i < total; i++ {
		m.lines = append(m.lines, chatLine{
			role:    "user",
			content: fmt.Sprintf("HISTORY_MARKER_%03d", i),
			ts:      time.Now(),
		})
	}
	m.renderAllDirect()
	text := m.textView.GetText(true)
	for _, want := range []string{"HISTORY_MARKER_000", "HISTORY_MARKER_050", fmt.Sprintf("HISTORY_MARKER_%03d", total-1)} {
		if !strings.Contains(text, want) {
			t.Fatalf("聊天区缺少 %s（历史窗口被截断）", want)
		}
	}
	// 向上翻到顶能看到最早一条
	m.scrollChat(-1 << 20)
	if row, _ := m.textView.GetScrollOffset(); row != 0 {
		t.Fatalf("跳顶后 offset = %d, want 0", row)
	}
}
