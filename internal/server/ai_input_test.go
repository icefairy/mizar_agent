package server

import (
	"strings"
	"testing"
	"time"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// TestSubmitAutoInputRunsOnMainAgent 外部输入（宿主函数 ai_input）的 server 接收端：
// 空闲时后台起一轮 Run，本轮并回主 agent 的历史（上下文连续性）。
func TestSubmitAutoInputRunsOnMainAgent(t *testing.T) {
	llm := &mockLLM{Fn: func(msgs []agent.Message) (string, error) {
		return `{"action":"reply","text":"收到外部输入"}`, nil
	}}
	a := agent.New(llm, testPluginManager(t))
	cfg := NewConfig("127.0.0.1:0", "t")
	cfg.SetAll(true, true, true)
	srv := New(cfg, a, session.New(t.TempDir()))

	if !srv.SubmitAutoInput("来自 alice 的 A2A 消息", "steer") {
		t.Fatal("空闲时应受理并起一轮")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		found := false
		for _, m := range srv.agent.Initial {
			if m.Role == agent.RoleUser && strings.Contains(m.Content, "来自 alice 的 A2A 消息") {
				found = true
				break
			}
		}
		if found {
			break // 本轮已跑完并并回历史
		}
		if time.Now().After(deadline) {
			t.Fatalf("自动输入的一轮没在 5s 内跑完（Initial=%d 条）", len(srv.agent.Initial))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestSubmitAutoInputEmptyText 空文本直接丢弃（不该白白起一轮空跑）。
func TestSubmitAutoInputEmptyText(t *testing.T) {
	llm := &mockLLM{}
	a := agent.New(llm, testPluginManager(t))
	cfg := NewConfig("127.0.0.1:0", "t")
	cfg.SetAll(true, true, true)
	srv := New(cfg, a, session.New(t.TempDir()))
	if srv.SubmitAutoInput("   ", "steer") {
		t.Fatal("空文本应返回 false")
	}
}

// TestSayNoticeFallsBackToToast 无会话时 ui_say 退化成全局 toast；有空会话时落进
// 该会话时间线（Kind=notice）——但不进模型上下文。
func TestSayNoticeFallsBackToToast(t *testing.T) {
	llm := &mockLLM{}
	a := agent.New(llm, testPluginManager(t))
	cfg := NewConfig("127.0.0.1:0", "t")
	cfg.SetAll(true, true, true)
	srv := New(cfg, a, session.New(t.TempDir()))

	if !srv.SayNotice("📨 来自 alice 的消息") {
		t.Fatal("SayNotice 应返回 true")
	}
	if srv.SayNotice("   ") {
		t.Error("空文本应返回 false")
	}
}

// TestIsBusyIdle 无会话在跑时 IsBusy=false。
func TestIsBusyIdle(t *testing.T) {
	llm := &mockLLM{}
	a := agent.New(llm, testPluginManager(t))
	cfg := NewConfig("127.0.0.1:0", "t")
	srv := New(cfg, a, session.New(t.TempDir()))
	if srv.IsBusy() {
		t.Error("空闲时 IsBusy 应为 false")
	}
}
