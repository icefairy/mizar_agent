package engine

// a2a 插件「空闲显示」端到端验证（真把 a2a.ts 编译进引擎跑一遍）：
//   manual + 空闲（is_busy=false）+ idle_show 默认开 → 收到伙伴 msg 包后调 ui_say，
//   把消息**全文**直接显示给用户（只显示、不进模型上下文，不调 ai_input）；
//   manual + 忙（is_busy=true）→ 不调 ui_say，只发 notify_user toast 摘要；
//   idle_show=false → 即使空闲也不调 ui_say。

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type a2aIdleResult struct {
	sayCalls int
	sayText  string
	notices  []string
	aiCalls  int
}

// runA2AIdleShowCase 用指定忙闲 / idle_show 跑一次「伙伴发来消息」。
func runA2AIdleShowCase(t *testing.T, port int, busy bool, idleShow *bool) a2aIdleResult {
	t.Helper()
	src, err := os.ReadFile("/root/.mizar/extensions/a2a.ts")
	if err != nil {
		t.Skip("没有 /root/.mizar/extensions/a2a.ts，跳过")
	}
	home := t.TempDir()
	t.Setenv("MIZAR_HOME", home)
	t.Setenv("MIZAR_PROFILE", "")
	dir := filepath.Join(home, ".mizar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	state := map[string]any{
		"name": "tester", "port": port, "group": "239.255.42.250",
		"mode": "manual", "input_mode": "steer", "heartbeat_sec": 0,
		"inbox": []any{},
	}
	if idleShow != nil {
		state["idle_show"] = *idleShow
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "a2a.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	var res a2aIdleResult
	host := &HostFuncs{
		Log: func(m string) { t.Logf("[plugin] %s", m) },
		FSRead: func(p string) (string, error) {
			b, err := os.ReadFile(p)
			return string(b), err
		},
		FSWrite:     func(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) },
		Env:         os.Getenv,
		UISetStatus: func(string, string) bool { return false },
		UINotify:    func(text string) { res.notices = append(res.notices, text) },
		UIBusy:      func() bool { return busy },
		UISay: func(text string) bool {
			res.sayCalls++
			res.sayText = text
			return true
		},
		AIInput:   func(text, m string) bool { res.aiCalls++; return true },
		UDPBridge: NewUDPBridge(),
	}
	e, err := New(host)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer e.Close()
	js, err := CompileTS("a2a.ts", string(src))
	if err != nil {
		t.Fatalf("编译 a2a.ts 失败: %v", err)
	}
	if err := e.RunScript("a2a.ts", js); err != nil {
		t.Fatalf("执行 a2a.ts 失败: %v", err)
	}
	if _, err := e.Call("plugin_init"); err != nil {
		t.Fatalf("plugin_init: %v", err)
	}
	defer func() { _, _ = e.Call("plugin_cleanup") }()

	pkt, _ := json.Marshal(map[string]any{
		"t": "msg", "id": "msg-idle-1", "from": "alice", "role": "dev",
		"instance": "other-instance", "to": "tester", "project": "",
		"body": "帮我看看 PR：https://example.com/pr/42", "ts": time.Now().Unix(),
	})
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		t.Fatalf("send udp: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for res.sayCalls == 0 && len(res.notices) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond) // 让 handleMsg 收尾
	return res
}

// TestA2APluginIdleShowDefault 空闲 + 默认 idle_show → 调 ui_say 显示消息全文，不进模型上下文。
func TestA2APluginIdleShowDefault(t *testing.T) {
	res := runA2AIdleShowCase(t, 7894, false, nil)
	if res.sayCalls != 1 {
		t.Fatalf("空闲时应调一次 ui_say，实际 %d 次", res.sayCalls)
	}
	for _, want := range []string{"alice", "帮我看看 PR", "/a2a read"} {
		if !strings.Contains(res.sayText, want) {
			t.Errorf("显示文本应包含 %q，实际：%s", want, res.sayText)
		}
	}
	if res.aiCalls != 0 {
		t.Error("空闲显示只显示、不该注入模型上下文（ai_input 不该被调）")
	}
	if len(res.notices) == 0 || !strings.Contains(res.notices[0], "已显示在对话中") {
		t.Errorf("应补一条 toast 轻提示，实际 %v", res.notices)
	}
}

// TestA2APluginIdleShowBusy 忙（is_busy=true）→ 不调 ui_say，只发 toast 摘要。
func TestA2APluginIdleShowBusy(t *testing.T) {
	res := runA2AIdleShowCase(t, 7895, true, nil)
	if res.sayCalls != 0 {
		t.Fatalf("忙时不该调 ui_say，实际 %d 次", res.sayCalls)
	}
	if res.aiCalls != 0 {
		t.Error("manual 模式不该调 ai_input")
	}
	if len(res.notices) == 0 || !strings.Contains(res.notices[0], "/a2a read") {
		t.Errorf("忙时应发 toast 提示 /a2a read，实际 %v", res.notices)
	}
}

// TestA2APluginIdleShowOff idle_show=false → 即使空闲也只发 toast。
func TestA2APluginIdleShowOff(t *testing.T) {
	off := false
	res := runA2AIdleShowCase(t, 7896, false, &off)
	if res.sayCalls != 0 {
		t.Fatalf("idle_show=off 不该调 ui_say，实际 %d 次", res.sayCalls)
	}
	if len(res.notices) == 0 || !strings.Contains(res.notices[0], "/a2a read") {
		t.Errorf("idle_show=off 应发 toast 提示，实际 %v", res.notices)
	}
}
