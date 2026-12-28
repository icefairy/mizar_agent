package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"mizar/internal/gateway"
	"mizar/internal/systask"
)

type notifyFakeAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	msgs []string
}

func newNotifyFakeAPI(t *testing.T) *notifyFakeAPI {
	t.Helper()
	f := &notifyFakeAPI{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-fake", "expire": 7200})
			return
		}
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		// 正文在 content 里（JSON 字符串）：text 消息取 text；卡片取 body.elements[].content
		var content string
		if c, ok := m["content"].(string); ok {
			content = c
			var inner map[string]any
			if json.Unmarshal([]byte(c), &inner) == nil {
				if t, _ := inner["text"].(string); t != "" {
					content = t
				} else if body, ok := inner["body"].(map[string]any); ok {
					if els, ok := body["elements"].([]any); ok {
						var sb strings.Builder
						for _, e := range els {
							if em, ok := e.(map[string]any); ok {
								if t, _ := em["content"].(string); t != "" {
									sb.WriteString(t)
								}
							}
						}
						content = sb.String()
					}
				}
			}
		}
		f.mu.Lock()
		f.msgs = append(f.msgs, content)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_1"}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *notifyFakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.msgs...)
}

func testNotifyTaskbook() *systask.TaskBook {
	return &systask.TaskBook{
		Name:         "agent-papers-monthly",
		Notify:       "oc_test",
		NotifyConfig: "", // 通过 -gw-config 传入
		Path:         "/tmp/agent-papers-monthly.md",
		Spec:         systask.Spec{},
	}
}

func writeTestGatewayCfg(t *testing.T, apiURL string) string {
	t.Helper()
	p := t.TempDir() + "/gateway.json"
	cfg := `{"feishu":{"enabled":true,"app_id":"cli_x","app_secret":"s","base_url":"` + apiURL + `"}}`
	if err := writeFileForTest(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFileForTest(p, content string) error {
	return os.WriteFile(p, []byte(content), 0644)
}

func errForTest(msg string) error { return errors.New(msg) }

// 三个推送路径（成功/失败/脚本原文）都必须带任务名；长文分块每块都带。
func TestNotifyTaskbookAlwaysIncludesName(t *testing.T) {
	api := newNotifyFakeAPI(t)
	cfg := writeTestGatewayCfg(t, api.srv.URL)
	tb := testNotifyTaskbook()

	notifyTaskbook(tb, "本月论文巡检完成，发现 3 篇", nil, cfg)
	notifyTaskbook(tb, "", errForTest("LLM 挂了"), cfg)
	notifyTaskbookRaw(tb, "脚本输出：一切正常", false, cfg)

	msgs := api.sent()
	if len(msgs) != 3 {
		t.Fatalf("应有 3 条消息，实际 %d: %v", len(msgs), msgs)
	}
	for i, m := range msgs {
		if !strings.Contains(m, "任务 **agent-papers-monthly**") {
			t.Errorf("第 %d 条缺任务名: %q", i+1, m)
		}
	}
	if !strings.Contains(msgs[0], "本月论文巡检完成") || !strings.Contains(msgs[1], "LLM 挂了") || !strings.Contains(msgs[2], "脚本输出") {
		t.Fatalf("正文丢失: %v", msgs)
	}
}

// 长文分块时每块都带任务名抬头（飞书里刷到任意一块都能认出任务）。
func TestNotifyTaskbookLongReplyHeaderPerChunk(t *testing.T) {
	api := newNotifyFakeAPI(t)
	cfg := writeTestGatewayCfg(t, api.srv.URL)
	tb := testNotifyTaskbook()
	notifyTaskbook(tb, strings.Repeat("论文摘要内容", 1000), nil, cfg)
	msgs := api.sent()
	if len(msgs) < 2 {
		t.Fatalf("长文应分块，实际 %d", len(msgs))
	}
	for i, m := range msgs {
		if !strings.Contains(m, "任务 **agent-papers-monthly**") {
			t.Errorf("第 %d 块缺任务名抬头: %q", i+1, m[:minInt(len(m), 80)])
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Sender.SetHeader 通用能力单测。
func TestSenderHeaderAppliesToEveryChunk(t *testing.T) {
	api := newNotifyFakeAPI(t)
	s, err := gateway.NewSenderFromConfig(&gateway.Config{Feishu: &gateway.FeishuConfig{
		Enabled: true, AppID: "cli_x", AppSecret: "s", BaseURL: api.srv.URL,
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.SetChat("oc_x")
	s.SetHeader("[HEADER]")
	if err := s.Send("", strings.Repeat("字", 5000)); err != nil {
		t.Fatal(err)
	}
	for i, m := range api.sent() {
		if !strings.HasPrefix(m, "[HEADER]\n") {
			t.Errorf("第 %d 块缺抬头: %q", i+1, m[:20])
		}
	}
}
