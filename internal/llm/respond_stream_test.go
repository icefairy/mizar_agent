package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mizar/internal/agent"
)

// respond 工具调用的参数增量必须流式透传，否则 UI/IM 收不到任何内容
// （2026-12-17 实测：飞书里让写长故事，最后一次性刷出一整段）。
func TestStreamRespondToolCallForwardsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []string{
			// 名字先到，参数分片到达（模拟真实 OpenAI SSE）
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"respond","arguments":""}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"text\":\"第一段"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"继续写\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAI(srv.URL+"/v1", "", "test-model")
	var deltas []string
	_, err := client.ChatWithToolsStreamCtx(context.Background(),
		[]agent.Message{{Role: "user", Content: "写个长故事"}}, nil, func(d agent.StreamDelta) {
			if d.Content != "" {
				deltas = append(deltas, d.Content)
			}
		})
	if err != nil {
		t.Fatalf("流式调用失败: %v", err)
	}

	// 把透传出来的协议增量喂给提取器：应当能看到逐步增长的可显示文本。
	var e agent.StreamTextExtractor
	var shown strings.Builder
	for _, d := range deltas {
		shown.WriteString(e.Feed(d))
	}
	if got := shown.String(); got != "第一段继续写" {
		t.Fatalf("应流式透传出完整正文，实际 %q（原始分片 %#v）", got, deltas)
	}
	if len(deltas) < 2 {
		t.Fatalf("应当分成多个增量透传，实际只有 %d 片: %#v", len(deltas), deltas)
	}
}

// 非 respond 的工具调用不该被当成答复透传出去（否则用户会看到噪音）。
func TestStreamOtherToolCallNotForwarded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"bash","arguments":""}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"text\":\"不要显示这个\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAI(srv.URL+"/v1", "", "test-model")
	var content string
	if _, err := client.ChatWithToolsStreamCtx(context.Background(),
		[]agent.Message{{Role: "user", Content: "x"}}, nil, func(d agent.StreamDelta) {
			content += d.Content
		}); err != nil {
		t.Fatalf("流式调用失败: %v", err)
	}
	if content != "" {
		t.Fatalf("非 respond 工具调用的参数不该透传: %q", content)
	}
}

func TestRespondTextRaw(t *testing.T) {
	cases := []struct {
		name, raw, want string
	}{
		{"半截（引号未闭合）", `{"text":"你好`, "你好"},
		{"完整", `{"text":"你好"}`, "你好"},
		{"转义原样保留", `{"text":"a\"b\nc"}`, `a\"b\nc`},
		{"无 text 字段", `{"other":"x"}`, ""},
		{"带空格", `{ "text" : "x" }`, "x"},
	}
	for _, c := range cases {
		if got := respondTextRaw(c.raw); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// 名字晚于参数到达（极端分片顺序）也要能补发已到的正文。
func TestRespondStreamLateName(t *testing.T) {
	var rs respondStream
	if got := rs.feed(`{"text":"abc"}`); got != "{\"action\":\"reply\",\"text\":\"abc" {
		t.Fatalf("首片应带协议前缀，实际 %q", got)
	}
	if got := rs.feed(`{"text":"abcdef"}`); got != "def" {
		t.Fatalf("后续只该发增量，实际 %q", got)
	}
	if got := rs.finish(); got != `"}` {
		t.Fatalf("收尾应闭合协议 JSON，实际 %q", got)
	}
}
