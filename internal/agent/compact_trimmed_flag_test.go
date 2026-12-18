package agent

import (
	"errors"
	"strings"
	"testing"
)

// alwaysOverflowLLM 每步都触发工具调用，让单轮 Run 跑很多步。
type alwaysOverflowLLM struct{ calls int }

func (m *alwaysOverflowLLM) Chat([]Message) (string, error) {
	m.calls++
	return `{"action":"tool","tool":"calc","args":"1+1"}`, nil
}

// 回归（用户日志 2026-12-18）：WebUI 长会话在同一 Run 内每个 step 都触发
// ShouldCompact → CompactSegment。压缩成功回写 Initial 后必须标记
// historyTrimmed，否则 WebUI 下一条消息又从落盘原史重建请求，每个 step 都
// 对同一份未压缩历史反复白烧摘要调用（日志里连串 compact_fail 且前后估算
// 完全相同就是这个症状）。
func TestRunCompactionMarksHistoryTrimmed(t *testing.T) {
	a, _, _ := newTestAgent()
	a.LLM = &alwaysOverflowLLM{}
	a.MaxSteps = 1

	summarizeCalls := 0
	a.Compactor = DefaultCompactor(func(msgs []Message) (string, error) {
		summarizeCalls++
		return "## Goal\n压缩摘要", nil
	})
	a.Compactor.ContextWindow = 6000
	a.Compactor.ReserveTokens = 300
	a.Compactor.KeepRecentTokens = 200

	// 历史必须大到「压一次仍超阈值」，迫使后续每个 step 再次触发压缩判定。
	for i := 0; i < 20; i++ {
		a.Initial = append(a.Initial,
			Message{Role: RoleUser, Content: strings.Repeat("用户问题", 50)},
			Message{Role: RoleAssistant, Content: strings.Repeat("回答内容", 50)},
		)
	}
	if _, err := a.Run("继续"); err != nil && !errors.Is(err, ErrMaxSteps) {
		t.Fatalf("run: %v", err)
	}
	if summarizeCalls == 0 {
		t.Fatal("前置条件不满足：本轮未触发过压缩")
	}
	if !a.HistoryTrimmed() {
		t.Fatal("循环内压缩回写了 Initial 却没标记 historyTrimmed —— " +
			"WebUI 不会落盘压缩成果，下一轮每条消息反复压缩失败白烧 LLM 调用")
	}
}