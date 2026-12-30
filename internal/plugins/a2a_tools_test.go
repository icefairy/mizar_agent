package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// a2a.ts 导出的 a2a_* 工具：模型可直接调（不必手敲 /a2a 斜杠命令、不必拼 UDP）。
// 用真实 a2a.ts + 临时 HOME 里的 a2a.json 验证：工具注册、描述可解析（非兜底）、
// a2a_inbox / a2a_read / a2a_status 走同一份 state。
func TestA2AToolsExportAndCall(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "assets", "extensions", "a2a.ts"))
	if err != nil {
		t.Skipf("读不到内置 a2a.ts: %v", err)
	}
	// 1) 源码层面：6 个工具都导出，描述能从注释解析（不是兜底文案）
	for _, fn := range []string{"tool_a2a_send", "tool_a2a_inbox", "tool_a2a_read",
		"tool_a2a_peers", "tool_a2a_discover", "tool_a2a_status"} {
		if !strings.Contains(string(src), "export function "+fn+"(") {
			t.Fatalf("a2a.ts 缺少 %s", fn)
		}
		d := describePluginFunc(string(src), fn)
		if d == "" || strings.Contains(d, "插件提供的能力") {
			t.Fatalf("%s 的描述退化为兜底（模型不知道何时用）: %q", fn, d)
		}
	}
	// 2) a2a_send 的 Args 注解可解析成 schema（to/text 两字段）
	sc := Tool{Name: "a2a_send", Description: describePluginFunc(string(src), "tool_a2a_send")}.ArgsSchema()
	if sc == nil {
		t.Fatalf("a2a_send 没有可解析的 Args 注解")
	}
	props, _ := sc["properties"].(map[string]any)
	for _, f := range []string{"to", "text"} {
		if _, ok := props[f]; !ok {
			t.Fatalf("a2a_send schema 缺 %s: %v", f, sc)
		}
	}

	// 3) 运行时：加载插件（临时 HOME + 一份 a2a.json），调 a2a_inbox / a2a_read / a2a_status
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".mizar"), 0o755)
	os.WriteFile(filepath.Join(home, ".mizar", "a2a.json"), []byte(`{"name":"tester","port":7801,"group":"239.255.42.99","heartbeat_sec":0,"peers":[],"projects":[],"current":"","inbox":[{"id":"abcdef1234","from":"dev","fromRole":"dev","to":"tester","project":"","body":"hi there","ts":1798541256,"read":false}]}`), 0o644)
	t.Setenv("HOME", home)
	t.Setenv("MIZAR_HOME", home)
	dir := t.TempDir()
	writeTS(t, dir, "a2a.ts", string(src))
	h := host()
	h.Env = func(k string) string { return os.Getenv(k) }
	h.FSRead = func(p string) (string, error) { b, err := os.ReadFile(p); return string(b), err }
	h.FSWrite = func(p, c string) error { os.MkdirAll(filepath.Dir(p), 0o755); return os.WriteFile(p, []byte(c), 0o644) }
	m := NewManager(dir, h)
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	got := map[string]bool{}
	for _, tl := range m.Tools() {
		got[tl.Name] = true
	}
	for _, n := range []string{"a2a_send", "a2a_inbox", "a2a_read", "a2a_peers", "a2a_discover", "a2a_status"} {
		if !got[n] {
			t.Errorf("未注册工具 %s（已注册: %v）", n, got)
		}
	}

	out, err := m.Call("a2a_inbox", "{}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hi there") || !strings.Contains(out, "1. ") {
		t.Fatalf("a2a_inbox 没列出带序号的消息: %s", out)
	}
	out2, err := m.Call("a2a_read", `{"id":"1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out2, "hi there") {
		t.Fatalf("a2a_read 按序号读失败: %s", out2)
	}
	st, err := m.Call("a2a_status", "{}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st, "A2A 状态") || !strings.Contains(st, "tester") {
		t.Fatalf("a2a_status 输出异常: %s", st)
	}
	// 参数缺失要有明确报错（不是 panic/空串）
	if o, _ := m.Call("a2a_send", `{"to":"dev"}`); !strings.Contains(o, "text") {
		t.Errorf("a2a_send 缺 text 应给提示: %q", o)
	}
}
