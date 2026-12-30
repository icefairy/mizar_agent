package agent

import "testing"

// Clone 必须继承进程级只读回调/决策器（SkillRelevant / Policy / PolicyTelemetry / PolicyMetrics）。
// 2026-12-30 审计：这四项此前漏拷 → WebUI 每会话克隆里「按任务相关性注入技能」永不触发
// （技能在 WebUI 没体现的根因），TS 策略层与策略遥测也不生效。
func TestCloneInheritsProcessLevelHooks(t *testing.T) {
	a := New(&scriptLLM{}, testManager(t))
	a.SkillRelevant = func(task string) string { return "REL:" + task }
	a.Policy = fakePolicy{}
	a.PolicyTelemetry = func(TelemetryEvent) {}
	a.PolicyMetrics = func() (float64, int, int) { return 0, 0, 0 }
	c := a.Clone()
	if c.SkillRelevant == nil {
		t.Error("Clone 丢了 SkillRelevant（WebUI 会话不会按任务注入相关技能）")
	} else if c.SkillRelevant("x") != "REL:x" {
		t.Error("Clone 的 SkillRelevant 不是同一个回调")
	}
	if c.Policy == nil {
		t.Error("Clone 丢了 Policy（TS 策略层在 WebUI 会话不生效）")
	}
	if c.PolicyTelemetry == nil {
		t.Error("Clone 丢了 PolicyTelemetry")
	}
	if c.PolicyMetrics == nil {
		t.Error("Clone 丢了 PolicyMetrics")
	}
}

type fakePolicy struct{}

func (fakePolicy) Decide(name, ctx string) (*PolicyDecision, bool) { return nil, false }

// 技能/记忆提示段是共享盒子：母体改一次，已存在的克隆立刻读到新值。
func TestCloneSharesSkillsAndMemoryPrompt(t *testing.T) {
	a := New(&scriptLLM{}, testManager(t))
	a.EnableSharedPrompts()
	c := a.Clone()

	a.SetSkillsPrompt("## 可用技能\n- [技能:new] 新增的")
	if got := c.skillsPromptText(); got == "" || got[:2] != "##" {
		t.Errorf("克隆应看到母体最新的技能提示段，got %q", got)
	}
	a.SetMemoryPrompt("新记住的事实")
	if got := c.memoryPromptText(); got != "新记住的事实" {
		t.Errorf("克隆应看到母体最新的记忆提示段，got %q", got)
	}
}
