package agent

import (
	"strings"
	"testing"
)

// 缓存亲和硬约束：system 在会话内冻结，任何改写都会被守卫抓到。
func TestCacheAffinitySystemFrozen(t *testing.T) {
	a := &Agent{cacheStats: &CacheStats{}}
	first := a.SystemPrompt()
	if first == "" {
		t.Fatal("system 不应为空")
	}
	// 模拟 /reload 修改了 AGENTS.md：system 不得被重写
	a.System = "新注入的用户指令"
	if got := a.SystemPrompt(); got != first {
		t.Fatal("system 前缀在会话内被改写")
	}
	if len(a.CacheAffinityViolations()) != 0 {
		t.Fatalf("正常 /reload 不应算违规: %v", a.CacheAffinityViolations())
	}
	// 直接绕过冻结改 messages[0] 的模拟：守卫必须抓到
	a.affinityGuard().checkSystem(first + "EXTRA")
	if vs := a.CacheAffinityViolations(); len(vs) != 1 || !strings.Contains(vs[0].Reason, "system") {
		t.Fatalf("应记录 system 前缀违规: %v", vs)
	}
}

// volatile 超预算时截断并记违规（不影响 system）。
func TestCacheAffinityVolatileBudget(t *testing.T) {
	t.Setenv("MIZAR_VOLATILE_MAX_CHARS", "40")
	a := &Agent{cacheStats: &CacheStats{}}
	sys := a.SystemPrompt()
	a.affinityGuard().freezeSystem(sys)
	got := a.affinityGuard().checkVolatile(strings.Repeat("x", 100), VolatileBudget())
	if len([]rune(got)) != 40 {
		t.Fatalf("volatile 应截断到 40 字符，got %d", len([]rune(got)))
	}
	if a.SystemPrompt() != sys {
		t.Fatal("volatile 截断不应影响 system")
	}
	if vs := a.CacheAffinityViolations(); len(vs) != 1 || !strings.Contains(vs[0].Reason, "预算") {
		t.Fatalf("应记录预算违规: %v", vs)
	}
}

// volatile 出现秒级实时时间必须告警（会炸前缀缓存）。
func TestCacheAffinityRejectsRealtimeInVolatile(t *testing.T) {
	a := &Agent{cacheStats: &CacheStats{}}
	a.affinityGuard().freezeSystem(a.SystemPrompt())
	a.affinityGuard().checkVolatile("【当前实时时间】2026-12-23 12:34:56", VolatileBudget())
	if vs := a.CacheAffinityViolations(); len(vs) != 1 || !strings.Contains(vs[0].Reason, "实时时间") {
		t.Fatalf("应记录实时时间违规: %v", vs)
	}
}

// 严格模式下违规直接 panic（测试/CI 用）。
func TestCacheAffinityStrictPanics(t *testing.T) {
	t.Setenv("MIZAR_CACHE_AFFINITY_STRICT", "1")
	a := &Agent{cacheStats: &CacheStats{}}
	a.SystemPrompt()
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("严格模式应 panic")
		}
	}()
	a.affinityGuard().checkSystem("tampered")
}

// 缓存未命中归因应包含缓存亲和违规原因。
func TestNotePerturbationIncludesAffinityViolation(t *testing.T) {
	a := &Agent{cacheStats: &CacheStats{}}
	a.SystemPrompt()
	a.affinityGuard().checkSystem("tampered")
	a.NotePerturbation("上下文压缩改写了历史")
	got := a.RecentPerturbation()
	if !strings.Contains(got, "缓存亲和违规") {
		t.Fatalf("归因应包含缓存亲和违规: %q", got)
	}
}
