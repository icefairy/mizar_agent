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

// mediaAPI 假飞书服务：资源下载 / 图片与文件上传 / 发消息。
type mediaAPI struct {
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []string
	bodies map[string]string // 路径 → 最后一次 body（发消息用）
}

func newMediaAPI(t *testing.T) *mediaAPI {
	t.Helper()
	m := &mediaAPI{bodies: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.calls = append(m.calls, r.Method+" "+r.URL.Path)
		m.bodies[r.URL.Path] = string(body)
		m.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-fake", "expire": 7200})
		case strings.Contains(r.URL.Path, "/resources/"):
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("file-body-123"))
		case strings.HasSuffix(r.URL.Path, "/im/v1/images"):
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"image_key": "img_k"}})
		case strings.HasSuffix(r.URL.Path, "/im/v1/files"):
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"file_key": "file_k"}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_x"}})
		}
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mediaAPI) adapter() *FeishuAdapter {
	a := NewFeishu(&FeishuConfig{AppID: "cli_x", AppSecret: "s"}, "feishu", nil, func(string, ...any) {})
	a.base = m.srv.URL
	return a
}

func (m *mediaAPI) hasCall(p string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.calls {
		if c == p {
			return true
		}
	}
	return false
}

// FetchResource 下载附件到 ~/.mizar/gateway-files/ 并返回绝对路径。
func TestFeishuFetchResourceSavesFile(t *testing.T) {
	t.Setenv("MIZAR_HOME", t.TempDir())
	api := newMediaAPI(t)
	ad := api.adapter()
	path, err := ad.FetchResource("om_1", "file_v3_abc", "file", "报告.txt")
	if err != nil {
		t.Fatalf("下载失败: %v", err)
	}
	if !strings.HasPrefix(path, FilesDir()) {
		t.Fatalf("应落在 gateway-files 目录: %s", path)
	}
	if !strings.Contains(filepath.Base(path), "报告") && !strings.Contains(filepath.Base(path), "_") {
		t.Fatalf("文件名应带原名或 message_id 前缀: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "file-body-123" {
		t.Fatalf("落盘内容不对: %q err=%v", data, err)
	}
	if !api.hasCall("GET /open-apis/im/v1/messages/om_1/resources/file_v3_abc") {
		t.Fatalf("下载接口路径不对: %v", api.calls)
	}
}

// notifyWithMedia 把本地路径拼进正文投递（Agent 从正文里拿路径去 read）。
func TestNotifyWithMediaInjectsPath(t *testing.T) {
	t.Setenv("MIZAR_HOME", t.TempDir())
	api := newMediaAPI(t)
	var got Inbound
	ad := api.adapter()
	ad.notify = func(in Inbound) { got = in }
	ad.notifyWithMedia(Inbound{
		Platform: "feishu", ID: "om_1", ChatID: "oc_1", ChatType: "dm", UserID: "ou_a",
		Media: []InboundMedia{{Kind: "file", Key: "file_v3_abc", Name: "报告.txt"}},
	})
	if !strings.Contains(got.Text, FilesDir()) {
		t.Fatalf("正文应包含本地路径: %q", got.Text)
	}
	if !strings.Contains(got.Text, "read") {
		t.Fatalf("正文应提示用 read 工具: %q", got.Text)
	}
	if got.ID != "om_1" || got.ChatID != "oc_1" {
		t.Fatalf("投递的消息字段应保留: %+v", got)
	}
}

// SendFile：图片走 im/v1/images + msg_type=image；其它走 im/v1/files + msg_type=file。
func TestFeishuSendFileImageAndDoc(t *testing.T) {
	api := newMediaAPI(t)
	ad := api.adapter()
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ad.SendFile("oc_1", img); err != nil {
		t.Fatalf("发图片失败: %v", err)
	}
	if !api.hasCall("POST /open-apis/im/v1/images") {
		t.Fatalf("图片应走 images 上传: %v", api.calls)
	}
	if b := api.bodies["/open-apis/im/v1/messages"]; !strings.Contains(b, `"msg_type":"image"`) || !strings.Contains(b, "img_k") {
		t.Fatalf("应发 image 消息且带 image_key: %s", b)
	}

	doc := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(doc, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ad.SendFile("oc_1", doc); err != nil {
		t.Fatalf("发文件失败: %v", err)
	}
	if !api.hasCall("POST /open-apis/im/v1/files") {
		t.Fatalf("文件应走 files 上传: %v", api.calls)
	}
	if b := api.bodies["/open-apis/im/v1/messages"]; !strings.Contains(b, `"msg_type":"file"`) || !strings.Contains(b, "file_k") {
		t.Fatalf("应发 file 消息且带 file_key: %s", b)
	}
}

func TestFeishuSendFileRejectsMissingOrDir(t *testing.T) {
	api := newMediaAPI(t)
	ad := api.adapter()
	if err := ad.SendFile("oc_1", filepath.Join(t.TempDir(), "nope.txt")); err == nil {
		t.Fatal("不存在的文件应报错")
	}
	if err := ad.SendFile("oc_1", t.TempDir()); err == nil {
		t.Fatal("目录应报错")
	}
}
