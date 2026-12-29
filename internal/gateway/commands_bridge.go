package gateway

// CLI 斜杠命令桥接：网关与终端共用同一套命令注册表（template.Commands）。
//
// 为什么不重新实现一遍：CLI 侧已经有 50+ 个精心设计的 /命令（/model /think
// /permission /skills /tasks /memory /search /learn /mcp …），再抄一份必然漂移。
// 网关只做三件事：
//   1. 认领 IM 专属的几个（/status /id /new /stop /queue /compact /help），
//      它们有会话语义或需要绕开排队守卫；
//   2. 拦掉几条「在聊天里执行会破坏网关不变量、或纯终端概念」的命令
//      （见 gatewayBlockedCommands），给出替代用法而不是静默失败；
//   3. 剩下的原样转交注册表，并把输出回发到聊天。
//
// 未注册的 /xxx 仍按普通消息交给 Agent（"/data/xxx 看一下" 这类路径输入
// 不能被当成命令吞掉，见 agent.CommandRegistry.parseCommandLine）。

import (
	"fmt"
	"strings"
	"time"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// gatewayBlockedCommands 在 IM 里禁用的 CLI 命令 → 一句替代说明。
//
// 只禁「做了会破坏网关不变量」或「纯终端概念」的，其余与 CLI 同权——
// 信任边界是 access.allowed_users（只有白名单用户能发指令）。
var gatewayBlockedCommands = map[string]string{
	"quit":     "网关没有交互会话可退（要停止当前任务用 /stop）",
	"exit":     "同上，用 /stop",
	"session":  "网关的会话由 chat 决定，聊天里不能切（要重开用 /new）",
	"sessions": "会话列表在服务器上看更准（mizar -session）；当前会话用 /id",
	"fork":     "分叉会换会话 id，与「chat ↔ 会话」的映射冲突（在服务器上用 /fork）",
	"handoff":  "交接文档要写在工作目录里，到服务器上看 handoff.md",
	"export":   "导出文件落在服务器上（在服务器上用 mizar -export）",
	"color":    "终端配色，IM 里没有意义",
	"mouse":    "终端鼠标设置，IM 里没有意义",
	"shell":    "切换命令执行器影响整个进程，建议在服务器上改",
	"zig":      "内嵌 Zig 工具链在服务器上释放，IM 里没有意义",
}

// cliRegistry 网关与终端共用的命令注册表（template.Commands 指针，共享只读）。
func (g *Gateway) cliRegistry() *agent.CommandRegistry {
	if g.template == nil {
		return nil
	}
	return g.template.Commands
}

// runCLICommand 把命令转交 CLI 注册表执行（异步，结果回发到聊天）。
// 返回 Handled=false 表示这条消息不是命令，交给 Agent 当普通消息。
func (g *Gateway) runCLICommand(s *chatSession, name, text string) cmdReply {
	if msg, blocked := gatewayBlockedCommands[name]; blocked {
		return cmdReply{Handled: true, Text: "⚠ /" + name + " 在网关里不可用：" + msg}
	}
	reg := g.cliRegistry()
	if reg == nil {
		return cmdReply{}
	}
	c, ok := reg.Get(name)
	if !ok {
		return cmdReply{} // 未注册 → 当普通消息（路径输入等）
	}
	if c.Ack != "" {
		s.sendf("%s", c.Ack)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	go func() {
		out, err := dispatchWithTimeout(reg, text, timeout)
		switch {
		case err != nil:
			s.sendf("✗ /%s 失败：%v", name, err)
		case strings.TrimSpace(out) == "":
			s.sendf("✓ /%s 已执行", name)
		default:
			s.sendf("%s", out)
		}
		// /plan、/grill 这类「进入模式即应开跑」的命令会把开场白放进 kickoff
		// （CLI/WebUI 用同一机制）。网关这里取出来当下一轮任务，用户不必再补一句
		// 「开始」——否则切换到计划模式后机器人完全没反应。
		if kick := strings.TrimSpace(reg.TakeKickoff()); kick != "" {
			if s.enqueue(kick) {
				s.sendf("（已排队，这一轮跑完就处理）")
			} else {
				s.submit(kick)
			}
		}
	}()
	// Text 留空 → 调用方不会再发一次（结果由上面的 goroutine 回发）。
	return cmdReply{Handled: true}
}

// dispatchWithTimeout 在 goroutine 里跑注册表命令并兜住 panic 与超时。
//
// 为什么单独一个 goroutine：命令里有网络/LLM 调用（/mcp auth、/compact、/model），
// 而 Handle 必须在 3 秒内 ACK 飞书事件，绝不能同步阻塞。
func dispatchWithTimeout(reg *agent.CommandRegistry, line string, timeout time.Duration) (string, error) {
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("命令 panic: %v", r)}
			}
		}()
		_, out, err := reg.Dispatch(line)
		ch <- result{out: out, err: err}
	}()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-time.After(timeout):
		return "", fmt.Errorf("执行超时（%s）", timeout)
	}
}

// cliCommandList 列出可用的 CLI 命令（名字 + 描述），供 /help 展示。
func (g *Gateway) cliCommandList() []agent.Command {
	reg := g.cliRegistry()
	if reg == nil {
		return nil
	}
	var out []agent.Command
	for _, c := range reg.List() {
		if _, blocked := gatewayBlockedCommands[c.Name]; blocked {
			continue
		}
		switch c.Name {
		case "help", "new", "reset", "stop", "abort", "compact": // 已有网关原生/reason 说明
			continue
		}
		out = append(out, c)
	}
	return out
}

// cmdQueue 把消息排队，本轮跑完再处理（与 CLI 的 /queue 同义）。
// 空闲时直接当作新任务提交——"排队"在空队列上就是"现在就做"。
func (g *Gateway) cmdQueue(s *chatSession, args string) cmdReply {
	args = strings.TrimSpace(args)
	if args == "" {
		return cmdReply{Handled: true, Text: "用法：/queue <消息> —— 不打断当前任务，本轮结束后自动发送"}
	}
	if s.enqueue(args) {
		return cmdReply{Handled: true, Text: "（已排队，这一轮跑完就处理）"}
	}
	s.submit(args)
	return cmdReply{Handled: true, Text: "（当前空闲，直接开跑）"}
}

// cmdCd 切换网关工作目录（/cd <path>），同步进程 cwd、所有会话 Agent、BgReview，
// 并把新目录写回 gateway.json，让重启后仍在目标项目里。
func (g *Gateway) cmdCd(s *chatSession, args string) cmdReply {
	arg := strings.TrimSpace(args)
	if arg == "" {
		return cmdReply{Handled: true, Text: "当前工作目录: " + agent.WorkDirs().Current()}
	}
	fields := strings.Fields(arg)
	if len(fields) > 1 {
		return cmdReply{Handled: true, Text: "用法: /cd <目录路径>（路径含空格请用引号；/cd 查看当前目录）"}
	}
	dir, err := agent.WorkDirs().Set(fields[0])
	if err != nil {
		return cmdReply{Handled: true, Text: "✗ " + err.Error()}
	}
	// 写回 gateway.json（失败不影响本次生效）
	g.mu.Lock()
	g.cfg.WorkDir = dir
	cfgPath := g.cfgPath
	snapshot := *g.cfg
	g.mu.Unlock()
	// 同步到当前会话已克隆的 Agent（registry 注册的实例化回调拿不到会话指针）
	if s != nil {
		if ag := s.currentAgent(); ag != nil {
			ag.WorkDir = dir
			ag.ReloadTools()
		}
	}
	if cfgPath != "" {
		if err := SaveConfig(cfgPath, &snapshot); err != nil {
			return cmdReply{Handled: true, Text: fmt.Sprintf("✓ 已切换工作目录: %s\n（写回 gateway.json 失败，重启后会回到旧目录：%v）", dir, err)}
		}
	}
	return cmdReply{Handled: true, Text: fmt.Sprintf("✓ 已切换工作目录: %s", dir)}
}

// cmdCompact 手动压缩本会话上下文（与 CLI 的 /compact 同义，但作用在内核
// 克隆出的会话 Agent 上，而不是模板实例）。
func (g *Gateway) cmdCompact(s *chatSession, args string) cmdReply {
	ag := s.currentAgent()
	if ag == nil {
		return cmdReply{Handled: true, Text: "还没有会话历史可压缩（先聊一轮）"}
	}
	if ag.Compactor == nil {
		return cmdReply{Handled: true, Text: "✗ 会话压缩未启用（启动时用了 --no-compact）"}
	}
	if s.isBusy() {
		return cmdReply{Handled: true, Text: "正在跑任务，等这一轮结束再 /compact"}
	}
	msgs := ag.Initial
	if len(msgs) <= 1 {
		return cmdReply{Handled: true, Text: "消息不足，无需压缩"}
	}
	s.sendf("收到压缩指令，正在压缩上下文…")
	go func() {
		est := agent.EstimateMessages(msgs)
		newMsgs, err := ag.Compactor.CompactForce(msgs, ag.Compactor.KeepRecentTokens)
		if err != nil {
			s.sendf("✗ 压缩失败：%v", err)
			return
		}
		ag.Initial = newMsgs
		newEst := agent.EstimateMessages(newMsgs)
		// 落盘压缩记录：否则退出/重启后 Load 读回压缩前的全量历史，白压一次。
		// first_kept_index 是「文件里第几条开始保留」，与 CompactSegment 的
		// dropped 同源（历史段里被摘要掉的条数），这里直接从保留段反推更稳。
		if g.store != nil {
			summary, kept := splitSummaryAndKept(newMsgs)
			if firstKept := firstKeptIndex(g.store, s.convID, kept); firstKept >= 0 {
				if err := g.store.AppendCompaction(s.convID, summary, firstKept, est); err != nil {
					g.logf("会话 %s 压缩记录落盘失败: %v", s.convID, err)
				}
			}
		}
		reduced := est - newEst
		pct := 0.0
		if est > 0 {
			pct = float64(reduced) / float64(est) * 100
		}
		s.sendf("✓ 已压缩：%d → %d tokens（节省 %d，%.1f%%）", est, newEst, reduced, pct)
	}()
	return cmdReply{Handled: true}
}

// splitSummaryAndKept 拆出压缩后消息里的摘要文本与「保留段条数」（不含摘要）。
func splitSummaryAndKept(msgs []agent.Message) (summary string, kept int) {
	for _, m := range msgs {
		if m.Kind == agent.KindSummary {
			if summary == "" {
				summary = m.Content
			}
			continue
		}
		kept++
	}
	return summary, kept
}

// firstKeptIndex 算「会话文件里第几条开始保留」= 文件条数 - 保留条数。
//
// 为什么要对文件算而不是数 msgs：msgs 里的摘要消息是 Load 合成的，文件里没有
// 这一行；第二次压缩时两边会差 1，直接拿 dropped 当索引会少留一条历史。
func firstKeptIndex(store *session.Store, convID string, kept int) int {
	raw, err := store.LoadRaw(convID)
	if err != nil {
		return -1
	}
	idx := len(raw) - kept
	if idx < 0 {
		idx = 0
	}
	return idx
}
