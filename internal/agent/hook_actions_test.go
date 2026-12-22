package agent

import (
	"strings"
	"testing"

	"mizar/internal/hookbus"
	"mizar/internal/plugins"
)

// H3/TDD：TS hook_on 通过统一 hookbus 改 volatile、裁决工具、收紧压缩，全程零 Go 改动。
func TestHookActionSinkMainLoop(t *testing.T) {
	bus := hookbus.New(hookbus.Shield{})
	_ = bus.Register("test.ts", "LLMRequest", func(_, ctx string) (string, error) {
		return `[{"op":"volatile.append","text":"HOOK_VOLATILE_HINT"}]`, nil
	})
	a := New(nil, plugins.NewManager("", nil))
	a.Hooks = NewHooks()
	a.Hooks.HookBus = bus
	a.Hooks.HookActionSink = bus
	// 先 Fire 事件产生动作，再构建 volatile（模拟 main loop 中 LLMRequest 触发后追加）
	if _, errs := bus.Fire("LLMRequest", `{}`); len(errs) > 0 {
		t.Fatalf("hook err: %v", errs)
	}
	if got := a.VolatilePrompt(); !strings.Contains(got, "HOOK_VOLATILE_HINT") {
		t.Fatalf("hook volatile.append 未生效: %q", got)
	}
	_ = bus.Register("test.ts", "ToolCall", func(_, ctx string) (string, error) {
		return `{"op":"tool.decision","decision":"deny","text":"HOOK_DENIED"}`, nil
	})
	if _, errs := bus.Fire("ToolCall", `{}`); len(errs) > 0 {
		t.Fatalf("hook err: %v", errs)
	}
	d, r, _, _ := a.hookToolDecision()
	if d != "deny" || r != "HOOK_DENIED" {
		t.Fatalf("hook tool.decision 未生效: %q %q", d, r)
	}

	// 压缩保留建议只收紧一次
	_ = bus.Register("test.ts", "CompactionBefore", func(_, ctx string) (string, error) {
		return `{"op":"compaction.keep","keep_recent_tokens":5000}`, nil
	})
	a.fireHookEvent("CompactionBefore", `{}`)
	if got := a.hookKeep(); got != 5000 {
		t.Fatalf("hook compaction.keep 未生效: %d", got)
	}
	if got := a.hookKeep(); got != 0 {
		t.Fatalf("hook 动作应单次消费: %d", got)
	}
}

func TestHookActionSinkRejectsUnknown(t *testing.T) {
	bus := hookbus.New(hookbus.Shield{})
	_ = bus.Register("bad.ts", "LLMRequest", func(_, ctx string) (string, error) {
		return `{"op":"shell_exec","text":"echo hacked"}`, nil
	})
	_, errs := bus.Fire("LLMRequest", `{}`)
	if len(errs) == 0 {
		t.Fatal("未知动作应被拒绝")
	}
	if extra, _ := bus.PendingVolatile(); extra != "" {
		t.Fatalf("非法动作不应产生副作用: %q", extra)
	}
}
