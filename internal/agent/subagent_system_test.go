package agent

import (
	"strings"
	"testing"
	"time"
)

// P2-2：精简 system 层——子代理默认不继承主 system 的委派策略与配置指路等段，
// 避免烧 token 与路径依赖；显式要求时才回退全量继承。
func TestSubagent_SlimSystemByDefault(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	sm.parentSys = "你是开阳(Mizar) Agent。\n## 子任务委派策略（delegate_task）\n只在确实能并行省时时拆。\n## Mizar 自身配置\n配置都在 ~/.mizar/"
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "精简 system"})
	waitState(sm, h.ID, 2*time.Second)
	if len(llm.gotMsgs) == 0 {
		t.Fatal("未调用 LLM")
	}
	var systemText string
	for _, m := range llm.gotMsgs[0] {
		if m.Role == RoleSystem {
			systemText += m.Content
		}
	}
	if strings.Contains(systemText, "子任务委派策略") || strings.Contains(systemText, "Mizar 自身配置") {
		t.Errorf("子代理 system 不应含主对话指路段: %s", truncate(systemText, 300))
	}
	if !strings.Contains(systemText, "你是开阳(Mizar) Agent") {
		t.Errorf("应保留第一句身份与语言约定: %s", truncate(systemText, 300))
	}
}

// 显式 inherit_system=true 时仍可全量继承（向后兼容）。
func TestSubagent_InheritSystemWhenRequested(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	sm.parentSys = "你是主代理。\n## Mizar 自身配置\n配置都在 ~/.mizar/"
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "全量继承", InheritSystem: true})
	waitState(sm, h.ID, 2*time.Second)
	var systemText string
	for _, m := range llm.gotMsgs[0] {
		if m.Role == RoleSystem {
			systemText += m.Content
		}
	}
	if !strings.Contains(systemText, "Mizar 自身配置") {
		t.Errorf("inherit_system=true 应全量继承: %s", truncate(systemText, 300))
	}
}
