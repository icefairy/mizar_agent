package gateway

// 飞书收发文件/图片。
//
// 收：im.message.receive_v1 里的 image/file/audio/media 消息只带资源 key；
// 用 GET /open-apis/im/v1/messages/:message_id/resources/:file_key?type=file|image
// 把二进制拉下来落到 ~/.mizar/gateway-files/，再把绝对路径拼进给 Agent 的正文
// （Agent 用 read 工具读；图片可配 image_describe 看）。
// 下载放在 goroutine 里：事件要在 3 秒内 ACK，不能把下载塞进入站链路。
//
// 发：先 POST /open-apis/im/v1/images（图片）或 /im/v1/files（其它文件）上传拿
// key，再发 msg_type=image / file 的消息。入口有两个：内置工具 im_send_file
// （Agent 主动发）与网关斜杠命令 /send <路径>。
//
// 权限：都用 im:resource（扫码建的应用已带，实测上传/下载均通）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxMediaBytes 附件大小上限（30MB，与飞书上传接口同量级）。
const maxMediaBytes = 30 << 20

// mediaHTTPTimeout 传文件用的超时（比普通 REST 的 15s 长）。
const mediaHTTPTimeout = 120 * time.Second

// FilesDir 网关落盘入站附件的目录（~/.mizar/gateway-files）。
func FilesDir() string { return filepath.Join(configDir(), "gateway-files") }

// notifyWithMedia 附件消息：先把文件/图片下载到本地，再把本地路径拼进正文投递。
func (a *FeishuAdapter) notifyWithMedia(in Inbound) {
	var lines []string
	if t := strings.TrimSpace(in.Text); t != "" {
		lines = append(lines, t)
	}
	for _, m := range in.Media {
		path, err := a.FetchResource(in.ID, m.Key, m.Kind, m.Name)
		if err != nil {
			a.logf("下载%s失败（key=%s）: %v", mediaLabel(m.Kind), m.Key, err)
			lines = append(lines, fmt.Sprintf("[用户发来%s，但下载失败了：%v]", mediaLabel(m.Kind), err))
			continue
		}
		lines = append(lines, mediaPromptLine(m, path))
	}
	in.Text = strings.Join(lines, "\n")
	a.notify(in)
}

func mediaLabel(kind string) string {
	if kind == "image" {
		return "图片"
	}
	return "文件"
}

// mediaPromptLine 给 Agent 看的附件说明（本地路径 + 名字 + 大小 + 用什么读）。
func mediaPromptLine(m InboundMedia, path string) string {
	name := m.Name
	if name == "" {
		name = filepath.Base(path)
	}
	size := ""
	if fi, err := os.Stat(path); err == nil {
		size = "，" + humanSize(fi.Size())
	}
	hint := "可用 read 工具读取这个路径"
	if m.Kind == "image" {
		hint = "图片可用 image_describe 工具查看"
	}
	return fmt.Sprintf("[用户发来%s：%s（%s%s）。%s]", mediaLabel(m.Kind), path, name, size, hint)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// FetchResource 下载消息里的附件到 ~/.mizar/gateway-files/，返回本地绝对路径。
//
// 接口：GET /open-apis/im/v1/messages/:message_id/resources/:file_key?type=file|image
func (a *FeishuAdapter) FetchResource(messageID, fileKey, kind, name string) (string, error) {
	if messageID == "" || fileKey == "" {
		return "", fmt.Errorf("缺少 message_id 或 file_key")
	}
	typ := "file"
	if kind == "image" {
		typ = "image"
	}
	apiPath := "/open-apis/im/v1/messages/" + url.PathEscape(messageID) +
		"/resources/" + url.PathEscape(fileKey) + "?type=" + typ
	data, ct, err := a.imGetBinary(apiPath)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = fileKey
	}
	if kind == "image" && filepath.Ext(name) == "" {
		name += extFromContentType(ct)
	}
	name = sanitizeFileName(name)
	dir := FilesDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// message_id 前缀：同名文件/同一文件重发不会互相覆盖
	prefix := messageID
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	dst := filepath.Join(dir, prefix+"_"+name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(dst); err == nil {
		return abs, nil
	}
	return dst, nil
}

// imGetBinary 带 token 的 GET，拿二进制响应（图片/文件资源）。
func (a *FeishuAdapter) imGetBinary(apiPath string) ([]byte, string, error) {
	tok, err := a.tokenFor(context.Background())
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequest(http.MethodGet, a.base+apiPath, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{Timeout: mediaHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, "", fmt.Errorf("下载失败 HTTP %d: %s", resp.StatusCode,
			truncate(strings.TrimSpace(string(raw)), 200))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxMediaBytes {
		return nil, "", fmt.Errorf("文件超过 %d MB 上限", maxMediaBytes>>20)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// SendFile 把本机文件/图片发到会话：图片走 im/v1/images + msg_type=image，
// 其它走 im/v1/files + msg_type=file。
func (a *FeishuAdapter) SendFile(chatID, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("文件路径为空")
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("这是目录不是文件: %s", path)
	}
	if fi.Size() == 0 {
		return fmt.Errorf("文件是空的: %s", path)
	}
	if fi.Size() > maxMediaBytes {
		return fmt.Errorf("文件 %s 超过 %d MB 上限（%s）", filepath.Base(path), maxMediaBytes>>20, humanSize(fi.Size()))
	}
	if isImageFile(path) {
		key, err := a.uploadImage(path)
		if err != nil {
			return err
		}
		content, _ := json.Marshal(map[string]string{"image_key": key})
		return a.sendPrebuilt(chatID, "image", string(content))
	}
	key, err := a.uploadFile(path)
	if err != nil {
		return err
	}
	content, _ := json.Marshal(map[string]string{"file_key": key})
	return a.sendPrebuilt(chatID, "file", string(content))
}

// sendPrebuilt 发一条 body 已经准备好的消息（图片/文件用）。
func (a *FeishuAdapter) sendPrebuilt(chatID, msgType, content string) error {
	body, _ := json.Marshal(map[string]any{
		"receive_id": chatID,
		"msg_type":   msgType,
		"content":    content,
	})
	_, err := a.imCall(http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=chat_id", body)
	return err
}

// uploadImage 上传图片拿 image_key（POST /open-apis/im/v1/images）。
func (a *FeishuAdapter) uploadImage(path string) (string, error) {
	data, err := a.uploadMultipart("/open-apis/im/v1/images", "image",
		map[string]string{"image_type": "message"}, path)
	if err != nil {
		return "", err
	}
	var out struct {
		ImageKey string `json:"image_key"`
	}
	_ = json.Unmarshal(data, &out)
	if out.ImageKey == "" {
		return "", fmt.Errorf("图片上传成功但未返回 image_key")
	}
	return out.ImageKey, nil
}

// uploadFile 上传文件拿 file_key（POST /open-apis/im/v1/files）。
func (a *FeishuAdapter) uploadFile(path string) (string, error) {
	data, err := a.uploadMultipart("/open-apis/im/v1/files", "file",
		map[string]string{"file_type": "stream", "file_name": filepath.Base(path)}, path)
	if err != nil {
		return "", err
	}
	var out struct {
		FileKey string `json:"file_key"`
	}
	_ = json.Unmarshal(data, &out)
	if out.FileKey == "" {
		return "", fmt.Errorf("文件上传成功但未返回 file_key")
	}
	return out.FileKey, nil
}

// uploadMultipart 发一个 multipart/form-data 上传请求，返回响应里的 data 字段。
func (a *FeishuAdapter) uploadMultipart(apiPath, field string, fields map[string]string, filePath string) (json.RawMessage, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	fw, err := mw.CreateFormFile(field, filepath.Base(filePath))
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(fw, f); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	tok, err := a.tokenFor(context.Background())
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, a.base+apiPath, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := &http.Client{Timeout: mediaHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.Code != 0 {
		return nil, fmt.Errorf("上传失败 code=%d msg=%s", out.Code, out.Msg)
	}
	return out.Data, nil
}

func isImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".ico", ".tif", ".tiff":
		return true
	}
	return false
}

// sanitizeFileName 文件名只留安全字符（字母数字 . - _），其它替换成下划线。
func sanitizeFileName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "file"
	}
	var sb strings.Builder
	for _, r := range name {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z',
			r == '.', r == '-', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteRune('_')
		}
	}
	out := sb.String()
	if rs := []rune(out); len(rs) > 80 {
		out = string(rs[:80])
	}
	return out
}

func extFromContentType(ct string) string {
	ct = strings.ToLower(ct)
	switch {
	case strings.Contains(ct, "png"):
		return ".png"
	case strings.Contains(ct, "gif"):
		return ".gif"
	case strings.Contains(ct, "webp"):
		return ".webp"
	case strings.Contains(ct, "bmp"):
		return ".bmp"
	default:
		return ".jpg"
	}
}
