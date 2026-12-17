package gateway

import (
	"strings"
	"testing"
	"time"

	"mizar/internal/agent"
)

// newTestGatewayWithRegistry 带 CLI 命令注册表的网关（验证桥接）。
func newTestGatewayWithRegistry(t *testing.T, cmds ...agent.Command) (*Gateway, *fakeAdapter) {
	t.Helper()
	g, ad := newTestGateway(t, nil, func(text string) (string, error) { return "答复:" + text, nil })
	reg := agent.NewCommandRegistry()
	for _, c := range cmds {
		reg.Register(c)
	}
	g.template = &agent.Agent{Commands: reg}
	return g, ad
}

// CLI 命令在聊天里可用：执行并把输出回发。
func TestGatewayBridgesCLICommands(t *testing.T) {
	g, ad := newTestGatewayWithRegistry(t, agent.Command{
		Name:        "think",
		Description: "查看/切换思考等级",
		Run:         func(args string) (string, error) { return "当前思考等级: high", nil },
	})
	if err := g.Handle(dm("c1", "ou_1", "/think high")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, 2*time.Second)
	if !strings.Contains(got[0], "当前思考等级: high") {
		t.Fatalf("CLI 命令输出应回发到聊天: %q", got[0])
	}
}

// 命令带 Ack 时先发提示（慢命令不能让人干等）。
func TestGatewayCLICommandAck(t *testing.T) {
	g, ad := newTestGatewayWithRegistry(t, agent.Command{
		Name:        "slow",
		Description: "慢命令",
		Ack:         "处理中…",
		Run:         func(args string) (string, error) { return "done", nil },
	})
	_ = g.Handle(dm("a1", "ou_1", "/slow"))
	got := ad.waitSends(t, 2, 2*time.Second)
	if got[0] != "处理中…" {
		t.Fatalf("应先发 Ack 提示: %q", got[0])
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := ad.sentTexts(); len(got) >= 2 && got[1] == "done" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("命令结果应回发: %#v", ad.sentTexts())
}

// 未注册的 /xxx 仍当普通消息交给 Agent（路径输入不能被吞）。
func TestGatewayUnknownSlashStillGoesToAgent(t *testing.T) {
	var got string
	g, ad := newTestGateway(t, nil, func(text string) (string, error) {
		got = text
		return "当普通消息", nil
	})
	g.template = &agent.Agent{Commands: agent.NewCommandRegistry()}
	_ = g.Handle(dm("u1", "ou_1", "/data/codes/mizar 看一下"))
	ad.waitSends(t, 1, 2*time.Second)
	if got != "/data/codes/mizar 看一下" {
		t.Fatalf("未注册命令应原样交给 Agent: %q", got)
	}
}

// 破坏网关不变量的 CLI 命令被拦下并给出替代说明。
func TestGatewayBlockedCommands(t *testing.T) {
	g, ad := newTestGatewayWithRegistry(t, agent.Command{
		Name:        "quit",
		Description: "退出交互模式",
		Run:         func(args string) (string, error) { return "再见", nil },
	})
	if err := g.Handle(dm("b1", "ou_1", "/quit")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, 2*time.Second)
	if !strings.Contains(got[0], "不可用") || !strings.Contains(got[0], "/stop") {
		t.Fatalf("应说明不可用并给替代: %q", got[0])
	}
}

// /queue 空闲时直接开跑，忙时排队。
func TestGatewayQueueCommand(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(text string) (string, error) { return "答复:" + text, nil })
	_ = g.Handle(dm("q1", "ou_1", "/queue 下一件事"))
	got := ad.waitSends(t, 2, 2*time.Second)
	if !strings.Contains(got[0], "空闲") {
		t.Fatalf("空闲时 /queue 应直接开跑: %q", got[0])
	}
	if !strings.Contains(got[1], "答复:下一件事") {
		t.Fatalf("应把 /queue 的内容当任务跑: %q", got[1])
	}
	// 无参数 = 用法提示
	_ = g.Handle(dm("q2", "ou_1", "/queue"))
	got = ad.waitSends(t, 3, 2*time.Second)
	if !strings.Contains(got[2], "用法") {
		t.Fatalf("/queue 无参数应给用法: %q", got[2])
	}
}

// /help 要能看到 CLI 命令（否则用户在聊天里不知道有哪些可用）。
func TestGatewayHelpListsCLICommands(t *testing.T) {
	g, _ := newTestGatewayWithRegistry(t, agent.Command{
		Name:        "model",
		Description: "查看/切换模型",
		Run:         func(args string) (string, error) { return "", nil },
	})
	s := g.sessionFor(dm("h1", "ou_1", "x"))
	out := g.runCommand(s, "/help").Text
	for _, want := range []string{"/status", "/queue", "/compact", "/model"} {
		if !strings.Contains(out, want) {
			t.Errorf("/help 应含 %s: %q", want, out)
		}
	}
	if strings.Contains(out, "/quit") {
		t.Errorf("/help 不该列出被拦下的命令: %q", out)
	}
}

// /plan、/grill 这类命令会 RequestKickoff（"进入模式即开跑"）。
// 网关要把 kickoff 取出来当下一轮任务，否则切完模式机器人没反应。
func TestGatewayCommandKickoffRuns(t *testing.T) {
	var reg *agent.CommandRegistry
	g, ad := newTestGatewayWithRegistry(t, agent.Command{
		Name:        "plan",
		Description: "计划模式",
		Run: func(args string) (string, error) {
			reg.RequestKickoff("开始规划这个需求")
			return "✓ 已进入计划模式", nil
		},
	})
	reg = g.template.Commands
	_ = g.Handle(dm("k1", "ou_1", "/plan 做个功能"))
	got := ad.waitSends(t, 2, 2*time.Second)
	joined := strings.Join(got, "\n---\n")
	if !strings.Contains(joined, "已进入计划模式") {
		t.Fatalf("命令输出应回发: %q", joined)
	}
	if !strings.Contains(joined, "答复:开始规划这个需求") {
		t.Fatalf("kickoff 应作为下一轮任务自动开跑: %q", joined)
	}
}
