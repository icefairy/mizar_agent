package server

import (
	"sync"

	"mizar/internal/agent"
)

// agentPool 按会话提供独立的 Agent 实例，实现真正的多会话并发。
//
// 为什么需要：Agent 实例上挂着本轮专属的可变状态 ——
//   - Initial（会话历史，每次 Run 前注入）
//   - OnLLMStream / OnToolExchange / OnCompact（流式与落盘回调，闭包捕获会话 id）
//   - steer 槽位、aborted 标志、runActive、runCancel、currentTask
//
// 这些字段一旦被两个会话同时 Run 就会互相覆盖：A 的流式增量会写进 B 的窗口，
// A 的纠正消息会被 B 的循环消费。所以并发的前提是每个会话一个实例。
//
// 而真正昂贵/全局的资源按设计共享：LLM client、插件管理器（工具注册表）、
// Jobs 后台任务注册表、GoalService 等 —— 它们本来就是进程级单例，
// 复制反而会让两边的注册表不一致。
//
// 参照 Hermes gateway 的做法（gateway/run.py 的 _agent_cache：
// OrderedDict[session_key] -> AIAgent，按会话缓存 + LRU 上限）。
// maxPoolConvs 池里最多保留多少个会话 Agent 实例。
//
// 为什么需要上限：/web/api/run|abort|steer 等入口只校验 convID 非空，传任意
// 不存在的 id 都会 Clone() 一个 Agent 并常驻 byConv（每个还带着会话历史），
// 而只有 DELETE 会话才 drop —— 一个脚本循环发随机 id 就能让内存只涨不落。
// 与文件头注释里提的 Hermes _agent_cache 对齐：按会话缓存 + LRU 上限。
const maxPoolConvs = 64

type agentPool struct {
	template *agent.Agent // 组装好的主实例，作为克隆模板兼「默认会话」实例
	mu       sync.Mutex
	byConv   map[string]*agent.Agent
	// order 最近使用顺序：末尾 = 刚用过，头部 = 最久未用（淘汰候选）。
	order []string
}

func newAgentPool(template *agent.Agent) *agentPool {
	return &agentPool{template: template, byConv: map[string]*agent.Agent{}}
}

// forConv 取该会话专属的 Agent，没有就克隆一个。
// convID 为空时返回模板实例（非 Web 入口 /v1、/rpc 无会话概念，沿用原行为）。
func (p *agentPool) forConv(convID string) *agent.Agent {
	if p == nil || p.template == nil {
		return nil
	}
	if convID == "" {
		return p.template
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if a, ok := p.byConv[convID]; ok {
		p.touchLocked(convID)
		return a
	}
	p.evictLocked()
	a := p.template.Clone()
	agent.WorkDirs().RegisterAgent(a)
	// 行为指标来源标注（分层看数据用：WebUI 与 CLI 的步数分布不该混在一张表里）
	a.MetricsSource = "webui"
	// 写入会话归属：Hooks 是进程级共享的，钩子只能从 HookContext.SessionID
	// 得知「这次事件属于哪个会话」。不设这一项，多会话并发时事件会带错 id，
	// 前端就把 A 的输出渲染进 B 的窗口（2026-11-14 用户实测问题）。
	a.ConvID = convID
	// 出站会话头（x-session-id）用同一个 id：WebUI 的会话 id 就是聊天窗口那个，
	// 跨轮恒定，网关据此把同一窗口的请求钉到同一上游实例。
	a.SessionUUID = convID
	p.byConv[convID] = a
	p.order = append(p.order, convID)
	return a
}

// touchLocked 把会话标记为「最近使用」（移到 order 末尾）。调用方须持锁。
func (p *agentPool) touchLocked(convID string) {
	for i, id := range p.order {
		if id == convID {
			p.order = append(append(p.order[:i], p.order[i+1:]...), convID)
			return
		}
	}
	p.order = append(p.order, convID)
}

// evictLocked 池子满时按 LRU 淘汰，但**正在跑的那一轮不能淘汰**（淘汰后下一次
// 取实例会 Clone 一个新的，跑着的那轮状态就丢了）——在跑的会话轮回到队尾继续等。
// 调用方须持锁。
func (p *agentPool) evictLocked() {
	for tries := 0; len(p.byConv) >= maxPoolConvs && tries < len(p.order); tries++ {
		if len(p.order) == 0 {
			return
		}
		oldest := p.order[0]
		p.order = p.order[1:]
		a, ok := p.byConv[oldest]
		if !ok {
			continue
		}
		if a != nil && a.Running() {
			p.order = append(p.order, oldest)
			continue
		}
		delete(p.byConv, oldest)
		if a != nil {
			agent.WorkDirs().UnregisterAgent(a)
		}
	}
}

// peek 取已存在的实例，不创建（用于查询 Running/Aborted 等）。
func (p *agentPool) peek(convID string) *agent.Agent {
	if p == nil {
		return nil
	}
	if convID == "" {
		return p.template
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byConv[convID]
}

// drop 会话删除时释放其 Agent（避免长期累积）。
func (p *agentPool) drop(convID string) {
	if p == nil || convID == "" {
		return
	}
	p.mu.Lock()
	a := p.byConv[convID]
	delete(p.byConv, convID)
	for i, id := range p.order { // 从 LRU 队列里一并摘掉，避免队列只增不减
		if id == convID {
			p.order = append(p.order[:i], p.order[i+1:]...)
			break
		}
	}
	p.mu.Unlock()
	// 会话删除时注销实例，避免 /cd 的同步集合长期累积失效指针
	if a != nil {
		agent.WorkDirs().UnregisterAgent(a)
	}
}

// busyConvs 返回当前真有 loop 在跑的会话 id 列表（供状态查询）。
func (p *agentPool) busyConvs() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for id, a := range p.byConv {
		if a != nil && a.Running() {
			out = append(out, id)
		}
	}
	if p.template != nil && p.template.Running() {
		out = append(out, "")
	}
	return out
}

// count 已分配的实例数（含模板不算）。测试与运维观测用。
func (p *agentPool) count() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byConv)
}
