package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"mizar/internal/plugins"
)

// P0-1/TDD：策略决策点 ctxJSON 必须喂饱元信息与实时指标（不再蒙眼调参）。
func TestPolicyContextRich(t *testing.T) {
	a := New(nil, plugins.NewManager("", nil))
	a.Compactor = &Compactor{ContextWindow: 128000, KeepRecentTokens: 20000}
	a.PolicyMetrics = func() (float64, int, int) { return 1.9, 2, 3 } // avg=0.95, fails=3
	pc := a.policyContext("LLMRequest", 7)
	raw := a.policyCtxJSON(pc)
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"event", "step", "context_window", "keep_recent_tokens", "recent_hit_rate", "compact_fails"} {
		if _, ok := m[k]; !ok {
			t.Errorf("ctxJSON 缺少 %s: %s", k, raw)
		}
	}
	if m["step"].(float64) != 7 || m["context_window"].(float64) != 128000 ||
		absFloat(m["recent_hit_rate"].(float64)-0.95) > 0.001 || m["compact_fails"].(float64) != 3 {
		t.Fatalf("策略上下文数值不对: %s", raw)
	}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// P0-2/TDD：max_volatile_chars 生效，策略可主动压制 volatile 注入长度。
func TestPolicyMaxVolatileChars(t *testing.T) {
	a := New(nil, plugins.NewManager("", nil))
	a.Policy = &testPolicyDecider{d: &PolicyDecision{
		VolatileExtra:    strings.Repeat("A", 50),
		MaxVolatileChars: 10,
	}}
	got := a.VolatilePrompt()
	if !strings.Contains(got, strings.Repeat("A", 10)) || strings.Contains(got, strings.Repeat("A", 11)) {
		t.Fatalf("max_volatile_chars 未生效: %q", got)
	}
}

type testPolicyDecider struct{ d *PolicyDecision }

func (p *testPolicyDecider) Decide(fn, ctx string) (*PolicyDecision, bool) { return p.d, true }

// P0-3/TDD：摘要复述重合度可从失败文案提取到遥测。
func TestCompactFailureEchoRatio(t *testing.T) {
	got := CompactFailureEchoRatio("压缩后未变小（100 → 120 tokens）：摘要疑似复述原文（重合度 85%），放弃本次压缩", nil)
	if absFloat(got-0.85) > 0.001 {
		t.Fatalf("重合度提取不对: %v", got)
	}
	if CompactFailureEchoRatio("压缩后未变小（100 → 120 tokens）", nil) != 0 {
		t.Fatal("无重合度文案应返回 0")
	}
}
