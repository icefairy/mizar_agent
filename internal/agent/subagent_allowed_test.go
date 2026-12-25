package agent

import (
	"testing"
	"time"

	"mizar/internal/plugins"
)

// 任务级工具白名单（文章「三交集」的第三项：本次任务被授权的）：
// 不在 allowed_tools 里的工具**根本不注册进子代理**——
// 边界靠工具层强制，不靠提示词约定。
func TestSubagent_TaskAllowedTools(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	pm := plugins.NewManager("", nil)
	pm.RegisterBuiltin(plugins.Tool{Name: "read", Description: "t", Run: func(string) (string, error) { return "", nil }})
	pm.RegisterBuiltin(plugins.Tool{Name: "bash", Description: "t", Run: func(string) (string, error) { return "", nil }})
	pm.RegisterBuiltin(plugins.Tool{Name: "edit", Description: "t", Run: func(string) (string, error) { return "", nil }})
	sm := NewSubagentManager(SubagentConfig{ParentLLM: llm, ParentSys: "sys", Plugins: pm})

	h, _ := sm.Launch(SubagentLaunchRequest{
		Goal: "只读调研", Role: "leaf",
		AllowedTools: []string{"read", "bash"},
	})
	waitState(sm, h.ID, 2*time.Second)

	llm.mu.Lock()
	defer llm.mu.Unlock()
	if len(llm.gotTool) == 0 {
		t.Fatal("子 agent 没发起 LLM 调用")
	}
	got := map[string]bool{}
	for _, tool := range llm.gotTool[0] {
		got[tool.Name] = true
	}
	for _, want := range []string{"read", "bash"} {
		if !got[want] {
			t.Fatalf("白名单内工具 %q 应可用，实际工具清单: %v", want, got)
		}
	}
	if got["edit"] {
		t.Fatalf("白名单外工具 edit 漏进了子代理（边界失效）: %v", got)
	}
	// 没列 delegate_task → 不给嵌套派发口，否则等于用嵌套把权限放大回去
	if got["delegate_task"] {
		t.Fatalf("allowed_tools 未列 delegate_task 时不应开放嵌套派发: %v", got)
	}
}

// 逐跳收窄：孙任务的 allowed_tools 只能取交集，不能放大。
func TestNarrowAllowedTools(t *testing.T) {
	cases := []struct {
		parent, child, want []string
		desc                string
	}{
		{nil, []string{"read"}, []string{"read"}, "父未限制 → 子自限"},
		{[]string{"read", "grep"}, nil, []string{"read", "grep"}, "子未声明 → 继承父（不放大）"},
		{[]string{"read", "grep"}, []string{"bash", "read"}, []string{"read"}, "都有 → 取交集"},
		{[]string{"read"}, []string{"bash"}, nil, "交集为空 → 谁都不许"},
	}
	for _, c := range cases {
		got := narrowAllowedTools(c.parent, c.child)
		if len(got) != len(c.want) {
			t.Fatalf("%s: got %v want %v", c.desc, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%s: got %v want %v", c.desc, got, c.want)
			}
		}
	}
}

// 默认行为零变化：不传 allowed_tools 时工具清单与之前一致（全量共享工具）。
func TestSubagent_TaskAllowedToolsDefaultUnchanged(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	pm := plugins.NewManager("", nil)
	pm.RegisterBuiltin(plugins.Tool{Name: "read", Description: "t", Run: func(string) (string, error) { return "", nil }})
	pm.RegisterBuiltin(plugins.Tool{Name: "edit", Description: "t", Run: func(string) (string, error) { return "", nil }})
	sm := NewSubagentManager(SubagentConfig{ParentLLM: llm, ParentSys: "sys", Plugins: pm})

	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "默认行为", Role: "leaf"})
	waitState(sm, h.ID, 2*time.Second)
	llm.mu.Lock()
	defer llm.mu.Unlock()
	got := map[string]bool{}
	for _, tool := range llm.gotTool[0] {
		got[tool.Name] = true
	}
	if !got["read"] || !got["edit"] {
		t.Fatalf("未传 allowed_tools 时应保持全量共享工具（零行为变化），实际: %v", got)
	}
}
