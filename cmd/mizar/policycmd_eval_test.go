package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/policy"
)

func TestPolicyCommandEvalAndPromote(t *testing.T) {
	dir := t.TempDir()
	tel := policy.NewTelemetry(filepath.Join(dir, "telemetry.jsonl"))
	// 写入稳定的基线遥测
	for i := 0; i < 4; i++ {
		tel.Emit(policy.TelemetryEvent{Event: "llm_usage", Step: i, PromptTokens: 10000, CachedTokens: 9500, HitRate: 0.95})
	}
	pm := policy.New(filepath.Join(dir, "policies"))
	cmd := newPolicyCommand(pm, tel)

	good := filepath.Join(dir, "good.ts")
	src := `export function policy_llm_request(ctx: string): string { return JSON.stringify({volatile_extra:"STABLE"}); }`
	_ = os.WriteFile(good, []byte(src), 0644)

	// eval 通过但不生效
	out, err := cmd.Run("eval " + good)
	if err != nil || !strings.Contains(out, "通过影子评估") || !strings.Contains(out, "可用 /policy promote") {
		t.Fatalf("eval 应通过且不生效: %q err=%v", out, err)
	}
	if len(pm.Names()) != 0 {
		t.Fatal("eval 不应启用策略")
	}

	// promote 达标才写入
	out, err = cmd.Run("promote " + good + " context")
	if err != nil || !strings.Contains(out, "已 promote") {
		t.Fatalf("promote 不对: %q err=%v", out, err)
	}
	if len(pm.Names()) != 1 || pm.Names()[0] != "context" {
		t.Fatalf("promote 后策略未生效: %v", pm.Names())
	}

	// 坏候选（抖动）应被 eval 与 promote 双重拒绝
	bad := filepath.Join(dir, "bad.ts")
	_ = os.WriteFile(bad, []byte(`export function policy_llm_request(ctx: string): string {
  const o = JSON.parse(ctx);
  return JSON.stringify({ volatile_extra: "x".repeat(10 + o.step * 300) });
}`), 0644)
	out, err = cmd.Run("eval " + bad)
	if err != nil || !strings.Contains(out, "未通过") {
		t.Fatalf("坏候选 eval 应拒绝: %q err=%v", out, err)
	}
	out, err = cmd.Run("promote " + bad + " context")
	if err != nil || !strings.Contains(out, "拒绝 promote") {
		t.Fatalf("坏候选 promote 应拒绝: %q err=%v", out, err)
	}
	// 原策略未被覆盖
	if d, ok := pm.Decide("policy_llm_request", `{}`); !ok || d.VolatileExtra != "STABLE" {
		t.Fatalf("被拒绝的 promote 不应覆盖生效策略: %+v", d)
	}
}
