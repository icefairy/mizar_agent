package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// overflowLLM 模拟"上游拒绝超长请求"的模型：
//
//	真实 token 比 mizar 的本地估算高（EstimateTokens 对 ASCII 密集内容按 2/7 估，
//	实际分词约 1/2）——这正是线上 400 的成因：本地估算不足 → 压缩阈值不触发。
//
// 请求超过 limit 时返回与 codebuddy 一致的 400 文案（"prompt is too long: N tokens > M maximum"）。
type overflowLLM struct {
	limit int
	mu    sync.Mutex
	sizes []int // 每次请求的（模拟）token 数，便于断言
}

func (m *overflowLLM) est(msgs []agent.Message) int {
	n := 0
	for _, mm := range msgs {
		n += len(mm.Content) / 2 // 1 token / 2 字符（比 mizar 的 2/7 乐观估算高一档）
	}
	return n
}

func (m *overflowLLM) Chat(msgs []agent.Message) (string, error) {
	t := m.est(msgs)
	m.mu.Lock()
	m.sizes = append(m.sizes, t)
	m.mu.Unlock()
	if t > m.limit {
		// 真实超限：N 远大于 M（codebuddy 那种 N=M+1 的模板假报另有用例，
		// 见 internal/agent 的 isSpuriousOverflow 测试）。
		return "", fmt.Errorf("llm status 400: prompt is too long: %d tokens > %d maximum", t, m.limit)
	}
	return `{"action":"reply","text":"好"}`, nil
}

func (m *overflowLLM) ModelName() string { return "deepseek-flash" }

// 线上现象：WebUI 里一个用久了的长会话，发新消息直接没响应，璇玑日志里
// 每发一次就多一条 400「prompt is too long」。
//
// 根因断言（这个测试在修复前应当失败）：
//  1. Agent 循环内的兜底压缩/裁剪只改了本次 Run 的局部 msgs，**没有回写 webStore**；
//  2. 于是下一轮再从 webStore 重建 Initial 时，历史又变回原来那份超限历史 → 再 400，
//     用户怎么重发都失败（"没响应"）。
func TestWebRunSelfHealsAfterOverflow(t *testing.T) {
	llm := &overflowLLM{limit: 60_000}
	pm := testPluginManager(t)
	a := agent.New(llm, pm)
	a.Compactor = agent.DefaultCompactor(func(msgs []agent.Message) (string, error) {
		return "【历史摘要】前面做了很多事", nil
	})
	// 本地估算（2/7≈0.29/字符）刻意低于真实（1/2=0.5/字符）：
	// 估算 8 万 token → 真实 14 万 token，落在 limit 之上。
	a.Compactor.TuneForWindow(200_000)

	cfg := NewConfig("127.0.0.1:0", "test-token")
	cfg.SetAll(true, true, true)
	cfg.Web = WebAuth{Enabled: true, Username: "admin", Password: "pw123"}
	srv := New(cfg, a, session.New(t.TempDir()))
	ts := httptest.NewServer(srv.mux)
	defer ts.Close()

	login := postJSON(t, ts.URL+"/web/api/login", map[string]any{"username": "admin", "password": "pw123"}, nil)
	if login.code != http.StatusOK {
		t.Fatalf("login failed: %s", login.body)
	}

	// 造一段"用久了"的历史：ASCII 密集（日志/代码），条数多、字符多。
	conv := srv.web.store.create("agent")
	line := "2026-12-15 13:04:14 [llm ] 流结束: chunks=33 finish=tool_calls prompt=215066 cached=214272 out=773\n"
	for i := 0; i < 300; i++ {
		srv.web.store.appendMsg(conv.ID, convMessage{Role: "user", Content: fmt.Sprintf("turn %d\n", i) + strings.Repeat(line, 3)})
		srv.web.store.appendMsg(conv.ID, convMessage{Role: "assistant", Content: "ok\n" + strings.Repeat(line, 3)})
	}
	beforeMsgs := len(srv.web.store.get(conv.ID).Messages)

	// 第 1 次发送：真实 token 超限，应当自愈并在同一轮内给出答复
	r := postJSON(t, ts.URL+"/web/api/run", map[string]any{"conversation_id": conv.ID, "message": "继续"}, login.cookies)
	if r.code != http.StatusOK {
		t.Fatalf("第 1 次发送应自愈成功（线上是 400 直接失败），got code=%d body=%s", r.code, r.body)
	}

	// 第 2 次发送：若上一轮的裁剪没有回写会话存储，历史会恢复原样 → 又 400
	r2 := postJSON(t, ts.URL+"/web/api/run", map[string]any{"conversation_id": conv.ID, "message": "再来一次"}, login.cookies)
	if r2.code != http.StatusOK {
		t.Fatalf("第 2 次发送不该再撞 400（历史应已被裁剪并回写），got code=%d body=%s", r2.code, r2.body)
	}

	t.Logf("上游请求的 token 序列: %v", llm.sizes)
	// 会话历史确实变小了（不是只在内存里裁）
	afterMsgs := len(srv.web.store.get(conv.ID).Messages)
	if afterMsgs >= beforeMsgs {
		t.Fatalf("会话历史未被裁剪回写: before=%d after=%d", beforeMsgs, afterMsgs)
	}
	var last map[string]any
	_ = json.Unmarshal([]byte(r2.body), &last)
	if reply, _ := last["reply"].(string); strings.TrimSpace(reply) == "" {
		t.Fatalf("第 2 次发送应拿到答复: %s", r2.body)
	}
}
