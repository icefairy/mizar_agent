package gateway

import (
	"context"
	"strings"
	"unicode/utf8"
)

// Inbound 一条平台无关的入站消息。适配器负责把平台事件翻译成本结构，
// 之后的准入 / 路由 / 会话全部平台无关（对齐 Hermes 的 MessageEvent + SessionSource）。
type Inbound struct {
	// Platform 平台名（"feishu"），参与会话 key 与展示。
	Platform string
	// ID 平台消息 id，用于幂等去重（飞书 message_id）。空则不去重。
	ID string
	// ChatID 会话/群 id（飞书 chat_id），投递回复的目标。
	ChatID string
	// ChatType "dm" 或 "group"。
	ChatType string
	// ChatName 群名（可空，仅展示用）。
	ChatName string
	// UserID 发送者稳定 id（飞书 open_id），参与白名单与会话 key。
	UserID string
	// UserName 发送者显示名（可空）。
	UserName string
	// Text 去掉 @提及 后的正文。
	Text string
	// Mentioned 机器人是否被 @（群聊 gating 用）。
	Mentioned bool
	// ReplyToMessageID 被回复的原消息 id（可空），回复时挂到该线程上。
	ReplyToMessageID string
	// Media 消息附带的文件/图片（平台原生描述）。适配器负责下载到本地并
	// 把绝对路径写进 Text 再投递；网关本身不关心平台差异。
	Media []InboundMedia
}

// InboundMedia 一条入站附件（文件/图片）的平台原生描述。
type InboundMedia struct {
	Kind string // "file" | "image"
	Key  string // 平台资源 key（飞书 file_key / image_key）
	Name string // 文件名（可能为空）
}

// IsGroup 是否群聊。
func (m *Inbound) IsGroup() bool { return m.ChatType == "group" }

// Sender 人类可读的发送者标识（日志与拒绝提示用）。
func (m *Inbound) Sender() string {
	if m.UserName != "" {
		return m.UserName + "(" + m.UserID + ")"
	}
	return m.UserID
}

// Adapter 一个 IM 平台适配器。实现者只需关心「收」和「发」，
// 路由/会话/并发都在 Gateway 里。
type Adapter interface {
	// Name 平台名（小写，参与会话 key，如 "feishu"）。
	Name() string
	// Serve 阻塞运行直到 ctx 结束或发生致命错误。断线重连由实现内部负责。
	Serve(ctx context.Context) error
	// Send 把一段文本投递到会话。实现负责平台侧的失败重试细节，
	// Gateway 只保证传入的 text 已按长度切好。
	Send(chatID, text string) error
	// Stop 主动关停（进程退出时调用）。
	Stop()
}

// Messenger 可选能力：发消息并拿回平台侧 message_id。
// 流式刷新（后面要原地编辑这条消息）必须要有 id，故与 Send 分开成独立接口。
type Messenger interface {
	// SendMessage 发消息到会话，返回 message_id。
	SendMessage(chatID, text string) (string, error)
}

// ReplierID 可选能力：回复某条消息并拿回新消息的 message_id（流式刷新挂在原消息下）。
type ReplierID interface {
	ReplyMessage(messageID, text string) (string, error)
}

// Editor 可选能力：原地编辑已发出的消息（流式刷新用）。
type Editor interface {
	EditMessage(messageID, text string) error
}

// FileSender 可选能力：把本机的一个文件/图片发到会话（im_send_file 工具与 /send 用）。
type FileSender interface {
	SendFile(chatID, path string) error
}

// ResourceFetcher 可选能力：把入站消息里的附件（文件/图片）下载到本地，
// 返回本地绝对路径。实现方负责大小上限与落盘位置。
type ResourceFetcher interface {
	FetchResource(messageID, fileKey, kind, name string) (string, error)
}

// ============================================================================
// 长文本分块
// ============================================================================

// maxChunkRunes 单条消息的字符上限。飞书文本上限远大于此，留足余量
// 是为了避免多端复制粘贴时的截断；改小可让长答复分多条推送。
const maxChunkRunes = 3600

// chunkText 按段落/行边界把长文本切成若干段，每段不超过 max 个字符（按 rune 计）。
//
// 为什么要切：IM 对单条消息长度有硬限制，超限直接报错整条丢失；
// 而 Agent 的答复经常是几百行的报告。
//
// 策略（尽量不破坏可读性）：
//  1. 先按空行切段落，段落能拼进当前块就拼；
//  2. 单段超长时退到按行切；
//  3. 单行还超长（例如一坨 base64）才硬切，硬切按 rune 边界，不切断多字节字符。
//
// 不做代码围栏配平：Agent 输出里围栏成对出现，跨块断裂只影响渲染美观，
// 为它引入状态机不值当（知止不殆）。
func chunkText(s string, max int) []string {
	if max <= 0 {
		max = maxChunkRunes
	}
	if utf8.RuneCountInString(s) <= max {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	curLen := 0
	flush := func() {
		if curLen == 0 {
			return
		}
		out = append(out, strings.TrimRight(cur.String(), "\n"))
		cur.Reset()
		curLen = 0
	}
	// appendPiece 追加一个片段（可能是段落、行或硬切块）。
	appendPiece := func(piece string) {
		pieceLen := utf8.RuneCountInString(piece)
		// 单片段就超限：先冲掉当前块，再按 max 硬切。
		if pieceLen > max {
			flush()
			for _, h := range hardSplit(piece, max) {
				out = append(out, h)
			}
			return
		}
		sep := 0
		if curLen > 0 {
			sep = 2 // "\n\n"
		}
		if curLen+sep+pieceLen > max {
			flush()
			sep = 0
		}
		if sep == 2 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(piece)
		curLen += sep + pieceLen
	}

	for _, para := range strings.Split(s, "\n\n") {
		if utf8.RuneCountInString(para) <= max {
			appendPiece(para)
			continue
		}
		// 超长段落：按行切
		flush()
		var lineBuf strings.Builder
		lineLen := 0
		for _, line := range strings.Split(para, "\n") {
			lineLenR := utf8.RuneCountInString(line)
			if lineLenR > max {
				if lineLen > 0 {
					out = append(out, lineBuf.String())
					lineBuf.Reset()
					lineLen = 0
				}
				out = append(out, hardSplit(line, max)...)
				continue
			}
			add := lineLenR
			if lineLen > 0 {
				add++
			}
			if lineLen+add > max {
				out = append(out, lineBuf.String())
				lineBuf.Reset()
				lineLen = 0
				add = lineLenR
			}
			if lineLen > 0 {
				lineBuf.WriteString("\n")
			}
			lineBuf.WriteString(line)
			lineLen += add
		}
		if lineLen > 0 {
			appendPiece(lineBuf.String())
		}
	}
	flush()
	return out
}

// hardSplit 按 rune 边界硬切成 max 长的块。
func hardSplit(s string, max int) []string {
	r := []rune(s)
	var out []string
	for len(r) > 0 {
		n := max
		if n > len(r) {
			n = len(r)
		}
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}
