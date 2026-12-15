package agent

import (
	"strings"
	"testing"
)

// TestSystemPromptAdmissionFrozenPrefix system 提示「准入」核心不变式：
// 首准入后 messages[0] 冻结；某段变化（/reload 后 AGENTS.md / 用户指令被改）
// 只生成「系统提示更新」走 volatile 后缀，不重写 messages[0]。
func TestSystemPromptAdmissionFrozenPrefix(t *testing.T) {
	a := newPromptTestAgent(t)
	a.System = "原始指令"
	before := a.SystemPrompt()

	a.System = "新的指令内容"
	a.ReloadTools()
	if got := a.SystemPrompt(); got != before {
		t.Fatalf("段变化后 system 必须逐字节不变（冻结，避免整条历史前缀作废）\nbefore %.200q\nafter  %.200q", before, got)
	}
	vol := a.VolatilePrompt()
	if !strings.Contains(vol, "新的指令内容") {
		t.Errorf("变化段应出现在 volatile 的「系统提示更新」里:\n%s", vol)
	}
	if !strings.Contains(vol, "系统提示更新") {
		t.Errorf("应带「系统提示更新」标题:\n%s", vol)
	}
}

// 无变化时 ReloadTools 不该产出更新文本（否则 volatile 每轮无谓变大）。
func TestSystemPromptAdmissionNoChangeNoUpdate(t *testing.T) {
	a := newPromptTestAgent(t)
	_ = a.SystemPrompt()
	a.ReloadTools()
	if u := a.SystemUpdatePrompt(); u != "" {
		t.Fatalf("无变化不应产生更新: %q", u)
	}
}

// 段消失（SOUL.md 被清空）也要告知模型作废，而不是默默沿用旧内容。
func TestSystemPromptAdmissionRetiredSection(t *testing.T) {
	a := newPromptTestAgent(t)
	a.Soul = "我是 SOUL"
	_ = a.SystemPrompt()
	a.Soul = ""
	a.ReloadTools()
	u := a.SystemUpdatePrompt()
	if !strings.Contains(u, "不再适用") {
		t.Fatalf("消失的段应提示作废: %q", u)
	}
}

// 冻结后再次改回原内容 → 更新文本清空（模型看到的就是冻结的那份）。
func TestSystemPromptAdmissionRevertsCleanly(t *testing.T) {
	a := newPromptTestAgent(t)
	a.System = "原始指令"
	_ = a.SystemPrompt()
	a.System = "临时指令"
	a.ReloadTools()
	if !strings.Contains(a.SystemUpdatePrompt(), "临时指令") {
		t.Fatal("应生成更新")
	}
	a.System = "原始指令"
	a.ReloadTools()
	if u := a.SystemUpdatePrompt(); u != "" {
		t.Fatalf("改回原内容后不应再有更新: %q", u)
	}
}
