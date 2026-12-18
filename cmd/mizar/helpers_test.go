package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// newTestAgentForReload 构建用于 onPluginFileWritten 测试的 pm + agent。
func newTestAgentForReload(t *testing.T, pluginDir string) (*plugins.Manager, *agent.Agent) {
	t.Helper()
	host := &engine.HostFuncs{
		LLMChat: func(messagesJSON string) (string, error) { return "llm", nil },
		Log:     func(msg string) {},
	}
	pm := plugins.NewManager(pluginDir, host)
	a := agent.New(nil, pm)
	return pm, a
}

// TestOnPluginFileWritten 验证插件文件写入过滤与自动重载闭环：
// 插件目录内的 .ts/.js → 触发重载并返回说明；其他目录/后缀 → 不触发。
func TestOnPluginFileWritten(t *testing.T) {
	pluginDir := t.TempDir()
	otherDir := t.TempDir()

	pm, a := newTestAgentForReload(t, pluginDir)
	cb := onPluginFileWritten(pluginDir, pm, a)

	// 1) 插件目录内 .ts：写入后触发重载，插件生效
	tsPath := filepath.Join(pluginDir, "hello.ts")
	if err := os.WriteFile(tsPath, []byte("export function tool_ping(args: string): string { return 'pong'; }"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := cb(tsPath)
	if out == "" {
		t.Fatal("plugin file write should trigger reload note")
	}
	if !strings.Contains(out, "hello.ts") {
		t.Fatalf("reload note should mention loaded plugin, got: %s", out)
	}
	if _, ok := pm.Get("ping"); !ok {
		t.Fatal("tool_ping should be registered after auto reload")
	}
	// v0.8.23 起工具清单在 volatile 层（user 消息，追加在 turn 之后），不在 system 里。
	// 这样热加载只让本轮 volatile 变一次，不再作废 system + 全部历史的前缀缓存。
	if !strings.Contains(a.VolatilePrompt(), "ping") {
		t.Fatal("VolatilePrompt should contain the new tool after reload")
	}
	if strings.Contains(a.SystemPrompt(), "- ping:") {
		t.Fatal("工具清单不该回到 system 前缀里")
	}

	// 2) 非插件目录 → 不触发
	if out := cb(filepath.Join(otherDir, "x.ts")); out != "" {
		t.Fatalf("non-plugin dir write should not trigger, got: %s", out)
	}

	// 3) 插件目录内非插件后缀 → 不触发
	if out := cb(filepath.Join(pluginDir, "note.md")); out != "" {
		t.Fatalf("non-plugin ext write should not trigger, got: %s", out)
	}

	// 4) 修改已有插件后回调 → 重载生效
	if err := os.WriteFile(tsPath, []byte("export function tool_ping2(args: string): string { return 'pong2'; }"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := cb(tsPath); out == "" {
		t.Fatal("modified plugin file should trigger reload")
	}
	if _, ok := pm.Get("ping2"); !ok {
		t.Fatal("tool_ping2 should be registered after modification reload")
	}
}

// TestClipBashOutput 锁定 "!" 本地命令输出的裁剪边界：
// 小输出原样返回；超行数/超字节数时只留头部，并如实报出总行数与总字节数。
func TestClipBashOutput(t *testing.T) {
	small := "a\nb\nc"
	head, lines, bytesN, truncated := clipBashOutput(small)
	if truncated || head != small || lines != 3 || bytesN != len(small) {
		t.Fatalf("小输出不应被裁剪: head=%q lines=%d bytes=%d truncated=%v", head, lines, bytesN, truncated)
	}

	// 1000 行 → 头部 bashHistoryMaxLines 行
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		sb.WriteString("line\n")
	}
	full := sb.String()
	head, lines, bytesN, truncated = clipBashOutput(full)
	if !truncated {
		t.Fatal("1000 行必须判定为超限")
	}
	if got := strings.Count(head, "\n") + 1; got != bashHistoryMaxLines {
		t.Fatalf("头部行数 = %d, want %d", got, bashHistoryMaxLines)
	}
	if lines != 1000 {
		t.Fatalf("总行数 = %d, want 1000", lines)
	}
	if bytesN != len(full) {
		t.Fatalf("总字节数 = %d, want %d", bytesN, len(full))
	}

	// 单行超 8KB 也必须裁剪
	big := strings.Repeat("x", bashHistoryMaxBytes+1)
	head, _, _, truncated = clipBashOutput(big)
	if !truncated || len(head) > bashHistoryMaxBytes {
		t.Fatalf("超字节数输出应裁剪: len(head)=%d truncated=%v", len(head), truncated)
	}
}

// TestBuildBashEchoContentDumpsLargeOutput 验证超长输出被落盘、
// 历史回显只保留头部 + 临时文件路径（否则一条 `!git log` 就能撑爆上下文）。
func TestBuildBashEchoContentDumpsLargeOutput(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 500; i++ {
		sb.WriteString("commit abcdef\n")
	}
	out := sb.String()
	echo := buildBashEchoContent("git log", out, nil)
	if !strings.HasPrefix(echo, "$ git log\n") {
		t.Fatalf("回显缺少命令前缀: %q", echo[:min(len(echo), 40)])
	}
	if len(echo) > bashHistoryMaxBytes*2 {
		t.Fatalf("回显仍然过长: %d 字节", len(echo))
	}
	if !strings.Contains(echo, "输出过长已截断") || !strings.Contains(echo, "完整内容: ") {
		t.Fatalf("缺少截断提示: %q", echo[max(0, len(echo)-200):])
	}
	// 提取落盘路径并校验内容完整
	idx := strings.Index(echo, "完整内容: ")
	rest := strings.TrimSuffix(echo[idx+len("完整内容: "):], "]")
	path := strings.TrimSpace(rest)
	if path == "" || strings.Contains(path, "\n") {
		t.Fatalf("落盘路径解析失败: %q", rest)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("临时文件不可读: %v", err)
	}
	if string(data) != out {
		t.Fatalf("临时文件内容不完整: got %d bytes, want %d", len(data), len(out))
	}

	// 小输出不落盘、不加提示
	small := buildBashEchoContent("echo hi", "hi", nil)
	if small != "$ echo hi\nhi" {
		t.Fatalf("小输出回显不应变化: %q", small)
	}
}
