package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// 插件 prompt_* 动态上下文：注入到本轮 volatile 消息（turn 之后），
// 且不破坏前缀缓存不变式（system + 历史 + turn 逐字节稳定）。
func TestPluginPromptInVolatileAndPrefixStable(t *testing.T) {
	dir := t.TempDir()
	src := `let n = 0;
export function prompt_tick(): string { n++; return "【动态】第" + n + "次"; }`
	if err := os.WriteFile(filepath.Join(dir, "tick.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := plugins.NewManager(dir, &engine.HostFuncs{Log: func(string) {}})
	if _, failed := m.LoadAll(); len(failed) > 0 {
		t.Fatalf("plugin load: %v", failed)
	}

	var runs [][]Message
	llm := &scriptLLM{fn: func(msgs []Message) (string, error) {
		runs = append(runs, append([]Message(nil), msgs...))
		return `{"action":"reply","text":"ok"}`, nil
	}}
	a := New(llm, m)
	a.Hooks = NewHooks()

	if _, err := a.Run("第一轮"); err != nil {
		t.Fatal(err)
	}
	a.Initial = []Message{
		{Role: RoleUser, Content: "第一轮"},
		{Role: RoleAssistant, Content: "ok"},
	}
	if _, err := a.Run("第二轮"); err != nil {
		t.Fatal(err)
	}

	if len(runs) != 2 {
		t.Fatalf("捕获请求数 = %d，应为 2", len(runs))
	}
	// 动态内容确实进上下文，且在 volatile 消息里（不是 system/turn）
	findVolatile := func(ms []Message) string {
		for _, x := range ms {
			if x.Kind == KindVolatile && strings.Contains(x.Content, "【动态】") {
				return x.Content
			}
		}
		return ""
	}
	v0, v1 := findVolatile(runs[0]), findVolatile(runs[1])
	if !strings.Contains(v0, "第1次") || !strings.Contains(v1, "第2次") {
		t.Fatalf("动态上下文应逐轮变化，v0=%q v1=%q", v0, v1)
	}
	for i, x := range runs[0] {
		if strings.Contains(x.Content, "【动态】") && x.Kind != KindVolatile {
			t.Fatalf("第 %d 条（kind=%q）不该带动态内容", i, x.Kind)
		}
	}

	// 前缀不变式：去掉每轮重算的 volatile 后，两轮逐条一致（缓存可复用）
	strip := func(ms []Message) []Message {
		out := make([]Message, 0, len(ms))
		for _, x := range ms {
			if x.Kind == KindVolatile {
				continue
			}
			out = append(out, x)
		}
		return out
	}
	p0, p1 := strip(runs[0]), strip(runs[1])
	for i := 0; i < len(p0); i++ {
		if i >= len(p1) {
			t.Fatalf("第二轮消息数偏少: %d vs %d", len(p1), len(p0))
		}
		if p0[i].Role != p1[i].Role || p0[i].Content != p1[i].Content {
			t.Fatalf("第 %d 条前缀发生变化（缓存失效）：\n%.60q\n%.60q", i, p0[i].Content, p1[i].Content)
		}
	}
	// volatile 之后不应再有别的消息（动态上下文只加在 volatile 内，位置稳定）
	last := runs[1][len(runs[1])-1]
	if last.Kind != KindVolatile {
		t.Fatalf("末条应为 volatile 消息，got kind=%q", last.Kind)
	}
}
