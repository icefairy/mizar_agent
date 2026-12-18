package server

// 排队/补发链路的回归测试（2026-12-19 用户实测「刷新页面后排队消息被重发一遍」）。
//
// 钉住的根因：busyRun 是全局单值，多会话并发时 A 会话结束
// （releaseRunFor → busyRun.Store(false)）会把「B 还在跑」误判成空闲
// → runLive()/anyRunLive() 返回 false → /web/api/steer 报告 running=false
// → 前端把打断消息降级成排队 → 排队消息又在刷新/补发时被重发一遍。
// 修法：runLive()/anyRunLive() 把按会话的窗口期集合（busyConvs）计入。

import (
	"encoding/json"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/config"
	"mizar/internal/session"
)

// TestChatOnceHistoryUsesConversationInitial 钉住根因 2：
// chatOnce 组装历史必须走 conversationInitial（正文 + 工具交换成对消息），
// 否则从 Agent 模式切回 chat 模式时，Kind=tool 消息只剩一行展示摘要，
// 工具输出体积丢失，与状态栏估算口径对不上（e5b29d1 只修了状态栏，没修实际发送）。
func TestChatOnceHistoryUsesConversationInitial(t *testing.T) {
	llm := &mockLLM{Fn: func(msgs []agent.Message) (string, error) {
		// 断言：工具交换已还原成 assistant(tool_call) + user(tool_result) 成对消息，
		// 且 tool_result 含真实工具输出而非一行摘要。
		var toolCall, toolResult bool
		var hasRealOutput bool
		for _, m := range msgs {
			if m.Kind == agent.KindToolCall {
				toolCall = true
			}
			if m.Kind == agent.KindToolResult {
				toolResult = true
				if strings.Contains(m.Content, "真实工具输出内容") {
					hasRealOutput = true
				}
			}
		}
		if !toolCall || !toolResult || !hasRealOutput {
			t.Errorf("chatOnce 历史未还原工具交换: toolCall=%v toolResult=%v realOutput=%v; msgs=%+v",
				toolCall, toolResult, hasRealOutput, msgs)
		}
		return "ok", nil
	}}
	pm := testPluginManager(t)
	a := agent.New(llm, pm)
	cfg := NewConfig("127.0.0.1:0", "t")
	cfg.SetAll(true, true, true)
	srv := New(cfg, a, session.New(t.TempDir()))
	c := srv.web.store.create("agent")
	srv.web.store.appendMsg(c.ID, convMessage{Role: "user", Content: "读取日志"})
	srv.web.store.appendToolMsg(c.ID, "bash", `{"cmd":"cat log"}`, "call_9",
		`{"action":"tool","tool":"bash"}`, "看看日志", "真实工具输出内容", nil)

	if _, err := srv.chatOnce(c.ID, "接下来分析", nil); err != nil {
		t.Fatalf("chatOnce: %v", err)
	}
}

// TestMaxConcurrentRunsFieldRoundTrip 钉住根因 1：
// max_concurrent_runs 必须能从 config.json 反序列化，供 main.go 注入 server.Config。
func TestMaxConcurrentRunsFieldRoundTrip(t *testing.T) {
	var c config.Config
	const raw = `{"max_concurrent_runs": 3}`
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.MaxConcurrentRuns != 3 {
		t.Fatalf("MaxConcurrentRuns=%d want 3", c.MaxConcurrentRuns)
	}
}

// TestRunLiveNotClearedByOtherConvRelease A 会话 release 后，
// 仍在跑（窗口期）的 B 会话必须让 runLive()/anyRunLive() 判「在跑」。
func TestRunLiveNotClearedByOtherConvRelease(t *testing.T) {
	s := &Server{}
	// 两个会话各占一轮窗口期（acquire → Run 置 runActive 之间）
	if !s.acquireRunFor("convA") {
		t.Fatal("acquireRunFor(convA) 应成功")
	}
	if !s.acquireRunFor("convB") {
		t.Fatal("acquireRunFor(convB) 应成功")
	}
	// A 结束、释放（全局 busyRun 会被清回 false —— 单值的先天缺陷）
	s.releaseRunFor("convA")
	// B 还在窗口期：runLive() 必须仍判「在跑」
	if !s.runLive() {
		t.Fatal("B 会话仍在窗口期，A 的 release 不能把 runLive() 判成空闲")
	}
	if !s.anyRunLive() {
		t.Fatal("B 会话仍在窗口期，anyRunLive() 不能为 false")
	}
	// 按会话判断不受 A 影响：convA 已释放、pool 为 nil 时 runLiveFor 退回
	// 全局 runLive()——B 还在窗口期所以全局为 true，这是非 Web 入口的已知
	// 兜底语义。关键是 convB 自身必须判「在跑」。
	if !s.runLiveFor("convB") {
		t.Fatal("runLiveFor(convB) 应为 true")
	}
	s.releaseRunFor("convB")
	if s.runLive() {
		t.Fatal("全部释放后 runLive() 应为 false")
	}
	if s.anyRunLive() {
		t.Fatal("全部释放后 anyRunLive() 应为 false")
	}
}

// TestAcquireRunForIndependentConvs 不同会话并发 acquire 互不影响；
// 同一会话第二个 acquire 必须失败（409 语义）。
func TestAcquireRunForIndependentConvs(t *testing.T) {
	s := &Server{}
	if !s.acquireRunFor("A") || !s.acquireRunFor("B") {
		t.Fatal("不同会话应能并发 acquire")
	}
	if s.acquireRunFor("A") {
		t.Fatal("同一会话第二个 acquire 必须失败")
	}
	s.releaseRunFor("A")
	if !s.acquireRunFor("A") {
		t.Fatal("A 释放后应能重新 acquire")
	}
	s.releaseRunFor("A")
	s.releaseRunFor("B")
}

// TestRunCountNotOverdrawnByForeignRelease 钉住根因 3：
// runCount 必须与实际持锁会话对齐。没占过名额的会话 release、
// 或同一会话重复 release，都不能把计数扣穿——否则并发上限形同虚设
// （还有两个会话在跑，计数却被误 release 成 0，第三个会话违规进入）。
func TestRunCountNotOverdrawnByForeignRelease(t *testing.T) {
	s := &Server{maxConcurrentRuns: 2}
	if !s.acquireRunFor("A") || !s.acquireRunFor("B") {
		t.Fatal("A、B 应能各占一个名额")
	}
	// 陌生会话误 release：不能腾出名额
	s.releaseRunFor("C")
	if s.acquireRunFor("D") {
		t.Fatal("C 从未 acquire，误 release 后不应腾出名额给 D")
	}
	// 同一会话重复 release：不能二次扣减
	s.releaseRunFor("A")
	s.releaseRunFor("A")
	if !s.acquireRunFor("E") {
		t.Fatal("A 释放后应恰好腾出一个名额给 E")
	}
	if s.acquireRunFor("F") {
		t.Fatal("重复 release(A) 若扣穿计数，F 会违规进入；现在 B、E 占满应拒绝 F")
	}
	s.releaseRunFor("B")
	s.releaseRunFor("E")
	// 全部释放后计数归零，能重新占满两个
	if !s.acquireRunFor("G") || !s.acquireRunFor("H") {
		t.Fatal("全部释放后 G、H 应能各占一个名额")
	}
	s.releaseRunFor("G")
	s.releaseRunFor("H")
}
