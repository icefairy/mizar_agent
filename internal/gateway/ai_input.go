package gateway

import "strings"

// SubmitAutoInput 把一条外部文本喂进 IM 网关的 AI 输入 —— 宿主函数
// ai_input(text, mode) 的网关接收端（A2A 自动模式等外部来源用）。
//
// 投给哪个会话：
//  1. 有且仅有一个会话正在跑 → 就是它（steer 插话的对象）；
//  2. 否则用主渠道会话（gateway.json feishu.home_channel）—— A2A 自动消息没有
//     「发消息的人」，主渠道本来就是「机器人自己的会话」，是最自然的落点；
//     主渠道还没起过会话就按同 key 建一个（回复按 chat_id 照样发得出去）；
//  3. 主渠道也没配 → 返回 false（没人可投，让调用方回落成用户提示）。
//
// 模式语义与 TUI 一致：steer（默认）= 在跑就插话（Steer 进当前循环），空闲就起新一轮
// （submit 提交新任务）；queue = 排队，本轮结束后再发。
func (g *Gateway) SubmitAutoInput(text, mode string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	s := g.autoInputSession()
	if s == nil {
		return false
	}
	if mode != "queue" && s.steer(text) {
		g.logf("ai_input steer (%s): %s", s.key, truncForLog(text))
		return true
	}
	s.submit(text)
	g.logf("ai_input submit (%s): %s", s.key, truncForLog(text))
	return true
}

// autoInputSession 外部输入该投给哪个会话（见 SubmitAutoInput 的规则）。
func (g *Gateway) autoInputSession() *chatSession {
	// 1) 唯一在跑的会话
	if s := g.busySessionForAsk(); s != nil {
		return s
	}
	// 2) 主渠道会话（没有就按相同会话 key 建一个）
	home := ""
	if g.cfg.Feishu != nil {
		home = strings.TrimSpace(g.cfg.Feishu.HomeChannel)
	}
	if home == "" {
		return nil
	}
	in := Inbound{Platform: "feishu", ChatID: home, ChatType: "dm"}
	key := SessionKey(in, g.cfg.groupPerUser())
	g.mu.Lock()
	existing := g.sessions[key]
	g.mu.Unlock()
	if existing != nil {
		return existing
	}
	return g.sessionFor(in)
}

// truncForLog 日志里截断长文本（不改变原文，只用于 log 行）。
func truncForLog(s string) string {
	const max = 80
	r := []rune(s)
	if len(r) <= max {
		return strings.ReplaceAll(s, "\n", " ")
	}
	return strings.ReplaceAll(string(r[:max]), "\n", " ") + "…"
}

// IsBusy 是否有会话正在跑任务（宿主函数 is_busy() 的网关接收端）。
func (g *Gateway) IsBusy() bool { return g.busyCount() > 0 }

// SayHome 把一段文本作为系统提示直接发到主渠道（宿主函数 ui_say(text) 的网关接收端）。
// 未配置主渠道返回 false（没有接收端显示）。
func (g *Gateway) SayHome(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return g.NotifyHome(text) == nil
}
