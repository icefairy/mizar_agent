package gateway

import (
	"testing"
	"time"

	"mizar/internal/agent"
)

// TestSubmitAutoInputSteersBusySession 外部输入（宿主函数 ai_input）默认插话：
// 会话正在跑就把文本 Steer 进当前循环，而不是排队。
func TestSubmitAutoInputSteersBusySession(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	s := g.sessionFor(dm("A1", "ou_1", "任务"))
	s.mu.Lock()
	s.ag = &agent.Agent{}
	s.busy = true // 模拟一轮正在跑
	s.mu.Unlock()

	if !g.SubmitAutoInput("来自 alice 的 A2A 消息", "steer") {
		t.Fatal("有在跑的会话时应返回 true（已投递）")
	}
	if !s.ag.PendingSteer() {
		t.Fatal("steer 模式应把文本注入当前循环（Agent steer 槽位）")
	}
}

// TestSubmitAutoInputQueueWaitsForTurn 排队模式：即使有会话在跑也不插话，
// 而是排进队列，本轮结束后再发（经 submit → 队列 → run）。
func TestSubmitAutoInputQueueWaitsForTurn(t *testing.T) {
	release := make(chan struct{})
	started := make(chan string, 4)
	g, ad := newTestGateway(t, nil, func(text string) (string, error) {
		started <- text
		<-release
		return "答复:" + text, nil
	})
	s := g.sessionFor(dm("Q1", "ou_1", "占位任务"))

	// 一轮在跑（占住 worker）
	go s.submit("第一轮")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("第一轮没起来")
	}

	if !g.SubmitAutoInput("排队的内容", "queue") {
		t.Fatal("queue 模式应返回 true")
	}
	if s.ag != nil && s.ag.PendingSteer() {
		t.Fatal("queue 模式不该 Steer 进当前循环")
	}
	close(release) // 放行第一轮 → 队列里的外部输入应被自动发出

	select {
	case got := <-started:
		if got != "排队的内容" {
			t.Fatalf("本轮结束后应发送排队的外部输入，实际 %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("排队的外部输入没有被发送")
	}
	_ = ad
}

// TestSubmitAutoInputHomeChannelFallback 没有会话在跑时，投给主渠道会话
// （gateway.json feishu.home_channel）—— A2A 自动消息没有「发消息的人」。
func TestSubmitAutoInputHomeChannelFallback(t *testing.T) {
	cfg := &Config{}
	cfg.Feishu = &FeishuConfig{HomeChannel: "oc_home"}
	g, ad := newTestGateway(t, cfg, func(text string) (string, error) { return "答复:" + text, nil })

	if !g.SubmitAutoInput("主页消息", "steer") {
		t.Fatal("配了主渠道时应能投递")
	}
	got := ad.waitSends(t, 1, 3*time.Second)
	if len(got) == 0 || got[len(got)-1] != "答复:主页消息" {
		t.Fatalf("答复应发回主渠道，实际 %#v", got)
	}
}

// TestSubmitAutoInputNoTarget 主渠道也没配、又没有在跑的会话 → 返回 false（没人可投）。
func TestSubmitAutoInputNoTarget(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	if g.SubmitAutoInput("没人接", "steer") {
		t.Fatal("没有可投的会话时应返回 false")
	}
	if g.SubmitAutoInput("  ", "steer") {
		t.Fatal("空文本应直接丢弃")
	}
}

// TestIsBusyAndSayHome is_busy() 的网关接收端看有会话在跑；ui_say 的网关接收端
// 发到主渠道（未配主渠道 → false，不报错）。
func TestIsBusyAndSayHome(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	if g.IsBusy() {
		t.Error("无会话忙时 IsBusy 应为 false")
	}
	s := g.sessionFor(dm("B1", "ou_1", "任务"))
	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()
	if !g.IsBusy() {
		t.Error("有会话忙时 IsBusy 应为 true")
	}
	if g.SayHome("   ") {
		t.Error("空文本应返回 false")
	}
	if g.SayHome("hello") {
		t.Error("未配主渠道时应返回 false（没有接收端）")
	}
}
