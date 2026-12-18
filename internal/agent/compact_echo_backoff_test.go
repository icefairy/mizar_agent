package agent

import (
	"strings"
	"testing"
)

// 回归（用户日志 2026-12-18 23:59）：Windows WebUI 长会话每个 step 报
// `compact_fail err= 压缩后未变小（139219 → 139219 tokens）`，est 恒超阈值、
// 前后完全相等——摘要模型把输入「原样复述」时守卫每步必触发，每步白烧一次
// 摘要 LLM 调用。修复分两层：
//  1. summaryEchoRatio 能识别「摘要≈复述原文」，报错文案给出重合度诊断；
//  2. loop.go 循环内连续失败 compactFailBackoff 次后退避，不再每步重试。

// TestSummaryEchoRatio 正常摘要（归纳重写）重合度低；复述原文重合度高。
func TestSummaryEchoRatio(t *testing.T) {
	toSummarize := []Message{
		{Role: RoleUser, Content: "帮我修改 internal/agent/compactor.go 的压缩逻辑"},
		{Role: RoleAssistant, Content: "好的，我先读取文件，然后修改 FindCutPoint 函数并补充测试"},
	}
	// 复述：摘要几乎原样包含输入正文
	echo := "帮我修改 internal/agent/compactor.go 的压缩逻辑\n好的，我先读取文件，然后修改 FindCutPoint 函数并补充测试"
	if r := summaryEchoRatio(echo, toSummarize); r < 0.8 {
		t.Errorf("复述原文的重合度应 ≥0.8，实际 %.2f", r)
	}
	// 归纳重写：重合度应显著低
	rewritten := "## Goal\n修复压缩逻辑\n## Progress\n### Done\n- 修改了切点函数\n### In Progress\n- 补测试"
	if r := summaryEchoRatio(rewritten, toSummarize); r >= 0.5 {
		t.Errorf("归纳摘要的重合度应 <0.5，实际 %.2f", r)
	}
	// 短摘要直接 0
	if r := summaryEchoRatio("太短", toSummarize); r != 0 {
		t.Errorf("短摘要重合度应为 0，实际 %.2f", r)
	}
}

// TestCompactSegmentEchoSummaryDiagnosable 摘要复述原文触发守卫时，
// 报错必须带「复述」诊断字样（用户能据此定位上游模型/代理问题）。
func TestCompactSegmentEchoSummaryDiagnosable(t *testing.T) {
	c := DefaultCompactor(func(msgs []Message) (string, error) {
		// 模拟「摘要=输入复述」的摘要模型
		var sb strings.Builder
		for _, m := range msgs {
			sb.WriteString(m.Content)
			sb.WriteByte('\n')
		}
		return sb.String(), nil
	})
	c.ContextWindow = 128000
	c.ReserveTokens = 16384
	c.KeepRecentTokens = 19200

	msgs := []Message{{Role: RoleSystem, Content: "S"}}
	for i := 0; i < 200; i++ {
		msgs = append(msgs, Message{Role: RoleUser, Content: strings.Repeat("用", 200)})
		msgs = append(msgs, Message{Role: RoleAssistant, Content: strings.Repeat("回", 200)})
	}
	_, err := c.CompactSegment(msgs, 1, len(msgs))
	if err == nil {
		t.Fatal("摘要复述原文时守卫应拒绝压缩")
	}
	if !strings.Contains(err.Error(), "复述") {
		t.Errorf("报错应含「复述」诊断，实际: %v", err)
	}
}

// alwaysOverflowLLM 复用 compact_trimmed_flag_test.go 的定义。

// TestCompactFailBackoff 连续压缩失败达阈值后退避：摘要调用次数被压到
// 至多 compactFailBackoff+少量，而不是每个 step 一次。
func TestCompactFailBackoff(t *testing.T) {
	a, _, _ := newTestAgent()
	a.LLM = &alwaysOverflowLLM{}
	a.MaxSteps = 10
	summarizeCalls := 0
	a.Compactor = DefaultCompactor(func(msgs []Message) (string, error) {
		summarizeCalls++
		// 复述原文 → 守卫必拒绝 → compact_fail
		var sb strings.Builder
		for _, m := range msgs {
			sb.WriteString(m.Content)
		}
		return sb.String(), nil
	})
	a.Compactor.ContextWindow = 6000
	a.Compactor.ReserveTokens = 300
	a.Compactor.KeepRecentTokens = 200
	for i := 0; i < 20; i++ {
		a.Initial = append(a.Initial,
			Message{Role: RoleUser, Content: strings.Repeat("用户问题", 50)},
			Message{Role: RoleAssistant, Content: strings.Repeat("回答内容", 50)},
		)
	}
	a.Run("继续") // 错误无所谓，看调用次数
	// 修复前：10 步里 ShouldCompact 每步越线 → 每步 1 次摘要调用（含 ② 整段
	// Compact 的第二次）。修复后：compactFailStreak 达到 compactFailBackoff(3)
	// 即退避，后续 step 直接跳过压缩检查。允许 ② 路径多烧一次的余量。
	if summarizeCalls > 6 {
		t.Errorf("退避未生效：摘要调用 %d 次（应 ≤ %d 次）", summarizeCalls, 6)
	}
	if summarizeCalls == 0 {
		t.Fatal("前置条件不满足：未触发过压缩")
	}
}