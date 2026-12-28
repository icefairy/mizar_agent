package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeSendAPI 只实现 token + 发消息两条接口，记录收到的 (receive_id, msg_type)。
type fakeSendAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	sent []map[string]any // 解析后的 body
}

func newFakeSendAPI(t *testing.T) *fakeSendAPI {
	t.Helper()
	f := &fakeSendAPI{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "tenant_access_token": "t-fake", "expire": 7200,
			})
		default:
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.mu.Lock()
			f.sent = append(f.sent, m)
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"message_id": "om_1"},
			})
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSendAPI) bodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.sent...)
}

// 配置驱动的一次性发送：读 gateway.json → 直接调开放平台发消息（不需要 gateway 进程）。
func TestSenderSendsWithConfigCredentials(t *testing.T) {
	api := newFakeSendAPI(t)
	cfg := &Config{Feishu: &FeishuConfig{
		Enabled: true, AppID: "cli_x", AppSecret: "s",
		HomeChannel: "oc_home", BaseURL: api.srv.URL,
	}}
	s, err := NewSenderFromConfig(cfg)
	if err != nil {
		t.Fatalf("建发送器失败: %v", err)
	}
	if s.HomeChannel() != "oc_home" {
		t.Fatalf("home_channel 应来自配置: %q", s.HomeChannel())
	}
	if err := s.Send("", "**粗体**消息"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	bs := api.bodies()
	if len(bs) != 1 {
		t.Fatalf("应发 1 条，实际 %d", len(bs))
	}
	if bs[0]["receive_id"] != "oc_home" {
		t.Fatalf("未传 chatID 时应发到 home_channel，实际 %v", bs[0]["receive_id"])
	}
	if bs[0]["msg_type"] != "interactive" {
		t.Fatalf("markdown 应走卡片 interactive，实际 %v", bs[0]["msg_type"])
	}
}

// 指定 chat_id 时发到指定会话（多会话/多机器人定位的核心）。
func TestSenderHonorsExplicitChatID(t *testing.T) {
	api := newFakeSendAPI(t)
	cfg := &Config{Feishu: &FeishuConfig{AppID: "cli_x", AppSecret: "s", HomeChannel: "oc_home", BaseURL: api.srv.URL}}
	s, _ := NewSenderFromConfig(cfg)
	if err := s.Send("oc_other", "hi"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if got := api.bodies()[0]["receive_id"]; got != "oc_other" {
		t.Fatalf("应发到显式 chat_id，实际 %v", got)
	}
}

// 既没 chat_id 也没 home_channel：报错且说清怎么查 chat_id。
func TestSenderWithoutTargetErrors(t *testing.T) {
	cfg := &Config{Feishu: &FeishuConfig{AppID: "cli_x", AppSecret: "s"}}
	s, err := NewSenderFromConfig(cfg)
	if err != nil {
		t.Fatalf("建发送器失败: %v", err)
	}
	err = s.Send("", "hi")
	if err == nil {
		t.Fatal("没有目标会话时应报错")
	}
	if !strings.Contains(err.Error(), "/id") {
		t.Fatalf("错误信息应提示用 /id 查 chat_id: %v", err)
	}
}

// 没凭据时的报错要可执行（提示 -gw-scan）。
func TestNewSenderWithoutCredentials(t *testing.T) {
	if _, err := NewSenderFromConfig(&Config{}); err == nil {
		t.Fatal("没凭据应报错")
	} else if !strings.Contains(err.Error(), "gw-scan") {
		t.Fatalf("错误信息应提示 -gw-scan: %v", err)
	}
}

// 长文自动分块并编号 (i/n)。
func TestSplitForSendNumbersChunks(t *testing.T) {
	long := strings.Repeat("字", 5000)
	chunks := splitForSend(long, 3600)
	if len(chunks) != 2 {
		t.Fatalf("应切成 2 块，实际 %d", len(chunks))
	}
	if !strings.HasPrefix(chunks[0], "(1/2)") || !strings.HasPrefix(chunks[1], "(2/2)") {
		t.Fatalf("分块应带编号: %q / %q", chunks[0][:8], chunks[1][:8])
	}
	if short := splitForSend("短文本", 3600); len(short) != 1 || short[0] != "短文本" {
		t.Fatalf("短文不该分块/加编号: %v", short)
	}
}

// -gw-chats 用的 KnownChats：从会话索引里解析 chat_id（索引形如 feishu:dm:<chat_id>）。
func TestKnownChatsParsesSessionIndex(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gateway.json")
	if err := os.WriteFile(cfgPath, []byte(`{"feishu":{"app_id":"a","app_secret":"b","home_channel":"oc_home"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	idx := `{"by_key":{"feishu:dm:oc_1":"conv1","feishu:group:oc_2:ou_9":"conv2","feishu:dm:oc_1":"dup"}}`
	if err := os.WriteFile(filepath.Join(dir, "gateway-sessions.json"), []byte(idx), 0o644); err != nil {
		t.Fatal(err)
	}
	home, chats, err := KnownChats(cfgPath)
	if err != nil {
		t.Fatalf("KnownChats 失败: %v", err)
	}
	if home != "oc_home" {
		t.Fatalf("home_channel 应读出: %q", home)
	}
	ids := map[string]string{}
	for _, c := range chats {
		ids[c.ChatID] = c.ChatType
	}
	if ids["oc_1"] != "dm" || ids["oc_2"] != "group" {
		t.Fatalf("应解析出 2 个会话（chat_id 去重）: %v", ids)
	}
}
