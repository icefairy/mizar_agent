package agent

import (
	"strings"
	"testing"
	"time"

	"mizar/internal/plugins"
)

type deDecider struct {
	byFn map[string]*PolicyDecision
}

func (d *deDecider) Decide(fn, ctx string) (*PolicyDecision, bool) {
	v, ok := d.byFn[fn]
	return v, ok
}

// P1-1/TDD：PreDelegation 策略提示进入 volatile 层。
func TestPreDelegationHintInVolatile(t *testing.T) {
	a := New(nil, plugins.NewManager("", nil))
	a.Policy = &deDecider{byFn: map[string]*PolicyDecision{
		"policy_pre_delegation": {DelegationHint: "POLICY_DELEGATION_HINT: 保持独立视角"},
	}}
	if got := a.VolatilePrompt(); !strings.Contains(got, "POLICY_DELEGATION_HINT") {
		t.Fatalf("委派提示未进入 volatile: %q", got)
	}
}

// P1-1/TDD：策略对子代理步数/超时「只收紧不放大」。
func TestSubagentPolicyLimitsOnlyTighten(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	sm.SetPolicyLimits(func() (int, int) { return 3, 7 })
	hs, _ := sm.LaunchBatch([]SubagentLaunchRequest{
		{Goal: "收紧测试", MaxSteps: 50, TimeoutSecs: 300},
	}, 1)
	waitState(sm, hs[0].ID, 2*time.Second)
	got, _ := sm.Get(hs[0].ID)
	if got.Request.MaxSteps != 3 || got.Request.TimeoutSecs != 7 {
		t.Fatalf("策略收紧未生效: steps=%d timeout=%d", got.Request.MaxSteps, got.Request.TimeoutSecs)
	}
	// 策略试图放宽：不放大
	sm.SetPolicyLimits(func() (int, int) { return 100, 999 })
	hs2, _ := sm.Launch(SubagentLaunchRequest{Goal: "不放大", MaxSteps: 10, TimeoutSecs: 30})
	waitState(sm, hs2.ID, 2*time.Second)
	got2, _ := sm.Get(hs2.ID)
	if got2.Request.MaxSteps != 10 || got2.Request.TimeoutSecs != 30 {
		t.Fatalf("策略不应放宽预算: steps=%d timeout=%d", got2.Request.MaxSteps, got2.Request.TimeoutSecs)
	}
}
