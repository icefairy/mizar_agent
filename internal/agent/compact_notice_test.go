package agent

import (
	"strings"
	"testing"
)

// 回归（WebUI 用户反馈）：上下文达到压缩阈值后页面"卡住没反应"，过一段时间
// 上下文比例才直接变化——压缩开始/失败全程无可见提示（4572f87 只补了成功后
// 的提示，开始与退避两个节点缺失）。本测试验证 OnCompactStart / OnCompactBackoff
// 两个回调在循环内正确触发且退避只提示一次。
func TestCompactStartAndBackoffCallbacks(t *testing.T) {
	a, _, _ := newTestAgent()
	a.LLM = &alwaysOverflowLLM{}
	a.MaxSteps = 6
	var startCalls, backoffCalls int
	a.OnCompactStart = func(tokensBefore int) {
		if tokensBefore <= 0 {
			t.Errorf("OnCompactStart tokensBefore 应 > 0，实际 %d", tokensBefore)
		}
		startCalls++
	}
	a.OnCompactBackoff = func(fails, est int) {
		backoffCalls++
	}
	a.Compactor = DefaultCompactor(func(msgs []Message) (string, error) {
		// 复述原文 → 守卫必拒绝 → compact_fail（同 TestCompactFailBackoff）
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
	a.Run("继续")
	if startCalls == 0 {
		t.Fatal("压缩触发时 OnCompactStart 未调用")
	}
	if backoffCalls != 1 {
		t.Errorf("OnCompactBackoff 应恰好触发一次（进入退避时），实际 %d", backoffCalls)
	}
}
