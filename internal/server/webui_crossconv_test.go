package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mizar/internal/agent"
)

// TestConvOfHookFallbackNoCrossTalk 钉住「A 会话运行、B 会话空闲时切到 B，
// B 的工具调用框里出现 A 的执行过程」的后端根因：
// 钩子上下文没有 SessionID 时，旧实现退回进程级 runConv（单值），A/B 并发时
// 被后开始的那一轮覆盖，A 的工具事件会被贴上 B 的 id。
// 修法：退回 runningConvs 集合中唯一那个会话；集合为空才回退 runConv
// （非 Web 入口 /v1、/rpc、TUI 只有单运行，老路径行为不变）。
func TestConvOfHookFallbackNoCrossTalk(t *testing.T) {
	srv, _, _ := newProviderTestServer(t)
	defer srv.setRunConv("")

	// 1) 单运行（非 Web 入口）：集合为空，退回 runConv
	srv.setRunConv("legacy")
	if got := srv.convOfHook(&agent.HookContext{}); got != "legacy" {
		t.Fatalf("单运行兜底=%q want legacy", got)
	}

	// 2) 多会话并发且 ctx 无 SessionID：只有一个会话在跑时取该会话，
	//    而不是后开始那一轮的全局 runConv
	srv.markRunning("conv-A", true)
	srv.setRunConv("conv-B")
	if got := srv.convOfHook(&agent.HookContext{}); got != "conv-A" {
		t.Fatalf("并发兜底=%q want conv-A（runConv 已被 B 覆盖）", got)
	}

	// 3) 两个会话都在跑、ctx 无 SessionID：无法判定，退回 runConv（不应猜）
	srv.markRunning("conv-B", true)
	if got := srv.convOfHook(&agent.HookContext{}); got != "conv-B" {
		t.Fatalf("双运行无归属=%q want conv-B", got)
	}

	// 4) ctx 有 SessionID 时始终优先
	srv.markRunning("conv-A", false)
	srv.markRunning("conv-B", false)
	if got := srv.convOfHook(&agent.HookContext{SessionID: "conv-A"}); got != "conv-A" {
		t.Fatalf("SessionID 优先=%q want conv-A", got)
	}
}

// TestEmitFillsConversationIDFromRunningSet 无归属事件在唯一运行会话时补上归属，
// 防止 A 的 notice/ask 事件被贴到 B 的 id（或进入 B 的回放缓冲）。
func TestEmitFillsConversationIDFromRunningSet(t *testing.T) {
	srv, ts, cookies := newProviderTestServer(t)
	defer srv.setRunConv("")
	srv.markRunning("conv-A", true)
	defer srv.markRunning("conv-A", false)
	// 全局 runConv 已被 B 覆盖（模拟 A 在跑时用户切到 B 发问）
	srv.setRunConv("conv-B")

	srv.emit(map[string]any{"type": "event", "event": "notice", "text": "来自 A 的提示"})
	jw := getWithCookies(t, ts.URL+"/web/api/events?conversation_id=conv-A&after=0", cookies)
	if jw.code != http.StatusOK {
		t.Fatalf("code=%d body=%s", jw.code, jw.body)
	}
	var j struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal([]byte(jw.body), &j); err != nil {
		t.Fatal(err)
	}
	if len(j.Events) != 1 || j.Events[0]["conversation_id"] != "conv-A" {
		t.Fatalf("事件归属不对: %s", jw.body)
	}
	// B 的缓冲里不该有 A 的事件
	jwB := getWithCookies(t, ts.URL+"/web/api/events?conversation_id=conv-B&after=0", cookies)
	if !strings.Contains(jwB.body, `"events":[]`) {
		t.Fatalf("B 收到了 A 的事件: %s", jwB.body)
	}
}

// TestWebUIStepsFilterCrossConv 守前端按会话 id 过滤 WS 事件 + 重放时切会话停手。
func TestWebUIStepsFilterCrossConv(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/app.js")
	if err != nil {
		t.Fatalf("读取内嵌 app.js: %v", err)
	}
	js := string(b)
	cases := []struct{ name, want string }{
		{"handleServerEvent 开头按会话过滤", `if (evConv !== "" && evConv !== S.curConv) return;`},
		{"重放时检查会话未切走", `if (S.curConv !== cur) return;`},
		{"backfillEvents 请求后检查会话切走", `if (convId !== S.curConv) return;`},
		{"WS 一次性帧会话快照", `function wsFrameMatches(c) { return wsFrameConv === c && S.curConv === c; }`},
		{"status 轮询请求后核对会话", `if (at !== S.curConv) {`},
		{"ask 提交前核对会话归属", `if (S.ask.conv && S.ask.conv !== S.curConv) {`},
	}
	for _, c := range cases {
		if !strings.Contains(js, c.want) {
			t.Errorf("%s：app.js 缺少 %q", c.name, c.want)
		}
	}
	// 过滤判断必须出现在事件渲染分支之前
	guard := strings.Index(js, `if (evConv !== "" && evConv !== S.curConv) return;`)
	render := strings.Index(js, `if (m.event === "tool_call")`)
	if guard < 0 || render < 0 || guard > render {
		t.Fatalf("会话过滤必须在事件渲染之前：guard=%d render=%d", guard, render)
	}
}
