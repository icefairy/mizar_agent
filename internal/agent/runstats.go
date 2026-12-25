package agent

import (
	"strings"
	"time"

	"mizar/internal/metrics"
)

// runStats 一次 Run 的行为计数器（供 Run 出口产出一条 metrics.RunRecord）。
//
// 为什么要在 Agent 内部数：这些量（步数、重试、重复调用、被拒次数）
// 只有循环自己知道，事后从日志里 grep 既慢又会漏（日志是给人看的，
// 不是给统计看的）。这里的字段全部是**计数**，不记内容，
// 所以随手加一处 ++ 也不会带出隐私或体积问题。
//
// 并发：只在 Run 的 goroutine 内写（runOneToolCall 由同一 goroutine 串行调用），
// 不需要锁。Run 出口由 defer 读一次。
type runStats struct {
	steps            int
	llmCalls         int
	llmRetries       int
	parseFailures    int
	toolCalls        int
	repeatedToolCall int
	guardReminders   int
	guardTerminated  bool
	permissionDenies int
	promptTokens     int
	completionTok    int
	truncated        bool
	maxStepsExceeded bool

	// lastToolKey 上一次工具调用的规范化 key（工具+规范化参数），
	// 用于统计「同动作重复率」——RepeatGuard 关心连续重复并会打断，
	// 这里只统计（即使守卫没触发，重复也在指标里留痕）。
	lastToolKey string

	start time.Time
}

// OnStep 记一次循环步（每轮 for 一次；包含工具步与纯 LLM 步）。
func (s *runStats) OnStep() {
	if s != nil {
		s.steps++
	}
}

// OnLLMCall 记一次 LLM 调用（含失败的尝试）。
func (s *runStats) OnLLMCall() {
	if s != nil {
		s.llmCalls++
	}
}

// OnLLMRetry 记一次 LLM 层重试。
func (s *runStats) OnLLMRetry() {
	if s != nil {
		s.llmRetries++
	}
}

// OnParseFailure 记一次模型输出解析失败。
func (s *runStats) OnParseFailure() {
	if s != nil {
		s.parseFailures++
	}
}

// OnUsage 累计 token 用量。
func (s *runStats) OnUsage(u *Usage) {
	if s == nil || u == nil {
		return
	}
	s.promptTokens += u.PromptTokens
	s.completionTok += u.CompletionTokens
}

// OnToolCall 记一次工具调用；与上一次同工具同规范化参数则计入「重复」。
func (s *runStats) OnToolCall(tool, args string) {
	if s == nil {
		return
	}
	s.toolCalls++
	key := tool + "|" + CanonicalizeArgs(args)
	if key == s.lastToolKey {
		s.repeatedToolCall++
	}
	s.lastToolKey = key
}

// OnGuardReminder 记一次循环守卫提醒。
func (s *runStats) OnGuardReminder() {
	if s != nil {
		s.guardReminders++
	}
}

// OnGuardTerminated 记一次「因重复调用被守卫终止」。
func (s *runStats) OnGuardTerminated() {
	if s != nil {
		s.guardTerminated = true
	}
}

// OnPermissionDeny 记一次权限门禁拒绝。
func (s *runStats) OnPermissionDeny() {
	if s != nil {
		s.permissionDenies++
	}
}

// OnTruncated 记一次 max_tokens 截断。
func (s *runStats) OnTruncated() {
	if s != nil {
		s.truncated = true
	}
}

// OnMaxStepsExceeded 记一次步数耗尽。
func (s *runStats) OnMaxStepsExceeded() {
	if s != nil {
		s.maxStepsExceeded = true
	}
}

// record 汇总成一条可落盘记录。
// 步数取 OnStep 计数（循环自己数的），不依赖调用方传参——
// 调用方那个 step 变量在「步数耗尽」「abort」等分支上取值口径不一致。
func (s *runStats) record(err error, session, model, source string) metrics.RunRecord {
	rec := metrics.RunRecord{
		Time:              time.Now().UTC(),
		Session:           session,
		Model:             model,
		Steps:             s.steps,
		LLMCalls:          s.llmCalls,
		LLMRetries:        s.llmRetries,
		ParseFailures:     s.parseFailures,
		ToolCalls:         s.toolCalls,
		RepeatedToolCalls: s.repeatedToolCall,
		GuardReminders:    s.guardReminders,
		GuardTerminated:   s.guardTerminated,
		PermissionDenies:  s.permissionDenies,
		PromptTokens:      s.promptTokens,
		CompletionTokens:  s.completionTok,
		Truncated:         s.truncated,
		MaxStepsExceeded:  s.maxStepsExceeded,
		OK:                err == nil,
		Source:            source,
	}
	if !s.start.IsZero() {
		rec.Duration = int(time.Since(s.start).Milliseconds())
	}
	if err != nil {
		rec.ErrKind = classifyRunError(err)
	}
	return rec
}

// classifyRunError 把 Run 的错误归成短类别（不记全文：可能是超长堆栈/含密钥）。
func classifyRunError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "aborted by user"):
		return "aborted"
	case strings.Contains(msg, "loop guard terminated"):
		return "loop_guard"
	case strings.Contains(msg, "已用满") && strings.Contains(msg, "步"):
		return "max_steps"
	case strings.Contains(msg, "llm chat"):
		return "llm_error"
	case strings.Contains(msg, "context deadline exceeded"), strings.Contains(msg, "timeout"):
		return "timeout"
	case strings.Contains(msg, "panicked"):
		return "panic"
	default:
		return "other"
	}
}
