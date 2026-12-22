package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/plugins"
)

// 编译期断言：Manager 满足 agent.PolicyDecider（避免两包接口漂移）。
var _ agent.PolicyDecider = (*Manager)(nil)

// 端到端（P1）：策略层接入 Agent.VolatilePrompt()，验证改策略 → 热重载 → 注入变化。
func TestAgentVolatilePromptFromPolicy(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "context.ts")
	write := func(extra string) {
		src := `export function policy_llm_request(ctx: string): string {
  return JSON.stringify({ volatile_extra: "` + extra + `" });
}`
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("POLICY_V1")
	pm := New(dir)
	if _, errs := pm.Reload(); len(errs) != 0 {
		t.Fatalf("reload: %v", errs)
	}
	a := agent.New(nil, plugins.NewManager("", nil))
	a.Policy = pm
	if got := a.VolatilePrompt(); !strings.Contains(got, "POLICY_V1") {
		t.Fatalf("策略 V1 未注入 volatile: %q", got)
	}
	// 热重载为新策略
	write("POLICY_V2")
	if _, errs := pm.Reload(); len(errs) != 0 {
		t.Fatalf("reload v2: %v", errs)
	}
	if got := a.VolatilePrompt(); !strings.Contains(got, "POLICY_V2") || strings.Contains(got, "POLICY_V1") {
		t.Fatalf("热重载未切换策略: %q", got)
	}
	// 无策略时零变化
	a.Policy = nil
	if got := a.VolatilePrompt(); strings.Contains(got, "POLICY_V2") {
		t.Fatalf("无策略时不应注入: %q", got)
	}
}
