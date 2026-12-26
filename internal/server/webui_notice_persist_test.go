package server

import (
	"testing"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// TestAppendNoticePersistsAndFilters 验证压缩/裁剪的系统通知：
//  1. appendNotice 把 Kind=notice 消息写进会话历史（切会话/刷新后仍可见）；
//  2. conversationInitial 过滤掉 notice 消息（不进 LLM 上下文，不占 token、
//     不会被摘要器当成正文）。
func TestAppendNoticePersistsAndFilters(t *testing.T) {
	cfg := NewConfig("127.0.0.1:0", "test-token")
	srv := New(cfg, agent.New(&mockLLM{}, testPluginManager(t)), session.New(t.TempDir()))
	st := srv.web.store

	conv := st.create("agent")
	convID := conv.ID
	st.appendMsg(convID, convMessage{Role: "user", Content: "你好"})

	srv.appendNotice(convID, "✂ 上下文已自动压缩：摘要掉 3 条历史消息")

	c := st.get(convID)
	if c == nil || len(c.Messages) != 2 {
		t.Fatalf("notice 应追加进历史，实际 %d 条", 0)
	}
	last := c.Messages[len(c.Messages)-1]
	if last.Role != "system" || last.Kind != "notice" {
		t.Fatalf("最后一条应为 system/notice，实际 role=%q kind=%q", last.Role, last.Kind)
	}
	if last.Content == "" || last.Ts == "" {
		t.Errorf("notice 消息应有内容与时间戳")
	}

	// conversationInitial 必须过滤 notice（否则压缩提示会被反复喂给 LLM）
	initial := conversationInitial(c)
	for _, m := range initial {
		if m.Content == last.Content {
			t.Fatalf("notice 消息泄漏进了 LLM 上下文: %q", m.Content)
		}
	}
	if len(initial) != 1 {
		t.Errorf("过滤后应只剩 1 条 user 消息，实际 %d", len(initial))
	}
}
