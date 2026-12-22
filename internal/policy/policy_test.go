package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManager_LoadAndDecide(t *testing.T) {
	dir := t.TempDir()
	src := `// @version 1.0.0
export function policy_llm_request(ctx: string): string {
  const o = JSON.parse(ctx);
  return JSON.stringify({ volatile_extra: "policy@" + o.event + ":" + String(count_tokens("中文abc")) });
}
`
	if err := os.WriteFile(filepath.Join(dir, "context.ts"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	loaded, failed := m.Reload()
	if len(loaded) != 1 || len(failed) != 0 || loaded[0] != "context" {
		t.Fatalf("reload 结果不对: loaded=%v failed=%v", loaded, failed)
	}
	if !m.Has("policy_llm_request") {
		t.Fatal("应检测到策略导出")
	}
	d, ok := m.Decide("policy_llm_request", `{"event":"LLMRequest"}`)
	if !ok || d == nil {
		t.Fatal("策略未返回决策")
	}
	// 中文 2 + abc 3 -> 3 -> 2+1=3
	if !strings.Contains(d.VolatileExtra, "policy@LLMRequest:3") {
		t.Errorf("决策内容不对: %+v", d)
	}
}

func TestManager_InvalidStrategyFallsBackAndKeepsPrevious(t *testing.T) {
	dir := t.TempDir()
	good := `export function policy_llm_request(ctx: string): string { return JSON.stringify({volatile_extra:"GOOD"}); }`
	bad := `export function policy_llm_request(ctx: string): string { syntax error !!! }`
	p := filepath.Join(dir, "context.ts")
	if err := os.WriteFile(p, []byte(good), 0644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	m.Reload()
	if d, ok := m.Decide("policy_llm_request", `{}`); !ok || d.VolatileExtra != "GOOD" {
		t.Fatalf("初始策略不对: %+v ok=%v", d, ok)
	}
	// 写入坏策略并推进 mtime
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(p, []byte(bad), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, failed := m.Reload()
	if len(loaded) != 0 || len(failed) != 1 {
		t.Fatalf("坏策略应报编译失败: loaded=%v failed=%v", loaded, failed)
	}
	// 上一版仍生效
	if d, ok := m.Decide("policy_llm_request", `{}`); !ok || d.VolatileExtra != "GOOD" {
		t.Fatalf("失败热重载应保留上一版: %+v ok=%v", d, ok)
	}
}

func TestManager_NoStrategyZeroChange(t *testing.T) {
	m := New(t.TempDir())
	if d, ok := m.Decide("policy_llm_request", `{}`); ok || d != nil {
		t.Fatalf("无策略时应返回 nil,false，实际 %+v %v", d, ok)
	}
	if m.Has("policy_llm_request") {
		t.Fatal("无策略时 Has 应为 false")
	}
}

func TestManager_ClampAndMalformedDecision(t *testing.T) {
	dir := t.TempDir()
	src := `export function policy_compaction_before(ctx: string): string {
  return JSON.stringify({keep_recent_tokens: 10});
}
export function policy_tool_decision(ctx: string): string {
  return "not-json";
}`
	if err := os.WriteFile(filepath.Join(dir, "guard.ts"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	m.Reload()
	d, ok := m.Decide("policy_compaction_before", `{}`)
	if !ok || d.KeepRecentTokens < minKeepRecentTokens {
		t.Fatalf("keep_recent_tokens 应被 clamp 到下限 %d，实际 %+v", minKeepRecentTokens, d)
	}
	if _, ok := m.Decide("policy_tool_decision", `{}`); ok {
		t.Fatal("非 JSON 决策应被忽略")
	}
}

func TestManager_DecisionSchema(t *testing.T) {
	// 钉住决策 JSON 字段，防止策略层与 Go 侧漂移。
	var d Decision
	if err := json.Unmarshal([]byte(`{"volatile_extra":"x","keep_recent_tokens":5000,"decision":"deny","reason":"r"}`), &d); err != nil {
		t.Fatal(err)
	}
	if d.VolatileExtra != "x" || d.KeepRecentTokens != 5000 || d.Decision != "deny" || d.Reason != "r" {
		t.Fatalf("决策字段解析不对: %+v", d)
	}
}
