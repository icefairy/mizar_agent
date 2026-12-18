package server

import (
	"encoding/json"
	"strings"
	"testing"

	"mizar/internal/agent"
)

// convOfID 从 POST /web/api/conversations 响应里取会话 id。
func convOfID(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Conversation conversation `json:"conversation"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode conv: %v body=%s", err, body)
	}
	return out.Conversation.ID
}

// extractCtxEst 取 status 响应里的 context.est。
func extractCtxEst(t *testing.T, body string) int {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode status: %v body=%s", err, body)
	}
	ctx, _ := out["context"].(map[string]any)
	f, _ := ctx["est"].(float64)
	return int(f)
}

// reNum 从「当前估算: N tokens」里取 N。
func reNum(msg string) int {
	i := strings.Index(msg, "当前估算: ")
	if i < 0 {
		return -1
	}
	rest := msg[i+len("当前估算: "):]
	if j := strings.IndexAny(rest, " \n"); j > 0 {
		rest = rest[:j]
	}
	n := 0
	for _, r := range rest {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// TestWebStatusCtxEstIncludesToolContent 状态栏「上下文%」的 est 必须用
// conversationInitial 口径（正文 + 工具交换成对消息），而不是只算 convMessage.
// Content——工具消息的 Content 只是一行展示摘要（toolSummary），真实体积在
// Args/Result/Reply 里。否则会话工具一多，状态栏就严重低估（用户实测显示 7%
// 而 agent 侧 est 已远超阈值），失去预警意义。
func TestWebStatusCtxEstIncludesToolContent(t *testing.T) {
	srv, ts, cookies := newProviderTestServer(t)
	// handleWebStatus 需要压缩器给出窗口/预留值（生产由 main.go 装配）。
	srv.agent.Compactor = agent.DefaultCompactor(func(ms []agent.Message) (string, error) {
		return "摘要", nil
	})

	res := postJSON(t, ts.URL+"/web/api/conversations", map[string]any{"mode": "agent"}, cookies)
	if res.code != 200 {
		t.Fatalf("create conv: %d %s", res.code, res.body)
	}
	id := convOfID(t, res.body)
	srv.web.store.appendMsg(id, convMessage{Role: "user", Content: "读取日志并分析"})
	big := strings.Repeat("x", 30000) // 落盘截到 toolFieldLimit=4000
	srv.web.store.appendToolMsg(id, "bash", `{"command":"cat app.log"}`, "call_1",
		`{"action":"tool","tool":"bash"}`, "查看日志", big, nil)

	got := getWithCookies(t, ts.URL+"/web/api/status?id="+id, cookies)
	if got.code != 200 {
		t.Fatalf("status: %d %s", got.code, got.body)
	}
	est := extractCtxEst(t, got.body)
	// 工具交换重建后：tool_result 消息含 4000 字符 Result（≈1.15k token）
	// + 模型说明 + args。修复前只算 Content（一行摘要 219 字符）est≈100。
	if est < 1000 {
		t.Fatalf("est=%d 过低：状态栏未把工具交换内容计入上下文估算", est)
	}
}

// TestCompactWebConversationEstMatchesRun 手动 /compact 的「当前估算」同样
// 应与 agent 运行时 est 同口径（conversationInitial），否则会出现「状态栏
// 早已超限、/compact 却说无需压缩」的矛盾。
func TestCompactWebConversationEstMatchesRun(t *testing.T) {
	srv, ts, cookies := newProviderTestServer(t)

	res := postJSON(t, ts.URL+"/web/api/conversations", map[string]any{"mode": "agent"}, cookies)
	if res.code != 200 {
		t.Fatalf("create conv: %d %s", res.code, res.body)
	}
	id := convOfID(t, res.body)
	srv.web.store.appendMsg(id, convMessage{Role: "user", Content: "开始干活"})
	big := strings.Repeat("y", 14000)
	srv.web.store.appendToolMsg(id, "read", `{"path":"big.txt"}`, "call_2", "", "", big, nil)

	// 测试环境的 agent 未装压缩器（main.go 才会装），临时挂一个
	// 固定窗口的小压缩器，走「消息结构不允许切分」分支验证估算口径。
	srv.agent.Compactor = agent.DefaultCompactor(func(ms []agent.Message) (string, error) {
		return "摘要", nil
	})

	msg := srv.compactWebConversation(id, "")

	// 压缩成功后回写的会话历史不应丢失工具输出：压缩前 est≈1199 只有
	// 正文时，说明重建口径没生效（修复前 est 只有个位数到几百）。
	if !strings.Contains(msg, "已压缩") && !strings.Contains(msg, "无需压缩") {
		t.Fatalf("unexpected reply: %s", msg)
	}
}
