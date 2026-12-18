package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/engine"
)

// hostWithFS 补齐 fs_read/fs_write/env（生产由 cmd/mizar/pluginfshost.go 提供）。
func hostWithFS() *engine.HostFuncs {
	h := host()
	h.Env = os.Getenv
	h.FSRead = func(p string) (string, error) {
		b, err := os.ReadFile(p)
		return string(b), err
	}
	h.FSWrite = func(p, content string) error {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(content), 0o644)
	}
	return h
}

// 插件导出 prompt_* 即被收集为动态上下文片段。
func TestPromptContextCollected(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "p.ts", `export function prompt_demo(): string { return "【演示】动态上下文"; }`)

	m := NewManager(dir, host())
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	if got := m.PromptContext(); !strings.Contains(got, "【演示】动态上下文") {
		t.Fatalf("PromptContext 应包含插件片段，got %q", got)
	}
	if names := m.PromptNames(); len(names) != 1 || names[0] != "demo" {
		t.Fatalf("PromptNames = %v，应为 [demo]", names)
	}

	// 返回空串 = 本轮不注入（不产生空行）
	writeTS(t, dir, "p.ts", `export function prompt_demo(): string { return ""; }`)
	if _, failed := m.ReloadAll(); len(failed) > 0 {
		t.Fatalf("reload: %v", failed)
	}
	if got := m.PromptContext(); got != "" {
		t.Fatalf("空片段不应产生内容，got %q", got)
	}

	// 卸载后片段消失
	m.SetPluginDisabled("p.ts", true)
	if got := m.PromptContext(); got != "" {
		t.Fatalf("禁用后不应再有片段，got %q", got)
	}
}

// 只导出 prompt_* 的插件（无 tool_/command_/rpc_）也应被接受并加载。
func TestPromptOnlyPluginLoads(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "only.ts", `export function prompt_only(): string { return "x"; }`)
	m := NewManager(dir, host())
	loaded, failed := m.LoadAll()
	if len(failed) > 0 {
		t.Fatalf("只导出 prompt_* 的插件应能加载: %v", failed)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded = %v", loaded)
	}
}

// 内置 time_context.ts：按间隔注入时间（间隔内返回空串），默认间隔 60 分钟，命令可改。
func TestTimeContextPluginInterval(t *testing.T) {
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join("..", "assets", "extensions", "time_context.ts"))
	if err != nil {
		t.Fatalf("读取 time_context.ts: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "time_context.ts"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MIZAR_HOME", "")

	m := NewManager(dir, hostWithFS())
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}

	// 首次：立即注入一次当前时间
	got := m.PromptContext()
	if !strings.Contains(got, "【当前时间】") {
		t.Fatalf("首次应注入当前时间，got %q", got)
	}
	// 紧接第二次：间隔未到 → 不注入（volatile 逐字节稳定，保住前缀缓存）
	if got := m.PromptContext(); got != "" {
		t.Fatalf("间隔未到不应注入，got %q", got)
	}

	// 配置落盘：默认 60 分钟
	cfgPath := filepath.Join(home, ".mizar", "time-context.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("配置未落盘: %v", err)
	}
	var st struct {
		IntervalMinutes int   `json:"interval_minutes"`
		LastInjectUnix  int64 `json:"last_inject_unix"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("配置解析失败: %v (%s)", err, raw)
	}
	if st.IntervalMinutes != 60 {
		t.Fatalf("默认间隔应为 60 分钟，got %d", st.IntervalMinutes)
	}
	if st.LastInjectUnix <= 0 {
		t.Fatalf("应记录上次注入时间，got %d", st.LastInjectUnix)
	}

	// 把「上次注入时间」拨到 61 分钟前 → 再次注入
	old := time.Now().Unix() - 61*60
	data, _ := json.Marshal(map[string]any{"interval_minutes": 60, "last_inject_unix": old})
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.PromptContext(); !strings.Contains(got, "【当前时间】") {
		t.Fatalf("超过间隔应再次注入，got %q", got)
	}

	// 斜杠命令：设置间隔 15 分钟（清掉上次注入时间 → 下一轮立即注入）
	cmd, ok := m.GetCommand("time_context")
	if !ok {
		t.Fatal("应导出 command_time_context")
	}
	out, err := cmd.Run("15")
	if err != nil {
		t.Fatalf("command: %v", err)
	}
	if !strings.Contains(out, "15") {
		t.Fatalf("命令回执应含新间隔，got %q", out)
	}
	if got := m.PromptContext(); !strings.Contains(got, "【当前时间】") {
		t.Fatalf("改间隔后下一轮应立即注入，got %q", got)
	}
	// 查看状态
	if out, err := cmd.Run(""); err != nil || !strings.Contains(out, "15 分钟") {
		t.Fatalf("状态查询应显示 15 分钟，got %q err=%v", out, err)
	}
}

// 默认禁用：即使老用户机的 .disabled.json 被改过（不含 time_context.ts），
// 该插件也应默认禁用；用户显式启用后留痕，重启仍是启用。
func TestTimeContextDefaultDisabled(t *testing.T) {
	dir := t.TempDir()
	writeTS(t, dir, "time_context.ts", `export function prompt_time_context(): string { return "T"; }`)
	writeTS(t, dir, "memory_hmem.ts", `export function tool_x(args: string): string { return "x"; }`)
	// 模拟老用户机：.disabled.json 只含旧条目，没有 time_context.ts
	if err := os.WriteFile(filepath.Join(dir, ".disabled.json"),
		[]byte(`{"disabled":["memory_hmem.ts"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(dir, host())
	m.LoadDisabledPlugins()
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	if !m.PluginDisabled("time_context.ts") {
		t.Fatal("time_context.ts 应默认禁用")
	}
	if got := m.PromptContext(); got != "" {
		t.Fatalf("默认禁用时不应注入，got %q", got)
	}

	// 用户显式启用（/plugins enable time_context）→ 落盘留痕
	m.SetPluginDisabled("time_context.ts", false)
	if m.PluginDisabled("time_context.ts") {
		t.Fatal("显式启用后不应再是禁用状态")
	}

	// 模拟重启：仍应启用并能注入
	m2 := NewManager(dir, host())
	m2.LoadDisabledPlugins()
	if m2.PluginDisabled("time_context.ts") {
		t.Fatal("显式启用后重启应仍启用")
	}
	if _, failed := m2.LoadAll(); len(failed) > 0 {
		t.Fatalf("reload: %v", failed)
	}
	if got := m2.PromptContext(); got != "T" {
		t.Fatalf("启用后应注入，got %q", got)
	}
	// 显式启用不影响其它默认禁用项
	if !m2.PluginDisabled("memory_hmem.ts") {
		t.Fatal("memory_hmem.ts 应仍禁用")
	}
}
