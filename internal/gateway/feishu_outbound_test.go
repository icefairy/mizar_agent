package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeFeishuAPI 记录出站请求（路径/方法/body），用来断言 msg_type、content 与 URL。
type fakeFeishuAPI struct {
	srv       *httptest.Server
	calls     []string // "POST /open-apis/..."
	lastBody  string
	cardFails atomic.Bool // 让卡片被拒（验证降级链）
	postFails atomic.Bool // 让 post 也被拒（验证纯文本兜底）
}

func newFakeFeishuAPI(t *testing.T) *fakeFeishuAPI {
	t.Helper()
	f := &fakeFeishuAPI{}
	mux := http.NewServeMux()
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.lastBody = string(body)
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-fake", "expire": 7200})
		case f.cardFails.Load() && strings.Contains(string(body), `"msg_type":"interactive"`):
			json.NewEncoder(w).Encode(map[string]any{
				"code": 230099, "msg": "Failed to create card content",
			})
		case f.postFails.Load() && strings.Contains(string(body), `"msg_type":"post"`):
			json.NewEncoder(w).Encode(map[string]any{
				"code": 230001, "msg": "content format of the post type is incorrect",
			})
		case strings.Contains(r.URL.Path, "/reactions"):
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"reaction_id": "rc_fake"},
			})
		default:
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"message_id": "om_fake"},
			})
		}
	}
	mux.HandleFunc("/", handler)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeFeishuAPI) adapter() *FeishuAdapter {
	a := NewFeishu(&FeishuConfig{AppID: "cli_x", AppSecret: "s"}, "feishu", nil, func(string, ...any) {})
	a.base = f.srv.URL
	return a
}

// markdown 消息以卡片（interactive）发出，内含 markdown 组件。
func TestFeishuSendUsesCard(t *testing.T) {
	f := newFakeFeishuAPI(t)
	ad := f.adapter()
	if err := ad.Send("oc_1", "# 标题\n**粗体**"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	var body struct {
		MsgType string `json:"msg_type"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal([]byte(f.lastBody), &body)
	if body.MsgType != "interactive" {
		t.Fatalf("应以卡片发送，实际 msg_type=%s", body.MsgType)
	}
	if !strings.Contains(body.Content, `"tag":"markdown"`) {
		t.Fatalf("卡片 content 里应有 markdown 组件: %s", body.Content)
	}
}

// 纯文本消息也走卡片（统一承载，便于原地更新）。
func TestFeishuSendPlainAlsoCard(t *testing.T) {
	f := newFakeFeishuAPI(t)
	ad := f.adapter()
	if err := ad.Send("oc_1", "就是一句普通话"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if !strings.Contains(f.lastBody, `"msg_type":"interactive"`) {
		t.Fatalf("纯文本也应走卡片: %s", f.lastBody)
	}
}

// 卡片被拒 → 降级 post；post 也被拒 → 纯文本。
func TestFeishuSendCardFallsBackToText(t *testing.T) {
	f := newFakeFeishuAPI(t)
	ad := f.adapter()
	f.cardFails.Store(true)
	if err := ad.Send("oc_1", "**粗体**文本"); err != nil {
		t.Fatalf("降级到 post 后应发送成功: %v", err)
	}
	if !strings.Contains(f.lastBody, `"msg_type":"post"`) {
		t.Fatalf("应降级为 post: %s", f.lastBody)
	}
	f.postFails.Store(true)
	if err := ad.Send("oc_1", "**粗体**文本"); err != nil {
		t.Fatalf("降级到 text 后应发送成功: %v", err)
	}
	if !strings.Contains(f.lastBody, `"msg_type":"text"`) {
		t.Fatalf("应降级为 text: %s", f.lastBody)
	}
}

// SendMessage 发卡片并返回 message_id；EditMessage 用 PATCH 更新卡片。
func TestFeishuSendMessageAndEdit(t *testing.T) {
	f := newFakeFeishuAPI(t)
	ad := f.adapter()
	id, err := ad.SendMessage("oc_1", "内容")
	if err != nil || id != "om_fake" {
		t.Fatalf("SendMessage 应返回 message_id，实际 %q err=%v", id, err)
	}
	if !strings.Contains(f.lastBody, `"msg_type":"interactive"`) {
		t.Fatalf("SendMessage 应发卡片: %s", f.lastBody)
	}
	if err := ad.EditMessage("om_fake", "**新**内容"); err != nil {
		t.Fatalf("EditMessage 失败: %v", err)
	}
	last := f.calls[len(f.calls)-1]
	if last != "PATCH /open-apis/im/v1/messages/om_fake" {
		t.Fatalf("卡片编辑应走 PATCH，实际: %s", last)
	}
	if !strings.Contains(f.lastBody, `"content"`) || !strings.Contains(f.lastBody, "update_multi") {
		t.Fatalf("PATCH body 应是卡片 content: %s", f.lastBody)
	}
}

// 「正在处理」表情：加在用户消息上，跑完用 reaction_id 删掉。
func TestFeishuReactionLifecycle(t *testing.T) {
	f := newFakeFeishuAPI(t)
	ad := f.adapter()
	rid, err := ad.AddReaction("om_user", "Typing")
	if err != nil || rid != "rc_fake" {
		t.Fatalf("AddReaction 应返回 reaction_id，实际 %q err=%v", rid, err)
	}
	if !strings.Contains(f.lastBody, `"emoji_type":"Typing"`) {
		t.Fatalf("body 里应有 emoji_type: %s", f.lastBody)
	}
	if err := ad.RemoveReaction("om_user", "rc_fake"); err != nil {
		t.Fatalf("RemoveReaction 失败: %v", err)
	}
	last := f.calls[len(f.calls)-1]
	if last != "DELETE /open-apis/im/v1/messages/om_user/reactions/rc_fake" {
		t.Fatalf("删除表情路径不对: %s", last)
	}
}

// 适配器实现了流式所需的全部可选接口（否则网关不会启用流式/表情）。
func TestFeishuImplementsStreamInterfaces(t *testing.T) {
	ad := &FeishuAdapter{}
	if _, ok := any(ad).(Messenger); !ok {
		t.Error("应实现 Messenger")
	}
	if _, ok := any(ad).(Editor); !ok {
		t.Error("应实现 Editor")
	}
	if _, ok := any(ad).(ReplierID); !ok {
		t.Error("应实现 ReplierID")
	}
	if _, ok := any(ad).(Reactor); !ok {
		t.Error("应实现 Reactor")
	}
}
