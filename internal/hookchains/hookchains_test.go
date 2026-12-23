package hookchains

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/hookbus"
)

func validConfig() Config {
	return Config{
		Version:              1,
		Enabled:              true,
		MaxChainDepth:        2,
		DefaultCooldownMs:    60000,
		DefaultDedupWindowMs: 60000,
		Rules: []Rule{{
			ID:      "tool-fail-hint",
			Enabled: true,
			Trigger: Trigger{Event: "ToolResult", Outcome: "failed"},
			Condition: Condition{
				ToolNames:     []string{"bash"},
				ErrorIncludes: []string{"timeout"},
			},
			Actions: []Action{{
				Type:           "volatile.append",
				PromptTemplate: "检测到 ${TOOL} 超时：${ERROR}",
			}},
		}},
	}
}

// 默认关闭：没有 MIZAR_ENABLE_HOOK_CHAINS=1 时即便配置 enabled 也不生效。
func TestDisabledByDefault(t *testing.T) {
	t.Setenv(EnvEnable, "")
	e := New(validConfig())
	if e.Enabled() {
		t.Fatal("默认应关闭")
	}
	ds := e.Evaluate("ToolResult", "failed", `{"tool":"bash","error":"timeout"}`, time.Now())
	if len(ds) != 0 {
		t.Fatalf("关闭时不应产出动作: %v", ds)
	}
}

// 启用后按条件命中，产出受控动作，且经过 hookbus 校验。
func TestEvaluateAndHookbusValidation(t *testing.T) {
	t.Setenv(EnvEnable, "1")
	e := New(validConfig())
	ds := e.Evaluate("ToolResult", "failed", `{"tool":"bash","error":"command timeout"}`, time.Now())
	if len(ds) != 1 || len(ds[0].Actions) != 1 {
		t.Fatalf("应命中 1 条规则 1 个动作: %v", ds)
	}
	acts, errs := hookbus.ParseActions(ds[0].Actions[0])
	if len(errs) != 0 || len(acts) != 1 || acts[0].Op != hookbus.OpVolatileAppend {
		t.Fatalf("动作应通过 hookbus 校验: acts=%v errs=%v", acts, errs)
	}
	if !strings.Contains(acts[0].Text, "bash 超时") {
		t.Fatalf("模板变量未渲染: %q", acts[0].Text)
	}
	// 条件不匹配不命中
	if got := e.Evaluate("ToolResult", "failed", `{"tool":"read","error":"timeout"}`, time.Now()); len(got) != 0 {
		t.Fatalf("工具不匹配不应命中: %v", got)
	}
}

// 冷却窗口内不重复触发。
func TestCooldownGuard(t *testing.T) {
	t.Setenv(EnvEnable, "1")
	e := New(validConfig())
	now := time.Now()
	payload := `{"tool":"bash","error":"timeout"}`
	if got := e.Evaluate("ToolResult", "failed", payload, now); len(got) != 1 {
		t.Fatal("首次应命中")
	}
	// 规则冷却 60s，但 dedup window 也是 60s —— 两重护栏任一拦下均可
	if got := e.Evaluate("ToolResult", "failed", payload, now.Add(5*time.Second)); len(got) != 0 {
		t.Fatalf("冷却内不应重复触发: %v", got)
	}
}

// 链深度护栏：达到 maxChainDepth 后不再派发。
func TestChainDepthGuard(t *testing.T) {
	t.Setenv(EnvEnable, "1")
	e := New(validConfig())
	if !e.BeginChain() {
		t.Fatal("首次应允许进入链")
	}
	if !e.BeginChain() {
		t.Fatal("深度 1 < 2 应允许")
	}
	if e.BeginChain() {
		t.Fatal("深度 2 应被拦下")
	}
	e.EndChain()
	e.EndChain()
	if !e.BeginChain() {
		t.Fatal("退出后应恢复")
	}
}

// 非法配置 fail-closed（保持关闭）。
func TestInvalidConfigFailClosed(t *testing.T) {
	t.Setenv(EnvEnable, "1")
	path := filepath.Join(t.TempDir(), "hook-chains.json")
	if err := os.WriteFile(path, []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	e := NewFromFile(path)
	if e.Enabled() {
		t.Fatal("非法配置应 fail-closed")
	}
}

// 未知动作类型被拒绝，不进入动作队列。
func TestUnknownActionRejected(t *testing.T) {
	t.Setenv(EnvEnable, "1")
	cfg := validConfig()
	cfg.Rules[0].Actions = []Action{{Type: "shell_exec", Text: "rm -rf /"}}
	e := New(cfg)
	if got := e.Evaluate("ToolResult", "failed", `{"tool":"bash","error":"timeout"}`, time.Now()); len(got) != 0 {
		t.Fatalf("未知动作不应产出决策: %v", got)
	}
}
