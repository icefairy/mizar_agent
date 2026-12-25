// Package agent 实现子代理委派（对齐 hermes delegate_tool / subagent_lifecycle）。
//
// 设计要点（v0.8.7 重写，修掉此前「僵尸骨架」）：
//   - 子 agent = 独立的 Agent 实例，跑原生 Run() 主循环——自带工具解析/执行/
//     纠错/压缩/步数预算，不再另写第二套解析循环（两套逻辑迟早漂移）。
//   - LLM 与插件注册表共享（进程级服务）；工具清单里过滤掉委派类工具，防无限递归。
//   - 运行态（Initial / 回调 / 取消槽）天然隔离：每个子 agent 一个 New() 实例。
//   - delegate_task 异步返回句柄：Plugins.Call 有 30s 硬超时，同步等子任务必被砍。
//   - 结果回灌：复用 Jobs.DrainDone() 已挂进主循环(loop.go:655)的完成通知通道，
//     零主循环改动即可让结果自动进主对话。
//   - tasks[] 一次 fan-out 多个并发跑；并发上限 semaphore + 超时 context + 真 Cancel。
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mizar/internal/metrics"
	"mizar/internal/plugins"
	"mizar/internal/worktree"
)

// ============================================================================
// 状态与句柄
// ============================================================================

type SubagentState string

const (
	SubagentPending   SubagentState = "PENDING"
	SubagentRunning   SubagentState = "RUNNING"
	SubagentSucceeded SubagentState = "SUCCEEDED"
	SubagentFailed    SubagentState = "FAILED"
	SubagentCancelled SubagentState = "CANCELLED"
)

// SubagentLaunchRequest 单个子任务。tasks[] 里每一项都是它。
type SubagentLaunchRequest struct {
	Goal         string   `json:"goal"`
	Context      string   `json:"context,omitempty"`
	Role         string   `json:"role,omitempty"`
	Model        string   `json:"model,omitempty"`
	BlockedTools []string `json:"blocked_tools,omitempty"`
	// AllowedTools 本次任务授权的工具白名单（文章「三交集」的第三项：
	// 用人的人此刻能做的 ∩ Agent 本身被允许做的 ∩ **本次任务被授权的**）。
	// 空 = 不额外收窄（沿用现行为）。非空时它是**硬白名单**：
	// 不在清单里的工具不会注册进子代理，模型不守约也调不到。
	// 嵌套派发时逐跳**只收窄不放宽**（见 narrowAllowedTools）。
	AllowedTools []string `json:"allowed_tools,omitempty"`
	WorkingDir   string   `json:"working_dir,omitempty"`
	TimeoutSecs  int      `json:"timeout_seconds,omitempty"`
	MaxSteps     int      `json:"max_steps,omitempty"`
	// P2-1 验收门槛：子任务正常收尾后执行 verify shell 命令（退出码 0 = 达标）；
	// 不达标则自动 continue 一轮（最多 VerifyRetries 次），把失败输出带给子代理修正。
	Verify        string `json:"verify,omitempty"`
	VerifyRetries int    `json:"verify_retries,omitempty"`
	// P2-2 精简 system：默认子代理只继承主 system 的基础身份与语言约定，
	// 不继承委派策略/配置指路等主对话专属段（省 token、降路径依赖）；
	// 显式 true 时全量继承（向后兼容）。
	InheritSystem bool `json:"inherit_system,omitempty"`
	// OwnerConv 派发者会话 id（由 loop.go 在调用 delegate_task 时按当前会话注入，
	// 用内部键 _owner_conv 传参；完成通知定向投递，避免多会话并发串台）。
	// 用带下划线的内部键而非 json:"-"，是因为工具参数走 JSON 解析后才能拿到。
	OwnerConv string `json:"_owner_conv,omitempty"`
	// BatchSize 同批派发的任务数（>1 表示并行 fan-out）。用于注入「独立视角」契约，
	// 防止多代理 structurally coupling 导致的多样性崩溃（arXiv:2604.18005）。
	BatchSize int `json:"_batch_size,omitempty"`
}

// SubagentHandle 一个子代理的运行句柄。register 写进 subs map 后 get/list 才查得到。
type SubagentHandle struct {
	ID         string        `json:"id"`
	Goal       string        `json:"goal"`
	State      SubagentState `json:"state"`
	CreatedAt  time.Time     `json:"created_at"`
	Depth      int           `json:"depth"`
	Role       string        `json:"role,omitempty"`  // 行为预设（内置四角色或自定义类型名）
	Model      string        `json:"model,omitempty"` // 实际使用的模型（req.Model 生效后回显）
	WorkingDir string        `json:"working_dir,omitempty"`
	Result     string        `json:"result,omitempty"`
	Error      string        `json:"error,omitempty"`
	// StepsUsed 本子任务实际执行步数（OnStep 回调计数，P0-2；此前恒为 0）。
	StepsUsed int `json:"steps_used,omitempty"`
	// Partial 标记结果/产出为「超时或步数耗尽时的部分产出」，主代理应按磁盘状态恢复而非重跑全批。
	Partial bool   `json:"partial,omitempty"`
	Batch   string `json:"batch,omitempty"` // 同一次 fan-out 的批次 id
	// TokensIn/TokensOut 本子任务累计 token 用量（GAP-S5）：流式路径的 usage 分片
	// 累加（prompt 每次调用含全量历史，总和即「处理过的 token」口径，可评估成本）。
	// 非流式 LLM / 网关不下发 usage 时为 0（best-effort 计量）。
	TokensIn  int `json:"tokens_in,omitempty"`
	TokensOut int `json:"tokens_out,omitempty"`

	// Progress 最近 N 条运行步骤（get_subagent / /subagents 可见；运行中持续更新，
	// 终态后保留最后一批供事后查看）。快照字段，由 snapshot() 从 progress 复制。
	Progress []string `json:"progress,omitempty"`
	// TraceFile 全量执行轨迹的落盘路径（A1 / TraceElephant：失败归因需要完整
	// 工具输入/上下文，不能只留终态快照）。为空表示未落盘或未采集。
	TraceFile string `json:"trace_file,omitempty"`

	cancel context.CancelFunc `json:"-"` // 运行态，不序列化
	child  *Agent             `json:"-"` // 运行中的子 Agent（供 Steer 注入纠正）

	progress []string // 运行中进度（child.OnStep 写入，sm.mu 保护）；快照时截取到 Progress

	// Transcript 子代理自己的对话历史（P1，2026-11-15）：child.OnTranscript 在
	// 每次 Run 结束时写入。供 delegate_task(action=continue) 续跑——重建 child 时
	// 把它灌进 Initial，子代理就「记得」上次说过什么、改过哪些文件。
	// 落盘时只保留可读消息（工具结果可能巨大，见 transcriptForPersist）。
	Transcript []Message `json:"transcript,omitempty"`
	// Request 原始派发参数（continue 时要沿用 role/model/working_dir/工具白名单）。
	Request SubagentLaunchRequest `json:"request,omitempty"`
	// Continues 续跑次数（continue 一次 +1），供观测。
	Continues int `json:"continues,omitempty"`
}

// maxSubagentProgress 进度缓冲上限：只留最近 N 条，防长任务把句柄撑爆。
const maxSubagentProgress = 20

// snapshot 返回可安全序列化的副本（去掉 cancel/child 运行态）。
// 调用方必须已持有 sm.mu（读锁即可）：progress 由子 goroutine 在写锁下追加。
func (h *SubagentHandle) snapshot() SubagentHandle {
	return SubagentHandle{
		ID: h.ID, Goal: h.Goal, State: h.State, CreatedAt: h.CreatedAt,
		Depth: h.Depth, Role: h.Role, Model: h.Model, WorkingDir: h.WorkingDir,
		Result: h.Result, Error: h.Error,
		StepsUsed: h.StepsUsed, Batch: h.Batch, Partial: h.Partial,
		TokensIn: h.TokensIn, TokensOut: h.TokensOut,
		Progress:   append([]string(nil), h.progress...),
		TraceFile:  h.TraceFile,
		Transcript: transcriptForPersist(h.Transcript),
		Request:    h.Request,
		Continues:  h.Continues,
	}
}

// modelDeriver 可选接口：LLM 能派生一个只换模型的新实例（子任务指定 model 时用）。
// 放在 agent 包用接口断言，避免 import llm 造成循环依赖。llm.OpenAI 实现它。
type modelDeriver interface {
	WithModel(model string) LLM
}

// ============================================================================
// SubagentManager
// ============================================================================

const (
	defaultMaxConcurrent = 4  // 子代理并发槽数：一次最多几个同时跑（原 10 太猛，易打爆上游导致集体超时）
	maxBatchSize         = 32 // 一次 fan-out 允许的任务数上限（> 并发槽数：多出的排队等槽，不直接拒绝）
	defaultMaxDepth      = 3
	defaultMaxSteps      = 50
	defaultTimeoutSecs   = 300
	// 排队等待槽位的固定上限：与执行预算（TimeoutSecs）解耦。
	// 排队是等别的任务腾槽，不该吃掉任务的执行时间；给一个独立的、较短的
	// 上限即可（队列太长时早失败早回灌，用户能立刻看到"排队超时"而非"执行超时"）。
	defaultQueueWaitSecs = 120
)

type SubagentManager struct {
	mu         sync.RWMutex
	subs       map[string]*SubagentHandle
	nextID     atomic.Int64
	maxDepth   int
	maxSteps   int
	parentLLM  LLM                   // 只要求 LLM（Run 内部自己按接口能力选 tools/ctx）
	parentSys  string                // 主 system（子 agent 个性化指令层）
	pm         *plugins.Manager      // 共享插件注册表（只读复制工具清单）
	jobNotify  func(note string)     // 结果回灌：完成通知塞进主循环可见通道
	onProgress func(id, line string) // 进度推送（GAP-S3 收尾）：每步进度行回调，nil = 关闭
	persister  func(SubagentHandle)  // 终态落盘（GAP-S4）：快照交调用方持久化，nil = 不落盘
	permission *PermissionGate       // 权限门禁（GAP-S2）：与主代理共用同一实例，nil = 无门禁
	// compactor / tuner：子代理上下文压缩与弱模型宽容（2026-11-15 审计修复）。
	// 此前子代理这两项恒 nil → 「自带压缩/纠错」不成立，长任务会撞上下文上限。
	compactor     *Compactor
	tuner         *WeakModelTuner
	customTypes   map[string]AgentType // 用户自定义子代理类型（GAP-S1 第二层），nil = 无
	sem           chan struct{}        // 并发上限
	maxConcurrent int                  // 并发槽数（由配置注入，默认 defaultMaxConcurrent）

	// 完成通知定向队列：key = 会话 id，value = 该会话专属的完成通知。
	// 背景：主 Agent 模板被 Clone 成每会话一个实例，但 SubagentManager 是进程级共享的
	// （clone.go 里 SubAgents 直接复用指针）。原实现把子代理完成通知塞进共享 Jobs Registry，
	// 任何会话的 Agent.Run 在循环头 DrainDone() 都会捞走全部通知——A 会话跑着，
	// 却收到 B 会话子代理的「完成」，串台且让模型以为自己派的任务完成了。
	// 改成按会话 id 分桶，每个 Run 只 drain 自己那一桶。
	jobNotes   sync.Map // map[string][]string
	jobNotesMu sync.Mutex
	// queueWait 排队等槽的上限（默认 defaultQueueWaitSecs 秒）。
	// 与执行预算解耦；测试里可改短以便快速验证排队超时。
	queueWait time.Duration
	// parentSessionID 取主代理当前会话 id（出站 x-session-id 继承用，nil = 不继承）。
	parentSessionID func() string
	// runMetrics 行为指标回调（nil = 不采集）。
	runMetrics func(metrics.RunRecord)
	// policyLimits 策略层对子代理步数/超时的「只收紧」上限（nil = 不启用）。
	// 返回 (maxSteps, timeoutSecs)，0 表示不收紧；由 main.go 接 PreDelegation 策略。
	policyLimits func() (int, int)
}

// SetPolicyLimits 注册策略层对子代理步数/超时的收紧上限（nil = 关闭）。
func (sm *SubagentManager) SetPolicyLimits(f func() (int, int)) {
	sm.mu.Lock()
	sm.policyLimits = f
	sm.mu.Unlock()
}

// SetOnProgress 注册进度推送回调（GAP-S3 收尾：推送式可见性）。nil = 关闭。
// 与 JobNotify（完成回灌）互补：OnStep 每步/每次工具调用触发，本回调把
// (句柄id, 进度行) 转给订阅方（TUI 状态栏 / WebUI WS 广播）。
// 回调在子 agent goroutine 里同步调用且**不带锁**——订阅方必须非阻塞
// （自己分发/节流），否则会拖慢子循环。
func (sm *SubagentManager) SetOnProgress(f func(id, line string)) {
	sm.mu.Lock()
	sm.onProgress = f
	sm.mu.Unlock()
}

// SetPersister 注册终态落盘回调（GAP-S4）。句柄到达 SUCCEEDED/FAILED/CANCELLED
// 时以快照调用一次（锁外）。回调可能做文件 IO，必须自己兜错误、不能 panic。
// nil = 不落盘（默认，行为与旧版一致）。
func (sm *SubagentManager) SetPersister(f func(SubagentHandle)) {
	sm.mu.Lock()
	sm.persister = f
	sm.mu.Unlock()
}

// persistTerminal 终态落盘：取快照（锁内）→ 回调（锁外）。
func (sm *SubagentManager) persistTerminal(id string) {
	sm.mu.RLock()
	h, ok := sm.subs[id]
	var snap SubagentHandle
	if ok {
		snap = h.snapshot()
	}
	f := sm.persister
	sm.mu.RUnlock()
	if !ok || f == nil {
		return
	}
	if snap.State == SubagentSucceeded || snap.State == SubagentFailed || snap.State == SubagentCancelled {
		f(snap)
	}
}

// SubagentConfig 构造参数。JobNotify 由 main.go 接入 Jobs 完成通知。
type SubagentConfig struct {
	ParentLLM LLM
	ParentSys string
	Plugins   *plugins.Manager
	// Permission 权限门禁（GAP-S2）：主代理与子代理共用同一实例（进程级策略，
	// 模式运行时可变）。nil = 子代理无门禁（与主代理一致）。子代理里的确认
	// 走 gate 的 ask 回调，与主代理共用 askMu 串行化（TUI 单槽不覆盖弹窗）。
	Permission *PermissionGate
	// JobNotify 子代理完成时调用，note 作为「【后台任务完成】」注入主循环。
	// nil 时结果仍可通过 get_subagent 查询，但不自动回灌。
	// 兼容兜底：无会话 id（TUI/CLI 单次任务）时 notify 走这里；
	// Web 多会话场景 OwnerConv 非空，走定向队列（见 notify）。
	JobNotify func(note string)
	// Compactor 子代理的上下文压缩器（2026-11-15 审计修复）。
	// 此前子代理 Compactor 恒 nil → 头注释宣称的「自带压缩」不成立，
	// 长任务子代理会撞上游上下文上限后直接失败。nil = 不压缩（保持旧行为）。
	Compactor *Compactor
	// Tuner 弱模型宽容策略（重试/解析降级）。nil = 不启用。
	Tuner *WeakModelTuner
	// ParentSessionID 取主代理当前会话 id（出站 x-session-id 继承）。
	// nil = 子代理不带头（行为与升级前一致）。
	ParentSessionID func() string
	// MaxConcurrent 子代理并发槽数（0 = defaultMaxConcurrent=4）。
	// 从配置注入：上游 LLM 扛得住可调大，扛不住调小（配合 max_subagent_concurrent）。
	MaxConcurrent int
	// RunMetrics 行为指标回调（nil = 不采集）。子代理的 Run 同样上报，
	// 否则「一批子代理集体空转」在指标里完全看不到——子代理跑的是
	// 与主代理同一个循环，同样会重复调用同一工具 8 次。
	RunMetrics func(metrics.RunRecord)
}

func NewSubagentManager(cfg SubagentConfig) *SubagentManager {
	maxConc := cfg.MaxConcurrent
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrent
	}
	return &SubagentManager{
		subs:            make(map[string]*SubagentHandle),
		maxDepth:        defaultMaxDepth,
		maxSteps:        defaultMaxSteps,
		maxConcurrent:   maxConc,
		parentLLM:       cfg.ParentLLM,
		parentSys:       cfg.ParentSys,
		pm:              cfg.Plugins,
		jobNotify:       cfg.JobNotify,
		permission:      cfg.Permission,
		compactor:       cfg.Compactor,
		tuner:           cfg.Tuner,
		parentSessionID: cfg.ParentSessionID,
		runMetrics:      cfg.RunMetrics,
		queueWait:       defaultQueueWaitSecs * time.Second,
		sem:             make(chan struct{}, maxConc),
	}
}

// slimSystemForSubagent 提取主 system 的基础段（身份 + 语言约定），
// 剔除主对话专属的委派策略、自身配置指路、MCP 指路等长段。
// 取到第一个 "## " 标题之前的内容；若主 system 无标题则返回全文。
func slimSystemForSubagent(parentSys string) string {
	if idx := strings.Index(parentSys, "\n## "); idx > 0 {
		return strings.TrimSpace(parentSys[:idx])
	}
	return parentSys
}

// subagentSystemPrompt 计算子代理实际使用的 system。
func (sm *SubagentManager) subagentSystemPrompt(req SubagentLaunchRequest) string {
	if req.InheritSystem {
		return sm.parentSys
	}
	return slimSystemForSubagent(sm.parentSys)
}

// createIsolatedWorktree 为 isolation=worktree 的自定义类型自动派生独立 worktree。
// 成功返回 (绝对路径, cleanup)；失败返回 error（调用方回退主工作区，不阻断任务）。
// 分支名带时间戳与随机后缀，避免并发撞名；cleanup 只在子代理结束后移除目录，
// 不删分支（与 worktree_leave 一致，改动可事后 merge / 审查）。
func (sm *SubagentManager) createIsolatedWorktree() (string, func(), error) {
	root, err := worktree.Root("")
	if err != nil {
		return "", nil, err
	}
	branch := fmt.Sprintf("mizar-subagent-%d", time.Now().UnixNano())
	path, err := worktree.Create(root, worktree.CreateOptions{Branch: branch})
	if err != nil {
		return "", nil, err
	}
	return path, func() { _ = worktree.Remove(root, path, true) }, nil
}

// maxRetainedSubagents 已终态句柄的保留上限（2026-11-15 审计修复）。
//
// 此前 sm.subs 只增不减：长跑进程里每派一个子任务就永久留一个句柄（含完整
// Result 文本与进度缓冲）。超出上限时按创建顺序淘汰最老的**终态**句柄；
// 运行中的一律保留（get/cancel/steer 还要用）。
const maxRetainedSubagents = 200

// register 把句柄真正写进 subs —— 旧实现最致命的缺失：Launch 造了句柄
// 却从不登记，导致 get/list/cancel 全部 "not found"，派出去就是孤儿。
func (sm *SubagentManager) register(h *SubagentHandle) {
	sm.mu.Lock()
	sm.subs[h.ID] = h
	sm.pruneLocked()
	sm.mu.Unlock()
}

// pruneLocked 淘汰超限的终态句柄（调用方必须已持锁）。
func (sm *SubagentManager) pruneLocked() {
	if len(sm.subs) <= maxRetainedSubagents {
		return
	}
	// 按 ID 数字序（ID 单调递增，等价于创建顺序）收集终态句柄
	type cand struct {
		id  string
		num int64
	}
	var finals []cand
	for id, h := range sm.subs {
		if h == nil {
			continue
		}
		switch h.State {
		case SubagentSucceeded, SubagentFailed, SubagentCancelled:
			var n int64
			fmt.Sscanf(id, "sub-%d", &n)
			finals = append(finals, cand{id: id, num: n})
		}
	}
	if len(finals) == 0 {
		return
	}
	sort.Slice(finals, func(i, j int) bool { return finals[i].num < finals[j].num })
	excess := len(sm.subs) - maxRetainedSubagents
	for i := 0; i < len(finals) && i < excess; i++ {
		delete(sm.subs, finals[i].id)
	}
}

// setState 在锁内安全更新句柄状态（子 goroutine 与主 goroutine 都会写）。
// 到达终态时触发落盘回调（GAP-S4）。
func (sm *SubagentManager) setState(id string, st SubagentState, result, errMsg string) {
	sm.mu.Lock()
	if h, ok := sm.subs[id]; ok {
		h.State = st
		if result != "" {
			h.Result = result
		}
		if errMsg != "" {
			h.Error = errMsg
		}
	}
	sm.mu.Unlock()
	if st == SubagentSucceeded || st == SubagentFailed || st == SubagentCancelled {
		sm.persistTerminal(id)
	}
}

// Launch 派单个子任务，异步返回句柄（深度 1，主对话直派）。
func (sm *SubagentManager) Launch(req SubagentLaunchRequest) (*SubagentHandle, error) {
	return sm.LaunchAtDepth(req, 1)
}

// LaunchAtDepth 派单个子任务并指定嵌套深度（子 agent 再委派时用）。
func (sm *SubagentManager) LaunchAtDepth(req SubagentLaunchRequest, depth int) (*SubagentHandle, error) {
	if depth <= 0 {
		depth = 1
	}
	if depth > sm.maxDepth {
		return nil, fmt.Errorf("subagent: max depth %d exceeded (got %d)", sm.maxDepth, depth)
	}
	hs := sm.launchBatch([]SubagentLaunchRequest{req}, depth)
	return hs[0], nil
}

// LaunchBatch 一次 fan-out 多个子任务并发生跑，返回同一批次的句柄列表。
func (sm *SubagentManager) LaunchBatch(reqs []SubagentLaunchRequest, depth int) ([]*SubagentHandle, error) {
	if len(reqs) == 0 {
		return nil, fmt.Errorf("subagent: tasks required")
	}
	if len(reqs) > maxBatchSize {
		return nil, fmt.Errorf("subagent: too many tasks (%d > %d)", len(reqs), maxBatchSize)
	}
	if depth <= 0 {
		depth = 1
	}
	if depth > sm.maxDepth {
		return nil, fmt.Errorf("subagent: max depth %d exceeded (got %d)", sm.maxDepth, depth)
	}
	return sm.launchBatch(reqs, depth), nil
}

func (sm *SubagentManager) launchBatch(reqs []SubagentLaunchRequest, depth int) []*SubagentHandle {
	batchID := fmt.Sprintf("batch-%d", sm.nextID.Add(1))
	handles := make([]*SubagentHandle, 0, len(reqs))
	for i, req := range reqs {
		req.BatchSize = len(reqs)
		badGoal := req.Goal == ""
		if badGoal {
			req.Goal = fmt.Sprintf("(task %d: 缺少 goal)", i+1)
		}
		// role 决定子代理的行为预设，注入到它的任务指令里（此前只赋默认值从不使用，
		// 是个形同虚设的字段）。未知值按 leaf 处理，不静默接受任意字符串；
		// 用户自定义类型（GAP-S1 第二层）名同样合法，命中后按类型白名单/模型/系统层执行。
		if req.Role == "" {
			req.Role = "leaf"
		}
		switch req.Role {
		case "leaf", "explore", "implement", "review", "plan":
		default:
			if _, ok := sm.customType(req.Role); !ok {
				req.Role = "leaf"
			}
		}
		if req.MaxSteps <= 0 {
			req.MaxSteps = sm.maxSteps
			if at, ok := sm.customType(req.Role); ok && at.MaxTurns > 0 {
				req.MaxSteps = at.MaxTurns
			}
		}
		if req.TimeoutSecs <= 0 {
			req.TimeoutSecs = defaultTimeoutSecs
		}
		// PreDelegation 策略只收紧不放大（保住不变量：策略不能把预算放宽到无穷）。
		sm.mu.RLock()
		limits := sm.policyLimits
		sm.mu.RUnlock()
		if limits != nil {
			ps, pt := limits()
			if ps > 0 && req.MaxSteps > ps {
				req.MaxSteps = ps
			}
			if pt > 0 && req.TimeoutSecs > pt {
				req.TimeoutSecs = pt
			}
		}
		h := &SubagentHandle{
			ID:         fmt.Sprintf("sub-%d-%d", sm.nextID.Add(1), i+1),
			Goal:       req.Goal,
			State:      SubagentPending,
			CreatedAt:  time.Now(),
			Depth:      depth,
			Role:       req.Role,
			Model:      req.Model, // 未指定时为空，runSubagent 里回显实际值
			WorkingDir: req.WorkingDir,
			Batch:      batchID,
			Request:    req,
		}
		sm.register(h)
		handles = append(handles, h)
		if badGoal {
			sm.setState(h.ID, SubagentFailed, "", "subagent: goal required")
			continue
		}
		go sm.runSubagent(h, req)
	}
	return handles
}

// runSubagent 跑一个子 agent：独立 Agent 实例 → 原生 Run() 主循环。
func (sm *SubagentManager) runSubagent(h *SubagentHandle, req SubagentLaunchRequest) {
	sm.runSubagentInner(h, req, nil)
}

// runSubagentInner 同 runSubagent，可带初始对话历史（续跑用，P1）。
func (sm *SubagentManager) runSubagentInner(h *SubagentHandle, req SubagentLaunchRequest, prior []Message) {
	// 排队超时与执行超时必须分开：排队是等别的任务腾槽，不该吃掉任务的执行预算。
	// 早前两者共用 req.TimeoutSecs，排队 250s 才拿到槽的任务执行只剩 50s，实际被饿死；
	// 更糟的是 10 个并发槽被长任务占满时，后面全在排队、一起撞同一个 TimeoutSecs，
	// 表现为「一堆子代理都提示超时」——其实一个都没开始执行。
	// 这里排队用独立且较短的固定上限（defaultQueueWaitSecs），拿到槽后执行预算重新计时。
	waitLimit := sm.queueWait
	select {
	case sm.sem <- struct{}{}:
		defer func() { <-sm.sem }()
	case <-time.After(waitLimit):
		sm.setState(h.ID, SubagentFailed, "",
			fmt.Sprintf("subagent: 等待并发槽超时（%ds，当前并发上限 %d；执行预算未消耗，可稍后重试或调大 max_subagent_concurrent）",
				int(waitLimit.Seconds()), sm.maxConcurrent))
		sm.notify(h, "")
		return
	}

	sm.setState(h.ID, SubagentRunning, "", "")
	// 执行预算从拿到槽后才开始计。
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.TimeoutSecs)*time.Second)
	sm.mu.Lock()
	h.cancel = cancel
	sm.mu.Unlock()
	defer cancel()

	if sm.parentLLM == nil || sm.pm == nil {
		sm.setState(h.ID, SubagentFailed, "", "subagent: 未配置 LLM 或插件注册表")
		sm.notify(h, "")
		return
	}

	// 子 agent 工具集：共享注册表副本，过滤掉委派类工具（防无限递归）
	// 和 req.BlockedTools。Tools() 返回新 slice，改动不影响主注册表。
	// 三层收窄（互斥）：
	//   1. 自定义类型带 tools 白名单（GAP-S1 第二层）→ 只保留白名单内的共享工具；
	//   2. 只读类内置角色（explore/review）→ 写类工具直接摘除，「不许改任何文件」
	//      从 roleHint 的提示词约定变成工具层强制——模型不守约也调不到 edit/write；
	//   3. 都不命中 → 全量共享工具。
	// bash 在 2/3 层仍保留：git log/grep 等只读检索依赖它，进程级写闸门归权限门禁做。
	at, isCustom := sm.customType(req.Role)
	blockedByRole := roleWriteBlocked(req.Role)
	// disallowedTools 在白名单之后生效（对齐 Claude Code：先白名单再黑名单）。
	blockedByType := map[string]bool{}
	if isCustom {
		for _, name := range at.DisallowedTools {
			blockedByType[name] = true
		}
	}
	var typeWhitelist map[string]bool
	if isCustom && len(at.Tools) > 0 {
		typeWhitelist = make(map[string]bool, len(at.Tools))
		for _, name := range at.Tools {
			typeWhitelist[name] = true
		}
	}
	childPM := plugins.NewManager("", nil)
	// working_dir（C-8）：把相对路径工具锚到子任务工作目录（worktree 隔离依赖它），
	// 否则 bash/read/write 仍落在主工作区，隔离形同虚设。
	// 类型 isolation=worktree 时由管理器自动派生独立 worktree（P1-2）。
	if isCustom && at.Isolation == "worktree" && req.WorkingDir == "" {
		if wd, cleanup, err := sm.createIsolatedWorktree(); err == nil {
			req.WorkingDir = wd
			defer cleanup()
		}
	}
	sharedTools := wrapToolsForWorkDir(sm.pm.Tools(), req.WorkingDir)
	// 任务级白名单（三交集的第三项）：非空时是硬白名单，不在清单里的工具
	// 根本不注册进子代理——「模型不守约也调不到」才算边界，提示词不算。
	// 与 typeWhitelist 叠加（取交集）：类型白名单是「这个角色固定能用什么」，
	// allowed_tools 是「这一次任务额外允许什么」。
	var taskAllowed map[string]bool
	if len(req.AllowedTools) > 0 {
		taskAllowed = make(map[string]bool, len(req.AllowedTools))
		for _, name := range req.AllowedTools {
			if n := strings.TrimSpace(name); n != "" {
				taskAllowed[n] = true
			}
		}
	}
	for _, t := range sharedTools {
		if isDelegationTool(t.Name) || containsStr(req.BlockedTools, t.Name) || blockedByType[t.Name] {
			continue
		}
		if taskAllowed != nil && !taskAllowed[t.Name] {
			continue
		}
		if typeWhitelist != nil {
			if !typeWhitelist[t.Name] {
				continue
			}
		} else if containsStr(blockedByRole, t.Name) {
			continue
		}
		childPM.RegisterBuiltin(t)
	}
	// 有限嵌套：子 agent 可以再派下一代，但深度 +1 且受 maxDepth 闸门拦住。
	// 只有未达上限、且调用方没显式屏蔽 delegate_task 时才开放，避免递归失控。
	// 任务级白名单同样管到这一层：父任务的 allowed_tools 没列 delegate_task，
	// 就不给孙任务派发口（否则等于用嵌套把权限放大回去）。
	allowNest := taskAllowed == nil || taskAllowed["delegate_task"]
	if h.Depth < sm.maxDepth && allowNest && !containsStr(req.BlockedTools, "delegate_task") {
		nextDepth := h.Depth + 1
		parentAllowed := req.AllowedTools
		childPM.RegisterBuiltin(plugins.Tool{
			Name:        "delegate_task",
			Description: fmt.Sprintf("（第 %d 层子代理）再派下一层子任务并行处理，深度上限 %d。", nextDepth, sm.maxDepth),
			Run: func(args string) (string, error) {
				// 嵌套孙任务继承父任务的 OwnerConv，完成通知同样定向回灌到
				// 同一个用户会话（否则 main.go 去掉全局 JobNotify 后，嵌套任务
				// 的完成通知会无处投递）。
				if h.Request.OwnerConv != "" {
					args = InjectOwnerConv(args, h.Request.OwnerConv)
				}
				var batch struct {
					Tasks []SubagentLaunchRequest `json:"tasks"`
				}
				var single SubagentLaunchRequest
				var hs []*SubagentHandle
				var err error
				if json.Unmarshal([]byte(args), &batch) == nil && len(batch.Tasks) > 0 {
					for i := range batch.Tasks {
						batch.Tasks[i].AllowedTools = narrowAllowedTools(parentAllowed, batch.Tasks[i].AllowedTools)
					}
					hs, err = sm.LaunchBatch(batch.Tasks, nextDepth)
				} else if json.Unmarshal([]byte(args), &single) == nil && single.Goal != "" {
					single.AllowedTools = narrowAllowedTools(parentAllowed, single.AllowedTools)
					var h *SubagentHandle
					h, err = sm.LaunchAtDepth(single, nextDepth)
					hs = []*SubagentHandle{h}
				} else {
					return `{"error": "goal required (or tasks[])"}`, fmt.Errorf("delegate_task: goal required")
				}
				if err != nil {
					return fmt.Sprintf(`{"error": %q}`, err.Error()), err
				}
				return marshalHandles(sm, hs), nil
			},
		})
	}

	// ACP CLI 子代理（model="acp:<cli>"）：官方 CLI 自带工具协议，
	// 不走 mizar agent 循环（两套工具协议强桥接只会扯皮），
	// 直接把任务交给 CLI 的 ACP 会话独立执行，最终文本作为 Result。
	// 与外部 CLI 平级对待：同一个 delegate_task 入口、同一套句柄/
	// 进度/超时/回灌，只是执行引擎不同。
	if strings.HasPrefix(req.Model, "acp:") {
		cli := strings.TrimPrefix(req.Model, "acp:")
		dep := func(step string) {
			sm.mu.Lock()
			h.progress = append(h.progress, step)
			if len(h.progress) > maxSubagentProgress {
				h.progress = h.progress[len(h.progress)-maxSubagentProgress:]
			}
			f := sm.onProgress
			sm.mu.Unlock()
			if f != nil && h.State == SubagentRunning {
				f(h.ID, step)
			}
		}
		reply, err := RunACPSubagent(cli, req.Goal, req.Context, req.WorkingDir, req.TimeoutSecs, dep)
		if err != nil {
			sm.setState(h.ID, SubagentFailed, reply, err.Error())
		} else {
			sm.setState(h.ID, SubagentSucceeded, reply, "")
			sm.notify(h, reply)
		}
		return
	}

	// 子任务可指定模型：parentLLM 若实现 modelDeriver 就派生一个只换 Model 的
	// 新实例；否则忽略 req.Model 用主模型（并在句柄标注，避免"以为换了其实没换"）。
	// 自定义类型可带类型默认 model（GAP-S1 第二层）：req.Model 未指定时生效，
	// req.Model 显式指定仍优先——per-task 请求比类型默认更具体。
	subLLM := sm.parentLLM
	effectiveModel := req.Model
	if effectiveModel == "" && isCustom {
		effectiveModel = at.Model
	}
	if effectiveModel != "" && effectiveModel != req.Model {
		// 类型默认模型写回句柄，get_subagent 可见实际生效值
		sm.mu.Lock()
		h.Model = effectiveModel
		sm.mu.Unlock()
	}
	if effectiveModel != "" {
		if d, ok := sm.parentLLM.(modelDeriver); ok {
			subLLM = d.WithModel(effectiveModel)
		} else {
			// 不支持派生：用主模型，但在句柄标注，避免"以为换了其实没换"。
			sm.mu.Lock()
			h.Error = "指定的 model 被忽略：当前 LLM 不支持按任务切换模型"
			sm.mu.Unlock()
		}
	}

	// A1 全量执行轨迹：边跑边落盘 JSONL，句柄只记路径（不占内存）。
	// 失败时不影响主任务；落盘失败返回 nil，trace.add 全为 nil 安全。
	tracer, _ := newSubagentTrace(h.ID, req.Goal)
	if tracer != nil {
		sm.mu.Lock()
		h.TraceFile = tracer.path
		sm.mu.Unlock()
		defer func() {
			// 带锁读快照：自动补派（Continue）会复用同一句柄并行开下一轮，
			// 无锁读 h.State/h.Result/h.Error 会与 setState 产生 data race。
			sm.mu.RLock()
			snap := SubagentHandle{State: h.State, Result: h.Result, Error: h.Error}
			sm.mu.RUnlock()
			tracer.add(0, "terminal", SubagentTraceEvent{
				State: string(snap.State), Goal: req.Goal, Result: snap.Result, Err: snap.Error,
			})
			tracer.close()
		}()
	}

	// 独立 Agent：LLM/插件共享，运行态天然隔离。
	child := New(subLLM, childPM)
	child.System = sm.subagentSystemPrompt(req)
	child.MaxSteps = req.MaxSteps
	child.WorkDir = req.WorkingDir
	// 出站会话头继承（2026-12-10）：子代理的 LLM 请求也带同一个 x-session-id，
	// 网关才可能把它和主代理的请求钉到同一上游账号。子代理共享主会话的前缀
	// （system + 前缀段），换号同样会命中率断崖。
	if sm.parentSessionID != nil {
		child.SessionIDFn = sm.parentSessionID
	}
	// 权限门禁继承（GAP-S2）：与主代理共用同一 gate 实例——模式运行时可变、
	// 子代理里的确认与主代理共用 askMu 串行化（TUI 单槽不覆盖弹窗）。
	child.Permission = sm.permission
	// 行为指标：子代理也上报（source=subagent），否则「一批子代理集体空转」
	// 在 /metrics 里完全看不到。
	child.RunMetrics = sm.runMetrics
	child.MetricsSource = "subagent"
	// 上下文压缩 + 弱模型宽容继承（2026-11-15 审计修复）：头注释说子代理
	// 「自带解析/纠错/压缩」，实际这两个字段此前都是 nil。
	if sm.compactor != nil {
		child.Compactor = sm.compactor
	}
	if sm.tuner != nil {
		// 用 Clone：子代理要有独立的解析失败/重试计数，不能与主代理共用
		// （主代理每轮 Run 开头 Reset，会把子代理的计数一起清掉）。
		child.Tuner = sm.tuner.Clone()
	}
	// 进度上报（GAP-S3）：子循环每步/每次工具调用回调一行摘要，写进句柄缓冲
	//（get_subagent 的 progress 字段与 /subagents 的「进度」行读取）。
	// 写锁保护；只留最近 maxSubagentProgress 条。推送回调锁外调用：
	// 只推 RUNNING 态的进度（终态走 JobNotify 完成回灌，不再推线），订阅方非阻塞。
	// 同时按 step 行递增 h.StepsUsed（P0-2，此前该字段从未赋值）；用局部 transcript
	// 收集助手进展，超时/步数耗尽时提取部分产出（P0-1）。
	// A1 全量轨迹钩子：记录每次 LLM 输入摘要/回复、工具调用与结果，
	// 使失败归因能定位「第一个不可逆错误步」（TraceElephant / AgentLocate）。
	var transcriptMu sync.Mutex
	var transcript []Message
	child.Hooks = NewHooks()
	child.Hooks.OnLLMRequest(func(ctx *HookContext) error {
		n, digest := tracePromptDigest(ctx.Messages)
		tracer.add(ctx.Step, "llm_request", SubagentTraceEvent{PromptLen: n, Content: digest})
		return nil
	})
	child.Hooks.OnLLMResponse(func(ctx *HookContext) error {
		tracer.add(ctx.Step, "llm_response", SubagentTraceEvent{Content: ctx.Reply})
		if ctx.Reply != "" {
			transcriptMu.Lock()
			transcript = append(transcript, Message{Role: RoleAssistant, Content: ctx.Reply})
			transcriptMu.Unlock()
		}
		return nil
	})
	child.Hooks.OnToolCall(func(ctx *HookContext) error {
		tracer.add(ctx.Step, "tool_call", SubagentTraceEvent{Tool: ctx.Tool, Args: ctx.Args, Content: ctx.Reason})
		return nil
	})
	child.Hooks.OnToolResult(func(ctx *HookContext) error {
		errStr := ""
		if ctx.Err != nil {
			errStr = ctx.Err.Error()
		}
		tracer.add(ctx.Step, "tool_result", SubagentTraceEvent{Tool: ctx.Tool, Args: ctx.Args, Result: ctx.Result, Err: errStr})
		return nil
	})
	stepLines := map[int]bool{} // step 去重：每步 OnStep 会触发「step N」与「step N: tool(...)」两行
	child.OnStep = func(step string) {
		sm.mu.Lock()
		h.progress = append(h.progress, step)
		if len(h.progress) > maxSubagentProgress {
			h.progress = h.progress[len(h.progress)-maxSubagentProgress:]
		}
		if strings.HasPrefix(step, "step ") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(step, "step "))); err == nil {
				if n > 0 && !stepLines[n] {
					stepLines[n] = true
					h.StepsUsed = len(stepLines)
				}
			}
		}
		f := sm.onProgress
		running := h.State == SubagentRunning
		sm.mu.Unlock()
		if f != nil && running {
			f(h.ID, step)
		}
	}
	// token 计量（GAP-S5）：子循环走流式路径（OnLLMStream 非空时 loop 优先选
	// CancellableStreamToolCallLLM），usage 分片累加进句柄。顺带收益：子代理
	// 的在途 LLM 请求也支持 ESC 取消。网关不下发 usage / 非流式回退时保持 0。
	child.OnLLMStream = func(step int, d StreamDelta) {
		if d.Usage == nil {
			return
		}
		sm.mu.Lock()
		h.TokensIn += d.Usage.PromptTokens
		h.TokensOut += d.Usage.CompletionTokens
		sm.mu.Unlock()
	}
	// 续跑（P1）：把上一轮对话历史灌进 Initial，子代理因此「记得」上次做了什么。
	if len(prior) > 0 {
		child.Initial = append([]Message(nil), prior...)
	}
	// 对话留档（P1）：Run 结束时把消息流存进句柄，供后续 continue。
	// 注意 OnTranscript 会被 defer 调用，此时 h 仍活着（不依赖 h.child）。
	child.OnTranscript = func(msgs []Message) {
		sm.mu.Lock()
		h.Transcript = transcriptForPersist(msgs)
		sm.mu.Unlock()
	}
	// 把 child 存进句柄，供 Steer(id, msg) 在任务运行中注入纠正消息。
	sm.mu.Lock()
	h.child = child
	sm.mu.Unlock()
	defer func() {
		sm.mu.Lock()
		h.child = nil
		sm.mu.Unlock()
	}()
	// 按 role 给子代理定行为边界（此前 role 从不生效）。
	// 自定义类型（GAP-S1 第二层）：正文即该类型的 system 附加层，原样注入；
	// 带白名单时加一句说明，避免模型反复尝试清单外工具。
	roleHint := ""
	if isCustom {
		roleHint = "\n你的角色类型：**" + at.Name + "**。" + at.System
		if len(at.Tools) > 0 || len(at.DisallowedTools) > 0 {
			roleHint += "\n你的可用工具已按类型白名单/黑名单收窄，清单外的工具不可调用，请直接在其能力范围内完成任务。"
		}
		if len(at.Skills) > 0 {
			roleHint += "\n建议参考技能：" + strings.Join(at.Skills, "、") + "（可用 skill 工具加载）。"
		}
	} else {
		switch req.Role {
		case "explore":
			roleHint = "\n你的角色：**探索者**。只读调研，弄清事实与位置即可；写类工具（edit/write）已对你关闭，结论里写清关键文件:行号与证据。"
		case "plan":
			roleHint = "\n你的角色：**方案设计者**。只读调研并输出可执行的实施计划（含文件:行号、改动步骤、风险与验证方式）；写类工具（edit/write）已对你关闭，不要动手改代码。"
		case "implement":
			roleHint = "\n你的角色：**实现者**。按 goal 直接动手改代码/写文件，完成后简述改了哪些文件与验证方式。"
		case "review":
			roleHint = "\n你的角色：**审查者**。只读审查，指出问题（含文件:行号、严重度、理由与修法）；写类工具（edit/write）已对你关闭，不要在结论里附修改后的完整文件。"
		default: // leaf
			roleHint = "\n你的角色：**叶子执行者**。独立完成这一件子任务并交付结果。"
		}
	}
	// 与下面注册 delegate_task 的条件保持一致：只有确实开放了有限嵌套时才告知可再派，
	// 避免任务书一边说「不要再委派」一边给工具的自相矛盾。
	delegateHint := "做完用 respond 工具直接交付结果，不要再委派。"
	if h.Depth < sm.maxDepth && !containsStr(req.BlockedTools, "delegate_task") {
		delegateHint = fmt.Sprintf("做完用 respond 工具直接交付结果；仅在确有必要且互不依赖时可按深度上限 %d 有限再派，避免递归失控。", sm.maxDepth)
	}
	// B1 防多样性崩溃（arXiv:2604.18005）：批量并行时给每个子代理注入独立视角契约，
	// 保持扁平星型拓扑与分歧，不从众、不互相参照、不预判同伴结论。
	var independenceHint string
	if req.BatchSize > 1 {
		independenceHint = "\n\n【独立视角契约】你与同批其他子代理并行工作，彼此互不可见。请只依据自己的调研/推理独立下结论：明确列出你的判断依据与不确定处，不要从众、不要猜测或附和同伴结论，也不要为了达成一致而收缩探索范围。"
	}
	task := fmt.Sprintf("%s\n\n【子任务背景/上下文】\n%s\n\n你是被委派的子代理，只完成上面这一件子任务，%s%s%s",
		req.Goal, req.Context, delegateHint, roleHint, independenceHint)

	type runRes struct {
		reply string
		err   error
	}
	done := make(chan runRes, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- runRes{"", fmt.Errorf("subagent panicked: %v", r)}
			}
		}()
		reply, err := child.Run(task)
		done <- runRes{reply, err}
	}()

	select {
	case res := <-done:
		if res.err != nil {
			// 步数耗尽等非超时失败也保留部分产出（工具调用清单 / 最后进展）。
			partial := partialResultFrom(transcript, h.progress, res.reply)
			if partial != "" {
				res.reply = combinePartial(partial, res.reply)
			}
			sm.setState(h.ID, SubagentFailed, res.reply, res.err.Error())
			if partial != "" {
				sm.mu.Lock()
				h.Partial = true
				sm.mu.Unlock()
				sm.persistTerminal(h.ID)
			}
		} else {
			// 验收自动补派：先置终态（让 Continue 通过「不在运行中」检查），
			// 再调 Continue 复用同一 id 重跑；否则 Continue 会拒绝 RUNNING 态句柄。
			if req.Verify != "" {
				passed, out := sm.runVerify(ctx, req.Verify, req.WorkingDir)
				if !passed {
					retries := req.VerifyRetries
					if retries <= 0 {
						retries = defaultVerifyRetries
					}
					if h.Continues < retries {
						sm.setState(h.ID, SubagentSucceeded, res.reply, "")
						message := fmt.Sprintf("【验收未通过，请修正后重新交付】\n%s\n\n上一轮回复：%s", out, truncate(res.reply, 400))
						if _, cerr := sm.Continue(h.ID, message); cerr != nil {
							res.reply = fmt.Sprintf("【⚠验收未通过（补派失败：%s）】%s\n%s", cerr, out, res.reply)
							sm.setState(h.ID, SubagentSucceeded, res.reply, "")
							sm.notify(h, res.reply)
						} else {
							return // 续跑的新句柄会自己回灌最终通知
						}
					} else {
						res.reply = fmt.Sprintf("【⚠验收未通过（已补派 %d 轮仍不达标）】%s\n%s",
							h.Continues, out, res.reply)
						sm.mu.Lock()
						h.Partial = true
						sm.mu.Unlock()
					}
				}
			}
			sm.setState(h.ID, SubagentSucceeded, res.reply, "")
		}
		sm.notify(h, res.reply)
	case <-ctx.Done():
		child.Abort() // 尽量中断在途 LLM；Run 结束后 goroutine 自然退出
		reason := ctx.Err().Error()
		// Cancel() 在锁内写 h.Error，这里必须带锁读，否则 -race 命中 data race。
		sm.mu.RLock()
		cancelledByUser := h.Error == "subagent: cancelled by user"
		sm.mu.RUnlock()
		if cancelledByUser {
			reason = "cancelled by user"
		}
		errMsg := fmt.Sprintf("subagent: 执行超时/取消（%s；执行预算 %ds 从拿到并发槽起算，可调 timeout_seconds）",
			reason, req.TimeoutSecs)
		// P0-1：超时（非用户主动取消）保留部分产出。子代理已落盘的文件与已得出的
		// 结论仍然有效——把它们写进 Result 并标记 Partial，主代理可按磁盘状态恢复，
		// 不必整批重跑。用户主动 Cancel 不伪造产出。
		var partial string
		if !cancelledByUser {
			transcriptMu.Lock()
			snap := append([]Message(nil), transcript...)
			transcriptMu.Unlock()
			sm.mu.RLock()
			prog := append([]string(nil), h.progress...)
			sm.mu.RUnlock()
			partial = partialResultFrom(snap, prog, "")
		}
		sm.setState(h.ID, SubagentCancelled, partial, errMsg)
		if partial != "" {
			sm.mu.Lock()
			h.Partial = true
			sm.mu.Unlock()
			sm.persistTerminal(h.ID)
		}
		sm.notify(h, partial)
	}
}

// partialResultFrom 从子代理中断前的消息流与进度行里提取「部分产出」摘要：
//   - 最后一条有实质内容的 assistant reason/文本（模型在调工具前的说明，常含阶段结论）
//   - 已完成的工具调用清单（去重、保留顺序，提示哪些文件/步骤已经做过）
//   - 步数统计（若 >0）
//
// 只做启发式文本提取，不调用 LLM（超时上下文里再发一次 LLM 只会更慢）。
// 返回 "" 表示没有任何可用线索。
func partialResultFrom(transcript []Message, progress []string, fallback string) string {
	var lastNote string
	var tools []string
	seen := map[string]bool{}
	for _, m := range transcript {
		if m.Role == RoleAssistant {
			if req, err := parseCallJSON(m.Content); err == nil {
				if txt := strings.TrimSpace(firstNonEmpty(req.Reason, req.Text)); txt != "" {
					lastNote = txt
				}
				for _, c := range req.Calls {
					name := c.Tool
					if name == "" {
						name = req.Tool
					}
					if name != "" && !seen[name] {
						seen[name] = true
						tools = append(tools, name)
					}
				}
			} else if txt := strings.TrimSpace(m.Content); !IsToolCallText(txt) {
				lastNote = txt
			}
		}
	}
	// 进度行兜底：OnStep 的 "step N: tool(args)" 行含工具名
	for _, p := range progress {
		if i := strings.Index(p, ": "); i > 0 {
			head := p[i+2:]
			if j := strings.Index(head, "("); j > 0 {
				name := head[:j]
				if !seen[name] {
					seen[name] = true
					tools = append(tools, name)
				}
			}
		}
	}
	if lastNote == "" {
		lastNote = strings.TrimSpace(fallback)
	}
	if lastNote == "" && len(tools) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【部分产出】任务未正常收尾，但以下内容已完成，请以磁盘状态为准恢复，勿整批重跑：\n")
	if lastNote != "" {
		fmt.Fprintf(&sb, "  最新进展：%s\n", truncate(lastNote, 600))
	}
	if len(tools) > 0 {
		fmt.Fprintf(&sb, "  已执行工具：%s（共 %d 种）\n", strings.Join(tools, ", "), len(tools))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// combinePartial 把部分产出附在失败原因之前，避免调用方只见错误不见已完成工作。
func combinePartial(partial, reply string) string {
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return partial
	}
	return partial + "\n" + reply
}

// InjectOwnerConv 在 delegate_task 的参数里注入派发者会话 id（内部键 _owner_conv），
// 供完成通知定向投递。tasks[] 批量时给每个 task 注入，单任务时给顶层注入。
// continue 分支不需要（沿用原句柄 Request 里已存的 OwnerConv）。
// 参数无法解析时原样返回——OwnerConv 为空只会退回兼容的全局通知，不会出错。
func InjectOwnerConv(args, convID string) string {
	if convID == "" {
		return args
	}
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return args
	}
	if tasks, ok := m["tasks"].([]any); ok {
		for _, t := range tasks {
			if tm, ok := t.(map[string]any); ok {
				tm["_owner_conv"] = convID
			}
		}
	} else {
		m["_owner_conv"] = convID
	}
	if b, err := json.Marshal(m); err == nil {
		return string(b)
	}
	return args
}

// notify 结果回灌：把完成摘要投递给「派发它的那个会话」。
// req.OwnerConv 由 delegate_task 工具在派发时按当前会话注入（loop.go 特判）；
// 有就投到该会话专属的桶（Agent.Run 循环头按自身会话 id DrainNotesFor 取），
// 避免多会话并发时别的会话捞走通知串台；无 OwnerConv（TUI/CLI 单会话）
// 则退回兼容的 JobNotify。
func (sm *SubagentManager) notify(h *SubagentHandle, reply string) {
	// snapshot 现在读 progress（OnStep 在子 goroutine 写），必须带锁。
	sm.mu.RLock()
	s := h.snapshot()
	sm.mu.RUnlock()
	line := fmt.Sprintf("子代理 %s [%s] %s → %s", s.ID, s.State, truncate(s.Goal, 60),
		truncate(subagentResultForNotify(s), 300))
	if s.Partial {
		line += " ⚠部分产出（超时/预算耗尽，按磁盘状态恢复未完成部分，勿重跑全批）"
	}
	if convID := h.Request.OwnerConv; convID != "" {
		sm.jobNotesMu.Lock()
		cur, _ := sm.jobNotes.Load(convID)
		notes, _ := cur.([]string)
		sm.jobNotes.Store(convID, append(notes, line))
		sm.jobNotesMu.Unlock()
		return
	}
	if sm.jobNotify != nil {
		sm.jobNotify(line)
	}
}

// DrainNotesFor 取走指定会话积攒的子代理完成通知（清空该桶）。
// Agent.Run 的循环头按自己的会话 id 调用，只拿属于本会话的通知。
func (sm *SubagentManager) DrainNotesFor(convID string) []string {
	if convID == "" {
		return nil
	}
	sm.jobNotesMu.Lock()
	defer sm.jobNotesMu.Unlock()
	cur, ok := sm.jobNotes.Load(convID)
	if !ok {
		return nil
	}
	sm.jobNotes.Delete(convID)
	notes, _ := cur.([]string)
	return notes
}

// subagentResultForNotify 组装回灌给主代理的结果摘要：优先用真正的产出
// （partial / reply / Result），其次才是错误文本；并附步数（P0-2/P0-3）。
func subagentResultForNotify(s SubagentHandle) string {
	body := firstNonEmpty(s.Result, s.Error)
	if body == "" {
		return ""
	}
	if s.StepsUsed > 0 {
		return fmt.Sprintf("（%d 步）%s", s.StepsUsed, body)
	}
	return body
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func isDelegationTool(name string) bool {
	switch name {
	case "delegate_task", "get_subagent", "list_subagents", "cancel_subagent":
		return true
	}
	return false
}

// narrowAllowedTools 逐跳收窄任务级工具白名单（三交集的传递规则）。
//
// 规则：只能变窄，不能变宽。
//   - 父任务没有白名单（nil/空）→ 直接用子声明的（父未限制，子自限）
//   - 父有白名单、子没声明 → 继承父的（默认继承 = 不放大）
//   - 两者都有 → 取交集（子想用的必须父也允许）
//
// 为什么必须有这一条：没有它，一个只被授权 read/grep 的子代理可以派孙任务
// 声明 allowed_tools=["bash","write"]，用嵌套把权限放大回去——
// 「子代理不继承父代理的全部权限」这条边界就形同虚设。
func narrowAllowedTools(parent, child []string) []string {
	if len(parent) == 0 {
		return child
	}
	if len(child) == 0 {
		return append([]string(nil), parent...)
	}
	allowed := make(map[string]bool, len(parent))
	for _, n := range parent {
		allowed[n] = true
	}
	var out []string
	for _, n := range child {
		if allowed[n] {
			out = append(out, n)
		}
	}
	return out
}

// roleWriteBlocked 返回只读类角色必须从工具清单摘除的写类工具名。
// explore/review 承诺「只读」，若清单里留着 edit/write，约束就只是提示词级的，
// 模型不守约照样能改文件（GAP-S1 第一层：提示词 → 工具层强制）。
// 其余角色（leaf/implement）返回 nil 不摘除。skill_manage 等其他写入口可按需追加。
func roleWriteBlocked(role string) []string {
	switch role {
	case "explore", "review", "plan":
		return []string{"edit", "write"}
	}
	return nil
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// unwrapArgsJSON 宽容解析模型传入的工具参数：剥掉 {"args":"<json 字符串>"}
// / {"args":{...}} 这类包装壳，返回可直接 json.Unmarshal 到目标结构的扁平
// JSON 对象文本；剥不出包装就原样返回。
//
// 为什么需要：Description 里写的 Args 形状只是示例，实测模型会按自己的习惯
// 多包一层（会话日志里出现过 get_subagent 收到 {"args":"{\"id\":\"sub-2-1\"}"}），
// 顶层解析不到 id 就整轮报错，而模型往往原样重试、越错越死循环。
// 与 builtins.ask.go 的 parseQuestions 同思路（最多剥 3 层）。
// 只认 args/arguments/params 三个壳键——delegate_task 等四个工具的合法参数
// 里没有这些键名，不会误伤。
func unwrapArgsJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return raw
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return raw
	}
	for depth := 0; depth < 3; depth++ {
		m, ok := v.(map[string]any)
		if !ok {
			break
		}
		var next any
		found := false
		for _, key := range []string{"args", "arguments", "params"} {
			if x, ok := m[key]; ok {
				next, found = x, true
				break
			}
		}
		if !found {
			break
		}
		if s, ok := next.(string); ok {
			var inner any
			if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &inner); err != nil {
				break
			}
			next = inner
		}
		v = next
	}
	if _, ok := v.(map[string]any); ok {
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return raw
}

// ============================================================================
// 查询 / 取消 / 汇总
// ============================================================================

func (sm *SubagentManager) Get(id string) (*SubagentHandle, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	h, ok := sm.subs[id]
	if !ok {
		return nil, false
	}
	s := h.snapshot()
	return &s, true
}

func (sm *SubagentManager) List() []*SubagentHandle {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	out := make([]*SubagentHandle, 0, len(sm.subs))
	for _, h := range sm.subs {
		s := h.snapshot()
		out = append(out, &s)
	}
	return out
}

// Cancel 真取消：调 context.CancelFunc 中断在途 LLM，并标记状态。
func (sm *SubagentManager) Cancel(id string) error {
	sm.mu.Lock()
	h, ok := sm.subs[id]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("subagent: %q not found", id)
	}
	if h.State == SubagentSucceeded || h.State == SubagentFailed || h.State == SubagentCancelled {
		sm.mu.Unlock()
		return nil // 已终结，幂等
	}
	if h.cancel != nil {
		h.cancel()
	}
	h.State = SubagentCancelled
	h.Error = "subagent: cancelled by user"
	sm.mu.Unlock()
	sm.persistTerminal(id)
	return nil
}

// Steer 向运行中的子代理注入一条纠正消息（对齐 Hermes steer）。
// child.Steer 是线程安全、非阻塞的：消息会在子循环下一步 LLM 调用前被消费。
// 只在 RUNNING 状态有效；已终结/未启动时返回明确错误，不静默丢弃。
func (sm *SubagentManager) Steer(id, content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("subagent: steer content required")
	}
	sm.mu.RLock()
	h, ok := sm.subs[id]
	var child *Agent
	var st SubagentState
	if ok {
		child = h.child
		st = h.State
	}
	sm.mu.RUnlock()
	if !ok {
		return fmt.Errorf("subagent: %q not found", id)
	}
	if child == nil || st != SubagentRunning {
		return fmt.Errorf("subagent %q 不在运行中（state=%s），无法 steer", id, st)
	}
	child.Steer(content)
	return nil
}

// RenderSubagentsForHuman 渲染子代理清单给人看（/subagents 内部命令用）：
// 按创建时间排序，含状态图标、批次、模型、步数与结果/错误摘要。
// 与 RenderResults（给模型的紧凑版）区分。
func (sm *SubagentManager) RenderSubagentsForHuman() string {
	// 收集快照而非活句柄：progress 由子 goroutine 在写锁下追加，
	// 活句柄在 RUnlock 后读取会 data race（race detector 实测命中）。
	sm.mu.RLock()
	subs := make([]SubagentHandle, 0, len(sm.subs))
	for _, h := range sm.subs {
		subs = append(subs, h.snapshot())
	}
	sm.mu.RUnlock()
	if len(subs) == 0 {
		return "（还没有派发过子任务。用 delegate_task 派发后这里会显示状态）"
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].CreatedAt.Before(subs[j].CreatedAt) })
	icon := map[SubagentState]string{
		SubagentPending:   "⏳",
		SubagentRunning:   "🏃",
		SubagentSucceeded: "✅",
		SubagentFailed:    "❌",
		SubagentCancelled: "⏹",
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "子任务 %d 个：\n", len(subs))
	for i := range subs {
		h := &subs[i]
		state := string(h.State)
		if h.State == SubagentRunning {
			state = "运行中"
		} else if h.State == SubagentPending {
			state = "排队中"
		} else if h.State == SubagentSucceeded {
			state = "已完成"
		} else if h.State == SubagentFailed {
			state = "失败"
		} else if h.State == SubagentCancelled {
			state = "已取消"
		}
		fmt.Fprintf(&sb, " %s %s  %s", icon[h.State], h.ID, state)
		if h.Batch != "" {
			fmt.Fprintf(&sb, "  [%s]", h.Batch)
		}
		if h.Role != "" {
			fmt.Fprintf(&sb, "  角色:%s", h.Role)
		}
		if h.Model != "" {
			fmt.Fprintf(&sb, "  模型:%s", h.Model)
		}
		if h.StepsUsed > 0 {
			fmt.Fprintf(&sb, "  %d步", h.StepsUsed)
		}
		if h.Partial {
			fmt.Fprintf(&sb, "  ⚠部分产出")
		}
		if h.TokensIn > 0 || h.TokensOut > 0 {
			fmt.Fprintf(&sb, "  tokens:%d入/%d出", h.TokensIn, h.TokensOut)
		}
		fmt.Fprintf(&sb, "\n     任务：%s\n", truncate(h.Goal, 80))
		// 最近一步（当前在干什么）；终态后 Progress 保留最后一批供事后查看
		if len(h.Progress) > 0 && h.State != SubagentPending {
			fmt.Fprintf(&sb, "     进度：%s\n", truncate(h.Progress[len(h.Progress)-1], 100))
		}
		if h.Result != "" {
			fmt.Fprintf(&sb, "     结果：%s\n", truncate(firstNonEmpty(h.Result, h.Error), 160))
		}
		if h.Error != "" && h.Result == "" {
			fmt.Fprintf(&sb, "     错误：%s\n", truncate(h.Error, 160))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// RenderResults 汇总所有句柄（含结果与错误），供 list_subagents / 结果总览用。
func (sm *SubagentManager) RenderResults() string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if len(sm.subs) == 0 {
		return "（无子代理记录）"
	}
	var sb strings.Builder
	for _, h := range sm.subs {
		fmt.Fprintf(&sb, "  [%s] %s → %s", h.ID, h.State, truncate(h.Goal, 60))
		if h.Result != "" {
			fmt.Fprintf(&sb, "\n       结果：%s", truncate(h.Result, 200))
		}
		if h.Error != "" {
			fmt.Fprintf(&sb, "\n       错误：%s", truncate(h.Error, 200))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// extractAssistantText 保留：历史测试 xml_multicall_test.go 引用它。
// 从模型一轮输出里取出「可当结果用」的文字。
func extractAssistantText(reply string) string {
	var parsed struct {
		Action  string `json:"action"`
		Text    string `json:"text,omitempty"`
		Reason  string `json:"reason,omitempty"`
		Tool    string `json:"tool,omitempty"`
		Command string `json:"command,omitempty"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(reply)), &parsed); err == nil {
		if parsed.Action == "reply" && parsed.Text != "" {
			return parsed.Text
		}
		return parsed.Reason
	}
	if IsToolCallText(reply) {
		return ""
	}
	return strings.TrimSpace(reply)
}

// ============================================================================
// 工具工厂
// ============================================================================

// DelegateTool：支持单任务 {goal,...} 与批量 {"tasks":[{goal,...},...]}。
// 自定义类型（GAP-S1 第二层）注册后追加进描述，模型可直接按类型名派发。
func DelegateTool(sm *SubagentManager) plugins.Tool {
	desc := "分派子代理并行处理子任务。复杂任务可一次派多个：{\"tasks\":[{\"goal\":\"子任务1\",\"context\":\"背景\"},{\"goal\":\"子任务2\"}]}；" +
		"单个用 {\"goal\":\"...\",\"context\":\"...\",\"max_steps\":30}。异步返回句柄 id，用 get_subagent 查结果，list_subagents 看全部，运行中可用 steer_subagent 纠偏。" +
		"Args: {goal?: string 单任务目标, tasks?: array 批量任务数组(直接传数组，不要序列化成字符串), action?: string await|continue, id?: string, message?: string 续跑指令}。" +
		"role 五选一：leaf(默认，独立执行)、implement(动手实现)、explore(只读调研)、plan(只读出实施方案)、review(只读审查)；explore/plan/review 的写类工具(edit/write)被强制摘除，只出结论。" +
		"权限收窄：单项可带 allowed_tools:[\"read\",\"grep\",\"bash\"]——**硬白名单**，不在清单里的工具压根不注册进子代理（写类边界不靠提示词，靠工具层强制）；也要把 delegate_task 写进去才允许它再派下一层，且孙任务的 allowed_tools 只能取交集、不能放大。只读任务务必传，别让子代理继承父代理的全部权限。" +
		"有先后依赖的子任务先记 todo（action=add, blocked_by），完成回灌会自动解锁后继；tasks[] 里只放互相独立的。上下文与主对话隔离。" +
		"大结果（代码/报告/长章节）优先落盘到文件，回传只给路径+摘要，避免失真与烧 token。" +
		"隔离实验：先 worktree_create 建独立 git worktree，再把其路径传 working_dir——子代理的 bash/read/write/grep/find/ls 都会锚定到该目录，改动不污染主工作区。" +
		"批次等待：可传 {\"action\":\"await\",\"batch\":\"batch-N\",\"timeout_seconds\":60} 一次等齐同批子任务（带 batch 字段返回），避免反复轮询。" +
		"验收闭环：tasks[] 单项可带 {\"verify\":\"shell 命令\",\"verify_retries\":2}，正常收尾后校验产物，不达标自动补派（有上限）。" +
		"system 精简：默认子代理只继承主 system 的基础身份段（省 token），传 inherit_system=true 可全量继承。" +
		"续跑：已完成/失败/取消的子代理可以追加一轮——{\"action\":\"continue\",\"id\":\"sub-3\",\"message\":\"把刚改的地方补测试\"}；" +
		"它会带着上一轮的对话历史继续（沿用原 role/model/working_dir），适用「改完再补测试」「接着排查」这类接续工作。运行中的请改用 steer_subagent。"
	if types := sm.AgentTypes(); len(types) > 0 {
		var sb strings.Builder
		sb.WriteString("\n可用自定义子代理类型（role 直接传类型名，工具集/模型/行为按类型定义执行）：")
		for _, at := range types {
			fmt.Fprintf(&sb, "\n- %s: %s", at.Name, at.Description)
		}
		desc += sb.String()
	}
	return plugins.Tool{
		Name:        "delegate_task",
		Description: desc,
		Run: func(raw string) (string, error) {
			// 模型偶尔把 {"action":"await",...} 再包一层 {"args":"..."}，
			// 剥壳会丢掉外层 action：先从原参识别 action，再剥壳交给 awaitBatchJSON。
			var rawAction struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal([]byte(raw), &rawAction)
			args := unwrapArgsJSON(raw)
			// P1 续跑：{"action":"continue","id":"sub-3","message":"..."}
			// 给已终态的子代理追加一轮，沿用原 role/model/working_dir 与工具白名单。
			var cont struct {
				Action  string `json:"action"`
				ID      string `json:"id"`
				Message string `json:"message"`
			}
			if strings.EqualFold(rawAction.Action, "await") {
				return sm.awaitBatchJSON(args)
			}
			if json.Unmarshal([]byte(args), &cont) == nil && strings.EqualFold(cont.Action, "await") {
				return sm.awaitBatchJSON(args)
			}
			if json.Unmarshal([]byte(args), &cont) == nil && strings.EqualFold(cont.Action, "continue") {
				if strings.TrimSpace(cont.ID) == "" {
					return `{"error": "continue 需要 id"}`, fmt.Errorf("delegate_task continue: id required")
				}
				h, err := sm.Continue(cont.ID, cont.Message)
				if err != nil {
					return fmt.Sprintf(`{"error": %q}`, err.Error()), err
				}
				return marshalHandles(sm, []*SubagentHandle{h}), nil
			}
			var batch struct {
				Tasks []SubagentLaunchRequest `json:"tasks"`
			}
			var single SubagentLaunchRequest
			trimmed := strings.TrimSpace(args)
			if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(args), &batch) == nil && len(batch.Tasks) > 0 {
				handles, err := sm.LaunchBatch(batch.Tasks, 1)
				if err != nil {
					return fmt.Sprintf(`{"error": %q}`, err.Error()), err
				}
				return marshalHandles(sm, handles), nil
			}
			// 模型常把 tasks 数组序列化成 JSON 字符串（{"tasks":"[{...}]"}），
			// 或把 goal 写成单个对象的 JSON 字符串。解一次再走正常分支，
			// 避免整轮报 "{goal} or {tasks:[]} required" 后原样重试。
			if strings.HasPrefix(trimmed, "{") {
				var raw map[string]json.RawMessage
				if json.Unmarshal([]byte(args), &raw) == nil {
					var fixed bool
					if t, ok := raw["tasks"]; ok && len(t) > 0 && (t[0] == '"' || t[0] == '{') {
						var s string
						if t[0] == '"' && json.Unmarshal(t, &s) == nil {
							var tasks []SubagentLaunchRequest
							if json.Unmarshal([]byte(s), &tasks) == nil && len(tasks) > 0 {
								batch.Tasks = tasks
								fixed = true
							} else {
								var one SubagentLaunchRequest
								if json.Unmarshal([]byte(s), &one) == nil && one.Goal != "" {
									batch.Tasks = []SubagentLaunchRequest{one}
									fixed = true
								}
							}
						} else {
							var one SubagentLaunchRequest
							if json.Unmarshal(t, &one) == nil && one.Goal != "" {
								batch.Tasks = []SubagentLaunchRequest{one}
								fixed = true
							} else {
								var tasks []SubagentLaunchRequest
								if json.Unmarshal(t, &tasks) == nil && len(tasks) > 0 {
									batch.Tasks = tasks
									fixed = true
								}
							}
						}
						if fixed {
							handles, err := sm.LaunchBatch(batch.Tasks, 1)
							if err != nil {
								return fmt.Sprintf(`{"error": %q}`, err.Error()), err
							}
							return marshalHandles(sm, handles), nil
						}
					}
					if g, ok := raw["goal"]; ok && len(g) > 0 && g[0] == '"' {
						var s string
						if json.Unmarshal(g, &s) == nil && strings.HasPrefix(strings.TrimSpace(s), "{") {
							var inner SubagentLaunchRequest
							if json.Unmarshal([]byte(s), &inner) == nil && inner.Goal != "" {
								single = inner
								fixed = true
							}
						}
					}
					if fixed && single.Goal != "" {
						h, err := sm.Launch(single)
						if err != nil {
							return fmt.Sprintf(`{"error": %q}`, err.Error()), err
						}
						return marshalHandles(sm, []*SubagentHandle{h}), nil
					}
				}
			}
			if err := json.Unmarshal([]byte(args), &single); err != nil || single.Goal == "" {
				return `{"error": "goal required (or tasks[])"}`, fmt.Errorf("delegate_task: {goal} or {tasks:[]} required")
			}
			h, err := sm.Launch(single)
			if err != nil {
				return fmt.Sprintf(`{"error": %q}`, err.Error()), err
			}
			return marshalHandles(sm, []*SubagentHandle{h}), nil
		},
	}
}

func marshalHandles(sm *SubagentManager, handles []*SubagentHandle) string {
	out := make([]SubagentHandle, 0, len(handles))
	for _, h := range handles {
		// 走带锁的 Get 读快照：子 goroutine 的 setState 可能正在改同一个句柄，
		// 直接 h.snapshot() 会 data race（race detector 实测命中）。
		if s, ok := sm.Get(h.ID); ok {
			out = append(out, *s)
		} else {
			sm.mu.RLock()
			out = append(out, h.snapshot())
			sm.mu.RUnlock()
		}
	}
	b, _ := json.Marshal(map[string]interface{}{"count": len(out), "handles": out})
	return string(b)
}

func GetSubagentTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "get_subagent",
		Description: "查询某个子代理的状态与结果。Args: {id}。返回含 state/result/error。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil || p.ID == "" {
				return `{"error": "id required"}`, fmt.Errorf("get_subagent: id required")
			}
			h, ok := sm.Get(p.ID)
			if !ok {
				return `{"error": "subagent not found"}`, fmt.Errorf("subagent %q not found", p.ID)
			}
			b, _ := json.Marshal(h)
			return string(b), nil
		},
	}
}

func ListSubagentsTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "list_subagents",
		Description: "列出全部分派过的子代理及其状态/结果（含并行批次）。Args: {batch?: \"batch-N\"}，带 batch 时只看该批次。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			var p struct {
				Batch string `json:"batch"`
			}
			_ = json.Unmarshal([]byte(args), &p)
			sm.mu.RLock()
			defer sm.mu.RUnlock()
			if len(sm.subs) == 0 {
				return "（无子代理记录）", nil
			}
			var sb strings.Builder
			count := 0
			for _, h := range sm.subs {
				if p.Batch != "" && h.Batch != p.Batch {
					continue
				}
				count++
				fmt.Fprintf(&sb, "  [%s] %s → %s", h.ID, h.State, truncate(h.Goal, 60))
				if h.Result != "" {
					fmt.Fprintf(&sb, "\n       结果：%s", truncate(h.Result, 200))
				}
				if h.Error != "" {
					fmt.Fprintf(&sb, "\n       错误：%s", truncate(h.Error, 200))
				}
				sb.WriteString("\n")
			}
			if count == 0 {
				return fmt.Sprintf("（批次 %s 无子代理记录）", p.Batch), nil
			}
			return sb.String(), nil
		},
	}
}

// CancelSubagentTool 供需要主动中止的场景（可选注册）。
func CancelSubagentTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "cancel_subagent",
		Description: "取消一个运行中的子代理。Args: {id}。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil || p.ID == "" {
				return `{"error": "id required"}`, fmt.Errorf("cancel_subagent: id required")
			}
			if err := sm.Cancel(p.ID); err != nil {
				return fmt.Sprintf(`{"error": %q}`, err.Error()), err
			}
			return `{"ok": true}`, nil
		},
	}
}

// DelegationGuide 返回注入主 system prompt 的委派策略（P2 自动分解）。
//
// 设计立场：不做硬编码复杂度判定（数句子/关键词那种规则引擎误判率高、维护差），
// 而是把「何时拆、怎么拆、何时别拆」讲清楚，由模型自己判断。关键是必须带
// 抑制条件——否则简单任务也会被拆成一堆子代理，白烧 token、结果还更难汇总。
func DelegationGuide() string {
	return `
## 子任务委派策略（delegate_task）
子代理的核心价值是**上下文隔离**（独立上下文消化大量检索/日志，只回传结论）与**并行压缩**，不是"看起来专业"。代价是约 15× 普通对话的 token 消耗，且编码任务真正可并行的部分远少于调研任务——只有确实能并行省时或需要隔离脏上下文时才拆。

满足以下全部条件才委派：
1. 任务能切成 **2 个以上互相独立**的子目标（彼此不依赖对方的中间结果）；
2. 每个子目标本身有实质工作量（要读多个文件 / 跑多次命令 / 多次检索），不是一两步就能完；
3. 这些子目标**并行做比顺序做明显更快**，或会把主对话灌满无关细节。

**投入规模标尺**（按复杂度选，不为简单任务过度投入）：
- 简单事实核对 / 单次查找 → 不派，自己做；
- 中等（2-4 个独立面，如同时调研 3 个方案、审查 2 个模块）→ 2-4 个子代理；
- 广度优先的大规模调研/批量生产 → 5-10 个子代理分批，批与批之间校验后再继续。

**不该拆**（直接自己做）：
- 单文件修改、单个问题排查、一次搜索能答的问题；
- 有强先后依赖的步骤（B 必须等 A 的结果）；
- 你自己一两步就能完成的小事——拆出去反而多一轮汇总开销。

拆的时候要写好**任务契约**（子代理看不到主对话，只收到 goal/context）：
- goal 写清"交付什么 + 边界（不碰哪些文件/不做哪些事）+ 验收标准"；
- context 补足它看不到的背景（路径、约定、已完成进度、文风/铁律）；
- 大结果（代码、报告、长章节）**优先落盘到文件**，回传只给路径 + 结论摘要，避免经主代理传递时失真与烧 token；
- 用 {"tasks":[{goal,context},{goal,context}]} 一次派多个，让它们真并行；tasks[] 里只放互相独立的，
- **保持独立视角防多样性崩溃**：批量子代理彼此互不可见（扁平星型拓扑，不加代理间密集通信）；
  goal 里要求各子代理独立下结论并列出依据，不从众、不互相参照——强模型/权威驱动/密集通信会让
  多代理收敛到同一思路（arXiv:2604.18005 结构性耦合），多样性崩溃的根因是交互结构而非模型能力；
  有先后依赖的先 todo add（blocked_by）落依赖，完成回灌会自动解锁后继；
- 派完可用 list_subagents 看状态；带 batch 的批次可用 await_subagents 一次等齐，避免反复 get_subagent 轮询；
  汇总后**自己写最终答复**，不要把子代理的原始输出直接甩给用户；
- 发现某个子代理跑偏，用 steer_subagent 发纠正（不终止），确实没救了再 cancel_subagent。

**超时/预算耗尽时**：子代理会返回「⚠部分产出」——已落盘文件与已得出的结论仍然有效。
先按磁盘状态盘点已完成部分，只补派缺口，不要整批重跑；可调大 timeout_seconds / max_steps 或调小批次粒度。
`
}

// SteerSubagentTool 向运行中的子代理注入纠正消息（对齐 Hermes steer）。
// 与 Cancel 的区别：Cancel 终止任务，Steer 只调整方向、任务继续跑。
func SteerSubagentTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "steer_subagent",
		Description: "给运行中的子代理发一条纠正指令，它会在此后各步优先遵守。Args: {id, message}。任务不终止。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			var p struct {
				ID      string `json:"id"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil || p.ID == "" || strings.TrimSpace(p.Message) == "" {
				return `{"error": "id and message required"}`, fmt.Errorf("steer_subagent: id and message required")
			}
			if err := sm.Steer(p.ID, p.Message); err != nil {
				return fmt.Sprintf(`{"error": %q}`, err.Error()), err
			}
			return `{"ok": true}`, nil
		},
	}
}
