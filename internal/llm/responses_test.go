package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/plugins"
)

// TestAPIModeDefaultAndSet：默认 chat；未知值回退 chat；responses 生效；WithModel 继承。
func TestAPIModeDefaultAndSet(t *testing.T) {
	o := NewOpenAI("http://x/v1", "", "m")
	if o.APIModeName() != "chat" || o.responsesMode() {
		t.Fatalf("default mode = %q, want chat", o.APIModeName())
	}
	o.SetAPIMode("responses")
	if o.APIModeName() != "responses" || !o.responsesMode() {
		t.Fatalf("mode after SetAPIMode(responses) = %q", o.APIModeName())
	}
	// WithModel 派生的实例要继承 APIMode（子代理切换模型时不能丢协议）
	if wm := o.WithModel("m2").(*OpenAI); wm.APIModeName() != "responses" {
		t.Errorf("WithModel lost APIMode: %q", wm.APIModeName())
	}
	o.SetAPIMode("junk")
	if o.APIModeName() != "chat" {
		t.Errorf("unknown mode should fallback chat, got %q", o.APIModeName())
	}
	o.SetAPIMode("")
	if o.APIModeName() != "chat" {
		t.Errorf("empty mode should be chat, got %q", o.APIModeName())
	}
}

// 非流式 + tools：验证请求映射（instructions/input/tools/reasoning）与响应转换（message+function_call）。
func TestResponsesChatWithToolsNonStream(t *testing.T) {
	var gotPath string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"resp_1","object":"response","status":"completed",
			"output":[
				{"type":"reasoning","id":"rs_1","summary":[],"content":[{"type":"reasoning_text","text":"think"}]},
				{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"好的"}]},
				{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{\"command\":\"hostname\"}"}
			],
			"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,
				"input_tokens_details":{"cached_tokens":4}}
		}`))
	}))
	defer srv.Close()

	o := NewOpenAI(srv.URL+"/v1", "sk-test", "m")
	o.SetAPIMode("responses")
	o.SetThinkingLevel("medium")
	o.SetThinkingStyle("effort")

	msgs := []agent.Message{
		{Role: agent.RoleSystem, Content: "你是助手"},
		{Role: agent.RoleUser, Content: "看下主机名"},
	}
	tools := []plugins.Tool{{Name: "bash", Description: "run bash"}}
	reply, err := o.ChatWithToolsCtx(context.Background(), msgs, tools)
	if err != nil {
		t.Fatalf("ChatWithToolsCtx: %v", err)
	}

	// 请求侧
	if gotPath != "/v1/responses" {
		t.Errorf("path = %q, want /v1/responses", gotPath)
	}
	if got["model"] != "m" {
		t.Errorf("model = %v", got["model"])
	}
	if got["instructions"] != "你是助手" {
		t.Errorf("instructions = %v", got["instructions"])
	}
	input, _ := got["input"].([]any)
	if len(input) != 1 {
		t.Fatalf("input len = %d, want 1: %v", len(input), got["input"])
	}
	it := input[0].(map[string]any)
	if it["type"] != "message" || it["role"] != "user" {
		t.Errorf("input[0] = %v", it)
	}
	parts := it["content"].([]any)
	if p := parts[0].(map[string]any); p["type"] != "input_text" || p["text"] != "看下主机名" {
		t.Errorf("content part = %v", p)
	}
	tl, _ := got["tools"].([]any)
	if len(tl) != 1 {
		t.Fatalf("tools = %v", got["tools"])
	}
	tool0 := tl[0].(map[string]any)
	if tool0["type"] != "function" || tool0["name"] != "bash" || tool0["description"] != "run bash" {
		t.Errorf("tool[0] = %v", tool0)
	}
	if _, nested := tool0["function"]; nested {
		t.Errorf("responses tool must be flat, got %v", tool0)
	}
	r, _ := got["reasoning"].(map[string]any)
	if r == nil || r["effort"] != "medium" {
		t.Errorf("reasoning = %v, want effort=medium", got["reasoning"])
	}
	if got["stream"] != nil && got["stream"] != false {
		t.Errorf("stream = %v, want unset/false", got["stream"])
	}

	// 响应侧：function_call → agent 工具调用 JSON 文本
	if !strings.Contains(reply, `"action":"tool"`) || !strings.Contains(reply, `"tool":"bash"`) {
		t.Fatalf("reply not tool-call text: %s", reply)
	}
	if !strings.Contains(reply, "hostname") {
		t.Errorf("reply missing args: %s", reply)
	}
	if u := o.LastUsage(); u == nil || u.PromptTokens != 10 || u.CompletionTokens != 5 || u.CachedTokens != 4 {
		t.Errorf("LastUsage = %+v", u)
	}
}

// 非流式纯文本（Chat 路径）：chatReq → responses 请求 / 响应 → 文本。
func TestResponsesChatText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r","object":"response","status":"completed",
			"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"你好"}]}]}`))
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL+"/v1", "", "m")
	o.SetAPIMode("responses")
	got, err := o.Chat([]agent.Message{{Role: agent.RoleUser, Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "你好" {
		t.Errorf("Chat = %q, want 你好", got)
	}
}

// 请求里不能丢历史工具调用（assistant function_call + tool 结果 → function_call_output）。
func TestResponsesRequestToolHistory(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()

	o := NewOpenAI(srv.URL+"/v1", "", "m")
	o.SetAPIMode("responses")
	msgs := []agent.Message{
		{Role: agent.RoleUser, Content: "看主机名"},
		{Role: agent.RoleAssistant, Kind: agent.KindToolCall, Content: `{"action":"tool","tool":"bash","args":"{}"}`,
			ToolCalls: []agent.ToolCallRef{{ID: "call_1", Name: "bash", Args: `{"command":"hostname"}`}}},
		{Role: agent.RoleUser, Kind: agent.KindToolResult, Content: "myhost", ToolCallID: "call_1"},
	}
	if _, err := o.ChatWithToolsCtx(context.Background(), msgs, []plugins.Tool{{Name: "bash"}}); err != nil {
		t.Fatal(err)
	}
	input, _ := got["input"].([]any)
	var sawCall, sawOut bool
	for _, raw := range input {
		it, _ := raw.(map[string]any)
		switch it["type"] {
		case "function_call":
			sawCall = true
			if it["call_id"] != "call_1" || it["name"] != "bash" || it["arguments"] != `{"command":"hostname"}` {
				t.Errorf("function_call = %v", it)
			}
		case "function_call_output":
			sawOut = true
			if it["call_id"] != "call_1" || it["output"] != "myhost" {
				t.Errorf("function_call_output = %v", it)
			}
		}
	}
	if !sawCall || !sawOut {
		t.Fatalf("missing function_call/function_call_output: %v", got["input"])
	}
}

// 流式纯文本：content delta 回调 + response.completed usage + reply 包装。
func TestResponsesStreamText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		b, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(b, &req)
		if req["stream"] != true {
			t.Errorf("stream = %v, want true", req["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		events := []string{
			`{"type":"response.created","response":{"id":"r","status":"in_progress","output":[]}}`,
			`{"type":"response.in_progress","response":{"id":"r","status":"in_progress","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
			`{"type":"response.content_part.added","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
			`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"你好"}`,
			`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"，世界"}`,
			`{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"你好，世界"}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"你好，世界"}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
			fl.Flush()
		}
	}))
	defer srv.Close()

	o := NewOpenAI(srv.URL+"/v1", "", "m")
	o.SetAPIMode("responses")
	var got []string
	var gotUsage *agent.Usage
	reply, err := o.ChatStream([]agent.Message{{Role: agent.RoleUser, Content: "hi"}}, func(d agent.StreamDelta) {
		if d.Content != "" {
			got = append(got, d.Content)
		}
		if d.Usage != nil {
			gotUsage = d.Usage
		}
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if strings.Join(got, "") != "你好，世界" {
		t.Errorf("content deltas = %v", got)
	}
	want := `{"action":"reply","text":"你好，世界"}`
	if reply != want {
		t.Errorf("reply = %q, want %q", reply, want)
	}
	if gotUsage == nil || gotUsage.PromptTokens != 10 || gotUsage.CompletionTokens != 5 {
		t.Errorf("stream usage = %+v", gotUsage)
	}
	if u := o.LastUsage(); u == nil || u.PromptTokens != 10 {
		t.Errorf("LastUsage = %+v", u)
	}
}

// 流式工具调用：output_item.added + arguments.delta + completed 的最终 output（权威）。
func TestResponsesStreamToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		events := []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_1","type":"function_call","status":"in_progress","call_id":"call_1","name":"bash","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"command\":"}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"\"hostname\"}"}`,
			`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"arguments":"{\"command\":\"hostname\"}"}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{\"command\":\"hostname\"}"}],"usage":{"input_tokens":20,"output_tokens":8,"total_tokens":28}}}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
			fl.Flush()
		}
	}))
	defer srv.Close()

	o := NewOpenAI(srv.URL+"/v1", "", "m")
	o.SetAPIMode("responses")
	reply, err := o.ChatWithToolsStream(
		[]agent.Message{{Role: agent.RoleUser, Content: "看主机名"}},
		[]plugins.Tool{{Name: "bash", Description: "run bash"}},
		nil,
	)
	if err != nil {
		t.Fatalf("ChatWithToolsStream: %v", err)
	}
	if !strings.Contains(reply, `"action":"tool"`) || !strings.Contains(reply, `"tool":"bash"`) {
		t.Fatalf("reply not tool-call text: %s", reply)
	}
	if !strings.Contains(reply, "hostname") {
		t.Errorf("reply missing arguments: %s", reply)
	}
	if !strings.Contains(reply, "call_1") {
		t.Errorf("reply missing call id: %s", reply)
	}
	if u := o.LastUsage(); u == nil || u.PromptTokens != 20 || u.CompletionTokens != 8 {
		t.Errorf("LastUsage = %+v", u)
	}
}

// 流式思考：reasoning_text.delta → onToken.Thinking。
func TestResponsesStreamThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		events := []string{
			`{"type":"response.reasoning_text.delta","item_id":"rs_1","output_index":0,"delta":"先想"}`,
			`{"type":"response.reasoning_text.delta","item_id":"rs_1","output_index":0,"delta":"一下"}`,
			`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"delta":"42"}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"42"}]}]}}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
			fl.Flush()
		}
	}))
	defer srv.Close()

	o := NewOpenAI(srv.URL+"/v1", "", "m")
	o.SetAPIMode("responses")
	var thinking, content string
	_, err := o.ChatStream([]agent.Message{{Role: agent.RoleUser, Content: "hi"}}, func(d agent.StreamDelta) {
		thinking += d.Thinking
		content += d.Content
	})
	if err != nil {
		t.Fatal(err)
	}
	if thinking != "先想一下" {
		t.Errorf("thinking = %q, want 先想一下", thinking)
	}
	if content != "42" {
		t.Errorf("content = %q, want 42", content)
	}
}

// chat 模式仍是默认：APIMode 未设置时必须打 /chat/completions（不能删老路径）。
func TestDefaultModeStillUsesChatCompletions(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL+"/v1", "", "m")
	if _, err := o.Chat([]agent.Message{{Role: agent.RoleUser, Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/chat/completions" {
		t.Fatalf("default mode path = %q, want /v1/chat/completions", path)
	}
}
