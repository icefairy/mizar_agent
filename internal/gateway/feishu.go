package gateway

// 飞书/Lark 适配器（长连接模式）。
//
// 为什么默认用长连接而不是 webhook：mizar 的定位是内网/离线单文件部署，
// webhook 要求公网回调地址 + 验签 + 防火墙放行；长连接由客户端主动出网建立
// WSS，无需公网 IP，也内置了通信加密，符合"拷一个二进制就能跑"的约束。
//
// 需要的飞书应用配置（开发者后台）：
//   - 企业自建应用，事件订阅方式选「使用长连接接收事件」；
//   - 订阅事件 im.message.receive_v1（接收消息）；
//   - 权限：im:message（读取与发送单聊/群聊消息）、im:message:send_as_bot、
//     im:chat（会话信息）；改完权限要发布一版应用才生效；
//   - 同 app_id 最多 50 个连接，且消息只投给其中一个连接（集群模式）——
//     所以别和别的机器人框架共用同一个应用，否则消息会被抢走。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// 飞书开放平台域名。
var feishuBases = map[string]string{
	"feishu": "https://open.feishu.cn",
	"lark":   "https://open.larksuite.com",
}

// FeishuAdapter 飞书长连接适配器。
type FeishuAdapter struct {
	appID     string
	appSecret string
	domain    string // feishu | lark
	base      string // API base（含 https://host）
	notify    func(Inbound)

	http   *http.Client
	ra     *retryAlarm
	token  atomic.Value // cachedToken
	botID  atomic.Value // string：机器人自己的 open_id（拿到后 @判定才精确）
	logf   func(string, ...any)
	stopCh chan struct{}

	mu   sync.Mutex
	conn *websocket.Conn
}

// cachedToken 缓存的 tenant_access_token。
type cachedToken struct {
	token     string
	expiresAt time.Time
}

// NewFeishu 创建适配器。cfg 需含 AppID/AppSecret。
func NewFeishu(cfg *FeishuConfig, domain string, notify func(Inbound), logf func(string, ...any)) *FeishuAdapter {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if domain == "" {
		domain = "feishu"
	}
	base, ok := feishuBases[domain]
	if !ok {
		base = feishuBases["feishu"]
	}
	// 专有云/私有化部署：显式配了 BaseURL 就以它为准（去掉尾斜杠避免双斜杠）。
	if u := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); u != "" {
		base = u
	}
	return &FeishuAdapter{
		appID:     cfg.AppID,
		appSecret: cfg.AppSecret,
		domain:    domain,
		base:      base,
		notify:    notify,
		http:      &http.Client{Timeout: 15 * time.Second},
		ra:        newRetryAlarm(),
		logf:      logf,
		stopCh:    make(chan struct{}),
	}
}

// Name 平台名。
func (a *FeishuAdapter) Name() string { return "feishu" }

// Stop 请求关停（中断 Serve 的重连循环）。
func (a *FeishuAdapter) Stop() {
	select {
	case <-a.stopCh:
	default:
		close(a.stopCh)
	}
	a.mu.Lock()
	c := a.conn
	a.conn = nil
	a.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// ============================================================================
// 长连接主循环
// ============================================================================

// Serve 建立并维持长连接，断线自动重连，直到 ctx 取消或 Stop。
func (a *FeishuAdapter) Serve(ctx context.Context) error {
	interval := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.stopCh:
			return nil
		default:
		}
		err := a.runOnce(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-a.stopCh:
			return nil
		default:
		}
		if err != nil {
			a.logf("飞书长连接断开: %v（%s 后重连）", err, interval)
		}
		// 指数退避封顶 60s + 抖动，避免飞书侧故障时疯狂重连。
		sleepBackoff(ctx, a.stopCh, interval)
		if interval < time.Minute {
			interval *= 2
			if interval > time.Minute {
				interval = time.Minute
			}
		}
	}
}

// runOnce 一次完整连接：取 endpoint → 拨号 → 收包（含心跳），返回断开原因。
func (a *FeishuAdapter) runOnce(ctx context.Context) error {
	wsURL, cfg, err := a.fetchEndpoint(ctx)
	if err != nil {
		if hint := WSHint(err); hint != "" {
			return fmt.Errorf("获取长连接地址失败: %w\n      提示: %s", err, hint)
		}
		return fmt.Errorf("获取长连接地址失败: %w", err)
	}
	serviceID := serviceIDFrom(wsURL)
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err != nil {
		if resp != nil {
			// 飞书在升级失败时把原因放在自定义响应头里。
			if hs := resp.Header.Get("Handshake-Status"); hs != "" {
				return fmt.Errorf("握手失败 status=%s msg=%s autherrcode=%s",
					hs, resp.Header.Get("Handshake-Msg"), resp.Header.Get("Handshake-Autherrcode"))
			}
		}
		return fmt.Errorf("拨号失败: %w", err)
	}
	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.conn == conn {
			a.conn = nil
		}
		a.mu.Unlock()
		_ = conn.Close()
	}()

	a.logf("飞书长连接已建立 (service_id=%d, ping=%ds)", serviceID, cfg.PingInterval)
	// 尽力拿机器人自己的 open_id：拿到后「是否 @ 我」才判得准，
	// 拿不到（未开通讯录权限）时退化为「有 mention 就算」。失败不致命。
	if id, err := a.fetchBotOpenID(ctx); err != nil {
		a.logf("获取机器人 open_id 失败（群聊 @判定将退化为「有 @ 即响应」）: %v", err)
	} else if id != "" {
		a.botID.Store(id)
		a.logf("机器人 open_id: %s", id)
	}

	pingEvery := time.Duration(cfg.PingInterval) * time.Second
	if pingEvery <= 0 {
		pingEvery = 100 * time.Second
	}
	var writeMu sync.Mutex
	// 心跳间隔可被服务端在 pong 里改掉，心跳 goroutine 与本函数共享它。
	var intervalMu sync.Mutex
	send := func(f *Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(websocket.BinaryMessage, EncodeFrame(f))
	}

	// 心跳：首个 ping 立刻发（服务端据此确认客户端存活），之后按间隔发。
	// 用 quit 通知退出——不能在 goroutine 内外两侧 close 同一个通道（会 panic）。
	pingQuit := make(chan struct{})
	defer close(pingQuit)
	go func() {
		// 间隔可能在收到 pong 后被服务端改掉，用轮询而非长睡 ticker。
		for {
			if err := send(NewPingFrame(serviceID)); err != nil {
				return
			}
			intervalMu.Lock()
			wait := pingEvery
			intervalMu.Unlock()
			t := time.NewTimer(wait)
			select {
			case <-pingQuit:
				t.Stop()
				return
			case <-a.stopCh:
				t.Stop()
				return
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()

	r := newReassembler()
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if mt != websocket.BinaryMessage {
			continue // 协议只走 binary，text 一律忽略（与官方 SDK 一致）
		}
		f, err := DecodeFrame(data)
		if err != nil {
			a.logf("帧解码失败（忽略）: %v", err)
			continue
		}
		switch f.Method {
		case methodControl:
			if f.Header("type") == "pong" && len(f.Payload) > 0 {
				// 服务端可在 pong 里下发新配置（含心跳间隔），下一轮生效。
				var pc clientConfigPayload
				if json.Unmarshal(f.Payload, &pc) == nil && pc.PingInterval > 0 {
					newEvery := time.Duration(pc.PingInterval) * time.Second
					intervalMu.Lock()
					changed := newEvery != pingEvery
					if changed {
						pingEvery = newEvery
					}
					intervalMu.Unlock()
					if changed {
						a.logf("飞书下发新心跳间隔: %s", newEvery)
					}
				}
			}
		case methodData:
			payload, ok := r.push(f)
			if !ok {
				// 分片未齐：不 ACK，等后续包（齐了那一次再 ACK）。
				continue
			}
			start := time.Now()
			if f.Header("type") == "event" {
				if err := a.handleEvent(payload); err != nil {
					a.logf("事件处理失败: %v", err)
				}
			}
			// ACK 必须回：不回的话飞书会按 15s/5min/1h/6h 重推同一事件（最多 4 次），
			// 而重推 + 我们的 Agent 会表现为「同一个任务被跑了好几遍」。
			if err := send(AckFrameFor(f, int(time.Since(start).Milliseconds()))); err != nil {
				return err
			}
		}
	}
}

// sleepBackoff 等待 d，期间可被取消。
func sleepBackoff(ctx context.Context, stop <-chan struct{}, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	case <-stop:
	}
}

// fetchEndpoint 申请长连接地址。
//
// 注意：这个接口不带 Authorization 头，凭据在 body 里（大写驼峰字段名），
// 且路径不在 /open-apis 下——照抄普通 API 的写法会 404。
func (a *FeishuAdapter) fetchEndpoint(ctx context.Context) (string, clientConfigPayload, error) {
	body, _ := json.Marshal(map[string]string{
		"AppID":           a.appID,
		"AppSecret":       a.appSecret,
		"ClientAssertion": "",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/callback/ws/endpoint", bytes.NewReader(body))
	if err != nil {
		return "", clientConfigPayload{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("locale", "zh")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", clientConfigPayload{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", clientConfigPayload{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			URL          string              `json:"URL"`
			ClientConfig clientConfigPayload `json:"ClientConfig"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", clientConfigPayload{}, fmt.Errorf("响应解析失败: %v (%s)", err, truncate(string(raw), 200))
	}
	if out.Code != 0 || out.Data.URL == "" {
		return "", clientConfigPayload{}, fmt.Errorf("code=%d msg=%s", out.Code, out.Msg)
	}
	return out.Data.URL, out.Data.ClientConfig, nil
}

// clientConfigPayload 服务端下发（或握手返回）的客户端参数。
type clientConfigPayload struct {
	ReconnectCount    int `json:"ReconnectCount"`
	ReconnectInterval int `json:"ReconnectInterval"`
	ReconnectNonce    int `json:"ReconnectNonce"`
	PingInterval      int `json:"PingInterval"`
}

// serviceIDFrom 从连接 URL 的 query 里取 service_id（每帧的 service 字段要回填它）。
func serviceIDFrom(wsURL string) int32 {
	u, err := url.Parse(wsURL)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(u.Query().Get("service_id"))
	return int32(n)
}

// reassembler 分片重组：header sum/seq/message_id。
//
// 大事件（比如很长的富文本消息）会被拆成多帧，sum 是总包数、seq 是包序号（0 起），
// 同一 message_id 的包拼起来才是完整 payload。未齐时不 ACK，等齐再 ACK。
type reassembler struct {
	mu  sync.Mutex
	buf map[string]*reassembleBuf
	ttl time.Duration
}

type reassembleBuf struct {
	parts []*reassemblePart
	total int
	seen  int
	at    time.Time
}

type reassemblePart struct {
	set bool
	b   []byte
}

func newReassembler() *reassembler {
	return &reassembler{buf: map[string]*reassembleBuf{}, ttl: 30 * time.Second}
}

// push 收一帧；返回 (完整 payload, 是否已齐)。sum<=1 时直接透传。
func (r *reassembler) push(f *Frame) ([]byte, bool) {
	total, _ := strconv.Atoi(f.Header("sum"))
	if total <= 1 {
		return f.Payload, true
	}
	seq, _ := strconv.Atoi(f.Header("seq"))
	mid := f.Header("message_id")
	if mid == "" || seq < 0 || seq >= total {
		return f.Payload, true // 拿不到分片信息，宁可当整包处理，也不要把事件吞掉
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evictLocked()
	b, ok := r.buf[mid]
	if !ok || b.total != total {
		b = &reassembleBuf{total: total, parts: make([]*reassemblePart, total)}
		r.buf[mid] = b
	}
	if b.parts[seq] == nil || !b.parts[seq].set {
		b.parts[seq] = &reassemblePart{set: true, b: f.Payload}
		b.seen++
	}
	b.at = time.Now()
	if b.seen < b.total {
		return nil, false
	}
	var out []byte
	for _, p := range b.parts {
		out = append(out, p.b...)
	}
	delete(r.buf, mid)
	return out, true
}

func (r *reassembler) evictLocked() {
	for k, b := range r.buf {
		if time.Since(b.at) > r.ttl {
			delete(r.buf, k)
		}
	}
}

// ============================================================================
// 事件解析
// ============================================================================

// fetchBotOpenID 取机器人自己的 open_id（供 @判定用）。
func (a *FeishuAdapter) fetchBotOpenID(ctx context.Context) (string, error) {
	_, id, err := a.fetchBotIdentity(ctx)
	return id, err
}

// botOpenID 机器人自己的 open_id（未知返回空串）。
func (a *FeishuAdapter) botOpenID() string {
	if v, ok := a.botID.Load().(string); ok {
		return v
	}
	return ""
}

func (a *FeishuAdapter) handleEvent(payload []byte) error {
	var ev feishuEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return fmt.Errorf("事件 JSON 解析失败: %w", err)
	}
	etype := ev.Header.EventType
	if etype == "" {
		etype = ev.Type // v1.0 老格式
	}
	if etype != "im.message.receive_v1" {
		a.logf("忽略事件类型 %s", etype)
		return nil
	}
	in, ok := parseFeishuMessageEvent(&ev, a.botOpenID())
	if !ok {
		return nil
	}
	// 附件消息（文件/图片）：下载是阻塞网络 IO（可能几十 MB），必须异步——
	// 事件要在 3 秒内 ACK，不能把下载放进入站链路。
	if len(in.Media) > 0 {
		go a.notifyWithMedia(in)
		return nil
	}
	a.notify(in)
	return nil
}

// feishuEvent 事件外层（v2.0 schema，兼容 v1.0 的 type 字段）。
type feishuEvent struct {
	Type   string `json:"type"`
	Header struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
		AppID     string `json:"app_id"`
	} `json:"header"`
	Event struct {
		Sender struct {
			SenderID struct {
				OpenID  string `json:"open_id"`
				UserID  string `json:"user_id"`
				UnionID string `json:"union_id"`
			} `json:"sender_id"`
			SenderType string `json:"sender_type"`
		} `json:"sender"`
		Message struct {
			MessageID   string `json:"message_id"`
			RootID      string `json:"root_id"`
			ParentID    string `json:"parent_id"`
			ChatID      string `json:"chat_id"`
			ChatType    string `json:"chat_type"`
			MessageType string `json:"message_type"`
			Content     string `json:"content"`
			Mentions    []struct {
				Key string `json:"key"`
				ID  struct {
					OpenID string `json:"open_id"`
					UserID string `json:"user_id"`
				} `json:"id"`
				Name string `json:"name"`
			} `json:"mentions"`
		} `json:"message"`
	} `json:"event"`
}

// parseFeishuMessageEvent 把事件翻成平台无关的 Inbound。
// botOpenID 为机器人自己的 open_id（空=未知，@判定退化为「有 mention 即算」）。
//
// 返回 ok=false 表示这条消息不该进 Agent（机器人自己发的、暂不支持的消息类型等）。
func parseFeishuMessageEvent(ev *feishuEvent, botOpenID string) (Inbound, bool) {
	m := ev.Event.Message
	if m.MessageID == "" || m.ChatID == "" {
		return Inbound{}, false
	}
	// 过滤自己发的：不过滤的话机器人会被自己的回复唤醒，形成死循环。
	if ev.Event.Sender.SenderType != "" && ev.Event.Sender.SenderType != "user" {
		return Inbound{}, false
	}
	sender := ev.Event.Sender.SenderID
	userID := sender.OpenID
	if userID == "" {
		userID = sender.UserID
	}
	if userID == "" {
		return Inbound{}, false
	}
	text, ok := feishuMessageText(m.MessageType, m.Content)
	if !ok {
		return Inbound{}, false
	}
	media := parseFeishuMedia(m.MessageType, m.Content)
	// 去掉 @ 占位符（飞书正文里 @ 人是 @_user_1 这种占位），并判断是否 @ 了机器人。
	// open_id 未知时（未开 bot 信息权限）退化为「有 mention 就算 @ 我」：
	// 宁可多响应几条，也不要漏掉真正的呼叫。
	mentioned := false
	for _, mt := range m.Mentions {
		if botOpenID == "" || mt.ID.OpenID == botOpenID {
			mentioned = true
		}
		text = strings.ReplaceAll(text, mt.Key, "")
	}
	text = strings.TrimSpace(text)
	if text == "" && len(media) == 0 && !mentioned {
		return Inbound{}, false
	}
	chatType := "dm"
	if m.ChatType == "group" {
		chatType = "group"
	}
	replyTo := m.ParentID
	if replyTo == "" {
		replyTo = m.RootID
	}
	return Inbound{
		Platform:         "feishu",
		ID:               m.MessageID,
		ChatID:           m.ChatID,
		ChatType:         chatType,
		UserID:           userID,
		Text:             text,
		Mentioned:        mentioned,
		ReplyToMessageID: replyTo,
		Media:            media,
	}, true
}

// feishuMessageText 从消息 content（一段 JSON 字符串）里取纯文本。
// 返回 ok=false 表示是不支持的消息类型（图片/文件/卡片等，M1 先不接）。
func feishuMessageText(msgType, content string) (string, bool) {
	switch msgType {
	case "text":
		var c struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(content), &c); err != nil {
			return "", false
		}
		return c.Text, true
	case "post":
		// 富文本：把所有 text 段按行拼起来，@ 占位符保留给上层清理。
		var c map[string]any
		if err := json.Unmarshal([]byte(content), &c); err != nil {
			return "", false
		}
		var lines []string
		collectPostText(c, &lines)
		return strings.Join(lines, "\n"), true
	// 文件/图片/语音等附件消息：正文为空，附件描述走 parseFeishuMedia。
	// 适配器下载到本地后会把路径拼进正文再投递，所以这里不算「读不了」。
	case "image", "file", "audio", "media":
		return "", true
	case "sticker":
		return "[用户发来一个表情贴纸，当前版本我还读不了内容]", true
	default:
		return "", false
	}
}

// parseFeishuMedia 从附件消息的 content（JSON 字符串）里取资源 key 与文件名。
// 非附件类型或解析失败返回 nil。
func parseFeishuMedia(msgType, content string) []InboundMedia {
	switch msgType {
	case "image":
		var c struct {
			ImageKey string `json:"image_key"`
		}
		if json.Unmarshal([]byte(content), &c) == nil && c.ImageKey != "" {
			return []InboundMedia{{Kind: "image", Key: c.ImageKey}}
		}
	case "file":
		var c struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(content), &c) == nil && c.FileKey != "" {
			return []InboundMedia{{Kind: "file", Key: c.FileKey, Name: c.FileName}}
		}
	case "audio":
		var c struct {
			FileKey string `json:"file_key"`
		}
		if json.Unmarshal([]byte(content), &c) == nil && c.FileKey != "" {
			return []InboundMedia{{Kind: "file", Key: c.FileKey}}
		}
	case "media":
		// 视频/多媒体：带 file_key + file_name（还有 image_key 封面，这里不取）。
		var c struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(content), &c) == nil && c.FileKey != "" {
			return []InboundMedia{{Kind: "file", Key: c.FileKey, Name: c.FileName}}
		}
	}
	return nil
}

// collectPostText 递归收集富文本里的 text 字段（每个 line 拼一行）。
func collectPostText(v any, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		if items, ok := t["content"].([]any); ok {
			for _, line := range items {
				var buf strings.Builder
				collectInlineText(line, &buf)
				if s := strings.TrimSpace(buf.String()); s != "" {
					*out = append(*out, s)
				}
			}
			return
		}
		if s, ok := t["text"].(string); ok && s != "" {
			*out = append(*out, s)
			return
		}
		for _, val := range t {
			collectPostText(val, out)
		}
	case []any:
		for _, it := range t {
			collectPostText(it, out)
		}
	}
}

func collectInlineText(v any, buf *strings.Builder) {
	switch t := v.(type) {
	case map[string]any:
		if s, ok := t["text"].(string); ok {
			buf.WriteString(s)
			buf.WriteString(" ")
		}
		for _, val := range t {
			if _, isMap := val.(map[string]any); isMap {
				collectInlineText(val, buf)
			}
		}
	case []any:
		for _, it := range t {
			collectInlineText(it, buf)
		}
	}
}

// ============================================================================
// 出站：发消息 / 回复 / token
// ============================================================================

// Send 以机器人身份发消息到会话（默认卡片承载，markdown 自动渲染）。
func (a *FeishuAdapter) Send(chatID, text string) error {
	_, err := a.SendMessage(chatID, text)
	return err
}

// Reply 把消息挂在某条消息下（群里能看出在回谁）。
func (a *FeishuAdapter) Reply(messageID, text string) error {
	_, err := a.ReplyMessage(messageID, text)
	return err
}

// ReplyMessage 回复某条消息并返回新消息的 message_id（流式刷新用）。
func (a *FeishuAdapter) ReplyMessage(messageID, text string) (string, error) {
	return a.sendWithFallback("", messageID, text)
}

// SendMessage 发消息并返回 message_id（流式刷新要拿它做后续编辑）。
func (a *FeishuAdapter) SendMessage(chatID, text string) (string, error) {
	return a.sendWithFallback(chatID, "", text)
}

// sendWithFallback 发一条消息（messageID 非空走 reply，否则发到 chatID）：
// 默认卡片；卡片被服务端拒绝时逐级退回 post(md) → 纯文本，宁可少渲染也别发不出去。
func (a *FeishuAdapter) sendWithFallback(chatID, messageID, text string) (string, error) {
	data, err := a.sendVariant(chatID, messageID, text, outboundBody)
	if err != nil {
		a.logf("卡片发送失败，降级 post: %v", err)
		if data, err = a.sendVariant(chatID, messageID, text, postBody); err != nil {
			a.logf("post 发送失败，降级纯文本: %v", err)
			data, err = a.sendVariant(chatID, messageID, text, textBody)
		}
	}
	if err != nil {
		return "", err
	}
	var out struct {
		MessageID string `json:"message_id"`
	}
	_ = json.Unmarshal(data, &out)
	return out.MessageID, nil
}

// sendVariant 用指定消息体（由 mk 给出 msg_type/content）发一条消息。
func (a *FeishuAdapter) sendVariant(chatID, messageID, text string, mk func(string) (string, string)) (json.RawMessage, error) {
	msgType, content := mk(text)
	if messageID != "" {
		body, _ := json.Marshal(map[string]any{"msg_type": msgType, "content": content})
		return a.imCall(http.MethodPost,
			"/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reply", body)
	}
	body, _ := json.Marshal(map[string]any{
		"receive_id": chatID,
		"msg_type":   msgType,
		"content":    content,
	})
	return a.imCall(http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=chat_id", body)
}

// EditMessage 原地编辑已发出的消息（流式刷新同一个气泡用）。
//
// 卡片消息必须用 PATCH（「更新已发送的消息卡片」）——PUT「编辑消息」只支持
// text/post，对 interactive 无效。若这张消息不是卡片（发送时降级过），PATCH
// 会失败，再退回 PUT post → PUT 纯文本。
//
// 注意：飞书同一条消息的编辑次数有上限（20 次左右），调用方必须自己节流
// （见 turnStream 的刷新间隔与每气泡的编辑预算）。
func (a *FeishuAdapter) EditMessage(messageID, text string) error {
	if _, err := a.patchCard(messageID, text); err == nil {
		return nil
	}
	mt, c := postBody(text)
	if _, err := a.editVariant(messageID, mt, c); err == nil {
		return nil
	}
	mt, c = textBody(text)
	_, err := a.editVariant(messageID, mt, c)
	return err
}

// patchCard 更新已发送的卡片内容（PATCH /im/v1/messages/:id，body 只有 content）。
func (a *FeishuAdapter) patchCard(messageID, text string) (json.RawMessage, error) {
	body, _ := json.Marshal(map[string]any{"content": markdownCardContent(text)})
	return a.imCall(http.MethodPatch,
		"/open-apis/im/v1/messages/"+url.PathEscape(messageID), body)
}

// editVariant 用 PUT 编辑一条 text/post 消息。
func (a *FeishuAdapter) editVariant(messageID, msgType, content string) (json.RawMessage, error) {
	body, _ := json.Marshal(map[string]any{
		"msg_type": msgType,
		"content":  content,
	})
	return a.imCall(http.MethodPut, "/open-apis/im/v1/messages/"+url.PathEscape(messageID), body)
}

// AddReaction 给某条消息加表情回复，返回 reaction_id。
//
// 用途：「正在处理」提示。飞书机器人没有 typing indicator，Hermes 的做法是
// 给用户那条消息挂一个 Typing 表情，跑完删掉、失败换 CrossMark。
func (a *FeishuAdapter) AddReaction(messageID, emoji string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"reaction_type": map[string]string{"emoji_type": emoji},
	})
	data, err := a.imCall(http.MethodPost,
		"/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reactions", body)
	if err != nil {
		return "", err
	}
	var out struct {
		ReactionID string `json:"reaction_id"`
	}
	_ = json.Unmarshal(data, &out)
	return out.ReactionID, nil
}

// RemoveReaction 删掉自己加的表情回复。
func (a *FeishuAdapter) RemoveReaction(messageID, reactionID string) error {
	_, err := a.imCall(http.MethodDelete,
		"/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reactions/"+url.PathEscape(reactionID), nil)
	return err
}

// outboundBody 出站消息体：默认飞书卡片（interactive），卡片里的 markdown
// 组件渲染 md（标题/粗体/代码块/表格），也支持用 PATCH 原地更新（流式刷新）。
func outboundBody(text string) (msgType, content string) {
	return "interactive", markdownCardContent(text)
}

// postBody 卡片被服务端拒绝时的降级形态：post 消息 + md 元素。
func postBody(text string) (string, string) {
	return "post", markdownPostContent(text)
}

// textBody 最终兜底：纯文本（不渲染 markdown，但一定能发出去）。
func textBody(text string) (string, string) {
	b, _ := json.Marshal(map[string]string{"text": text})
	return "text", string(b)
}

// imCall 带 tenant_access_token 的 REST 调用；token 失效时刷新重试一次。
// 返回响应里的 data 字段（没有则返回整个 body）。
func (a *FeishuAdapter) imCall(method, path string, body []byte) (json.RawMessage, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := a.tokenFor(context.Background())
		if err != nil {
			return nil, err
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, a.base+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := a.http.Do(req)
		if err != nil {
			return nil, a.ra.alarm(fmt.Errorf("发送失败: %w", err))
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		var out struct {
			Code int             `json:"code"`
			Msg  string          `json:"msg"`
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(raw, &out)
		if resp.StatusCode == http.StatusOK && out.Code == 0 {
			a.ra.ok()
			if len(out.Data) > 0 {
				return out.Data, nil
			}
			return raw, nil
		}
		// 99991663/99991661 ≈ token 无效/过期：清缓存重来一次。
		if out.Code == 99991663 || out.Code == 99991661 || resp.StatusCode == http.StatusUnauthorized {
			a.token.Store(cachedToken{})
			continue
		}
		return nil, a.ra.alarm(fmt.Errorf("飞书返回 code=%d msg=%s", out.Code, out.Msg))
	}
	return nil, fmt.Errorf("token 刷新后仍失败")
}

// imPost 保持旧签名（向后兼容内部调用方）：只关心成功与否。
func (a *FeishuAdapter) imPost(path string, body []byte) error {
	_, err := a.imCall(http.MethodPost, path, body)
	return err
}

// tokenFor 取 tenant_access_token（进程内缓存，提前 2 分钟刷新）。
func (a *FeishuAdapter) tokenFor(ctx context.Context) (string, error) {
	if c, ok := a.token.Load().(cachedToken); ok && c.token != "" && time.Now().Before(c.expiresAt) {
		return c.token, nil
	}
	body, _ := json.Marshal(map[string]string{"app_id": a.appID, "app_secret": a.appSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.base+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("token 响应解析失败: %v (%s)", err, truncate(string(raw), 200))
	}
	if out.Code != 0 || out.TenantAccessToken == "" {
		return "", fmt.Errorf("取 token 失败 code=%d msg=%s（检查 app_id/app_secret 与域名 %s）", out.Code, out.Msg, a.domain)
	}
	exp := time.Duration(out.Expire) * time.Second
	if exp <= 0 {
		exp = time.Hour
	}
	a.token.Store(cachedToken{token: out.TenantAccessToken, expiresAt: time.Now().Add(exp - 2*time.Minute)})
	return out.TenantAccessToken, nil
}

// PreflightResult 部署前自检结果：把「凭据能不能用 / 机器人叫什么 /
// 长连接是否已开通」一次问清，用户不必自己猜该去哪配什么。
type PreflightResult struct {
	TokenOK   bool // tenant_access_token 换到了（凭据有效）
	TokenErr  error
	BotName   string // 机器人名（展示用）
	BotOpenID string // 机器人 open_id（拿到后群聊 @判定才精确）
	WSOK      bool   // 已能申请到长连接地址（事件订阅方式 = 长连接）
	WSErr     error
}

// Ready 三项全通才认为「可以直接在飞书里发消息了」。
func (r *PreflightResult) Ready() bool { return r.TokenOK && r.WSOK }

// Preflight 逐项自检。全部只用凭据就能问出来，不需要人进后台。
//
// 为什么要这一步：PersonalAgent 模板扫码创建的应用，飞书后端已经代配好
// bot 能力、IM scope、事件订阅（im.message.receive_v1）与长连接方式——
// 也就是说「扫完码直接就能用」。这个自检就是去**验证**这一点并如实报告，
// 而不是让用户自己去后台逐项核对。
func (a *FeishuAdapter) Preflight(ctx context.Context) *PreflightResult {
	res := &PreflightResult{}
	if _, err := a.tokenFor(ctx); err != nil {
		res.TokenErr = err
		return res
	}
	res.TokenOK = true
	if name, openID, err := a.fetchBotIdentity(ctx); err != nil {
		a.logf("读机器人身份失败（不影响收发）: %v", err)
	} else {
		res.BotName, res.BotOpenID = name, openID
	}
	if _, _, err := a.fetchEndpoint(ctx); err != nil {
		res.WSErr = err
	} else {
		res.WSOK = true
	}
	return res
}

// WSHint 把「申请长连接地址失败」的错误翻成可执行的下一步提示。
//
// 为什么需要：这个接口失败的原因就那么几种，但返回的只是 code/msg，
// 用户看到 "code=514 msg=AuthFailed" 完全不知道要做什么。
func WSHint(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "1000040350"):
		return "该应用的在线长连接数已超上限（每个应用最多 50 个）。先在别处停掉多余的连接，再重试。"
	case strings.Contains(msg, "1000040344"), strings.Contains(msg, "1000040343"):
		return "凭据不被接受。确认 app_id/app_secret 与域名（feishu / lark）匹配。"
	case strings.Contains(msg, "514"), strings.Contains(msg, "403"):
		return "凭据有效但长连接被拒。最常见的原因是事件订阅方式还不是「使用长连接接收事件」——" +
			"到 https://open.feishu.cn/app 选中这个应用 → 事件与回调 → 事件配置 里改一下（保存时需要本机有在线连接，故先起 mizar -gateway 再保存）。"
	}
	return ""
}

// fetchBotIdentity 取机器人名字与 open_id。
func (a *FeishuAdapter) fetchBotIdentity(ctx context.Context) (name, openID string, err error) {
	tok, err := a.tokenFor(ctx)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  struct {
			OpenID  string `json:"open_id"`
			AppName string `json:"app_name"`
			BotName string `json:"bot_name"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", err
	}
	if out.Code != 0 {
		return "", "", fmt.Errorf("code=%d msg=%s", out.Code, out.Msg)
	}
	name = out.Bot.AppName
	if name == "" {
		name = out.Bot.BotName
	}
	return name, out.Bot.OpenID, nil
}

// retryAlarm 反复失败的告警收敛：连续失败只报第一次和每 10 次一次，
// 免得投递失败把日志刷满（网络抖动时尤其吵）。
type retryAlarm struct {
	mu sync.Mutex
	n  int
}

func newRetryAlarm() *retryAlarm { return &retryAlarm{} }

func (r *retryAlarm) alarm(err error) error {
	r.mu.Lock()
	r.n++
	n := r.n
	r.mu.Unlock()
	if n == 1 || n%10 == 0 {
		return fmt.Errorf("%w（连续第 %d 次失败）", err, n)
	}
	return err
}

func (r *retryAlarm) ok() {
	r.mu.Lock()
	r.n = 0
	r.mu.Unlock()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
