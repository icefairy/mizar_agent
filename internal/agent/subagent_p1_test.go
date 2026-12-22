package agent

import (
	"strings"
	"testing"
	"time"
)

// P1-2：plan 内置只读角色（工具层强制摘除 edit/write，提示词含方案输出契约）。
func TestSubagent_PlanRoleReadOnly(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"实施计划"}`}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "设计重构方案", Role: "plan"})
	waitState(sm, h.ID, 2*time.Second)
	if len(llm.gotTool) == 0 {
		t.Fatal("未调用 LLM")
	}
	for _, tool := range llm.gotTool[0] {
		if tool.Name == "edit" || tool.Name == "write" {
			t.Errorf("plan 角色不应拿到写类工具: %s", tool.Name)
		}
	}
	if len(llm.gotMsgs) == 0 {
		t.Fatal("未记录消息")
	}
	found := false
	for _, m := range llm.gotMsgs[0] {
		if strings.Contains(m.Content, "方案设计者") && strings.Contains(m.Content, "实施计划") {
			found = true
		}
	}
	if !found {
		t.Error("plan 角色应注入方案设计者行为边界与输出契约")
	}
}

// P1-2：AgentType 扩展字段解析（disallowedTools / max_turns / isolation / skills）。
func TestAgentType_ExtendedFields(t *testing.T) {
	at, err := parseAgentTypeMD(`---
name: code-auditor
description: 只读审计
tools: [read, grep, bash]
disallowedTools: [bash]
model: deepseek-flash
max_turns: 12
isolation: worktree
skills: [skill-a, skill-b]
---
你是审计专家，只输出问题清单。`)
	if err != nil {
		t.Fatal(err)
	}
	if at.Name != "code-auditor" || at.Model != "deepseek-flash" || at.MaxTurns != 12 ||
		at.Isolation != "worktree" || !containsStr(at.Tools, "read") ||
		!containsStr(at.DisallowedTools, "bash") || !containsStr(at.Skills, "skill-a") {
		t.Fatalf("扩展字段解析不对: %+v", at)
	}
}

// 旧格式仍兼容（无新字段时零值）。
func TestAgentType_LegacyFormat(t *testing.T) {
	at, err := parseAgentTypeMD("---\nname: tester\ndescription: 跑测试\ntools: [bash, read]\n---\n你是测试型子代理。")
	if err != nil {
		t.Fatal(err)
	}
	if at.MaxTurns != 0 || at.Isolation != "" || len(at.Skills) != 0 || len(at.DisallowedTools) != 0 {
		t.Fatalf("旧格式应保留零值: %+v", at)
	}
}
