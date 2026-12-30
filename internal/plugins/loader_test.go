package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/engine"
)

func host() *engine.HostFuncs {
	return &engine.HostFuncs{
		LLMChat: func(messagesJSON string) (string, error) { return "llm", nil },
		Log:     func(msg string) {},
	}
}

// writeTS 写一个测试插件文件。
func writeTS(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAndCall(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "a.ts", `export function tool_hello(args: string): string { return "hi:" + args; }
export function tool_noop(): string { return "ok"; }`)
	m := NewManager(dir, host())
	loaded, failed := m.LoadAll()
	if len(failed) > 0 {
		t.Fatalf("load failed: %v", failed)
	}
	if len(loaded) != 1 {
		t.Fatalf("want 1 loaded got %v", loaded)
	}
	tools := m.Tools()
	if len(tools) != 2 {
		t.Fatalf("want 2 tools got %d: %v", len(tools), tools)
	}
	out, err := m.Call("hello", "mizar")
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if out != "hi:mizar" {
		t.Fatalf("want hi:mizar got %q", out)
	}
	// 未知工具
	if _, err := m.Call("nope", ""); err == nil {
		t.Fatal("expected error for unknown tool")
	}
}

func TestReloadDetectsChange(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "b.ts", `export function tool_v(): string { return "v1"; }`)
	m := NewManager(dir, host())
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	out, _ := m.Call("v", "")
	if out != "v1" {
		t.Fatalf("want v1 got %s", out)
	}
	// 修改后重载
	time.Sleep(10 * time.Millisecond)
	writeTS(t, dir, "b.ts", `export function tool_v(): string { return "v2"; }`)
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	out, _ = m.Call("v", "")
	if out != "v2" {
		t.Fatalf("want v2 got %s", out)
	}
}

func TestLoadErrorsReported(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "bad.ts", `export function broken( {`)
	m := NewManager(dir, host())
	_, failed := m.LoadAll()
	if len(failed) != 1 {
		t.Fatalf("want 1 failure got %v", failed)
	}
	// 无 tool_ 导出
	writeTS(t, dir, "empty.ts", `export function helper(): string { return "x"; }`)
	m2 := NewManager(dir, host())
	_, failed = m2.LoadAll()
	if len(failed) != 2 {
		t.Fatalf("want 2 failures got %v", failed)
	}
}

func TestTimeout(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "slow.ts", `
export function tool_slow(args: string): string {
    const end = Date.now() + 5000;
    while (Date.now() < end) {}
    return "done";
}`)
	m := NewManager(dir, host())
	m.SetMaxExec(200 * time.Millisecond)
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	if _, err := m.Call("slow", ""); err == nil {
		t.Fatal("expected timeout error")
	}
}

// TestCallRecoversPanic 验证工具 panic 时转为错误返回而不是崩溃进程。
func TestCallRecoversPanic(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, host())
	m.RegisterBuiltin(Tool{
		Name: "boom",
		Run:  func(args string) (string, error) { panic("kaboom") },
	})
	out, err := m.Call("boom", "{}")
	if err == nil {
		t.Fatalf("expected error, got out=%q", out)
	}
	if out != "" {
		t.Fatalf("expected empty out, got %q", out)
	}
}

// TestNoTimeoutTool 声明 NoTimeout 的工具不受 maxExec 限制，一直等到 Run 返回。
func TestNoTimeoutTool(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	m.SetMaxExec(50 * time.Millisecond)
	m.RegisterBuiltin(Tool{
		Name:      "wait",
		NoTimeout: true,
		Run: func(args string) (string, error) {
			time.Sleep(300 * time.Millisecond)
			return "answered", nil
		},
	})
	out, err := m.Call("wait", "")
	if err != nil {
		t.Fatalf("NoTimeout tool should not time out, got %v", err)
	}
	if out != "answered" {
		t.Fatalf("got %q", out)
	}
}

// TestTimeoutForOverridesMaxExec 覆盖 maxExec：TimeoutFor 按参数放宽上限后不应被默认 30s 判死。
// 对应内置 bash 的 timeout 参数（此前 timeout:300 的命令 30s 就被判 tool execution timeout，
// 输出全丢、子进程还在后台跑）。
func TestTimeoutForOverridesMaxExec(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	m.SetMaxExec(50 * time.Millisecond)
	m.RegisterBuiltin(Tool{
		Name: "slow_ok",
		Run: func(args string) (string, error) {
			time.Sleep(200 * time.Millisecond)
			return "ok", nil
		},
		TimeoutFor: func(args string) time.Duration { return 2 * time.Second },
	})
	out, err := m.Call("slow_ok", `{"timeout":2}`)
	if err != nil {
		t.Fatalf("TimeoutFor 放宽后的调用不应超时，got %v", err)
	}
	if out != "ok" {
		t.Fatalf("got %q", out)
	}
}

// TestTimeoutForZeroKeepsMaxExec 返回 0 时沿用 maxExec（默认行为不变）。
func TestTimeoutForZeroKeepsMaxExec(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	m.SetMaxExec(50 * time.Millisecond)
	m.RegisterBuiltin(Tool{
		Name: "slow_ng",
		Run: func(args string) (string, error) {
			time.Sleep(500 * time.Millisecond)
			return "ok", nil
		},
		TimeoutFor: func(args string) time.Duration { return 0 },
	})
	if _, err := m.Call("slow_ng", ""); err == nil {
		t.Fatal("expected timeout error")
	}
}

// TestTimeoutErrTellsSideEffectsMayHaveHappened 超时文案要交代「调用已放弃但副作用可能已发生，
// 先检查状态再重试」——只说超时会让模型把等待中的副作用当成没发生而原地重试。
func TestTimeoutErrTellsSideEffectsMayHaveHappened(t *testing.T) {
	m := NewManager(t.TempDir(), host())
	m.SetMaxExec(30 * time.Millisecond)
	m.RegisterBuiltin(Tool{
		Name: "hang",
		Run: func(args string) (string, error) {
			time.Sleep(500 * time.Millisecond)
			return "late", nil
		},
	})
	_, err := m.Call("hang", "")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	msg := err.Error()
	for _, want := range []string{"tool execution timeout: hang", "副作用可能已发生", "先检查状态"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("超时文案缺 %q: %s", want, msg)
		}
	}
}
