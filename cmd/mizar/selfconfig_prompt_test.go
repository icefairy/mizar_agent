package main

import (
	"strings"
	"testing"
)

// 系统提示里的「自身配置」指路段：agent 看不见源码时得知道去哪看配置字段表。
func TestSelfConfigGuide(t *testing.T) {
	got := selfConfigGuide()
	for _, want := range []string{
		"~/.mizar/",    // 配置目录
		"config.json",  // 主配置
		"gateway.json", // IM 网关配置
		"mcp.json",     // MCP 配置
		"mizar-config", // 字段表所在技能名（必须点名，否则 agent 不知道去哪查）
		"字段名",          // 「照抄别自创」的提醒
		"重启",           // 改完要重启
	} {
		if !strings.Contains(got, want) {
			t.Errorf("自身配置指路段缺少 %q:\n%s", want, got)
		}
	}
	// 只是指路，不能把整份字段表塞进系统提示（那会白占几 k token）。
	if len(got) > 800 {
		t.Errorf("指路段过长（%d 字符）——字段表应留在技能里，系统提示只放指针", len(got))
	}
}
