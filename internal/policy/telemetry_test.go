package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTelemetryEmitRecentSummary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "telemetry.jsonl")
	tel := NewTelemetry(p)
	tel.Emit(TelemetryEvent{Event: "llm_usage", PromptTokens: 1000, CachedTokens: 900, HitRate: 0.9})
	tel.Emit(TelemetryEvent{Event: "llm_usage", PromptTokens: 1000, CachedTokens: 500, HitRate: 0.5})
	tel.Emit(TelemetryEvent{Event: "compact", CompactFail: true, SummaryEchoRatio: 0.85})

	evs, err := tel.Recent(10)
	if err != nil || len(evs) != 3 {
		t.Fatalf("recent 不对: %d err=%v", len(evs), err)
	}
	s := ComputeSummary(evs)
	if s.Samples != 2 || s.AvgHitRate < 0.69 || s.AvgHitRate > 0.71 ||
		s.MinHitRate != 0.5 || s.CompactFails != 1 || s.AvgEchoRatio != 0.85 {
		t.Fatalf("summary 不对: %+v", s)
	}
	// limit 只取最近 N 条
	last, _ := tel.Recent(1)
	if len(last) != 1 || !last[0].CompactFail {
		t.Fatalf("limit 不对: %+v", last)
	}
}

func TestMetricsQueryHostFunc(t *testing.T) {
	// 遥测落盘到真实默认路径，策略内 metrics_query 应能读到聚合指标。
	tel := NewTelemetry("")
	tel.Emit(TelemetryEvent{Event: "llm_usage", PromptTokens: 1000, CachedTokens: 950, HitRate: 0.95})
	dir := t.TempDir()
	src := `export function policy_llm_request(ctx: string): string {
  const m = JSON.parse(metrics_query(50));
  return JSON.stringify({ volatile_extra: "hit=" + String(m.avg_hit_rate) });
}`
	if err := os.WriteFile(filepath.Join(dir, "m.ts"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	m.Reload()
	d, ok := m.Decide("policy_llm_request", `{}`)
	if !ok || !strings.HasPrefix(d.VolatileExtra, "hit=0.95") {
		t.Fatalf("metrics_query 结果不对: %+v ok=%v", d, ok)
	}
}
