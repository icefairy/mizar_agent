package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/policy"
)

func TestPolicyCommandListReloadRollback(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "context.ts")
	src := `// @version 1.0.0
export function policy_llm_request(ctx: string): string { return JSON.stringify({volatile_extra:"V1"}); }`
	if err := os.WriteFile(p, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	pm := policy.New(dir)
	pm.Reload()
	tel := policy.NewTelemetry(filepath.Join(dir, "telemetry.jsonl"))
	cmd := newPolicyCommand(pm, tel)

	// 1) 查看
	out, err := cmd.Run("")
	if err != nil || !strings.Contains(out, "context.ts") || !strings.Contains(out, "1.0.0") ||
		!strings.Contains(out, "policy_llm_request") {
		t.Fatalf("查看不对: out=%q err=%v", out, err)
	}

	// 2) path
	out, err = cmd.Run("path")
	if err != nil || strings.TrimSpace(out) != dir {
		t.Fatalf("path 不对: %q %v", out, err)
	}

	// 3) 改策略 + reload
	v2 := `// @version 2.0.0
export function policy_llm_request(ctx: string): string { return JSON.stringify({volatile_extra:"V2"}); }`
	if err := os.WriteFile(p, []byte(v2), 0644); err != nil {
		t.Fatal(err)
	}
	out, err = cmd.Run("reload")
	if err != nil || !strings.Contains(out, "context") {
		t.Fatalf("reload 不对: %q %v", out, err)
	}
	if d, ok := pm.Decide("policy_llm_request", `{}`); !ok || d.VolatileExtra != "V2" {
		t.Fatalf("reload 后决策不对: %+v", d)
	}

	// 4) rollback：写 .bak 为 V1，回滚后应恢复 V1
	if err := os.WriteFile(p+".bak", []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	out, err = cmd.Run("rollback context")
	if err != nil || !strings.Contains(out, "已回滚") {
		t.Fatalf("rollback 不对: %q %v", out, err)
	}
	if d, ok := pm.Decide("policy_llm_request", `{}`); !ok || d.VolatileExtra != "V1" {
		t.Fatalf("rollback 后决策不对: %+v", d)
	}
}

func TestPolicyCommandBadArgs(t *testing.T) {
	cmd := newPolicyCommand(policy.New(t.TempDir()), policy.NewTelemetry(filepath.Join(t.TempDir(), "telemetry.jsonl")))
	if _, err := cmd.Run("rollback ../escape"); err == nil {
		t.Fatal("路径穿越应拒绝")
	}
	if _, err := cmd.Run("unknown"); err == nil {
		t.Fatal("未知子命令应报错")
	}
}
