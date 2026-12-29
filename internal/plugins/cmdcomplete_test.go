package plugins

// cmdcomplete_test.go —— 插件命令 @complete 注解 → Command.ArgComplete。
//
// 背景：/a2a 这类插件命令的子命令此前按 Tab 只有兜底提示（无候选），因为
// ArgComplete 只在内置命令（cmd/mizar/cmdcomplete.go 的表）里挂过，插件命令
// 的注册链路（plugins.Command → pluginAgentCommands → agent.Command）根本没这个字段。
// 现在插件在命令注释里用 @complete 静态声明候选，Go 侧解析后透传。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/engine"
)

// newMetaManager 建一个只含单个命令插件的 Manager。
func newMetaManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	src := `/**
 * 演示命令。
 * @timeout 20s
 * @ack 正在演示…
 * @complete peers discover inbox
 * @complete project: add use del
 */
export function command_demo(args: string): string { return "demo:" + args; }
function tool_x(a: string): string { return "x"; }`
	if err := os.WriteFile(filepath.Join(dir, "demo.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	return m
}

func TestCommandCompleteAnnotation(t *testing.T) {
	cmd, ok := newMetaManager(t).GetCommand("demo")
	if !ok {
		t.Fatal("/demo 未注册")
	}
	if cmd.ArgComplete == nil {
		t.Fatal("ArgComplete 未从 @complete 注解挂上")
	}
	// 第一层候选
	if got := strings.Join(cmd.ArgComplete(""), ","); got != "peers,discover,inbox" {
		t.Fatalf("第一层候选错误: %s", got)
	}
	// 正在输入第一层（无末尾空格）
	if got := strings.Join(cmd.ArgComplete("pe"), ","); got != "peers,discover,inbox" {
		t.Fatalf("第一层补全也应返回全量候选（由入口按前缀过滤）: %s", got)
	}
	// 已输入 project 后的第二层
	if got := strings.Join(cmd.ArgComplete("project "), ","); got != "add,use,del" {
		t.Fatalf("第二层候选错误: %s", got)
	}
	// 第二层尚未敲完（无末尾空格）也走第二层
	if got := strings.Join(cmd.ArgComplete("project a"), ","); got != "add,use,del" {
		t.Fatalf("第二层补全错误: %s", got)
	}
	// 未知子命令 / 更深层：无候选
	if cands := cmd.ArgComplete("peers "); len(cands) != 0 {
		t.Fatalf("未声明的层不该有候选: %v", cands)
	}
	if cands := cmd.ArgComplete("project add "); len(cands) != 0 {
		t.Fatalf("第三层不该有候选: %v", cands)
	}
	// @ack 解析不受影响
	if cmd.Ack != "正在演示…" {
		t.Fatalf("Ack 解析被破坏: %q", cmd.Ack)
	}
}

// 没有 @complete 注解的命令：ArgComplete 为 nil（入口回退显示命令描述）。
func TestCommandCompleteAbsent(t *testing.T) {
	dir := t.TempDir()
	src := `/**
 * 无补全的命令。
 */
export function command_plain(args: string): string { return args; }
function tool_x(a: string): string { return "x"; }`
	if err := os.WriteFile(filepath.Join(dir, "plain.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	cmd, ok := m.GetCommand("plain")
	if !ok {
		t.Fatal("/plain 未注册")
	}
	if cmd.ArgComplete != nil {
		t.Fatal("无 @complete 注解时 ArgComplete 应为 nil")
	}
}

// @complete 注解行不得混进命令描述（describePluginFunc 需跳过它）。
func TestCommandCompleteNotInDescription(t *testing.T) {
	cmd, ok := newMetaManager(t).GetCommand("demo")
	if !ok {
		t.Fatal("/demo 未注册")
	}
	if strings.Contains(cmd.Description, "@complete") || strings.Contains(cmd.Description, "peers") {
		t.Fatalf("注解泄漏进描述: %q", cmd.Description)
	}
}

// 内置 a2a 插件确实带 @complete 声明，/a2a 的子命令能 Tab 补全。
// 只解析源码，不加载 JS（避免测试里真开 UDP 组播端口）。
func TestA2AAssetCompleteAnnotation(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "assets", "extensions", "a2a.ts"))
	if err != nil {
		t.Skipf("读不到内置 a2a.ts: %v", err)
	}
	src := string(b)
	_, _, complete := parseCmdMeta(pluginFuncComment(src, "command_a2a"), time.Minute)
	if complete == nil {
		t.Fatal("a2a.ts 的 command_a2a 缺少 @complete 注解（/a2a 子命令无法 Tab 补全）")
	}
	got := strings.Join(complete(""), ",")
	for _, sub := range []string{"peers", "discover", "heartbeat", "inbox", "read", "send", "project", "name", "role", "clear", "help"} {
		if !strings.Contains(got, sub) {
			t.Fatalf("第一层候选缺 %q: %s", sub, got)
		}
	}
	if got := strings.Join(complete("project "), ","); got != "add,use,del" {
		t.Fatalf("project 子命令候选错误: %s", got)
	}
}
