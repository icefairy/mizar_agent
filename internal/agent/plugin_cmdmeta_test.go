package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// TestAgentNewRegistersPluginCmdMeta agent.New 注册插件命令时必须带上
// Timeout/Ack/ArgComplete（此前只带 Run，慢命令被 TUI 5s 默认超时掐、
// 没有即时提示、按 Tab 也没有子命令候选）。
func TestAgentNewRegistersPluginCmdMeta(t *testing.T) {
	dir := t.TempDir()
	src := `export function tool_x(a: string): string { return "x"; }
/**
 * /slow 慢命令演示。
 * @timeout 90s
 * @ack 正在慢慢干…
 * @complete one two
 */
export function command_slow(args: string): string { return "done"; }`
	if err := os.WriteFile(filepath.Join(dir, "slow.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	pm := plugins.NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := pm.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	a := New(nil, pm)
	c, ok := a.Commands.Get("slow")
	if !ok {
		t.Fatal("/slow 未注册")
	}
	if c.Timeout != 90*time.Second {
		t.Fatalf("Timeout 应为 90s（agent.New 丢了字段），实际 %v", c.Timeout)
	}
	if c.Ack != "正在慢慢干…" {
		t.Fatalf("Ack 应为「正在慢慢干…」（agent.New 丢了字段），实际 %q", c.Ack)
	}
	if c.ArgComplete == nil {
		t.Fatal("ArgComplete 应从 @complete 透传（agent.New 丢了字段）")
	}
	if got := c.ArgComplete(""); len(got) != 2 {
		t.Fatalf("第一层候选应为 2 个，得到 %v", got)
	}
}
