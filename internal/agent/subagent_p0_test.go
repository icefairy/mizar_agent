package agent

import (
	"strings"
	"testing"
	"time"
)

// P0-2：StepsUsed 应随 OnStep 的 step N 行真实递增（此前恒 0）。
func TestSubagent_StepsUsedCounted(t *testing.T) {
	llm := &scriptedLLM{script: []string{
		`{"action":"tool","tool":"ping","args":"{}"}`,
		`{"action":"tool","tool":"ping","args":"{}"}`,
		`{"action":"reply","text":"done"}`,
	}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "步数计数"})
	if st := waitState(sm, h.ID, 3*time.Second); st != SubagentSucceeded {
		t.Fatalf("应成功，实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if got.StepsUsed != 3 {
		t.Fatalf("3 轮调用应记 3 步，实际 %d", got.StepsUsed)
	}
	shown := sm.RenderSubagentsForHuman()
	if !strings.Contains(shown, "3步") {
		t.Errorf("/subagents 应显示 3步: %s", shown)
	}
}

// P0-3：完成通知含步数，且部分产出带明确恢复提示。
func TestSubagent_NotifyStructuredWithSteps(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	notes := &safeNotes{}
	sm := newTestManager(llm, notes)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "结构化通知"})
	waitState(sm, h.ID, 2*time.Second)
	lines := notes.snapshot()
	if len(lines) != 1 || !strings.Contains(lines[0], "（1 步）") || !strings.Contains(lines[0], "ok") {
		t.Fatalf("通知应含步数与结果: %v", lines)
	}
}
