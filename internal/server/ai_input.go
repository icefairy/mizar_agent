package server

import (
	"strings"
	"time"

	"mizar/internal/agent"
)

// SubmitAutoInput 把一条外部文本喂进 Server 模式的 AI 输入 —— 宿主函数
// ai_input(text, mode) 的服务器接收端（A2A 自动模式等外部来源用）。
//
// 落点是**主 agent**（s.agent，与 /v1/chat/completions、/rpc agent.run 同一个实例）：
//   - 不凭空造 WebUI 会话：自动输入没有「当前会话」的概念，WebUI 的多会话是人的；
//   - 连续多轮外部输入天然有上下文（Agent.Run 会把本轮并回 a.Initial）。
//
// 模式语义与 TUI 一致：
//   - steer（默认）：agent 正在跑 → 直接 Steer 进当前循环；
//   - queue / 空闲：后台 goroutine 等运行权（与其它入口同一把串行锁）再 Run。
//
// 不阻塞调用方（插件在 UDP 收包回调里调）；答复摘要走 ui_notice 推给 WebUI。
func (s *Server) SubmitAutoInput(text, mode string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	// steer：只有 s.agent 自己真在跑才 Steer 得进去（WebUI 会话跑的是 pool 里的克隆）。
	if mode != "queue" && s.agent != nil && s.agent.Running() {
		s.agent.Steer(text)
		s.logf("ai_input steer: %s", truncateStr(text, 80))
		return true
	}
	if s.agent == nil {
		return false
	}
	go func() {
		// 等运行权：与 /v1、/rpc 等非会话入口共用 conv="" 那把锁（串行）。
		// 轮询 TryLock：agent.Run 内部还有预算判断，这里等不到就放弃，别把队列堵死。
		deadline := time.Now().Add(10 * time.Minute)
		for !s.acquireRunFor("") {
			if time.Now().After(deadline) {
				s.logf("ai_input: 等运行权超时（10 分钟），丢弃本次输入: %s", truncateStr(text, 60))
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		defer s.releaseRunFor("")
		start := time.Now()
		reply, err := s.agent.Run(text)
		if err != nil {
			s.logf("ai_input run error: %v", err)
			s.EmitNotice("", "⚠ 自动输入执行失败："+truncateStr(err.Error(), 120))
			return
		}
		// 把本轮并回主 agent 历史：非 Web 入口的 Run 不会自动维护 Initial（每次只带
		// 本轮 task），不写回的话连续几条自动输入互相看不到上文（上下文断裂）。
		s.agent.Initial = append(s.agent.Initial,
			agent.Message{Role: agent.RoleUser, Content: text},
			agent.Message{Role: agent.RoleAssistant, Content: reply})
		s.logf("ai_input run ok: %d chars, %s", len(reply), time.Since(start).Round(time.Millisecond))
		// 答复推到前端（ui_notice 渲染成提示行）；截断避免把整段长答复塞进 toast
		s.EmitNotice("", "🤖 自动输入答复："+truncateStr(reply, 300))
	}()
	return true
}

// IsBusy 当前是否有会话在跑（宿主函数 is_busy() 的 Server 接收端）。
func (s *Server) IsBusy() bool { return s.anyRunLive() }

// SayNotice 把一段文本作为系统提示行直接显示给用户（宿主函数 ui_say(text) 的
// Server 接收端）：落到「最近更新的会话」的时间线（Kind=notice，不进 LLM 上下文，
// 刷新后仍在）；没有任何会话时退化成全局 toast（convID 为空广播）。
func (s *Server) SayNotice(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	convID := ""
	if s.web != nil && s.web.store != nil {
		if list := s.web.store.list(); len(list) > 0 {
			convID = list[0].ID
		}
	}
	if convID != "" {
		s.appendNotice(convID, text)
		return true
	}
	s.EmitNotice("", text)
	return true
}
