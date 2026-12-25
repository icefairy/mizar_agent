package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/metrics"
	"mizar/internal/profile"
)

// /metrics 命令：能读指标文件并渲染四个关键指标。
// 配置目录是 <HOME>/.mizar[/profiles/<name>]，所以用 t.Setenv("HOME", tmp)
// 把它整体挪到临时目录，避免碰真实 ~/.mizar。
func TestMetricsCommandRenders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv(profile.EnvName, "")

	// 直接调 metrics 包落盘（路径与命令读取一致：<ConfigDir>/logs/run-metrics.jsonl）
	path := runMetricsPath()
	if !strings.HasPrefix(path, dir) {
		t.Fatalf("HOME 未生效，指标会写到真实配置目录: %s", path)
	}
	l := metrics.NewLog(path)
	for i := 0; i < 5; i++ {
		l.Append(metrics.RunRecord{Steps: 4, LLMCalls: 5, ToolCalls: 4, PromptTokens: 300, OK: true})
	}
	l.Append(metrics.RunRecord{Steps: 30, LLMCalls: 30, ToolCalls: 28, GuardTerminated: true, OK: false, ErrKind: "loop_guard"})

	out, err := newMetricsCommand().Run("")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"行为指标", "步数分布", "同动作重复率", "守卫终止", "数据源"} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺 %q:\n%s", want, out)
		}
	}
	// 限定窗口：只取最近 2 条 → 平均步数应显著大于全量均值
	out2, err := newMetricsCommand().Run("2")
	if err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if !strings.Contains(out2, "最近 2 次 Run") {
		t.Fatalf("limit 未生效:\n%s", out2)
	}
}

// 指标文件不存在时不报错（首次使用就该看到一句人话，不是 go 错误）。
func TestMetricsCommandNoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv(profile.EnvName, "")
	// 确保不存在
	_ = os.Remove(filepath.Join(dir, "logs", "run-metrics.jsonl"))
	out, err := newMetricsCommand().Run("")
	if err != nil {
		t.Fatalf("无文件不应返回 error: %v", err)
	}
	if !strings.Contains(out, "读不到行为指标") {
		t.Fatalf("应给出可读提示:\n%s", out)
	}
}
