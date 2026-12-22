package assets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReleasePolicyTemplates 内置策略模板应能释放到用户目录，且用户改动不被覆盖。
func TestReleasePolicyTemplates(t *testing.T) {
	dir := t.TempDir()
	res := ReleaseTree("policies", dir, false)
	if len(res.Written) != 3 || len(res.Errors) != 0 {
		t.Fatalf("应释放 3 个策略模板: written=%v errors=%v", res.Written, res.Errors)
	}
	p := filepath.Join(dir, "context_policy.ts")
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "policy_llm_request") {
		t.Fatal("模板缺少 policy_llm_request 导出")
	}
	// 用户改写后重释不应覆盖
	custom := "export function policy_llm_request(ctx: string): string { return '{}'; }\n"
	_ = os.WriteFile(p, []byte(custom), 0644)
	res2 := ReleaseTree("policies", dir, false)
	if len(res2.Updated) != 0 || len(res2.Skipped) != 1 {
		t.Fatalf("用户改动的策略不应被重置: %+v", res2)
	}
	got, _ := os.ReadFile(p)
	if string(got) != custom {
		t.Fatal("用户策略被覆盖")
	}
}
