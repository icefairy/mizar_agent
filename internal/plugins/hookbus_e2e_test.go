package plugins

import (
	"os"
	"path/filepath"
	"testing"

	"mizar/internal/engine"
	"mizar/internal/hookbus"
)

func TestHookOnEndToEndWithHookBus(t *testing.T) {
	dir, _ := os.MkdirTemp("", "mizar-hookbus-e2e-*")
	defer os.RemoveAll(dir)
	src := `
export function tool_noop(): string { return ""; }
hook_on("LLMRequest", (ctx: string): string => {
  return JSON.stringify([{op:"volatile.append", text:"HOOKBUS_E2E_HINT"}]);
});
`
	_ = os.WriteFile(filepath.Join(dir, "h.ts"), []byte(src), 0644)
	bus := hookbus.New(hookbus.Shield{})
	m := NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	m.SetHookBus(bus)
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("load: %v", failed)
	}
	if _, errs := m.FireHook("LLMRequest", `{}`); len(errs) > 0 {
		t.Fatalf("fire: %v", errs)
	}
	got, _ := bus.PendingVolatile()
	if got != "HOOKBUS_E2E_HINT\n" {
		t.Fatalf("hook_on 动作未到 bus: %q", got)
	}
}
