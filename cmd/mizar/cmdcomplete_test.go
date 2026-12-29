package main

// cmdcomplete_test.go —— 内部命令 Tab 补全的逻辑测试（不依赖 TUI/终端）。
//
// 锁定的契约：
//   1. 命令名按前缀补全；
//   2. 命令参数按 ArgComplete 给出的候选补全（/config cont → context_window）；
//   3. 无候选时回退给命令描述提示（Tab 一定有反应）；
//   4. 非命令输入（绝对路径消息）不插手。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// testCommand 构造带补全器的命令。
func testCommand(name string, arg *[]string) agent.Command {
	c := agent.Command{Name: name, Description: name + " 的用法说明"}
	if arg != nil {
		c.ArgComplete = staticArgs(*arg...)
	}
	return c
}

func TestCompleteCommandToken_CommandName(t *testing.T) {
	cmds := []agent.Command{
		testCommand("config", &[]string{"context_window"}),
		testCommand("compact", nil),
		testCommand("help", nil),
	}
	head, cands, _, hint := completeCommandToken("/co", cmds)
	if head != "" {
		t.Fatalf("head 应为空，得到 %q", head)
	}
	if got := strings.Join(cands, ","); got != "/compact,/config" {
		t.Fatalf("候选错误: %v", cands)
	}
	if hint != "" {
		t.Fatalf("命令名补全不该给 hint，得到 %q", hint)
	}
}

func TestCompleteCommandToken_ArgFromCompleter(t *testing.T) {
	cmds := []agent.Command{testCommand("config", &[]string{"context_window", "thinking_level"})}
	head, cands, tail, hint := completeCommandToken("/config cont", cmds)
	if head != "/config " {
		t.Fatalf("head 错误: %q", head)
	}
	if len(cands) != 1 || cands[0] != "context_window" {
		t.Fatalf("候选错误: %v", cands)
	}
	if tail != "" || hint != "" {
		t.Fatalf("tail/hint 应为空，得到 %q/%q", tail, hint)
	}
}

func TestCompleteCommandToken_NextTokenAfterSpace(t *testing.T) {
	// 末尾空格 = 在补下一个 token：候选应为完整列表，head 保留空格
	cmds := []agent.Command{testCommand("config", &[]string{"context_window", "thinking_level"})}
	head, cands, _, _ := completeCommandToken("/config ", cmds)
	if head != "/config " {
		t.Fatalf("head 错误: %q", head)
	}
	if len(cands) != 2 {
		t.Fatalf("末尾空格应列出全部候选，得到 %v", cands)
	}
}

func TestCompleteCommandToken_FallbackHint(t *testing.T) {
	// 没有补全器的命令：回退给描述（Tab 不至于毫无反应）
	cmds := []agent.Command{{Name: "chat", Description: "用法: /chat <内容>\n第二行说明"}}
	_, cands, _, hint := completeCommandToken("/chat 你好", cmds)
	if len(cands) != 0 {
		t.Fatalf("无补全器时不该有候选: %v", cands)
	}
	if !strings.Contains(hint, "/chat <内容>") || strings.Contains(hint, "\n") {
		t.Fatalf("hint 应为一行的用法描述，得到 %q", hint)
	}
}

func TestCompleteCommandToken_NotACommand(t *testing.T) {
	// 绝对路径消息（含路径分隔符）不当作命令，补全不插手
	cmds := []agent.Command{testCommand("config", &[]string{"context_window"})}
	head, cands, _, hint := completeCommandToken("/data/codes/mizar 看看", cmds)
	if head != "" || len(cands) != 0 || hint != "" {
		t.Fatalf("非命令输入应返回零值，得到 head=%q cands=%v hint=%q", head, cands, hint)
	}
}

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		args string
		done []string
		cur  string
	}{
		{"", nil, ""},
		{"cont", nil, "cont"},
		{"cont ", []string{"cont"}, ""},
		{"thinking_level h", []string{"thinking_level"}, "h"},
		{"gate add ", []string{"gate", "add"}, ""},
	}
	for _, c := range cases {
		done, cur := splitArgs(c.args)
		if strings.Join(done, "|") != strings.Join(c.done, "|") || cur != c.cur {
			t.Fatalf("splitArgs(%q) = %v/%q，期望 %v/%q", c.args, done, cur, c.done, c.cur)
		}
	}
}

func TestConfigCompleter_KeysAndValues(t *testing.T) {
	fields := []cfgField{
		{key: "context_window", typ: "int"},
		{key: "thinking_level", typ: "enum", enum: []string{"auto", "off", "high"}},
		{key: "mouse", typ: "bool"},
		{key: "skill_evolution", typ: "optbool"},
		{key: "deprecated_item", typ: "int", hidden: true},
	}
	c := newCommandCompleters(cmdCompleteDeps{configFields: fields})["config"]

	// 键名：不含 hidden
	keys := strings.Join(c(""), ",")
	if !strings.Contains(keys, "context_window") || strings.Contains(keys, "deprecated_item") {
		t.Fatalf("键名候选错误: %s", keys)
	}
	// 枚举项
	if got := strings.Join(c("thinking_level "), ","); got != "auto,off,high" {
		t.Fatalf("枚举候选错误: %s", got)
	}
	// 布尔
	if got := strings.Join(c("mouse "), ","); got != "on,off" {
		t.Fatalf("布尔候选错误: %s", got)
	}
	// 可选布尔含 default
	if got := strings.Join(c("skill_evolution "), ","); got != "on,off,default" {
		t.Fatalf("可选布尔候选错误: %s", got)
	}
	// 整数无候选
	if cands := c("context_window "); len(cands) != 0 {
		t.Fatalf("整数配置项不该有取值候选: %v", cands)
	}
}

func TestSubArgsCompleter(t *testing.T) {
	deps := cmdCompleteDeps{plugins: func() []string { return []string{"calc.ts", "db.ts"} }}
	table := newCommandCompleters(deps)

	// 子命令本身
	if got := strings.Join(table["plugins"](""), ","); !strings.Contains(got, "enable") {
		t.Fatalf("子命令候选错误: %s", got)
	}
	// enable 后的插件名
	if got := strings.Join(table["plugins"]("enable "), ","); got != "calc.ts,db.ts" {
		t.Fatalf("插件名候选错误: %s", got)
	}
	// reload 不需要参数
	if cands := table["plugins"]("reload "); len(cands) != 0 {
		t.Fatalf("reload 后不该有候选: %v", cands)
	}
	// 别名 /enable_plugin 直接给插件名
	if got := strings.Join(table["enable_plugin"](""), ","); got != "calc.ts,db.ts" {
		t.Fatalf("别名候选错误: %s", got)
	}
}

func TestAttachCommandCompleters(t *testing.T) {
	reg := agent.NewCommandRegistry()
	reg.Register(agent.Command{Name: "config", Description: "配置"})
	reg.Register(agent.Command{Name: "chat", Description: "自由文本"})
	attachCommandCompleters(reg, map[string]func(string) []string{
		"config": staticArgs("context_window"),
		"nope":   staticArgs("x"), // 未注册的命令：跳过，不 panic
	})
	c, _ := reg.Get("config")
	if c.ArgComplete == nil || len(c.ArgComplete("")) != 1 {
		t.Fatalf("补全器未挂上")
	}
	chat, _ := reg.Get("chat")
	if chat.ArgComplete != nil {
		t.Fatalf("未登记补全器的命令不应被改动")
	}
}

// 插件命令的 @complete 注解应一路走到 TUI/REPL 共用的 completeCommandToken。
// 回归背景：/a2a 等插件命令的子命令此前按 Tab 无候选（ArgComplete 只在插件命令
// 的注册链路里被漏掉，只有内置命令表才有补全器）。
func TestPluginCommandCompleteFlowsToToken(t *testing.T) {
	dir := t.TempDir()
	src := `/**
 * 演示插件命令。
 * @complete peers discover heartbeat project
 * @complete project: add use del
 */
export function command_demo(args: string): string { return args; }
function tool_x(a: string): string { return "x"; }`
	if err := os.WriteFile(filepath.Join(dir, "demo.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	pm := plugins.NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := pm.LoadAll(); len(failed) > 0 {
		t.Fatalf("加载失败: %v", failed)
	}
	// 走启动路径的转换（pluginAgentCommands），与实际注册完全同源
	cmds := pluginAgentCommands(pm)
	_, cands, _, _ := completeCommandToken("/demo pro", cmds)
	if got := strings.Join(cands, ","); got != "project" {
		t.Fatalf("第一层补全错误: %v", cands)
	}
	_, cands, _, _ = completeCommandToken("/demo project ", cmds)
	if got := strings.Join(cands, ","); got != "add,del,use" {
		t.Fatalf("第二层补全错误（应为 add/use/del 排序后）: %v", cands)
	}
}
