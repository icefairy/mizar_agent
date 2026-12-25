package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mizar/internal/engine"
	"mizar/internal/metrics"
	"mizar/internal/plugins"
)

// runStats 计数闭环：Run 结束时产出的记录要反映本次 Run 的真实行为。
func TestRunStatsCounts(t *testing.T) {
	s := &runStats{}
	for i := 0; i < 7; i++ {
		s.OnStep()
	}
	s.OnLLMCall()
	s.OnLLMCall()
	s.OnLLMRetry()
	s.OnUsage(&Usage{PromptTokens: 100, CompletionTokens: 20})
	s.OnUsage(&Usage{PromptTokens: 50, CompletionTokens: 5})
	// 两次完全相同的调用（参数键序不同也算同一次）→ 重复 1 次
	s.OnToolCall("bash", `{"a":1,"b":2}`)
	s.OnToolCall("bash", `{"b":2,"a":1}`)
	s.OnToolCall("read", `{"path":"x"}`)
	s.OnGuardReminder()
	s.OnPermissionDeny()
	s.OnTruncated()
	s.OnParseFailure()

	rec := s.record(nil, "sess-1", "m", "cli")
	if rec.Steps != 7 || rec.LLMCalls != 2 || rec.LLMRetries != 1 {
		t.Fatalf("步数/调用/重试计数不符: %+v", rec)
	}
	if rec.PromptTokens != 150 || rec.CompletionTokens != 25 || rec.TotalTokens() != 175 {
		t.Fatalf("token 累计不符: %+v", rec)
	}
	if rec.ToolCalls != 3 || rec.RepeatedToolCalls != 1 {
		t.Fatalf("工具调用/重复计数不符: %+v", rec)
	}
	if rec.GuardReminders != 1 || rec.PermissionDenies != 1 || !rec.Truncated || rec.ParseFailures != 1 {
		t.Fatalf("守卫/门禁/截断/解析失败计数不符: %+v", rec)
	}
	if !rec.OK || rec.ErrKind != "" {
		t.Fatalf("无错结束应 OK=true 且无 ErrKind: %+v", rec)
	}
	if rec.Session != "sess-1" || rec.Model != "m" || rec.Source != "cli" {
		t.Fatalf("元信息不符: %+v", rec)
	}
	if rec.Time.IsZero() || rec.Duration < 0 {
		t.Fatalf("时间字段不符: %+v", rec)
	}
}

// 错误要归成短类别（不记全文：可能是超长堆栈/含密钥）。
func TestClassifyRunError(t *testing.T) {
	cases := map[string]string{
		"aborted by user":            "aborted",
		"loop guard terminated: ...": "loop_guard",
		"超过上限（已用满 60 步）":             "max_steps",
		"llm chat: 400":              "llm_error",
		"context deadline exceeded":  "timeout",
		"agent run panicked: boom":   "panic",
		"some other failure":         "other",
	}
	for msg, want := range cases {
		if got := classifyRunError(errors.New(msg)); got != want {
			t.Fatalf("classify(%q) = %q want %q", msg, got, want)
		}
	}
	if got := classifyRunError(nil); got != "" {
		t.Fatalf("nil 错误应返回空，实际 %q", got)
	}
}

// Run 出口必须上报一次指标（失败也要报，且 OK=false）——否则「失败的任务」
// 在指标里根本不存在，会系统性低估重试率与失败率。
func TestRunReportsMetrics(t *testing.T) {
	a, _, _ := newTestAgent(`{"action":"reply","text":"好的"}`)
	var got []metrics.RunRecord
	a.RunMetrics = func(r metrics.RunRecord) { got = append(got, r) }

	if _, err := a.Run("x"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("应上报 1 条指标，实际 %d", len(got))
	}
	if !got[0].OK || got[0].LLMCalls != 1 || got[0].Steps < 1 {
		t.Fatalf("指标内容不符: %+v", got[0])
	}

	// 失败路径（mock LLM 耗尽）：同样上报，且 OK=false、ErrKind 非空
	got = nil
	a2, _, _ := newTestAgent() // 无回复 → LLM 调用失败
	a2.RunMetrics = func(r metrics.RunRecord) { got = append(got, r) }
	if _, err := a2.Run("y"); err == nil {
		t.Fatal("应失败")
	}
	if len(got) != 1 {
		t.Fatalf("失败也应上报 1 条，实际 %d", len(got))
	}
	if got[0].OK {
		t.Fatalf("失败的一次 Run 不应记成 OK: %+v", got[0])
	}
	if got[0].ErrKind == "" {
		t.Fatalf("失败 Run 应有 err_kind: %+v", got[0])
	}
}

// 循环守卫触发时指标要记下 guard_terminated（这是「空转失控」的唯一事后证据）。
func TestRunMetricsGuardTerminated(t *testing.T) {
	// 同一工具同参数连打 9 次（默认阈值 [3,5,8]，第 9 次超阈 → 终止）
	replies := []string{}
	for i := 0; i < 12; i++ {
		replies = append(replies, `{"action":"tool","tool":"echo","args":"same"}`)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "echo.ts"),
		[]byte(`export function tool_echo(args: string): string { return "ECHO:" + args; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	m := plugins.NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("plugin load failed: %v", failed)
	}
	a := New(&mockLLM{replies: replies}, m)
	var got []metrics.RunRecord
	a.RunMetrics = func(r metrics.RunRecord) { got = append(got, r) }

	_, err := a.Run("空转")
	if err == nil {
		t.Fatal("应因重复调用被终止")
	}
	if len(got) != 1 || !got[0].GuardTerminated {
		t.Fatalf("应记下 guard_terminated: %+v", got)
	}
	if got[0].RepeatedToolCalls == 0 {
		t.Fatalf("同动作重复应有计数: %+v", got[0])
	}
	if got[0].ErrKind != "loop_guard" {
		t.Fatalf("err_kind 应为 loop_guard，实际 %q", got[0].ErrKind)
	}
}
