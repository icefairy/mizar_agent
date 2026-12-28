package gateway

// 一次性发送：带 gateway.json 里的凭据直接调飞书发消息，**不依赖常驻的
// `mizar -gateway` 进程**。
//
// 为什么这样设计（而不是让任务书去打一个本地 HTTP 端口给网关进程）：
//   - 任务书由 cron / 计划任务拉起，是短命进程；要求「gateway 恰好在线」
//     等于把定时通知绑死在常驻进程上。发消息只需要 app_id/app_secret，
//     本进程直接发就行。
//   - 多实例：用哪个 HOME（或 -gw-config）就读哪个 gateway.json → 发哪个
//     机器人的消息；chat_id 决定发到哪个会话。两维唯一定位，不用额外注册表。
//     代价是必须能拿到对方的 app_secret（都在本机各 HOME 下，天然满足）。

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Sender 一次性发送器。
type Sender struct {
	ad     Adapter
	chat   string // home_channel（未指定 chat_id 时的默认目标）
	header string // 可选：每块消息的统一抬头（任务书通知用，长文分块也带任务名）
}

// SetChat 指定/覆盖本次发送的目标会话（如任务书 notify 的 chat_id）。
func (s *Sender) SetChat(chatID string) { s.chat = strings.TrimSpace(chatID) }

// Chat 返回当前目标会话（日志/审计用）。
func (s *Sender) Chat() string { return s.chat }

// SetHeader 设置每块消息的统一抬头（空=不加）。
func (s *Sender) SetHeader(header string) { s.header = strings.TrimSpace(header) }

// NewSender 按配置文件建发送器；path 为空用 ~/.mizar/gateway.json。
func NewSender(path string) (*Sender, error) {
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("读网关配置失败: %w", err)
	}
	return NewSenderFromConfig(cfg)
}

// NewSenderFromConfig 用已有配置建发送器。当前只支持飞书（与网关一致）。
func NewSenderFromConfig(cfg *Config) (*Sender, error) {
	if cfg == nil || cfg.Feishu == nil || cfg.Feishu.AppID == "" || cfg.Feishu.AppSecret == "" {
		return nil, errors.New("没有可用的飞书凭据：先跑 `mizar -gw-scan` 扫码建应用，" +
			"或在 ~/.mizar/gateway.json 里写 feishu.app_id / feishu.app_secret")
	}
	ad := NewFeishu(cfg.Feishu, cfg.Feishu.Domain, nil, func(string, ...any) {})
	return &Sender{ad: ad, chat: strings.TrimSpace(cfg.Feishu.HomeChannel)}, nil
}

// HomeChannel 配置里的默认投递会话（可能为空）。
func (s *Sender) HomeChannel() string { return s.chat }

// Send 把文本发到指定会话；chatID 为空时用 home_channel。
// 长文自动分块并标 (i/n)；markdown 由适配器渲染成 post 消息。
func (s *Sender) Send(chatID, text string) error {
	if chatID == "" {
		chatID = s.chat
	}
	if strings.TrimSpace(chatID) == "" {
		return errors.New("没有目标会话：没传 chat_id 且未配置 feishu.home_channel" +
			"（在飞书里给机器人发 /id 可查 chat_id）")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("消息内容为空")
	}
	// 预留抬头预算，保证抬头 + 正文不超单块上限。
	budget := maxChunkRunes - len([]rune(s.header)) - 1
	if budget < 200 {
		budget = 200
	}
	chunks := chunkText(text, budget)
	for i, c := range chunks {
		if len(chunks) > 1 {
			c = fmt.Sprintf("(%d/%d)\n%s", i+1, len(chunks), c)
		}
		if s.header != "" {
			c = s.header + "\n" + c
		}
		if err := s.ad.Send(chatID, c); err != nil {
			return fmt.Errorf("第 %d/%d 块发送失败: %w", i+1, len(chunks), err)
		}
	}
	return nil
}

// SendFile 把一个本地文件/图片发到指定会话（chatID 空时用 home_channel）。
// 走适配器的 FileSender 能力（飞书：图片内联展示，其它文件显示为文件卡片）。
func (s *Sender) SendFile(chatID, path string) error {
	if chatID == "" {
		chatID = s.chat
	}
	if strings.TrimSpace(chatID) == "" {
		return errors.New("没有目标会话：没传 chat_id 且未配置 feishu.home_channel" +
			"（在飞书里给机器人发 /id 可查 chat_id）")
	}
	fs, ok := s.ad.(FileSender)
	if !ok {
		return errors.New("当前平台适配器不支持发文件")
	}
	return fs.SendFile(chatID, path)
}

// splitForSend 长文切块并编号。
//
// 分多条时标 (i/n)：IM 里消息可能被别的聊天插进来，没标号就看不出是连续的。
func splitForSend(text string, max int) []string {
	chunks := chunkText(text, max)
	if len(chunks) > 1 {
		for i := range chunks {
			chunks[i] = fmt.Sprintf("(%d/%d)\n%s", i+1, len(chunks), chunks[i])
		}
	}
	return chunks
}

// KnownChat 一个已知会话（从会话索引里解析出来的，只有 chat_id 没有名字）。
type KnownChat struct {
	ChatID   string
	ChatType string // dm / group
}

// KnownChats 列出知道的会话：默认投递目标（home_channel）+ 会话索引里出现过的。
//
// 用途：写任务书 notify 时要知道 chat_id 填什么。更准的办法是在飞书里给
// 机器人发 `/id`（同时给出会话 id 与 chat id），这里只是不用翻文件。
func KnownChats(cfgPath string) (home string, chats []KnownChat, err error) {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return "", nil, err
	}
	if cfg.Feishu != nil {
		home = strings.TrimSpace(cfg.Feishu.HomeChannel)
	}
	// 索引路径与 Gateway 默认一致（与 gateway.json 同目录的 gateway-sessions.json）。
	ipath := cfgPath
	if ipath == "" {
		ipath = Path()
	}
	idx := loadIndex(filepath.Join(filepath.Dir(ipath), "gateway-sessions.json"))
	seen := map[string]bool{}
	for k := range idx.ByKey {
		parts := strings.Split(k, ":")
		// 形态 platform:chatType:chatID[:user]
		if len(parts) < 3 {
			continue
		}
		id := parts[2]
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		chats = append(chats, KnownChat{ChatID: id, ChatType: parts[1]})
	}
	return home, chats, nil
}
