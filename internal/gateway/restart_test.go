package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// envMap 用 map 造一个 env getter（避免依赖真实进程环境）。
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// TestDetectRestartPlanSupervisor supervisor 拉起的进程 → supervisorctl restart <name>。
func TestDetectRestartPlanSupervisor(t *testing.T) {
	plan := detectRestartPlan(envMap(map[string]string{
		"SUPERVISOR_ENABLED":      "1",
		"SUPERVISOR_PROCESS_NAME": "mizar-dev-gateway",
	}), "")
	if plan.Kind != "supervisor" || plan.Name != "mizar-dev-gateway" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Cmd != "supervisorctl restart mizar-dev-gateway" {
		t.Fatalf("Cmd = %q", plan.Cmd)
	}
}

// TestDetectRestartPlanSystemd INVOCATION_ID 或 cgroup 的 .service → systemctl restart <unit>。
func TestDetectRestartPlanSystemd(t *testing.T) {
	// 靠 INVOCATION_ID（cgroup 为空）
	plan := detectRestartPlan(envMap(map[string]string{"INVOCATION_ID": "abc123"}), "")
	if plan.Kind != "systemd" {
		t.Fatalf("plan = %+v", plan)
	}
	// 靠 cgroup 拿到真实 unit 名
	plan = detectRestartPlan(envMap(map[string]string{}), "0::/system.slice/mizar-gateway.service\n")
	if plan.Kind != "systemd" || plan.Name != "mizar-gateway.service" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Cmd != "systemctl restart mizar-gateway.service" {
		t.Fatalf("Cmd = %q", plan.Cmd)
	}
}

// TestDetectRestartPlanBare 裸进程（无守护者）→ 原地 re-exec。
func TestDetectRestartPlanBare(t *testing.T) {
	plan := detectRestartPlan(envMap(map[string]string{}), "0::/user.slice/session-1.scope")
	if plan.Kind != "exec" {
		t.Fatalf("裸进程应判 exec, got %+v", plan)
	}
	if !strings.Contains(plan.Cmd, "re-exec") {
		t.Errorf("Cmd 应说明 re-exec: %q", plan.Cmd)
	}
}

// TestSystemdUnitFromCgroup 各种 cgroup 形态。
func TestSystemdUnitFromCgroup(t *testing.T) {
	cases := map[string]string{
		"0::/system.slice/mizar-gateway.service\n": "mizar-gateway.service",
		"12:memory:/system.slice/x.service":        "x.service",
		"0::/user.slice/user-0.slice/session.scope": "",
		"": "",
	}
	for in, want := range cases {
		if got := systemdUnitFromCgroup(in); got != want {
			t.Errorf("systemdUnitFromCgroup(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRestartSkillText 技能正文要带上探测结论（命令写进去）。
func TestRestartSkillText(t *testing.T) {
	txt := restartSkillText(restartPlan{Kind: "supervisor", Name: "mizar", Cmd: "supervisorctl restart mizar"})
	for _, want := range []string{"name: gateway-restart", "supervisor", "supervisorctl restart mizar", "```bash"} {
		if !strings.Contains(txt, want) {
			t.Errorf("技能正文缺 %q:\n%s", want, txt)
		}
	}
	// 正文里不该残留占位符
	if strings.Contains(txt, "@KIND@") || strings.Contains(txt, "@CMD@") {
		t.Errorf("占位符未替换:\n%s", txt)
	}
}

// TestCmdRestartWritesSkillAndCallsRestartFn /restart 要探测+写技能+调重启。
func TestCmdRestartWritesSkillAndCallsRestartFn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUPERVISOR_ENABLED", "1")
	t.Setenv("SUPERVISOR_PROCESS_NAME", "mizar-test")

	g, ad := newTestGateway(t, nil, func(text string) (string, error) { return "", nil })
	done := make(chan restartPlan, 1)
	g.restartFn = func(p restartPlan) error { done <- p; return nil }

	s := g.sessionFor(dm("r1", "ou_1", "x"))
	rep := g.runCommand(s, "/restart")
	if !rep.Handled {
		t.Fatal("/restart 应被识别为命令")
	}
	// 回复走同步 deliver → fakeAdapter 立刻能看到
	got := ad.sentTexts()
	if len(got) == 0 || !strings.Contains(got[len(got)-1], "即将重启") {
		t.Fatalf("应先发一条重启提示: %#v", got)
	}
	// 探测到 supervisor
	select {
	case p := <-done:
		if p.Kind != "supervisor" || p.Name != "mizar-test" {
			t.Fatalf("重启方案 = %+v", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("restartFn 未被调用")
	}
	// 技能文件已写
	skill := filepath.Join(home, ".mizar", "skills", "gateway-restart", "SKILL.md")
	b, err := os.ReadFile(skill)
	if err != nil {
		t.Fatalf("技能未写入 %s: %v", skill, err)
	}
	if !strings.Contains(string(b), "supervisorctl restart mizar-test") {
		t.Errorf("技能里应写明重启命令:\n%s", b)
	}
}

// TestCmdRestartRefusesWhenBusy 有会话在跑任务时拒绝（除非 force）。
func TestCmdRestartRefusesWhenBusy(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(text string) (string, error) { return "", nil })
	called := false
	g.restartFn = func(restartPlan) error { called = true; return nil }

	s := g.sessionFor(dm("b1", "ou_1", "x"))
	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()

	rep := g.runCommand(s, "/restart")
	if !rep.Handled || !strings.Contains(rep.Text, "正在跑任务") {
		t.Fatalf("忙时应拒绝并说明: %q", rep.Text)
	}
	time.Sleep(200 * time.Millisecond)
	if called {
		t.Error("拒绝时不该调重启")
	}
}

// TestCmdRestartHelpListed /help 里能看到 /restart。
func TestCmdRestartHelpListed(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(text string) (string, error) { return "", nil })
	s := g.sessionFor(dm("h1", "ou_1", "x"))
	if out := g.runCommand(s, "/help").Text; !strings.Contains(out, "/restart") {
		t.Errorf("/help 应含 /restart: %q", out)
	}
}

// TestDetectRestartPlanSupervisorBeatsSystemd 本机真实形态：supervisor 自己由
// systemd 拉起，环境变量一路继承到子进程 → 同时有 SUPERVISOR_* 和 INVOCATION_ID。
// 必须判 supervisor（否则会去重启 supervisor.service，连累整台机器所有程序）。
func TestDetectRestartPlanSupervisorBeatsSystemd(t *testing.T) {
	plan := detectRestartPlan(envMap(map[string]string{
		"SUPERVISOR_ENABLED":      "1",
		"SUPERVISOR_PROCESS_NAME": "mizar-dev-gateway",
		"INVOCATION_ID":           "2ff292edc66843e788b4912d8bfa0ef9",
		"JOURNAL_STREAM":          "9:8088",
	}), "0::/system.slice/supervisor.service\n")
	if plan.Kind != "supervisor" {
		t.Fatalf("有 SUPERVISOR_* 时必须判 supervisor（不能被 INVOCATION_ID 抢走）, got %+v", plan)
	}
	if plan.Name != "mizar-dev-gateway" {
		t.Fatalf("Name = %q", plan.Name)
	}
}
