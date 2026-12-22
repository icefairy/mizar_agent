package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shadowEvents() []TelemetryEvent {
	return []TelemetryEvent{
		{Event: "llm_usage", Step: 0, PromptTokens: 10000, CachedTokens: 9500, HitRate: 0.95, VolatileExtraLen: 0},
		{Event: "llm_usage", Step: 1, PromptTokens: 12000, CachedTokens: 11400, HitRate: 0.95, VolatileExtraLen: 0},
		{Event: "llm_usage", Step: 2, PromptTokens: 14000, CachedTokens: 13300, HitRate: 0.95, VolatileExtraLen: 0},
		{Event: "llm_usage", Step: 3, PromptTokens: 16000, CachedTokens: 15200, HitRate: 0.95, VolatileExtraLen: 0},
	}
}

func TestEvaluateShadow_PassAndPromoteCandidate(t *testing.T) {
	evs := shadowEvents()
	// 稳定注入固定短文本：前缀稳定，评估通过
	src := []byte(`export function policy_llm_request(ctx: string): string {
  return JSON.stringify({ volatile_extra: "STABLE_HINT" });
}`)
	rep, err := EvaluateShadow(nil, "candidate.ts", src, evs)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed {
		t.Fatalf("稳定短注入应通过评估: %+v", rep)
	}
	if rep.Samples != 4 || rep.BaselineHit != 0.95 {
		t.Errorf("基线指标不对: %+v", rep)
	}
	if rep.DeltaVolatile != len("STABLE_HINT")*4 {
		t.Errorf("volatile 增量不对: %d", rep.DeltaVolatile)
	}
}

func TestEvaluateShadow_RejectVolatileJitter(t *testing.T) {
	evs := shadowEvents()
	// 每步注入长度剧烈抖动：破坏前缀稳定 → 拒绝
	src := []byte(`export function policy_llm_request(ctx: string): string {
  const o = JSON.parse(ctx);
  return JSON.stringify({ volatile_extra: "x".repeat(10 + o.step * 300) });
}`)
	rep, err := EvaluateShadow(nil, "jitter.ts", src, evs)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed {
		t.Fatalf("剧烈抖动应被拒绝: %+v", rep)
	}
	if len(rep.Warnings) == 0 {
		t.Error("应给出抖动警告")
	}
}

func TestEvaluateShadow_NoSamplesAndBadSyntax(t *testing.T) {
	if _, err := EvaluateShadow(nil, "bad.ts", []byte(`export function policy_llm_request( {`), shadowEvents()); err == nil {
		t.Fatal("语法错误应报错")
	}
	rep, err := EvaluateShadow(nil, "ok.ts", []byte(`export function policy_llm_request(c:string):string { return "{}"; }`), nil)
	if err != nil || rep.Passed {
		t.Fatalf("无样本应拒绝: %+v err=%v", rep, err)
	}
}

func TestPromoteCandidateWritesFile(t *testing.T) {
	dir := t.TempDir()
	// 用候选路径位于策略目录内，promote 直接写目标文件（备份旧版）
	target := filepath.Join(dir, "context.ts")
	_ = os.WriteFile(target, []byte("OLD"), 0644)
	cand := filepath.Join(t.TempDir(), "candidate.ts")
	src := `export function policy_llm_request(ctx: string): string { return JSON.stringify({volatile_extra:"NEW"}); }`
	_ = os.WriteFile(cand, []byte(src), 0644)
	rep, err := EvaluateShadow(nil, cand, []byte(src), shadowEvents())
	if err != nil || !rep.Passed {
		t.Fatalf("候选应通过: %+v err=%v", rep, err)
	}
	if err := PromoteCandidate(cand, target); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if !strings.Contains(string(got), "NEW") {
		t.Fatalf("promote 未写入新内容: %s", got)
	}
	bak, err := os.ReadFile(target + ".bak")
	if err != nil || string(bak) != "OLD" {
		t.Fatalf("promote 应备份旧版: %q err=%v", bak, err)
	}
}
