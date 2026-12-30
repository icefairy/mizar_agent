package builtins

import (
	"strings"
	"testing"
	"time"

	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// 无 timeout：普通命令立即返回
func TestBashNoTimeoutNormal(t *testing.T) {
	out, err := toolBash().Run(`{"command": "echo hello"}`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("out: %s", out)
	}
}

// 无 timeout：长命令不被截断（对齐 pi：timeout 可选，无默认超时）
func TestBashNoTimeoutLongRuns(t *testing.T) {
	start := time.Now()
	out, err := toolBash().Run(`{"command": "sleep 1 && echo done-long"}`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Fatalf("returned too fast")
	}
	if !strings.Contains(out, "done-long") {
		t.Fatalf("out: %s", out)
	}
}

// 显式 timeout：命令超过限制触发超时报错
func TestBashExplicitTimeout(t *testing.T) {
	start := time.Now()
	_, err := toolBash().Run(`{"command": "sleep 10", "timeout": 1}`)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timeout after 1s") {
		t.Fatalf("err: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

// bashTimeoutFor：把插件管理器的执行上限对齐到 bash 自己的 timeout 参数。
// 此前 maxExec(30s) 会抢先掐断带 `timeout:300` 的命令（输出全丢、子进程还在跑）。
func TestBashTimeoutFor(t *testing.T) {
	cases := []struct {
		args string
		want time.Duration
	}{
		{`{"command":"ls"}`, 65 * time.Second},
		{`{"command":"ls","timeout":300}`, 305 * time.Second},
		{`{"command":"ls","timeout":999999}`, time.Duration(maxBashTimeoutSeconds+5) * time.Second},
	}
	for _, c := range cases {
		if got := bashTimeoutFor(c.args); got != c.want {
			t.Fatalf("%s => %v, want %v", c.args, got, c.want)
		}
	}
}

// 端到端：管理器 maxExec 很小（模拟 30s）时，带 timeout 参数的 bash 仍能跑完并带回输出。
func TestBashNotKilledByMaxExec(t *testing.T) {
	m := plugins.NewManager(t.TempDir(), &engine.HostFuncs{Log: func(string) {}})
	m.SetMaxExec(50 * time.Millisecond)
	m.RegisterBuiltin(toolBash())
	out, err := m.Call("bash", `{"command":"sleep 0.5 && echo survived","timeout":10}`)
	if err != nil {
		t.Fatalf("bash 不应被 maxExec 掐断: %v", err)
	}
	if !strings.Contains(out, "survived") {
		t.Fatalf("输出丢失: %q", out)
	}
}
