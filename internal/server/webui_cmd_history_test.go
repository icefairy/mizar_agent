package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// TestCmdOutputNotInLLMContext 内部命令（/repomap、/help…）的输出只做时间线展示，
// 绝不能进 LLM 上下文：存成 Kind=cmd（Role=system），conversationInitial 会跳过它。
func TestCmdOutputNotInLLMContext(t *testing.T) {
	cfg := NewConfig("127.0.0.1:0", "test-token")
	srv := New(cfg, agent.New(&mockLLM{}, testPluginManager(t)), session.New(t.TempDir()))
	st := srv.web.store

	conv := st.create("chat")
	convID := conv.ID
	st.appendMsg(convID, convMessage{Role: "user", Content: "看看这个项目"})

	srv.appendCmdTimeline(convID, "/repomap", "## Repo Map (/data/x)\n  internal/ 574 文件")

	c := st.get(convID)
	if c == nil || len(c.Messages) != 3 {
		t.Fatalf("命令回显与输出应进时间线，实际共 %d 条", len(c.Messages))
	}
	for _, m := range c.Messages[1:] {
		if m.Role != "system" || m.Kind != "cmd" {
			t.Fatalf("命令消息应为 system/cmd，实际 role=%q kind=%q", m.Role, m.Kind)
		}
	}
	// conversationInitial 只取 text/tool：命令输出不得出现
	for _, m := range conversationInitial(c) {
		if strings.Contains(m.Content, "Repo Map") || strings.Contains(m.Content, "/repomap") {
			t.Fatalf("命令输出泄漏进 LLM 上下文: %q", m.Content)
		}
	}
	if n := len(conversationInitial(c)); n != 1 {
		t.Errorf("过滤后应只剩 1 条正文消息，实际 %d 条", n)
	}
}

// TestWebChatCommandKeepsHistoryClean /web/api/chat 走斜杠命令时，会话历史里不得留下
// text 正文（否则下一轮会被当作用户说过的话喂给模型）。
func TestWebChatCommandKeepsHistoryClean(t *testing.T) {
	a := agent.New(&mockLLM{}, testPluginManager(t))
	a.Commands.Register(agent.Command{
		Name:        "repomap",
		Description: "测试用命令",
		Run:         func(string) (string, error) { return "## Repo Map (/data/x)\n  internal/ 574 文件", nil },
	})

	cfg := NewConfig("127.0.0.1:0", "test-token")
	cfg.SetAll(true, true, true)
	cfg.Web = WebAuth{Enabled: true, Username: "admin", Password: "pw123"}
	srv := New(cfg, a, session.New(t.TempDir()))
	ts := httptest.NewServer(srv.mux)
	defer ts.Close()

	login := postJSON(t, ts.URL+"/web/api/login", map[string]any{"username": "admin", "password": "pw123"}, nil)
	if login.code != http.StatusOK {
		t.Fatalf("login code=%d body=%s", login.code, login.body)
	}

	convID := srv.web.store.create("chat").ID
	r := postJSON(t, ts.URL+"/web/api/chat",
		map[string]any{"conversation_id": convID, "message": "/repomap"}, login.cookies)
	if r.code != http.StatusOK {
		t.Fatalf("chat code=%d body=%s", r.code, r.body)
	}
	var resp map[string]any
	_ = json.Unmarshal([]byte(r.body), &resp)
	if reply, _ := resp["reply"].(string); !strings.Contains(reply, "Repo Map") {
		t.Fatalf("命令输出应回给前端: %s", r.body)
	}

	c := srv.web.store.get(convID)
	if c == nil {
		t.Fatal("会话不应被删")
	}
	for _, m := range c.Messages {
		if m.isText() {
			t.Fatalf("命令输出被存成了正文（会进 LLM 上下文）: role=%s kind=%q content=%q", m.Role, m.Kind, m.Content)
		}
	}
	if len(conversationInitial(c)) != 0 {
		t.Fatalf("命令后 LLM 上下文应为空，实际 %d 条", len(conversationInitial(c)))
	}
}
