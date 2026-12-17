package agent

import (
	"strings"
	"testing"
)

// TestIndexSectionHidesUnusedTools 0 次使用的长尾工具不列进索引段（省 token），
// 但仍能被 tool_search 检索到并加载（能力不丢）。
func TestIndexSectionHidesUnusedTools(t *testing.T) {
	a := toolIndexTestAgent(t, ToolInjectIndex)
	a.ToolUses = func() map[string]int {
		return map[string]int{"db_query": 12} // 只有 db_query 用过
	}
	p := a.VolatilePrompt()
	if !strings.Contains(p, "db_query") {
		t.Errorf("用过的工具应留在索引段:\n%s", p)
	}
	if strings.Contains(p, "kb_search_documents") || strings.Contains(p, "anysearch") {
		t.Errorf("0 次使用的工具不应列进索引段（省 token）:\n%s", p)
	}
	// 提示里要说明还有被隐藏的工具，否则模型以为没别的能力了
	if !strings.Contains(p, "未列出") {
		t.Errorf("应提示存在未列出的工具:\n%s", p)
	}
	// 隐藏 ≠ 删除：关键词检索仍能命中并加载
	out, err := ToolSearchTool(a).Run(`{"query":"知识库"}`)
	if err != nil {
		t.Fatalf("tool_search: %v", err)
	}
	if !strings.Contains(out, "kb_search_documents") {
		t.Errorf("被隐藏的工具应仍可检索到: %s", out)
	}
	if !a.IsToolLoadedForSession("kb_search_documents") {
		t.Error("检索命中后应加载该工具")
	}
}

// TestIndexSectionKeepsAllWhenNoStats 没有统计（全新环境 / 统计关闭）时不做隐藏。
func TestIndexSectionKeepsAllWhenNoStats(t *testing.T) {
	a := toolIndexTestAgent(t, ToolInjectIndex)
	if p := a.VolatilePrompt(); !strings.Contains(p, "kb_search_documents") {
		t.Errorf("无统计时不应隐藏任何工具:\n%s", p)
	}
	a2 := toolIndexTestAgent(t, ToolInjectIndex)
	a2.ToolUses = func() map[string]int { return map[string]int{} } // 空表
	if p := a2.VolatilePrompt(); !strings.Contains(p, "kb_search_documents") {
		t.Errorf("统计表为空时不应隐藏任何工具:\n%s", p)
	}
}

// TestIndexSectionUnusedLatch 隐藏集合在会话内冻结：用了老工具后索引段字节不变
// （索引段在 volatile 层，但会话内抖动仍会反复作废那一条消息的缓存）。
func TestIndexSectionUnusedLatch(t *testing.T) {
	a := toolIndexTestAgent(t, ToolInjectIndex)
	uses := map[string]int{"db_query": 1}
	a.ToolUses = func() map[string]int {
		out := map[string]int{}
		for k, v := range uses {
			out[k] = v
		}
		return out
	}
	first := a.VolatilePrompt()
	uses["kb_search_documents"] = 99 // 模拟统计变成"用过"
	if second := a.VolatilePrompt(); second != first {
		t.Errorf("索引段应在会话内冻结（字节稳定）\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

// TestIndexSectionUnusedAppliesToFullModeNot 全量模式没有索引段，不应受影响。
func TestIndexSectionUnusedNotInFullMode(t *testing.T) {
	a := toolIndexTestAgent(t, ToolInjectFull)
	a.ToolUses = func() map[string]int { return map[string]int{"db_query": 1} }
	names := toolNames(a.ActiveTools())
	if !names["kb_search_documents"] {
		t.Error("full 模式必须注入全部工具，与使用统计无关")
	}
}
