package agent

import (
	"strings"
	"testing"
	"time"
)

// B1 TDD：批量任务应注入「独立视角」契约，防止多样性崩溃（arXiv:2604.18005）。
func TestSubagent_BatchIndependentViewContract(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`, `{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	hs, _ := sm.LaunchBatch([]SubagentLaunchRequest{
		{Goal: "调研方案 A"},
		{Goal: "调研方案 B"},
	}, 1)
	for _, h := range hs {
		waitState(sm, h.ID, 3*time.Second)
	}
	if len(llm.gotMsgs) < 2 {
		t.Fatal("应有 2 次 LLM 调用")
	}
	found := 0
	for _, snap := range llm.gotMsgs {
		for _, m := range snap {
			if strings.Contains(m.Content, "独立视角") && strings.Contains(m.Content, "不要从众") {
				found++
			}
		}
	}
	if found != len(hs) {
		t.Errorf("每个批量子任务都应注入独立视角契约，实际 %d/%d", found, len(hs))
	}
}

// 单任务（非批量）不需要强塞独立视角契约。
func TestSubagent_SingleTaskNoCrowdClause(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "单任务"})
	waitState(sm, h.ID, 2*time.Second)
	for _, snap := range llm.gotMsgs {
		for _, m := range snap {
			if strings.Contains(m.Content, "不要从众") {
				t.Error("非批量单任务不应注入独立视角契约")
			}
		}
	}
}

// DelegationGuide 应包含防多样性崩溃的指引。
func TestDelegationGuide_AntiDiversityCollapse(t *testing.T) {
	g := DelegationGuide()
	for _, want := range []string{"独立视角", "多样性", "不从众", "扁平"} {
		if !strings.Contains(g, want) {
			t.Errorf("DelegationGuide 缺少防多样性崩溃关键词 %q", want)
		}
	}
}
