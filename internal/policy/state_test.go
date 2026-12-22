package policy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPolicyStateGetSetAndIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewPolicyState(path)
	if s.Get("k") != "" {
		t.Fatal("初始应为空")
	}
	if !s.Set("k", "v") || s.Get("k") != "v" {
		t.Fatal("Set/Get 不对")
	}
	// 空值删除
	if !s.Set("k", "") || s.Get("k") != "" {
		t.Fatal("空值应删除键")
	}
	// 超限拒绝
	if s.Set("k", string(make([]byte, 5000))) {
		t.Fatal("超长值应拒绝")
	}
	// 文件损坏容错
	_ = os.WriteFile(path, []byte("not json"), 0644)
	if s.Get("anything") != "" {
		t.Fatal("损坏文件应降级为空状态")
	}
}

func TestPolicyStateHostFuncsAcrossReload(t *testing.T) {
	// 用独立 state 文件（不污染用户目录），验证策略热重载后仍能读到之前写入的状态。
	stateFile := filepath.Join(t.TempDir(), "state.json")
	oldPath := policyStatePathOverride
	policyStatePathOverride = stateFile
	defer func() { policyStatePathOverride = oldPath }()
	dir := t.TempDir()
	src := `export function policy_llm_request(ctx: string): string {
  let n = Number(policy_state_get("counter") || "0") + 1;
  policy_state_set("counter", String(n));
  return JSON.stringify({ volatile_extra: "n=" + String(n) });
}`
	if err := os.WriteFile(filepath.Join(dir, "counter.ts"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	m.Reload()
	d1, ok := m.Decide("policy_llm_request", `{}`)
	if !ok || d1.VolatileExtra != "n=1" {
		t.Fatalf("第一次不对: %+v", d1)
	}
	// 模拟热重载（新 Manager 实例）= 进程重启/策略替换
	m2 := New(dir)
	m2.Reload()
	d2, ok := m2.Decide("policy_llm_request", `{}`)
	if !ok || d2.VolatileExtra != "n=2" {
		t.Fatalf("热重载后跨轮状态丢失: %+v", d2)
	}
}
