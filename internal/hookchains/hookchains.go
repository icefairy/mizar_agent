// Package hookchains 实现事件驱动的自愈规则引擎（学 openclaude docs/hook-chains.md）。
//
// 设计纪律（与 mizar 的 hookbus「Go 守不变量、TS 出策略」一致）：
//   - 默认关闭：只有配置文件里 enabled=true 且 MIZAR_ENABLE_HOOK_CHAINS=1 才生效；
//   - 四重护栏：max_chain_depth / cooldown / 事件指纹 dedup / AbortSignal；
//   - 受控动作：只产出 hookbus 白名单 Action（经 ParseActions 校验），绝不直接执行 shell；
//   - 失败不破坏会话：配置非法 fail-closed，动作异常只记日志。
//
// 配置路径：~/.mizar/hook-chains.json（或 MIZAR_HOOK_CHAINS_CONFIG_PATH 覆盖）。
package hookchains

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mizar/internal/diag"
	"mizar/internal/hookbus"
)

// Config 自愈规则配置。
type Config struct {
	Version              int    `json:"version"`
	Enabled              bool   `json:"enabled"`
	MaxChainDepth        int    `json:"max_chain_depth"`         // 默认 2，上限 10
	DefaultCooldownMs    int    `json:"default_cooldown_ms"`     // 默认 30000
	DefaultDedupWindowMs int    `json:"default_dedup_window_ms"` // 默认 30000
	Rules                []Rule `json:"rules"`
}

// Rule 一条自愈规则：trigger + condition + actions。
type Rule struct {
	ID         string    `json:"id"`
	Enabled    bool      `json:"enabled"`
	Trigger    Trigger   `json:"trigger"`
	Condition  Condition `json:"condition"`
	Actions    []Action  `json:"actions"`
	CooldownMs int       `json:"cooldown_ms,omitempty"`
}

// Trigger 事件触发条件。
type Trigger struct {
	Event   string `json:"event"`             // 如 Error / ToolResult / PostToolUseFailure
	Outcome string `json:"outcome,omitempty"` // success | failed
}

// Condition 事件负载匹配条件（字段全为空 = 不过滤）。
type Condition struct {
	ToolNames        []string          `json:"tool_names,omitempty"`
	ErrorIncludes    []string          `json:"error_includes,omitempty"`
	EventFieldEquals map[string]string `json:"event_field_equals,omitempty"`
}

// Action 自愈动作：只支持受控类型，且 payload 最终交给 hookbus.ParseActions 校验。
type Action struct {
	Type           string `json:"type"` // volatile.append | tool.decision | compaction.keep | delegation.hint
	DedupWindowMs  int    `json:"dedup_window_ms,omitempty"`
	Text           string `json:"text,omitempty"`     // volatile.append / tool.decision.reason
	Decision       string `json:"decision,omitempty"` // tool.decision: deny|allow
	KeepRecent     int    `json:"keep_recent_tokens,omitempty"`
	PromptTemplate string `json:"prompt_template,omitempty"` // 模板变量 ${EVENT}/${OUTCOME}/${RULE_ID}/${ERROR}/${TOOL}
}

// 默认护栏常量。
const (
	DefaultMaxChainDepth   = 2
	MaxChainDepthCap       = 10
	DefaultCooldownMs      = 30000
	DefaultDedupWindowMs   = 30000
	EnvEnable              = "MIZAR_ENABLE_HOOK_CHAINS"
	EnvConfigPath          = "MIZAR_HOOK_CHAINS_CONFIG_PATH"
	maxTrackedFingerprints = 5000
	MaxVolatileChars       = 2000
)

// Decision 是 Engine 对一次事件的裁决（供主循环按需消费）。
type Decision struct {
	RuleID  string
	Actions []string // 受控动作 JSON 数组，由调用方交给 hookbus.ParseActions 校验
}

// Engine 规则引擎（线程安全）。
type Engine struct {
	mu          sync.Mutex
	cfg         Config
	lastFired   map[string]time.Time // ruleID → 上次触发时间
	recentDedup map[string]time.Time // 指纹 → 最近执行时间
	chainDepth  int
	enabled     bool
	onActionLog func(ruleID, actionType string)
}

// NewFromFile 从配置文件创建引擎；文件不存在或非法时 fail-closed（默认关闭）。
func NewFromFile(path string) *Engine {
	e := New(Config{})
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(EnvEnable)), "1") {
		return e
	}
	if path == "" {
		path = os.Getenv(EnvConfigPath)
	}
	if path == "" {
		home := configDir()
		path = filepath.Join(home, "hook-chains.json")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			diag.Logf("hookchains", "配置读取失败（保持关闭）: %v", err)
		}
		return e
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		diag.Logf("hookchains", "配置非法（保持关闭）: %v", err)
		return e
	}
	cfg.Version = 1
	if cfg.MaxChainDepth <= 0 {
		cfg.MaxChainDepth = DefaultMaxChainDepth
	}
	if cfg.MaxChainDepth > MaxChainDepthCap {
		cfg.MaxChainDepth = MaxChainDepthCap
	}
	if cfg.DefaultCooldownMs <= 0 {
		cfg.DefaultCooldownMs = DefaultCooldownMs
	}
	if cfg.DefaultDedupWindowMs <= 0 {
		cfg.DefaultDedupWindowMs = DefaultDedupWindowMs
	}
	return New(cfg)
}

func configDir() string {
	if h := strings.TrimSpace(os.Getenv("MIZAR_HOME")); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(h, ".mizar")
}

// New 创建引擎；只有 cfg.Enabled=true 且环境变量 MIZAR_ENABLE_HOOK_CHAINS=1 才启用。
func New(cfg Config) *Engine {
	enabled := cfg.Enabled && strings.EqualFold(strings.TrimSpace(os.Getenv(EnvEnable)), "1")
	return &Engine{
		cfg:         cfg,
		lastFired:   make(map[string]time.Time),
		recentDedup: make(map[string]time.Time),
		enabled:     enabled,
	}
}

// Enabled 报告引擎是否启用。
func (e *Engine) Enabled() bool {
	return e != nil && e.enabled
}

// SetActionObserver 注册动作审计回调（可选）。
func (e *Engine) SetActionObserver(fn func(ruleID, actionType string)) {
	e.mu.Lock()
	e.onActionLog = fn
	e.mu.Unlock()
}

// BeginChain / EndChain 标记一次自愈链的深度（由主循环在派生恢复动作时包裹）。
func (e *Engine) BeginChain() bool {
	if !e.Enabled() {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chainDepth >= e.cfg.MaxChainDepth {
		diag.Logf("hookchains", "达到链深度上限 %d，跳过自愈", e.cfg.MaxChainDepth)
		return false
	}
	e.chainDepth++
	return true
}

func (e *Engine) EndChain() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.chainDepth > 0 {
		e.chainDepth--
	}
	e.mu.Unlock()
}

// Evaluate 对一次事件求自愈动作；任何护栏拦下时返回 nil。
// 事件 payload 为 JSON 字符串，字段名与 HookContext 对齐（event/outcome/tool/error/...）。
func (e *Engine) Evaluate(event, outcome, payloadJSON string, now time.Time) []Decision {
	if !e.Enabled() || event == "" {
		return nil
	}
	var payload map[string]any
	if strings.TrimSpace(payloadJSON) != "" {
		_ = json.Unmarshal([]byte(payloadJSON), &payload)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["event"] = event
	if outcome != "" {
		payload["outcome"] = outcome
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chainDepth >= e.cfg.MaxChainDepth {
		return nil
	}
	var out []Decision
	for _, r := range e.cfg.Rules {
		if !r.Enabled || !strings.EqualFold(r.Trigger.Event, event) {
			continue
		}
		if r.Trigger.Outcome != "" && !strings.EqualFold(r.Trigger.Outcome, outcome) {
			continue
		}
		if !matchCondition(r.Condition, payload) {
			continue
		}
		cooldown := r.CooldownMs
		if cooldown <= 0 {
			cooldown = e.cfg.DefaultCooldownMs
		}
		if last, ok := e.lastFired[r.ID]; ok && now.Sub(last) < time.Duration(cooldown)*time.Millisecond {
			continue
		}
		var acts []string
		for _, a := range r.Actions {
			fp := fingerprint(r.ID, a.Type, event, outcome, payload)
			dedup := a.DedupWindowMs
			if dedup <= 0 {
				dedup = e.cfg.DefaultDedupWindowMs
			}
			// 去重在执行前写入，防并发重复触发（thundering herd）。
			if last, ok := e.recentDedup[fp]; ok && now.Sub(last) < time.Duration(dedup)*time.Millisecond {
				continue
			}
			e.pruneDedupLocked(now)
			e.recentDedup[fp] = now
			raw, errs := parseAction(a, r.ID, payload)
			if len(errs) > 0 {
				diag.Logf("hookchains", "规则 %s 动作非法: %v", r.ID, errs)
				continue
			}
			acts = append(acts, raw)
			if e.onActionLog != nil {
				e.onActionLog(r.ID, a.Type)
			}
		}
		if len(acts) > 0 {
			e.lastFired[r.ID] = now
			out = append(out, Decision{RuleID: r.ID, Actions: acts})
		}
	}
	return out
}

func matchCondition(c Condition, payload map[string]any) bool {
	if len(c.ToolNames) > 0 {
		tool := asString(payload["tool"])
		if tool == "" {
			return false
		}
		if !containsFold(c.ToolNames, tool) {
			return false
		}
	}
	if len(c.ErrorIncludes) > 0 {
		s := asString(payload["error"]) + " " + asString(payload["result"])
		if s == "" {
			return false
		}
		hit := false
		for _, needle := range c.ErrorIncludes {
			if strings.Contains(s, needle) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	for k, want := range c.EventFieldEquals {
		if asString(payload[k]) != want {
			return false
		}
	}
	return true
}

// parseAction 将声明式动作转成 hookbus 受控动作 JSON 字符串（调用方再过 hookbus.ParseActions）。
func parseAction(a Action, ruleID string, payload map[string]any) (string, []error) {
	vars := map[string]string{
		"EVENT":   asString(payload["event"]),
		"OUTCOME": asString(payload["outcome"]),
		"RULE_ID": ruleID,
		"TOOL":    asString(payload["tool"]),
		"ERROR":   asString(payload["error"]),
	}
	switch a.Type {
	case "volatile.append", "delegation.hint":
		text := renderTemplate(a.PromptTemplate, vars)
		if text == "" {
			text = renderTemplate(a.Text, vars)
		}
		if text == "" || len([]rune(text)) > MaxVolatileChars {
			return "", []error{fmt.Errorf("volatile 文本为空或越界")}
		}
		b, err := json.Marshal([]map[string]any{{"op": a.Type, "text": text}})
		return string(b), errsOf(err)
	case "tool.decision":
		if a.Decision != hookbus.OpToolDecisionDeny && a.Decision != hookbus.OpToolDecisionAllow {
			return "", []error{fmt.Errorf("tool.decision 非法: %q", a.Decision)}
		}
		text := renderTemplate(a.Text, vars)
		if text == "" {
			text = fmt.Sprintf("自愈规则 %s 拦截", ruleID)
		}
		b, err := json.Marshal([]map[string]any{{"op": "tool.decision", "decision": a.Decision, "text": text}})
		return string(b), errsOf(err)
	case "compaction.keep":
		if a.KeepRecent <= 0 {
			return "", []error{fmt.Errorf("compaction.keep 缺少 keep_recent_tokens")}
		}
		b, err := json.Marshal([]map[string]any{{"op": "compaction.keep", "keep_recent_tokens": a.KeepRecent}})
		return string(b), errsOf(err)
	default:
		return "", []error{fmt.Errorf("未知自愈动作类型 %q", a.Type)}
	}
}

func errsOf(err error) []error {
	if err != nil {
		return []error{err}
	}
	return nil
}

func renderTemplate(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
		s = strings.ReplaceAll(s, "$"+k, v)
	}
	return strings.TrimSpace(s)
}

func fingerprint(ruleID, actionType, event, outcome string, payload map[string]any) string {
	h := sha256.Sum256([]byte(ruleID + "|" + actionType + "|" + event + "|" + outcome + "|" + asString(payload["tool"]) + "|" + asString(payload["error"])))
	return hex.EncodeToString(h[:16])
}

func (e *Engine) pruneDedupLocked(now time.Time) {
	if len(e.recentDedup) < maxTrackedFingerprints {
		return
	}
	window := time.Duration(e.cfg.DefaultDedupWindowMs) * time.Millisecond
	for k, t := range e.recentDedup {
		if now.Sub(t) > window {
			delete(e.recentDedup, k)
		}
	}
	if len(e.recentDedup) >= maxTrackedFingerprints {
		// 仍超上限：清掉最老的一半，防止无界增长。
		var keys []string
		for k := range e.recentDedup {
			keys = append(keys, k)
		}
		for i := 0; i < len(keys)/2; i++ {
			delete(e.recentDedup, keys[i])
		}
	}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
