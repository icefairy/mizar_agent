package main

import (
	"testing"

	"mizar/internal/agent"
)

// 手动 /compact 落盘时算「摘要掉多少条 + 摘要文本」：dropped 只数非摘要消息，
// 才能和会话文件里的消息下标（first_kept_index）对得上。
func TestCompactionDelta(t *testing.T) {
	old := []agent.Message{
		{Role: agent.RoleUser, Content: "a"},
		{Role: agent.RoleAssistant, Content: "b"},
		{Role: agent.RoleUser, Content: "c"},
	}
	out := []agent.Message{
		{Role: agent.RoleUser, Kind: agent.KindSummary, Content: "摘要"},
		{Role: agent.RoleAssistant, Content: "b"},
		{Role: agent.RoleUser, Content: "c"},
	}
	dropped, summary := compactionDelta(old, out)
	if dropped != 1 || summary != "摘要" {
		t.Fatalf("dropped=%d summary=%q, want 1/摘要", dropped, summary)
	}
	// 没有摘要消息 → 0（没切分，不该落盘）
	if d, _ := compactionDelta(old, old); d != 0 {
		t.Fatalf("没压缩不应算 dropped: %d", d)
	}
	// 旧列表里带上一份摘要（Load 后）时，它不该计入 dropped
	old2 := append([]agent.Message{{Role: agent.RoleUser, Kind: agent.KindSummary, Content: "旧摘要"}}, old...)
	out2 := []agent.Message{
		{Role: agent.RoleUser, Kind: agent.KindSummary, Content: "新摘要"},
		{Role: agent.RoleUser, Content: "c"},
	}
	if d, s := compactionDelta(old2, out2); d != 2 || s != "新摘要" {
		t.Fatalf("dropped=%d summary=%q, want 2/新摘要", d, s)
	}
}
