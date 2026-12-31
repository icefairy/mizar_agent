package gateway

// 流式刷新：把 LLM 的增量按「段落级」刷新到一条 IM 消息上（原地编辑）。
//
// 为什么不逐字刷：飞书对同一条消息的编辑次数有上限（20 次左右），逐 token
// 编辑必然超限；而且用户明确要的是「一段一段输出就够」。
// 策略（参考 feisuo 的 streamState / Hermes 的 stream_consumer）：
//   - 刷新间隔 ≥ 1.2 秒，或新增内容 ≥ 400 字才发一次；
//   - 每条消息的编辑预算 8 次，用完之后停止编辑，结束时只补发用户没看到的尾部；
//   - 中间态带一个游标字符（▍）表示还在写，终稿时去掉；
//   - 中间态若围栏未闭合，补一个 ``` 让飞书 md 渲染器不吞掉后文；
//   - 任何一步失败都只是退化成「结束时一次性发全文」，不影响这轮任务本身。

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	streamMinInterval = 800 * time.Millisecond // 两次刷新之间的最小间隔
	streamMinChars    = 400                    // 或者新增这么多字符就立刻刷新
	streamMaxEdits    = 14                     // 单个气泡的编辑预算（飞书硬上限约 20；用尽就换新气泡续段）
	streamCursor      = " ▍"                   // 生成中的游标
	streamFirstSendAt = 24                     // 首条消息至少攒够这么多字符才发（避免 1-2 个 token 就开气泡）
)

// turnStream 一轮对话的流式刷新器。nil 表示这次不流式（适配器不支持或已降级）。
type turnStream struct {
	g    *Gateway
	ad   Adapter
	chat string

	userMsgID string // 用户那条消息的 id（挂「正在处理」表情用）
	replyTo   string // 首条回复挂在它下面

	mu        sync.Mutex
	full      strings.Builder // 当前气泡累计的可显示文本
	shown     string          // 用户当前看到的内容（不含游标）
	msgID     string          // 流式消息 id（空=还没发出去）
	edits     int
	carried   int // 本步里已被前面气泡（rollOver 定稿的）吃掉的字符数（rune 计）
	lastFlush time.Time
	stopped   bool // 刷新失败/已禁用 → 不再刷新

	reactID string // 「正在处理」表情的 reaction_id
}

// newTurnStream 为某轮对话建流式刷新器；适配器不支持「发消息拿 id + 编辑」时返回 nil。
func (g *Gateway) newTurnStream(s *chatSession) *turnStream {
	if g.replyMode() == "whole" {
		return nil // 整段回复模式：不刷中间态，等这一轮跑完一次性发
	}
	ad := g.adapterFor(s.platform())
	if ad == nil {
		return nil
	}
	if _, ok := ad.(Messenger); !ok {
		return nil
	}
	if _, ok := ad.(Editor); !ok {
		return nil
	}
	s.mu.Lock()
	userMsgID, replyTo := s.in.ID, s.in.ReplyToMessageID
	s.mu.Unlock()
	return &turnStream{g: g, ad: ad, chat: s.chatID, userMsgID: userMsgID, replyTo: replyTo}
}

// adapterFor 按平台名找适配器（找不到返回 nil）。
func (g *Gateway) adapterFor(platform string) Adapter {
	for _, a := range g.adapters {
		if a.Name() == platform {
			return a
		}
	}
	return nil
}

// hasSent 已经发出过流式消息（用户能看到内容在长）。
func (ts *turnStream) hasSent() bool {
	if ts == nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.msgID != ""
}

// Begin 开始一轮：给用户那条消息挂一个「正在处理」表情。
//
// 飞书机器人 API 没有 typing indicator，Hermes（plugins/platforms/feishu/adapter.py
// 的 on_processing_start）就是用消息表情来表达「正在输入」——挂 Typing，跑完删掉、
// 失败换 CrossMark。缺 im:message.reactions 权限时会失败，只记日志不影响功能。
func (ts *turnStream) begin() {
	if ts == nil {
		return
	}
	r, ok := ts.ad.(Reactor)
	if !ok || ts.userMsgID == "" {
		return
	}
	id, err := r.AddReaction(ts.userMsgID, "Typing")
	if err != nil {
		ts.g.logf("加「正在处理」表情失败（不影响对话）: %v", err)
		return
	}
	ts.mu.Lock()
	ts.reactID = id
	ts.mu.Unlock()
}

// end 收尾表情：成功删掉，失败换成 CrossMark。
func (ts *turnStream) endReaction(failed bool) {
	if ts == nil {
		return
	}
	r, ok := ts.ad.(Reactor)
	if !ok || ts.userMsgID == "" {
		return
	}
	ts.mu.Lock()
	id := ts.reactID
	ts.reactID = ""
	ts.mu.Unlock()
	if id == "" {
		return
	}
	if err := r.RemoveReaction(ts.userMsgID, id); err != nil {
		ts.g.logf("删「正在处理」表情失败（忽略）: %v", err)
		// 删不掉就别再叠一个，否则界面上「在处理」和「已完成/失败」同时出现。
		return
	}
	if failed {
		if _, err := r.AddReaction(ts.userMsgID, "CrossMark"); err != nil {
			ts.g.logf("加失败表情失败（忽略）: %v", err)
		}
	}
}

// Chunk 收到一段可显示的增量文本。
func (ts *turnStream) Chunk(text string) {
	if ts == nil || text == "" {
		return
	}
	ts.mu.Lock()
	ts.full.WriteString(text)
	full := ts.full.String()
	stopped := ts.stopped
	needFlush := ts.msgID == "" && utf8.RuneCountInString(full) >= streamFirstSendAt
	if !needFlush && ts.msgID != "" && !stopped {
		now := time.Now()
		needFlush = now.Sub(ts.lastFlush) >= streamMinInterval ||
			utf8.RuneCountInString(full)-utf8.RuneCountInString(ts.shown) >= streamMinChars
	}
	ts.mu.Unlock()

	if needFlush && !stopped {
		ts.flush()
	}
}

// flush 把当前累计内容刷新到平台（首条消息发送，之后原地编辑）。
func (ts *turnStream) flush() {
	ts.mu.Lock()
	if ts.stopped {
		ts.mu.Unlock()
		return
	}
	full := ts.full.String()
	if strings.TrimSpace(full) == "" {
		ts.mu.Unlock()
		return
	}
	if ts.msgID != "" && full == ts.shown {
		ts.mu.Unlock()
		return
	}
	if ts.msgID != "" && ts.edits >= streamMaxEdits {
		// 单个气泡的编辑预算用尽：把它定稿，后面开新气泡续段——
		// 而不是卡住不动、等整轮结束才一次性把终稿写进去（长回复会看起来「半天没动静」）。
		ts.mu.Unlock()
		ts.rollOver()
		return
	}
	msgID := ts.msgID
	body := closeFences(full) + streamCursor
	ts.mu.Unlock()

	if msgID == "" {
		id, err := ts.send(body)
		if err != nil {
			ts.g.logf("流式首条发送失败，转为结束一次性发送: %v", err)
			ts.disable()
			return
		}
		ts.mu.Lock()
		ts.msgID = id
		ts.shown = full
		ts.lastFlush = time.Now()
		ts.mu.Unlock()
		return
	}
	if err := ts.ad.(Editor).EditMessage(msgID, body); err != nil {
		ts.g.logf("流式刷新失败，停止刷新（结束时再发全文）: %v", err)
		ts.disable()
		return
	}
	ts.mu.Lock()
	ts.shown = full
	ts.edits++
	ts.lastFlush = time.Now()
	ts.mu.Unlock()
}

// rollOver 编辑预算用尽时换气泡：把当前气泡定稿（去掉游标），重置段内状态，
// 后面的增量会开一条新气泡继续流式。记下已定稿的字符数（carried），
// Finish 时才知道终稿里哪一段属于最后一个气泡、不重复显示前面已经发过的内容。
func (ts *turnStream) rollOver() {
	ts.mu.Lock()
	full := ts.full.String()
	msgID := ts.msgID
	ts.mu.Unlock()
	if msgID == "" || strings.TrimSpace(full) == "" {
		return
	}
	if err := ts.ad.(Editor).EditMessage(msgID, full); err != nil {
		// 定稿失败：不再折腾，结束时走常规发送兜底。
		ts.g.logf("流式换段定稿失败，停止刷新（结束时补发全文）: %v", err)
		ts.disable()
		return
	}
	ts.mu.Lock()
	ts.carried += utf8.RuneCountInString(full)
	ts.full.Reset()
	ts.shown = ""
	ts.msgID = ""
	ts.edits = 0
	ts.lastFlush = time.Time{}
	ts.mu.Unlock()
}

// Break 分段：模型在两步之间（一次工具调用之后）会重新输出，
// 这时把当前气泡定稿、后续内容开一个新气泡。
//
// 为什么要分段：一步的「工具调用前说明」和下一步的「最终回复」是两件事，
// 挤在同一个气泡里会连成一段谁也看不懂的文字。
func (ts *turnStream) Break() {
	if ts == nil {
		return
	}
	ts.mu.Lock()
	full := ts.full.String()
	msgID := ts.msgID
	ts.mu.Unlock()

	if msgID != "" && strings.TrimSpace(full) != "" {
		// 定稿当前段：去掉游标，不用再补围栏（正文已经写完）。
		if err := ts.ad.(Editor).EditMessage(msgID, full); err != nil {
			ts.g.logf("分段定稿失败（忽略）: %v", err)
		}
	} else if strings.TrimSpace(full) != "" {
		// 段内文本还没发过（不足 streamFirstSendAt 没触发首条）→ 不能随 Break 清零丢掉：
		// 典型是用户纠正后模型回一句「好的，我改」再去调工具——这句话必须让用户看到。
		if _, err := ts.send(closeFences(full)); err != nil {
			ts.g.logf("分段补发短文本失败（忽略）: %v", err)
		}
	}
	ts.mu.Lock()
	ts.full.Reset()
	ts.shown = ""
	ts.msgID = ""
	ts.edits = 0
	ts.carried = 0 // 新的一步：终稿文本从头算，carried 归零
	ts.stopped = false
	ts.mu.Unlock()
}

// send 发一条消息（有 reply 目标就挂在它下面），返回 message_id。
func (ts *turnStream) send(text string) (string, error) {
	if ts.replyTo != "" {
		if r, ok := ts.ad.(ReplierID); ok {
			if id, err := r.ReplyMessage(ts.replyTo, text); err == nil && id != "" {
				return id, nil
			}
		}
	}
	return ts.ad.(Messenger).SendMessage(ts.chat, text)
}

// disable 停止接力刷新（后面的内容等结束一次性发）。
func (ts *turnStream) disable() {
	ts.mu.Lock()
	ts.stopped = true
	ts.mu.Unlock()
}

// Finish 结束本轮：把终稿落到同一条消息上（去掉游标）。
// 返回 true 表示终稿已经交付，调用方不要再单独发一次；false 表示没交付（请走普通发送）。
func (ts *turnStream) Finish(final string, failed bool) bool {
	if ts == nil {
		return false
	}
	ts.endReaction(failed)
	ts.mu.Lock()
	msgID := ts.msgID
	shown := ts.shown
	carried := ts.carried
	ts.mu.Unlock()
	if msgID == "" {
		return false // 还没发出过流式消息 → 交给常规发送
	}
	if strings.TrimSpace(final) == "" {
		final = shown // 没有终稿（比如被中止）：把已显示的内容定稿
	} else if carried > 0 {
		// 这一步的内容被 rollOver 拆成过多个气泡：前面的已经在旧气泡里定稿，
		// 终稿只把属于当前气泡的后半段写进来，否则整段重复显示在最后一个气泡里。
		if tail := dropRunes(final, carried); strings.TrimSpace(tail) != "" {
			final = tail
		} else {
			final = shown
		}
	}
	if err := ts.ad.(Editor).EditMessage(msgID, final); err != nil {
		// 终稿写不进这条消息 → 退回常规发送（宁可重复一点，也不要丢答复）。
		ts.g.logf("终稿编辑失败，改发新消息: %v", err)
		return false
	}
	return true
}

// dropRunes 丢掉开头 n 个 rune（按 rune 边界，不切断多字节字符）。
func dropRunes(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if n >= len(r) {
		return ""
	}
	return string(r[n:])
}

// closeFences 补齐未闭合的代码围栏。
//
// 为什么：飞书的 md 渲染器遇到没闭合的 ``` 会把其后的内容吞掉，
// 中间态恰好停在一个代码块中间是很常见的（模型正在写代码）。
func closeFences(text string) string {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			n++
		}
	}
	if n%2 == 1 {
		return text + "\n```"
	}
	return text
}
