package plugins

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mizar/internal/engine"
)

// TestPluginCommandAfterReloadAll 回归：serve/gui 启动路径会 pm.LoadAll 后再
// pm.ReloadAll（注入 ws_emit），旧引擎被 Close。若命令注册表没随重载同步，
// 注册表里的 Run 闭包仍指向旧引擎，插件命令一调用即报 "engine closed"
// （Windows GUI /market ppt 实测复现）。
// 本测试锁定：ReloadAll 后从 Manager 取出的命令必须可正常执行。
func TestPluginCommandAfterReloadAll(t *testing.T) {
	dir := t.TempDir()
	src := `export function tool_x(a: string): string { return "ok"; }
/**
 * /demo 演示命令。
 * @ack 干活中…
 */
export function command_demo(args: string): string { return "done:" + args; }`
	if err := os.WriteFile(filepath.Join(dir, "demo.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	// 模拟 serve 启动路径的第二次强制重载（main.go：强制重载使 ws_emit 生效）
	time.Sleep(10 * time.Millisecond)
	if _, failed := m.ReloadAll(); len(failed) > 0 {
		t.Fatal(failed)
	}
	cmd, ok := m.GetCommand("demo")
	if !ok {
		t.Fatal("重载后命令丢失")
	}
	out, err := cmd.Run("t")
	if err != nil {
		t.Fatalf("重载后执行插件命令失败（engine closed 回归）: %v", err)
	}
	if out != "done:t" {
		t.Fatalf("输出异常: %q", out)
	}
}