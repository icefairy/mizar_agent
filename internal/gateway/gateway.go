package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// Gateway 网关核心：平台无关的准入、去重、会话路由与投递。
//
// 一个会话（同一个人 / 同一个群里的连续对话）对应：
//   - 一个 mizar 会话 id（历史落盘文件名，CLI 可用 -session 续接）
//   - 一个 Agent 实例（template.Clone()，共享 LLM/插件/技能，隔离运行态）
//   - 一个 worker goroutine（同会话串行，保证上下文顺序）
//
// 平台适配器只把 Inbound 丢进 Handle，其余都在这里。
type Gateway struct {
	cfg      *Config
	template *agent.Agent   // 组装好的主实例，作为克隆模板
	store    *session.Store // 会话历史（与 CLI 同一套 jsonl）
	idxPath  string         // 会话索引落盘路径
	cfgPath  string         // gateway.json 路径（/reply 切换模式时写回用；空=不持久化）
	version  string

	logf func(format string, args ...any)
	// run 一轮执行器（默认 runWithAgent）。测试里替换成 fake，
	// 就能在不启动 LLM 的前提下验证路由/排队/并发/命令这些网关自己的逻辑。
	run      func(s *chatSession, text string) (string, error)
	adapters []Adapter
	// senders 按「平台+会话」串行的出站队列。
	//
	// 为什么异步：适配器投递是一次同步 HTTP，而飞书要求在 3 秒内 ACK 事件，
	// 否则按 15s/5min/1h/6h 重推。把发送放在入站线程里，遇到网络抖动就会
	// 拖过 ACK 期限，表现为「同一个问题被回答好几遍」。
	// 为什么按会话串行：同一会话的「还在处理」提示与最终答复必须保持提交顺序。
	senders map[string]chan outMsg

	mu       sync.Mutex
	sessions map[string]*chatSession // 会话 key → 会话
	seen     *lruSet                 // 入站消息幂等（平台至少一次投递）
	denied   *lruSet                 // 已提示过「未授权」的用户（避免每条消息都回一句）
	sem      chan struct{}           // 全局并发闸（每轮占一格）
	idx      *sessionIndex
	stopped  bool
	// restartFn 执行重启（默认 doRestart）。测试注入替身，避免真把测试进程重启掉。
	restartFn func(restartPlan) error
}

// Options 构造参数。
type Options struct {
	Template *agent.Agent
	Store    *session.Store
	Config   *Config
	Version  string
	Logf     func(string, ...any)
	// IndexPath 会话索引落盘路径（空 = ~/.mizar/gateway-sessions.json）。
	IndexPath string
	// ConfigPath gateway.json 路径（/reply 切换回复模式后写回它；空=只改内存）。
	ConfigPath string
}

// New 创建网关。Template/Store 必填，配置为 nil 时用零值。
func New(o Options) *Gateway {
	if o.Config == nil {
		o.Config = &Config{}
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	path := o.IndexPath
	if path == "" {
		path = filepath.Join(configDir(), "gateway-sessions.json")
	}
	g := &Gateway{
		cfg:      o.Config,
		template: o.Template,
		store:    o.Store,
		idxPath:  path,
		cfgPath:  o.ConfigPath,
		version:  o.Version,
		logf:     logf,
		sessions: map[string]*chatSession{},
		senders:  map[string]chan outMsg{},
		seen:     newLRUSet(2048),
		denied:   newLRUSet(256),
		sem:      make(chan struct{}, o.Config.maxConcurrent()),
		idx:      loadIndex(path),
	}
	g.run = g.runWithAgent
	g.restartFn = doRestart
	return g
}

// Register 注册一个平台适配器（Serve 前调用）。
func (g *Gateway) Register(a Adapter) { g.adapters = append(g.adapters, a) }

// Config 暴露配置（适配器读取凭据用）。
func (g *Gateway) Config() *Config { return g.cfg }

// replyMode 当前回复模式："stream"（流式编辑）或 "whole"（整段一次发）。
func (g *Gateway) replyMode() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.replyMode()
}

// setReplyMode 切换回复模式（立即对所有会话生效），并尽量写回 gateway.json 持久化。
// 写盘失败不影响本次切换，只是重启后会回到文件里的旧值——错误返回给调用方提示。
func (g *Gateway) setReplyMode(mode string) error {
	g.mu.Lock()
	g.cfg.Session.ReplyMode = mode
	path := g.cfgPath
	snapshot := *g.cfg
	snapshot.Session = g.cfg.Session
	g.mu.Unlock()
	if path == "" {
		return nil
	}
	return SaveConfig(path, &snapshot)
}

// toolNotice 是否把每次工具调用摘要发到聊天（默认开）。
func (g *Gateway) toolNotice() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.toolNotice()
}

// setToolNotice 开关工具调用摘要（立即生效）并尽量写回 gateway.json。
func (g *Gateway) setToolNotice(on bool) error {
	g.mu.Lock()
	g.cfg.Session.ToolNotice = &on
	path := g.cfgPath
	snapshot := *g.cfg
	snapshot.Session = g.cfg.Session
	g.mu.Unlock()
	if path == "" {
		return nil
	}
	return SaveConfig(path, &snapshot)
}

// Serve 启动全部适配器，阻塞直到 ctx 取消且全部适配器退出。
func (g *Gateway) Serve(ctx context.Context) error {
	if len(g.adapters) == 0 {
		return errors.New("网关没有可用平台：检查 ~/.mizar/gateway.json 的 feishu 配置")
	}
	var wg sync.WaitGroup
	errCh := make(chan error, len(g.adapters))
	for _, a := range g.adapters {
		wg.Add(1)
		go func(a Adapter) {
			defer wg.Done()
			g.logf("平台 %s 启动", a.Name())
			if err := a.Serve(ctx); err != nil && !g.stopping() {
				g.logf("平台 %s 退出: %v", a.Name(), err)
				errCh <- fmt.Errorf("%s: %w", a.Name(), err)
			}
		}(a)
	}
	<-ctx.Done()
	g.Stop()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		return err
	}
	return nil
}

// Stop 关停所有适配器与 worker。
func (g *Gateway) Stop() {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	for _, a := range g.adapters {
		a.Stop()
	}
}

func (g *Gateway) stopping() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stopped
}

// ============================================================================
// 入站主链路
// ============================================================================

// ErrDenied 准入被拒（调用方可据此静默丢弃，不必再重试投递）。
var ErrDenied = errors.New("未授权")

// Handle 处理一条入站消息。适配器在收件事件里调用它，返回的 error 只用于
// 让适配器记日志——消息本身要么被处理、要么已被明确拒绝，不会静默丢失。
//
// 契约：**本函数不得做阻塞式网络 IO**。飞书要求事件在 3 秒内 ACK，
// 适配器是在 ACK 之前同步调用这里的；所有投递都走异步发送队列。
func (g *Gateway) Handle(in Inbound) error {
	if g.stopping() {
		return nil
	}
	// 1) 幂等：平台事件是「至少一次」投递，重推会让 Agent 把同一个任务再跑一遍。
	if in.ID != "" && !g.seen.add(in.ID) {
		g.logf("重复消息 %s，忽略", in.ID)
		return nil
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil
	}
	// 2) 准入：白名单为空且未开 AllowAll 时不跑 Agent（只回一次提示）。
	if !g.admit(in) {
		g.logf("拒绝 %s 的消息（未授权 user=%s）", in.Platform, in.UserID)
		// 只在第一次回提示：未授权的人连发十条就回十条，像被无视了反而更好。
		if !g.denied.add(in.Platform + ":" + in.UserID) {
			return ErrDenied
		}
		g.sendText(in.Platform, in.ChatID, in.ReplyToMessageID,
			"我还不能为你服务：这个用户不在网关白名单里。\n\n"+
				"服务器上要放行我，请在 ~/.mizar/gateway.json 的 access.allowed_users 里加上你的 id：\n"+in.UserID+
				"\n（或设 access.allow_all=true 放行全部成员，仅建议在自己私有的自建应用上用。）")
		return ErrDenied
	}
	// 3) 群聊 gating：没 @ 我且不是续问，就安静待着。
	if in.IsGroup() && g.cfg.groupRequireMention() && !in.Mentioned {
		g.logf("群 %s 消息未 @ 机器人，忽略", in.ChatID)
		return nil
	}

	s := g.sessionFor(in)

	// 4) Agent 正在提问（ask_user_question）：本条消息是答案，不进新任务。
	if s.takeAnswer(text) {
		g.logf("会话 %s 收到提问答复", s.convID)
		return nil
	}

	// 5) 斜杠命令：必须在排队与运行守卫之前（对齐 Hermes「两道守卫都要放行控制命令」），
	//    否则任务跑着的时候 /stop 会掉进队列，等这一轮跑完才生效——等于没用。
	if strings.HasPrefix(text, "/") {
		r := g.runCommand(s, text)
		if r.Handled {
			if r.Abort {
				s.abort()
			}
			if r.Reset {
				s.reset()
			}
			g.sendText(in.Platform, in.ChatID, in.ReplyToMessageID, r.Text)
			return nil
		}
	}

	// 6) 会话忙：优先当「实时纠正」注入（steer，当前这步做完就生效）；
	//    槽位已被占（上一条纠正还没被消费）才排队，避免丢消息。
	if s.steer(text) {
		g.logf("会话 %s 注入实时纠正", s.convID)
		return nil
	}
	if s.enqueue(text) {
		g.sendText(in.Platform, in.ChatID, in.ReplyToMessageID,
			"（已收到，正在排队；这一轮跑完就处理）")
		return nil
	}
	// 7) 空闲：交给 worker 开新一轮。
	s.submit(text)
	return nil
}

// admit 准入判定。
func (g *Gateway) admit(in Inbound) bool {
	if g.cfg.Access.AllowAll {
		return true
	}
	if len(g.cfg.Access.AllowedUsers) == 0 {
		return false
	}
	for _, u := range g.cfg.Access.AllowedUsers {
		if u == in.UserID {
			return true
		}
	}
	return false
}

// Replier 可选能力：把回复挂在某条原消息下（飞书的 reply 接口）。
// 未实现的适配器走普通 Send。
type Replier interface {
	Reply(messageID, text string) error
}

// Reactor 可选能力：给消息加/删表情（「正在处理」提示）。
// 飞书机器人 API 没有 typing indicator，Hermes 的做法就是给用户那条消息
// 挂一个 Typing 表情，跑完删掉、失败换 CrossMark。
type Reactor interface {
	// AddReaction 加表情，返回 reaction_id（删除时要用）。
	AddReaction(messageID, emoji string) (string, error)
	// RemoveReaction 删掉自己加的表情。
	RemoveReaction(messageID, reactionID string) error
}

// sendText 异步投递到平台（按会话串行，失败只记日志）。
func (g *Gateway) sendText(platform, chatID, replyTo, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if g.stopping() {
		// 关停路径上同步发一次：否则退出时的收尾提示会被直接丢掉。
		g.deliver(platform, chatID, replyTo, text)
		return
	}
	key := platform + "|" + chatID
	g.mu.Lock()
	ch, ok := g.senders[key]
	if !ok {
		ch = make(chan outMsg, 32)
		g.senders[key] = ch
		go g.senderLoop(key, platform, chatID, ch)
	}
	g.mu.Unlock()
	select {
	case ch <- outMsg{text: text, replyTo: replyTo}:
	default:
		g.logf("出站队列已满（%s），本条丢弃（%d 字）", key, len(text))
	}
}

// outMsg 一条待投递消息。
type outMsg struct {
	text    string
	replyTo string
}

// senderLoop 一个会话的出站发送循环；空闲 5 分钟后退出并摘掉映射。
func (g *Gateway) senderLoop(key, platform, chatID string, ch chan outMsg) {
	for {
		select {
		case m := <-ch:
			g.deliver(platform, chatID, m.replyTo, m.text)
		case <-time.After(5 * time.Minute):
			g.mu.Lock()
			if len(ch) == 0 && g.senders[key] == ch {
				delete(g.senders, key)
				g.mu.Unlock()
				return
			}
			g.mu.Unlock()
		}
	}
}

// deliver 真正的投递（分块 + 找不到适配器时记日志）。
func (g *Gateway) deliver(platform, chatID, replyTo, text string) {
	var ad Adapter
	for _, a := range g.adapters {
		if a.Name() == platform {
			ad = a
			break
		}
	}
	if ad == nil {
		g.logf("找不到平台 %s 的适配器，消息丢弃（%d 字）", platform, len(text))
		return
	}
	chunks := chunkText(text, maxChunkRunes)
	// 分多条时标上 (i/n)：IM 里消息可能被别的聊天插进来，没标号就看不出是连续的。
	for i, chunk := range chunks {
		if len(chunks) > 1 {
			chunk = fmt.Sprintf("(%d/%d)\n%s", i+1, len(chunks), chunk)
		}
		// 首条挂到原消息下（群里能看出是在回谁），后续分块直接发到会话。
		if i == 0 && replyTo != "" {
			if r, ok := ad.(Replier); ok {
				if err := r.Reply(replyTo, chunk); err == nil {
					continue
				} else {
					g.logf("回复投递失败，退回普通发送: %v", err)
				}
			}
		}
		if err := ad.Send(chatID, chunk); err != nil {
			g.logf("投递失败 %s→%s: %v", platform, chatID, err)
			return
		}
	}
}

// Notify 主动推送到某个会话（定时任务/后台作业完成通知用）。
// platform 为空时按 chat_id 前缀猜（oc_ 开头是飞书群/会话）。
func (g *Gateway) Notify(platform, chatID, text string) error {
	if platform == "" {
		if strings.HasPrefix(chatID, "oc_") || strings.HasPrefix(chatID, "ou_") {
			platform = "feishu"
		} else {
			return fmt.Errorf("无法从 chat_id %q 推断平台", chatID)
		}
	}
	g.sendText(platform, chatID, "", text)
	return nil
}

// NotifyHome 推送到配置的主渠道（feishu.home_channel / FEISHU_HOME_CHANNEL）。
// 未配置返回 error，调用方降级为日志。
func (g *Gateway) NotifyHome(text string) error {
	if g.cfg.Feishu == nil || g.cfg.Feishu.HomeChannel == "" {
		return errors.New("未配置主渠道（gateway.json feishu.home_channel）")
	}
	return g.Notify("feishu", g.cfg.Feishu.HomeChannel, text)
}

// ============================================================================
// 会话与 worker
// ============================================================================

// chatSession 一个聊天会话的运行态。
//
// 对外语义就是「一次聊天里的连续对话」（名字避开 internal/session 包的语义）。
type chatSession struct {
	g      *Gateway
	key    string
	convID string
	chatID string

	in Inbound // 最近一条入站（投递目标、平台名都从这取）

	mu        sync.Mutex
	ag        *agent.Agent
	busy      bool
	queue     []string
	pendingCh chan string // 等待用户回答 ask_user_question 时的收件通道
	stream    *turnStream // 本轮流式刷新器（nil=不流式）
	steered   string      // 最近一次注入但可能未被消费的纠正文本
	lastTask  string      // 本轮正在处理的任务（已落盘，回灌历史时要排除它）
	// skipAppend 下一条作为「新一轮」续跑的文本已在 steer 时落过盘，
	// turn() 不再重复 append（否则历史里会出现两条一样的纠正）。
	skipAppend string
	worker     bool
}

// sessionFor 取（或建）该入站消息所属会话。
func (g *Gateway) sessionFor(in Inbound) *chatSession {
	key := SessionKey(in, g.cfg.groupPerUser())
	g.mu.Lock()
	if s, ok := g.sessions[key]; ok {
		s.mu.Lock()
		s.in = in
		s.mu.Unlock()
		g.mu.Unlock()
		return s
	}
	convID := g.idx.idFor(key, newConvID)
	g.mu.Unlock()

	s := &chatSession{g: g, key: key, convID: convID, chatID: in.ChatID, in: in}

	g.mu.Lock()
	g.sessions[key] = s
	g.mu.Unlock()
	g.persistIndex()
	return s
}

// SessionKey 会话 key：谁在哪个会话里说的话。
//
// 形态 `<platform>:<chat_type>:<chat_id>[:<user>]`，与 Hermes 的
// build_session_key 同一套语义：
//   - 私聊按 chat_id 隔离（一人一会话）；
//   - 群聊默认再按用户细分（A、B 在同一个群里各自有上下文，互不串），
//     关掉 group_per_user 则整群共享一条。
func SessionKey(in Inbound, groupPerUser bool) string {
	chatType := in.ChatType
	if chatType == "" {
		chatType = "dm"
	}
	parts := []string{in.Platform, chatType, in.ChatID}
	if chatType != "dm" && groupPerUser && in.UserID != "" {
		parts = append(parts, in.UserID)
	}
	return strings.Join(parts, ":")
}

// ensureAgent 延迟克隆 Agent 实例（首次真正跑任务时才克隆）。
//
// 为什么延迟：/help、/status、/id 这类命令只需要会话信息，克隆一个 Agent
// （连带注册回调、复制指针）纯属浪费；更重要的是让这段路由逻辑能脱离
// LLM/插件独立测试。
func (s *chatSession) ensureAgent() *agent.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ag != nil || s.g.template == nil {
		return s.ag
	}
	ag := s.g.template.Clone()
	if ag == nil {
		return nil
	}
	agent.WorkDirs().RegisterAgent(ag)
	ag.MetricsSource = "gateway"
	ag.ConvID = s.convID
	ag.SessionUUID = s.convID
	// 注意：不给 ag.AskUser 赋值——那个字段没有任何代码读取，
	// ask_user_question 走的是 builtins 的**包级全局**回调。
	// 网关的提问通路在 Gateway.AskUser 里按会话路由，由 main 接线。
	s.ag = ag
	return ag
}

// submit 提交一条新任务（worker 不在就起一个）。
func (s *chatSession) submit(text string) {
	s.mu.Lock()
	if s.worker {
		s.queue = append(s.queue, text)
		s.mu.Unlock()
		return
	}
	s.worker = true
	s.mu.Unlock()
	go s.run(text)
}

// enqueue 忙时排队；返回是否被排入队列。
func (s *chatSession) enqueue(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.busy {
		return false
	}
	s.queue = append(s.queue, text)
	return true
}

// steer 尝试把消息作为实时纠正注入正在跑的循环。
func (s *chatSession) steer(text string) bool {
	s.mu.Lock()
	ag := s.ag
	busy := s.busy
	has := false
	if ag != nil {
		has = ag.PendingSteer()
	}
	s.mu.Unlock()
	// 只看 s.busy：它在 turn 执行期间为真，等价于「Agent 正在跑」，
	// 且比 ag.Running() 更贴近网关的会话语义（后者是 Agent 实例的全局状态）。
	if !busy || ag == nil || has {
		return false
	}
	ag.Steer(text)
	// 落盘到会话历史：否则这轮结束后的历史里没有这条纠正（下一轮回灌 Initial 时
	// 只有 AI 的答复、没有纠正原文），用户回看/续聊都会漏掉它。
	// 与 WebUI handleWebSteer 的 appendMsg 对齐。
	s.append(agent.Message{Role: agent.RoleUser, Content: text})
	s.mu.Lock()
	s.steered = text
	s.mu.Unlock()
	return true
}

// takeAnswer 若该会话正等待用户回答提问，把文本投过去并返回 true。
func (s *chatSession) takeAnswer(text string) bool {
	s.mu.Lock()
	ch := s.pendingCh
	s.pendingCh = nil
	s.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- text:
		return true
	default:
		return false
	}
}

func (s *chatSession) abort() {
	s.mu.Lock()
	ag := s.ag
	s.mu.Unlock()
	if ag != nil {
		ag.Abort()
		ag.ClearSteer()
	}
}

// reset 清空上下文：内存里的 Initial 与落盘历史都清掉，
// 但保留会话 id（否则 /id 打印的东西和实际文件对不上）。
func (s *chatSession) reset() {
	s.mu.Lock()
	ag := s.ag
	s.mu.Unlock()
	if ag != nil {
		ag.Reset()
	}
	if s.g.store != nil {
		_ = s.g.store.Delete(s.convID)
	}
}

// run worker 主循环：串行消费该会话的任务。
//
// 退出前再查一次队列：turn 结束到 worker 摘牌之间会有新消息落进 queue，
// 那时 Handle 看 worker 还在就不会另起 goroutine（只 append），
// 若这里不再捞一次，那条消息就永远没人处理了。
func (s *chatSession) run(text string) {
	for text != "" {
		text = s.turn(text)
	}
	if next := s.retire(); next != "" {
		go s.run(next)
	}
}

// retire 尝试结束 worker；若期间又有排队消息，返回下一条并保住 worker 标志。
// 队列确实空了才从会话表摘除——否则 map 会随「聊过的人」无限增长
// （每条会话还挂着一个克隆的 Agent 实例）。
func (s *chatSession) retire() string {
	s.mu.Lock()
	if len(s.queue) > 0 {
		next := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		return next // worker 保持 true，交回调用方续跑
	}
	s.worker = false
	s.mu.Unlock()

	g := s.g
	// 锁顺序统一为 g.mu → s.mu（与 sessionFor 一致），反序会死锁。
	g.mu.Lock()
	if g.sessions[s.key] == s {
		s.mu.Lock()
		idle := !s.busy && !s.worker && len(s.queue) == 0
		s.mu.Unlock()
		if idle {
			delete(g.sessions, s.key)
		}
	}
	g.mu.Unlock()
	return ""
}

// turn 跑一轮：抢并发闸 → 执行（g.run，默认走 Agent）→ 落盘 → 投递 → 续跑排队消息。
func (s *chatSession) turn(text string) string {
	s.semAcquire()
	defer s.semRelease()

	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()

	// 用户消息先落盘：运行期间新增的排队消息才会排在它之后（顺序与聊天里一致）。
	// 放在网关层而不是执行器里，历史归属才不依赖具体执行方式。
	s.mu.Lock()
	s.lastTask = text
	skipAppend := s.skipAppend == text && text != ""
	if skipAppend {
		s.skipAppend = ""
	}
	s.mu.Unlock()
	if !skipAppend {
		s.append(agent.Message{Role: agent.RoleUser, Content: text})
	}

	// 进度提示：Agent 在 IM 里跑几分钟很正常（读代码、跑测试），
	// 但没有 TUI 的那行 spinner，用户只会以为机器人死了。
	stopAck := s.ackSlow()
	// 流式：把 LLM 的段落增量刷到一条消息上（适配器支持就地编辑才启用）。
	// 「正在处理」表情也在这里挂上（飞书没有 typing indicator，Hermes 用表情替代）。
	ts := s.g.newTurnStream(s)
	s.mu.Lock()
	s.stream = ts
	s.mu.Unlock()
	ts.begin()
	start := time.Now()
	reply, err := s.g.run(s, text)
	stopAck()
	failed := err != nil && !errors.Is(err, agent.ErrAborted)
	delivered := ts.Finish(reply, failed)
	s.mu.Lock()
	s.stream = nil
	s.mu.Unlock()
	if failed {
		s.g.logf("会话 %s 运行失败: %v", s.convID, err)
		s.sendf("⚠️ 这一轮失败了：%v", err)
		reply = ""
	}
	if strings.TrimSpace(reply) != "" {
		s.append(agent.Message{Role: agent.RoleAssistant, Content: reply})
		if !delivered {
			s.sendf("%s", reply)
		}
	}
	s.g.logf("会话 %s 一轮结束: %d 字答复, %s", s.convID, len(reply), time.Since(start).Round(time.Second))

	// 注入过但没被循环消费的纠正（在最后一步之后才注入的）不能当空气：
	// agent 不公开读取 steer 内容，所以自己留了副本，这里当作新任务续跑。
	ag := s.currentAgent()
	s.mu.Lock()
	left := s.steered
	s.steered = ""
	if left != "" && ag != nil && ag.PendingSteer() {
		ag.ClearSteer()
		// 这条纠正 steer 时已经落过盘：续跑成新一轮时别在 turn() 里重复 append。
		s.skipAppend = left
		s.mu.Unlock()
		return left
	}
	if len(s.queue) > 0 {
		next := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		return next
	}
	s.mu.Unlock()
	return ""
}

// currentAgent 当前克隆出的 Agent（未克隆返回 nil）。
func (s *chatSession) currentAgent() *agent.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ag
}

// currentStream 当前轮次的流式刷新器（没有则 nil）。
func (s *chatSession) currentStream() *turnStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream
}

// history 回灌用的历史：落盘历史去掉末尾「本轮刚写入的用户消息」。
func (s *chatSession) history() []agent.Message {
	if s.g.store == nil {
		return nil
	}
	msgs, err := s.g.store.Load(s.convID)
	if err != nil {
		s.g.logf("会话 %s 历史加载失败（本轮按新会话跑）: %v", s.convID, err)
		return nil
	}
	s.mu.Lock()
	task := s.lastTask
	s.mu.Unlock()
	if n := len(msgs); n > 0 && msgs[n-1].Role == agent.RoleUser && msgs[n-1].Content == task {
		msgs = msgs[:n-1]
	}
	return msgs
}

// runWithAgent 默认的一轮执行器：取 Agent、回灌历史、落盘、跑循环。
func (g *Gateway) runWithAgent(s *chatSession, text string) (string, error) {
	ag := s.ensureAgent()
	if ag == nil {
		return "", errors.New("网关没有可用的 Agent 实例（模板未初始化）")
	}
	// 回灌历史（含压缩成果）：Run 只认 a.Initial。
	// 排除本轮刚落盘的那条用户消息——它会作为 task 由 Run 自己加进去，
	// 留着就变成「同一句用户消息在请求里出现两次」。
	ag.Initial = s.history()

	// 工具交换实时落盘：不这样做，Agent 模式下的工具过程只活在内存，
	// 下一轮（或崩溃后）历史里就没有工具交换，前缀缓存从工具段起断裂。
	var exMu sync.Mutex
	ag.OnToolExchange = func(tool, args, callID, reply, reason, out string, err error) {
		msgs := agent.ToolExchangeMessagesWith(callID, reply, tool, args, reason, out, err)
		exMu.Lock()
		defer exMu.Unlock()
		for _, m := range msgs {
			s.append(m)
		}
		// 工具调用摘要发到聊天（默认开，/toolnotice off 可关）：IM 没有过程面板，
		// 一行「🔧 bash · <参数>」让用户知道 Agent 在干什么。
		if g.toolNotice() {
			s.sendf("%s", toolNoticeText(tool, args, err))
		}
	}
	// 压缩/自愈落盘：跨进程续接时才不会重复压缩。
	convID, store := s.convID, g.store
	ag.OnCompact = func(summary string, dropped, tokensBefore int) {
		if store == nil {
			return
		}
		if err := store.AppendCompaction(convID, summary, dropped, tokensBefore); err != nil {
			g.logf("会话 %s 压缩记录落盘失败: %v", convID, err)
		}
	}
	// 流式：把每步 LLM 的可显示增量接给本轮 turnStream（提取器剥掉控制 JSON）。
	var stopStream func()
	if ts := s.currentStream(); ts != nil {
		var extr agent.StreamTextExtractor
		curStep := -1
		ag.OnLLMStream = func(step int, d agent.StreamDelta) {
			if step != curStep {
				// 步骤切换：工具调用后模型会重新输出，提取器要重置；
				// 已经吐过的前导说明自成一段气泡，最终答复另起一条。
				extr.Reset()
				if curStep >= 0 {
					ts.Break()
				}
				curStep = step
			}
			if d.Content == "" {
				return
			}
			if inc := extr.Feed(d.Content); inc != "" {
				ts.Chunk(inc)
			}
		}
		stopStream = func() { ag.OnLLMStream = nil }
	}
	reply, err := ag.Run(text)
	if stopStream != nil {
		stopStream()
	}
	ag.OnToolExchange = nil
	ag.OnCompact = nil
	return reply, err
}

// ackSlow 起一个延迟提示：超过 ackAfter 秒还没结束就发一句「还在跑」。
// 返回的函数必须调用（停掉定时器）。
//
// 已经在流式刷新（用户能看到内容在长）时不再发这句——两条消息会互相干扰。
func (s *chatSession) ackSlow() func() {
	secs := s.g.cfg.ackAfter()
	if secs <= 0 {
		return func() {}
	}
	stopped := false
	var mu sync.Mutex
	t := time.AfterFunc(time.Duration(secs)*time.Second, func() {
		mu.Lock()
		done := stopped
		mu.Unlock()
		if done {
			return
		}
		if ts := s.currentStream(); ts != nil && ts.hasSent() {
			return // 已经在流式输出，不用再提醒
		}
		s.sendf("还在处理，请稍等（跑久了可以直接发消息纠正方向，或 /stop 停止）")
	})
	return func() {
		mu.Lock()
		stopped = true
		mu.Unlock()
		t.Stop()
	}
}

// AskUser 是 ask_user_question / 权限确认 / 计划审批的提问通路（main 里接到
// builtins.SetAskUser 与 agent.SetPlanAskUser）：把问题发到聊天里，
// 阻塞等该会话的下一条消息作为答复。
//
// 为什么需要「猜会话」：那条通路是包级全局回调，签名里没有会话信息
// （Web 侧的 Server.AskUser 也是同样处境，用「恰好一个会话在跑」判定）。
// 判不出来时不猜——退回降级文案，让模型把选项写进正文，用户回选项字母即成新任务，
// 这样在多个会话并发时也不会把 A 的问题弹到 B 的群里。
func (g *Gateway) AskUser(questionsJSON string) (string, error) {
	s := g.busySessionForAsk()
	if s == nil {
		return degradeAnswers(questionsJSON, "无法确定该向谁提问（同时有多个会话在跑，或缺少会话信息）。"+
			"请把这些选项作为普通文本写进你的回复正文，请用户在下一条消息里回复选项字母；不要重试本工具。"), nil
	}
	return s.askUser(questionsJSON)
}

// busySessionForAsk 唯一在跑的会话；0 个或多个都返回 nil（宁可不问，不要问错人）。
func (g *Gateway) busySessionForAsk() *chatSession {
	g.mu.Lock()
	all := make([]*chatSession, 0, len(g.sessions))
	for _, s := range g.sessions {
		all = append(all, s)
	}
	g.mu.Unlock()
	var found *chatSession
	n := 0
	for _, s := range all {
		if s.isBusy() {
			n++
			found = s
		}
	}
	if n == 1 {
		return found
	}
	return nil
}

// askUser 把问题发到本会话的聊天里，阻塞等下一条消息作为答复。
func (s *chatSession) askUser(questionsJSON string) (string, error) {
	ch := make(chan string, 1)
	s.mu.Lock()
	if s.pendingCh != nil {
		s.mu.Unlock()
		return "", errors.New("已有一个待回答的提问")
	}
	s.pendingCh = ch
	s.mu.Unlock()

	s.sendf("%s", formatAskJSON(questionsJSON))
	select {
	case ans := <-ch:
		return parseAnswer(questionsJSON, ans), nil
	case <-time.After(askTimeout):
		s.mu.Lock()
		if s.pendingCh == ch {
			s.pendingCh = nil
		}
		s.mu.Unlock()
		s.sendf("（刚才的问题超时没等到答复，我按自己的判断继续。）")
		// 返回合法 answers JSON 而不是 error：builtins 会把回调结果按
		// []builtins.Answer 解析，给一段裸文本会变成工具报错，模型看不到原因。
		return degradeAnswers(questionsJSON, "用户超时未答复，请按自己的判断继续，并在回复里说明你做了什么假设。"), nil
	}
}

// askTimeout 提问等待上限。Web 侧刻意不设超时（人可能几小时后才回来），
// 但 IM 里机器人重启会丢掉这个 goroutine，留个上限更稳。
const askTimeout = 60 * time.Minute

func (s *chatSession) append(m agent.Message) {
	if s.g.store == nil {
		return
	}
	if err := s.g.store.Append(s.convID, m); err != nil {
		s.g.logf("会话 %s 落盘失败: %v", s.convID, err)
	}
}

func (s *chatSession) sendf(format string, args ...any) {
	s.g.sendText(s.in.Platform, s.chatID, s.in.ReplyToMessageID, fmt.Sprintf(format, args...))
}

// toolNoticeText 工具调用摘要（一行）：🔧 bash · <参数前80字>；出错时换成 ✗ 并带错误摘要。
// 参数/错误里的换行压成空格，保证是一条单行消息（不把聊天刷成多行）。
func toolNoticeText(tool, args string, err error) string {
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	icon := "🔧"
	if err != nil {
		icon = "✗"
	}
	line := icon + " " + tool
	if a := flat(args); a != "" {
		line += " · " + truncate(a, 80)
	}
	if err != nil {
		line += " → " + truncate(flat(err.Error()), 60)
	}
	return line
}

func (s *chatSession) semAcquire() { s.g.sem <- struct{}{} }
func (s *chatSession) semRelease() { <-s.g.sem }

// ============================================================================
// 工具
// ============================================================================

// newConvID 生成会话 id（与 CLI 的 uuid 风格不必一致，只要求唯一且文件名安全）。
func newConvID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("gw-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// lruSet 一个有界的「见过的 id」集合。
//
// 平台事件是至少一次投递（飞书在 3 秒内没收到 ACK 会按 15s/5min/1h/6h 重推），
// 不去重的后果是同一个任务被跑两遍——在能改文件的 Agent 上这很危险。
type lruSet struct {
	mu    sync.Mutex
	order []string
	set   map[string]bool
	max   int
}

func newLRUSet(max int) *lruSet {
	if max <= 0 {
		max = 1024
	}
	return &lruSet{set: map[string]bool{}, max: max}
}

// add 记入 id；返回 false 表示之前已经见过（重复投递）。
func (l *lruSet) add(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.set[id] {
		return false
	}
	l.set[id] = true
	l.order = append(l.order, id)
	if len(l.order) > l.max {
		drop := l.order[0]
		l.order = l.order[1:]
		delete(l.set, drop)
	}
	return true
}

// ---- 会话索引持久化 ----

func loadIndex(path string) *sessionIndex {
	ix := newSessionIndex()
	b, err := os.ReadFile(path)
	if err != nil {
		return ix
	}
	_ = json.Unmarshal(b, ix)
	if ix.ByKey == nil {
		ix.ByKey = map[string]string{}
	}
	return ix
}

// persistIndex 写盘（失败只记日志：丢了索引只是下次从新会话开始，不影响运行）。
func (g *Gateway) persistIndex() {
	g.mu.Lock()
	b, err := json.MarshalIndent(g.idx, "", "  ")
	g.mu.Unlock()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(g.idxPath), 0o755); err != nil {
		g.logf("会话索引目录创建失败: %v", err)
		return
	}
	if err := os.WriteFile(g.idxPath, b, 0o644); err != nil {
		g.logf("会话索引写盘失败: %v", err)
	}
}

// Sessions 当前活跃会话数（诊断用）。
// busyCount 正在跑任务的会话数（/status 用）。
func (g *Gateway) busyCount() int {
	g.mu.Lock()
	all := make([]*chatSession, 0, len(g.sessions))
	for _, s := range g.sessions {
		all = append(all, s)
	}
	g.mu.Unlock()
	n := 0
	for _, s := range all {
		s.mu.Lock()
		if s.busy {
			n++
		}
		s.mu.Unlock()
	}
	return n
}

// Sessions 当前活跃会话数（诊断用）。
func (g *Gateway) Sessions() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.sessions)
}

// identity 取会话名与最近一次发送者 id 的快照（读 s.in 必须走锁）。
func (s *chatSession) identity() (chatName, userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.in.ChatName, s.in.UserID
}

// platform 该会话所属平台名。
func (s *chatSession) platform() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.in.Platform
}

// isBusy 该会话是否正在跑任务。
func (s *chatSession) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}
