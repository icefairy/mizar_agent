// Package hookbus 是 Go 与 TS 之间的统一 hook 内核（学 dsh 的分层）：
//
//	Go 守不变量与执行：只提供受控原语（volatile 追加/限长、工具 deny/rewrite、
//	压缩 keep 收紧、子代理预算收紧、持久化 KV、遥测查询），并逐项 schema 校验、
//	范围 clamp、硬拒绝未知动作；
//	TS 出 hook 与策略：任意 .ts 文件用 hook_on(event, cb) 注册，cb(ctxJSON)
//	返回动作 JSON，按事件在 main loop 关键决策点生效。
//
// 与旧 internal/policy 的关系：policy 是 N 个固定决策点，保留兼容；
// hookbus 是统一的事件总线，新增策略能力无需改 Go。
package hookbus

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// 受控动作上限（Go 侧不变量，TS 不可越界）。
const (
	MaxVolatileChars       = 2000 // 单次 hook 追加到 volatile 的字符上限
	MaxActionsPerEvent     = 16   // 单次事件最多消费的动作数，防 hook 放大
	MinKeepRecentTokens    = 1000
	MaxKeepRecentTokens    = 200000
	MinSubagentSteps       = 1
	MaxSubagentSteps       = 200
	MinSubagentTimeoutSecs = 10
	MaxSubagentTimeoutSecs = 3600
	MaxStateKeyLen         = 256
	MaxStateValLen         = 4096
)

// Action 是 TS hook 唯一能影响主循环的载体：受控白名单动作。
// 任何非法/未知动作在 ParseActions 阶段被拒绝并记录，绝不执行。
type Action struct {
	Op               string `json:"op"`                           // 见下方 Op* 常量
	Text             string `json:"text,omitempty"`               // volatile.append / tool.deny.reason
	Limit            int    `json:"limit,omitempty"`              // volatile.limit
	KeepRecentTokens int    `json:"keep_recent_tokens,omitempty"` // compaction.keep（只收紧）
	Decision         string `json:"decision,omitempty"`           // tool.decision: deny|rewrite
	Tool             string `json:"tool,omitempty"`               // tool.rewrite.tool
	Args             string `json:"args,omitempty"`               // tool.rewrite.args
	MaxSteps         int    `json:"max_steps,omitempty"`          // delegation.limit（只收紧）
	TimeoutSecs      int    `json:"timeout_secs,omitempty"`       // delegation.limit（只收紧）
	Key              string `json:"key,omitempty"`                // state.set / state.get
	Value            string `json:"value,omitempty"`              // state.set（空=删除）
	LimitArg         int    `json:"limit_arg,omitempty"`          // metrics.query
}

const (
	OpVolatileAppend    = "volatile.append"
	OpVolatileLimit     = "volatile.limit"
	OpToolDecision      = "tool.decision"
	OpToolRewrite       = "tool.rewrite"
	OpCompactionKeep    = "compaction.keep"
	OpDelegationHint    = "delegation.hint"
	OpDelegationLimit   = "delegation.limit"
	OpStateSet          = "state.set"
	OpMetricsQuery      = "metrics.query"
	OpToolDecisionDeny  = "deny"
	OpToolDecisionAllow = "allow"
)

// Shield 是执行动作所需的外部能力（由 main.go 注入，不依赖具体包）。
type Shield struct {
	// VolatileAppend 追加到 volatile 层（Go 侧截断到 MaxVolatileChars）
	VolatileAppend func(text string)
	// VolatileLimit 设置本次请求 volatile 字符上限（>0 生效）
	VolatileLimit func(limit int)
	// ToolDecision 工具裁决：deny 或 allow（不实现则忽略）
	ToolDecision func(decision, reason string)
	// ToolRewrite 工具参数改写（不实现则忽略）
	ToolRewrite func(tool, args string)
	// CompactionKeep 压缩保留 token 收紧建议（单次生效，Go 侧复原）
	CompactionKeep func(keep int)
	// DelegationHint 委派策略提示追加到 volatile 层
	DelegationHint func(text string)
	// DelegationLimit 子代理步数/超时收紧上限
	DelegationLimit func(maxSteps, timeoutSecs int)
	// StateSet 持久化 KV 写入
	StateSet func(key, value string)
	// MetricsQuery 只读遥测查询，注入到后续 hook 的 ctxJSON.metrics
	MetricsQuery func(limit int) map[string]any
}

// Dispatch 是单个 hook 回调的签名（TS 函数包装后形式）。
type Dispatch func(event, ctxJSON string) (string, error)

// Bus 是事件 → 回调的注册表，支持文件级热重载与快照回滚。
type Bus struct {
	mu       sync.RWMutex
	byEvt    map[string][]entry
	shield   Shield
	onAction func(event, op string) // 可选：审计回调

	// 单次决策周期的受控动作暂存（由 Go 主循环在关键决策点消费并清空）
	pendingVolatile                                string
	pendingVolatileLimit                           int
	pendingToolDecision                            string
	pendingToolReason                              string
	pendingToolRewriteTool, pendingToolRewriteArgs string
	pendingKeep                                    int
	pendingSubSteps                                int
	pendingSubTimeout                              int
}

type entry struct {
	file string
	fn   Dispatch
}

func New(shield Shield) *Bus {
	return &Bus{byEvt: make(map[string][]entry), shield: shield}
}

func normalize(event string) string {
	event = strings.ToLower(strings.TrimSpace(event))
	event = strings.ReplaceAll(event, "-", "")
	event = strings.ReplaceAll(event, "_", "")
	return event
}

// Register 注册一个 hook（file 用于热重载清理/快照）。
func (b *Bus) Register(file, event string, fn Dispatch) error {
	event = normalize(event)
	if event == "" {
		return fmt.Errorf("hook_on: 事件名不能为空")
	}
	if fn == nil {
		return fmt.Errorf("hook_on: 回调不能为 nil")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.byEvt[event] = append(b.byEvt[event], entry{file: file, fn: fn})
	return nil
}

// RemoveFile 移除某文件注册的全部 hook（热重载/卸载时调用）。
func (b *Bus) RemoveFile(file string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for evt, entries := range b.byEvt {
		kept := entries[:0]
		for _, e := range entries {
			if e.file != file {
				kept = append(kept, e)
			}
		}
		if len(kept) == 0 {
			delete(b.byEvt, evt)
		} else {
			b.byEvt[evt] = kept
		}
	}
}

// Count 返回某事件已注册回调数。
func (b *Bus) Count(event string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.byEvt[normalize(event)])
}

// Events 返回已注册的事件名（排序）。
func (b *Bus) Events() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	evts := make([]string, 0, len(b.byEvt))
	for k := range b.byEvt {
		evts = append(evts, k)
	}
	sort.Strings(evts)
	return evts
}

// Fire 触发一个事件：依次执行所有回调，解析并 Apply 受控动作。
// 任何回调异常/动作非法都只记日志，不阻断主循环、不污染其它回调。
func (b *Bus) Fire(event, ctxJSON string) (int, []error) {
	event = normalize(event)
	b.mu.RLock()
	fns := make([]Dispatch, 0, 4)
	for _, e := range b.byEvt[event] {
		fns = append(fns, e.fn)
	}
	b.mu.RUnlock()

	ok := 0
	var errs []error
	applied := 0
	for _, fn := range fns {
		func() {
			defer func() {
				if r := recover(); r != nil {
					errs = append(errs, fmt.Errorf("hook %s panic: %v", event, r))
				}
			}()
			res, err := fn(event, ctxJSON)
			if err != nil {
				errs = append(errs, fmt.Errorf("hook %s: %w", event, err))
				return
			}
			actions, bad := ParseActions(res)
			for _, e := range bad {
				errs = append(errs, fmt.Errorf("hook %s 动作被拒: %v", event, e))
			}
			for _, a := range actions {
				if applied >= MaxActionsPerEvent {
					errs = append(errs, fmt.Errorf("hook %s 动作数超过上限 %d", event, MaxActionsPerEvent))
					break
				}
				if err := b.apply(a); err != nil {
					errs = append(errs, fmt.Errorf("hook %s 动作 %s: %w", event, a.Op, err))
				} else {
					applied++
				}
			}
			ok++
		}()
	}
	return ok, errs
}

// ParseActions 从 TS hook 返回值解析受控动作数组。
// 兼容两种形态：单个动作 JSON 对象，或动作数组；空字符串/纯日志字符串视为无动作。
func ParseActions(raw string) ([]Action, []error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	// 纯文本日志（非 JSON）直接忽略，保留旧 hook_on 返回字符串记日志的语义。
	if !strings.HasPrefix(raw, "{") && !strings.HasPrefix(raw, "[") {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &rawItems); err != nil {
			return nil, []error{fmt.Errorf("动作 JSON 非法: %w", err)}
		}
	} else {
		rawItems = []json.RawMessage{json.RawMessage(raw)}
	}
	var out []Action
	var errs []error
	for _, item := range rawItems {
		var a Action
		if err := json.Unmarshal(item, &a); err != nil {
			errs = append(errs, fmt.Errorf("动作解析失败: %w", err))
			continue
		}
		if err := validate(&a); err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, a)
	}
	return out, errs
}

func validate(a *Action) error {
	switch a.Op {
	case OpVolatileAppend, OpDelegationHint:
		if strings.TrimSpace(a.Text) == "" {
			return fmt.Errorf("%s 缺少 text", a.Op)
		}
		if len([]rune(a.Text)) > MaxVolatileChars {
			a.Text = string([]rune(a.Text)[:MaxVolatileChars])
		}
	case OpVolatileLimit:
		if a.Limit <= 0 || a.Limit > 100000 {
			return fmt.Errorf("%s limit 越界: %d", a.Op, a.Limit)
		}
	case OpToolDecision:
		if a.Decision != OpToolDecisionDeny && a.Decision != OpToolDecisionAllow {
			return fmt.Errorf("%s decision 非法: %q", a.Op, a.Decision)
		}
	case OpToolRewrite:
		if a.Tool == "" && a.Args == "" {
			return fmt.Errorf("%s 缺少 tool/args", a.Op)
		}
	case OpCompactionKeep:
		if a.KeepRecentTokens <= 0 {
			return fmt.Errorf("%s keep_recent_tokens 必须 >0", a.Op)
		}
		if a.KeepRecentTokens < MinKeepRecentTokens {
			a.KeepRecentTokens = MinKeepRecentTokens
		}
		if a.KeepRecentTokens > MaxKeepRecentTokens {
			a.KeepRecentTokens = MaxKeepRecentTokens
		}
	case OpDelegationLimit:
		if a.MaxSteps == 0 && a.TimeoutSecs == 0 {
			return fmt.Errorf("%s 缺少 max_steps/timeout_secs", a.Op)
		}
		if a.MaxSteps < 0 || a.MaxSteps > MaxSubagentSteps ||
			a.TimeoutSecs < 0 || a.TimeoutSecs > MaxSubagentTimeoutSecs {
			return fmt.Errorf("%s 参数越界", a.Op)
		}
	case OpStateSet:
		if a.Key == "" || len(a.Key) > MaxStateKeyLen || len(a.Value) > MaxStateValLen {
			return fmt.Errorf("%s key/value 越界", a.Op)
		}
	case OpMetricsQuery:
		if a.LimitArg < 0 || a.LimitArg > 10000 {
			return fmt.Errorf("%s limit_arg 越界", a.Op)
		}
	default:
		return fmt.Errorf("未知动作 op=%q", a.Op)
	}
	return nil
}

func (b *Bus) apply(a Action) error {
	s := b.shield
	switch a.Op {
	case OpVolatileAppend:
		text := []rune(strings.TrimSpace(a.Text))
		if len(text) > MaxVolatileChars {
			text = text[:MaxVolatileChars]
		}
		b.VolatileAppend(string(text))
		if s.VolatileAppend != nil {
			s.VolatileAppend(string(text))
		}
	case OpVolatileLimit:
		b.VolatileLimit(a.Limit)
		if s.VolatileLimit != nil {
			s.VolatileLimit(a.Limit)
		}
	case OpToolDecision:
		b.ToolDecision(a.Decision, a.Text)
		if s.ToolDecision != nil {
			s.ToolDecision(a.Decision, a.Text)
		}
	case OpToolRewrite:
		b.ToolRewrite(a.Tool, a.Args)
		if s.ToolRewrite != nil {
			s.ToolRewrite(a.Tool, a.Args)
		}
	case OpCompactionKeep:
		b.CompactionKeep(a.KeepRecentTokens)
		if s.CompactionKeep != nil {
			s.CompactionKeep(a.KeepRecentTokens)
		}
	case OpDelegationHint:
		text := []rune(strings.TrimSpace(a.Text))
		if len(text) > MaxVolatileChars {
			text = text[:MaxVolatileChars]
		}
		b.DelegationHint(string(text))
		if s.DelegationHint != nil {
			s.DelegationHint(string(text))
		}
	case OpDelegationLimit:
		b.DelegationLimit(a.MaxSteps, a.TimeoutSecs)
		if s.DelegationLimit != nil {
			s.DelegationLimit(a.MaxSteps, a.TimeoutSecs)
		}
	case OpStateSet:
		if s.StateSet != nil {
			s.StateSet(a.Key, a.Value)
		}
	case OpMetricsQuery:
		// 只读查询无副作用，由 main.go 在 Fire 前注入 ctxJSON.metrics 供后续 hook 使用。
	}
	if b.onAction != nil {
		b.onAction(a.Op, a.Op)
	}
	return nil
}

// SetActionObserver 注册动作审计回调（可选）。
func (b *Bus) SetActionObserver(fn func(event, op string)) {
	b.mu.Lock()
	b.onAction = fn
	b.mu.Unlock()
}

// MustJSON 把任意值序列化为 JSON 字符串（失败返回 "{}"）。
func MustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// NowUnix 供测试/宿主注入的时间戳辅助。
func NowUnix() int64 { return time.Now().Unix() }

// === HookActionSink 实现（供 agent.Hooks.HookActionSink 直接注入） ===

// VolatileAppend 将文本追加到 HookContext 的 volatile 暂存（由 Agent 在构建 volatile 时消费）。
func (b *Bus) VolatileAppend(text string) {
	b.mu.Lock()
	b.pendingVolatile += text + "\n"
	b.mu.Unlock()
}

// VolatileLimit 收紧本次 volatile 字符上限。
func (b *Bus) VolatileLimit(limit int) {
	b.mu.Lock()
	b.pendingVolatileLimit = limit
	b.mu.Unlock()
}

// PendingVolatile 取出并清空本次 volatile 追加与上限（Go 侧按上限截断）。
func (b *Bus) PendingVolatile() (string, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pendingVolatile, b.pendingVolatileLimit
}

// ToolDecision 记录工具裁决动作（Agent 在工具执行前消费）。
func (b *Bus) ToolDecision(decision, reason string) {
	b.mu.Lock()
	if b.pendingToolDecision == "" {
		b.pendingToolDecision, b.pendingToolReason = decision, reason
	}
	b.mu.Unlock()
}

// ToolRewrite 记录工具参数改写动作。
func (b *Bus) ToolRewrite(tool, args string) {
	b.mu.Lock()
	b.pendingToolRewriteTool, b.pendingToolRewriteArgs = tool, args
	b.mu.Unlock()
}

// PendingToolAction 取出并清空本次工具裁决/改写动作。
func (b *Bus) PendingToolAction() (decision, reason, tool, args string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pendingToolDecision, b.pendingToolReason, b.pendingToolRewriteTool, b.pendingToolRewriteArgs
}

// CompactionKeep 记录压缩保留 token 收紧建议（单次生效，只收紧）。
func (b *Bus) CompactionKeep(keep int) {
	b.mu.Lock()
	if b.pendingKeep == 0 || keep < b.pendingKeep {
		b.pendingKeep = keep
	}
	b.mu.Unlock()
}

// PendingCompactionKeep 取出并清空本次压缩保留建议。
func (b *Bus) PendingCompactionKeep() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := b.pendingKeep
	b.pendingKeep = 0
	return v
}

// DelegationHint 记录委派策略提示（追加到 volatile 层）。
func (b *Bus) DelegationHint(text string) { b.VolatileAppend(text) }

// DelegationLimit 记录子代理步数/超时收紧上限（只收紧）。
func (b *Bus) DelegationLimit(maxSteps, timeoutSecs int) {
	b.mu.Lock()
	if maxSteps > 0 {
		b.pendingSubSteps = maxSteps
	}
	if timeoutSecs > 0 {
		b.pendingSubTimeout = timeoutSecs
	}
	b.mu.Unlock()
}

// PendingDelegationLimit 取出并清空本次子代理收紧上限。
func (b *Bus) PendingDelegationLimit() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, t := b.pendingSubSteps, b.pendingSubTimeout
	b.pendingSubSteps, b.pendingSubTimeout = 0, 0
	return s, t
}

// StateSet 与 MetricsQuery 复用 Shield（由 main.go 注入）。
func (b *Bus) StateSet(key, value string) {
	if b.shield.StateSet != nil {
		b.shield.StateSet(key, value)
	}
}

func (b *Bus) MetricsQuery(limit int) map[string]any {
	if b.shield.MetricsQuery != nil {
		return b.shield.MetricsQuery(limit)
	}
	return map[string]any{"samples": 0}
}
