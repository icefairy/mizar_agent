package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/engine"
)

// TestCommandTimeoutReachesEngine 命令声明的 @timeout 必须传导到引擎调用层。
// 回归背景：/market 声明 @timeout 300s，但引擎 Call 默认 30s 就 vm.Interrupt，
// 外层 DispatchAsync 的 300s 形同虚设——批量安装慢命令照样 "call timed out"。
func TestCommandTimeoutReachesEngine(t *testing.T) {
	dir := t.TempDir()
	// JS 侧 busy-wait 约 1.2s；引擎默认调用超时设 200ms（模拟 30s 太短的场景），
	// 命令声明 @timeout 10s。若 Timeout 没传导到 CallWithTimeout，会被 200ms 掐死。
	src := `function tool_x(a: string): string { return "x:" + a; }
/**
 * /slow 慢命令。
 * @timeout 10s
 */
export function command_slow(args: string): string {
  var t = Date.now();
  while (Date.now() - t < 1200) {}
  return "done:" + args;
}`
	if err := os.WriteFile(filepath.Join(dir, "slow.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	cmd, ok := m.GetCommand("slow")
	if !ok {
		t.Fatal("/slow 未注册")
	}
	if cmd.Timeout != 10*time.Second {
		t.Fatalf("Timeout 应为 10s，实际 %v", cmd.Timeout)
	}
	// 引擎默认调用超时压到 200ms：Run 内部若没走 CallWithTimeout(cmd.Timeout)，
	// 1.2s 的 JS 必被 Interrupt；传导正确则应正常返回 done:t1。
	out, err := cmd.Run("t1")
	if err != nil {
		t.Fatalf("命令执行失败（@timeout 未传导到引擎层）: %v", err)
	}
	if !strings.Contains(out, "done:t1") {
		t.Fatalf("输出异常: %q", out)
	}
}