// Package policy 实现用户现场可自演化的 TS 策略层（ADR: docs/adr-ts-policy-kernel.md）。
//
// 设计立场（对齐 mizar 的 goja 自带运行时与单二进制前提）：
//   - Go 守不变量与执行，TS 出策略与建议；策略只返回结构化决策 JSON，
//     经 Go 侧 schema 校验后才生效，非法/超时/异常一律回退默认行为。
//   - 与插件体系分权：策略只用最小宿主子集（无 fs_write/shell_exec/http_*），
//     天然沙箱；用户拿到二进制即可改 ~/.mizar/policies/*.ts 自演化，无需发版。
//   - 默认关闭：无策略文件时零行为变化；热重载失败保留上一版本心。
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	"mizar/internal/agent"
	"mizar/internal/config"
	"mizar/internal/engine"
)

// 编译期钉住接口一致性：Manager 满足 agent.PolicyDecider。
var _ agent.PolicyDecider = (*Manager)(nil)

// Decision 三类决策点的结构化返回（Go 侧校验后消费）。
type Decision struct {
	// LLMRequest
	VolatileExtra    string `json:"volatile_extra,omitempty"`     // 追加到 volatile 层的文本
	MaxVolatileChars int    `json:"max_volatile_chars,omitempty"` // volatile 层字符预算建议（>0 生效）
	// CompactionBefore
	KeepRecentTokens int `json:"keep_recent_tokens,omitempty"` // 压缩保留 token 建议（有 clamp）
	// ToolCallDecision
	Decision string `json:"decision,omitempty"` // allow | deny | rewrite
	Reason   string `json:"reason,omitempty"`
	Tool     string `json:"tool,omitempty"` // rewrite
	Args     string `json:"args,omitempty"` // rewrite
	// PreDelegation
	DelegationHint      string `json:"delegation_hint,omitempty"`
	MaxSubagentSteps    int    `json:"max_subagent_steps,omitempty"`
	TimeoutSubagentSecs int    `json:"timeout_subagent_secs,omitempty"`
}

const (
	// 策略层上限：防单条策略把上下文/决策撑爆。
	maxVolatileExtraChars  = 2000
	maxKeepRecentTokens    = 200000
	minKeepRecentTokens    = 1000
	minSubagentSteps       = 1
	maxSubagentSteps       = 200
	minSubagentTimeoutSecs = 10
	maxSubagentTimeoutSecs = 3600
	policyCallTimeout      = 100 * time.Millisecond // 策略是每步低频决策，超时即回退默认行为
	policyFileExt          = ".ts"
)

// Policy 一个已编译的策略脚本（持 goja Runtime，非并发安全，由 Manager 串行调用）。
type Policy struct {
	Name    string
	File    string
	ModTime time.Time
	Size    int64
	Sum     string // 内容 sha256（热重载以内容为准，规避 mtime 粒度问题）
	Version string // 从 @version 标注提取（无则空）
	vm      *goja.Runtime
}

// Manager 管理内置默认策略 + 用户覆盖层。
type Manager struct {
	mu       sync.Mutex
	dir      string             // 用户策略目录（~/.mizar/policies）
	policies map[string]*Policy // name -> 当前生效版本
}

// New 创建策略管理器。dir 为空时用 ~/.mizar/policies。
// 构造时不强制执行加载（可按需 Reload），避免无策略目录时产生多余 IO。
func New(dir string) *Manager {
	if dir == "" {
		dir = filepath.Join(config.ConfigDir(), "policies")
	}
	return &Manager{dir: dir, policies: map[string]*Policy{}}
}

// Reload 扫描策略目录，按文件名增量编译；编译失败保留上一版，返回失败清单。
// 热重载语义：只替换内容/版本变化的文件，失败不破坏已生效策略。
func (m *Manager) Reload() (loaded []string, failed map[string]error) {
	failed = map[string]error{}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, failed
		}
		return nil, map[string]error{"dir": err}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), policyFileExt) {
			continue
		}
		name := strings.TrimSuffix(e.Name(), policyFileExt)
		seen[name] = true
		path := filepath.Join(m.dir, e.Name())
		info, err := e.Info()
		if err != nil {
			failed[name] = err
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			failed[name] = err
			continue
		}
		sum := sha256Hex(src)
		if cur, ok := m.policies[name]; ok && cur.Sum == sum && cur.File == path {
			continue // 内容未变，保持当前 Runtime
		}
		p, err := compilePolicy(name, path, info.ModTime(), src, sum)
		if err != nil {
			failed[name] = err
			continue
		}
		m.policies[name] = p
		loaded = append(loaded, name)
	}
	for name := range m.policies {
		if !seen[name] {
			delete(m.policies, name)
		}
	}
	sort.Strings(loaded)
	return loaded, failed
}

// PolicyInfo 策略的只读元信息（供 /policy 命令展示）。
type PolicyInfo struct {
	Name    string
	Version string
	Exports []string
}

func (i PolicyInfo) VersionLabel() string {
	if i.Version == "" {
		return "(无 @version)"
	}
	return "@version " + i.Version
}

// Info 返回某策略的元信息（含导出函数名）。
func (m *Manager) Info(name string) (PolicyInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.policies[name]
	if !ok {
		return PolicyInfo{}, false
	}
	var exports []string
	for _, fn := range []string{"policy_llm_request", "policy_compaction_before", "policy_tool_decision"} {
		if _, ok := goja.AssertFunction(p.vm.Get(fn)); ok {
			exports = append(exports, fn)
		}
	}
	return PolicyInfo{Name: p.Name, Version: p.Version, Exports: exports}, true
}

// Dir 返回策略目录路径。
func (m *Manager) Dir() string { return m.dir }

// Names 返回当前生效策略名（按名排序）。
func (m *Manager) Names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.policies))
	for name := range m.policies {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Has 判断某策略是否生效（用于决定是否触发对应决策点）。
func (m *Manager) Has(fnName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.policies {
		if _, ok := goja.AssertFunction(p.vm.Get(fnName)); ok {
			return true
		}
	}
	return false
}

// Decide 调用所有导出了 fnName 的策略，合并/校验返回决策 JSON。
// 无策略、无导出或异常时返回 (nil, false)——调用方直接走默认行为。
// 多个策略同名导出时按名排序，后一个可覆盖前一个字段（用户覆盖内置）。
func (m *Manager) Decide(fnName, ctxJSON string) (*agent.PolicyDecision, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.policies) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(m.policies))
	for name := range m.policies {
		names = append(names, name)
	}
	sort.Strings(names)
	var out agent.PolicyDecision
	hit := false
	for _, name := range names {
		p := m.policies[name]
		fn, ok := goja.AssertFunction(p.vm.Get(fnName))
		if !ok {
			continue
		}
		raw, err := callWithTimeout(p.vm, fn, ctxJSON)
		if err != nil {
			log.Printf("policy %s.%s: %v（已忽略，回退默认行为）", name, fnName, err)
			continue
		}
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "null" || raw == "undefined" {
			continue
		}
		var d Decision
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			log.Printf("policy %s.%s 返回非 JSON 决策: %v（已忽略）", name, fnName, err)
			continue
		}
		mergeDecision(&out, d)
		hit = true
	}
	if !hit {
		return nil, false
	}
	return &out, true
}

// mergeDecision 合并并按不变量 clamp 决策字段。
func mergeDecision(dst *agent.PolicyDecision, src Decision) {
	if src.VolatileExtra != "" {
		dst.VolatileExtra = truncateRunes(src.VolatileExtra, maxVolatileExtraChars)
	}
	if src.MaxVolatileChars > 0 {
		dst.MaxVolatileChars = src.MaxVolatileChars
	}
	if src.KeepRecentTokens > 0 {
		n := src.KeepRecentTokens
		if n < minKeepRecentTokens {
			n = minKeepRecentTokens
		}
		if n > maxKeepRecentTokens {
			n = maxKeepRecentTokens
		}
		dst.KeepRecentTokens = n
	}
	if src.DelegationHint != "" {
		dst.DelegationHint = truncateRunes(src.DelegationHint, maxVolatileExtraChars)
	}
	if src.MaxSubagentSteps >= minSubagentSteps && src.MaxSubagentSteps <= maxSubagentSteps {
		dst.MaxSubagentSteps = src.MaxSubagentSteps
	}
	if src.TimeoutSubagentSecs >= minSubagentTimeoutSecs && src.TimeoutSubagentSecs <= maxSubagentTimeoutSecs {
		dst.TimeoutSubagentSecs = src.TimeoutSubagentSecs
	}
	switch src.Decision {
	case "allow", "deny", "rewrite":
		dst.Decision = src.Decision
		dst.Reason = src.Reason
		dst.Tool = src.Tool
		dst.Args = src.Args
	}
}

// compilePolicy 编译一个 TS 策略文件，只注入最小宿主子集。
func compileCandidateJS(path string, src []byte) (string, error) {
	js, err := engine.CompileTS(path, string(src))
	if err != nil {
		return "", fmt.Errorf("编译失败: %w", err)
	}
	return js, nil
}

// newPolicyVM 构造只含最小宿主子集的隔离 goja VM（策略与影子评估共用）。
func newPolicyVM(name string) (*goja.Runtime, error) {
	vm := goja.New()
	// engine.CompileTS 输出 CommonJS（module.exports），需先注入与 engine 相同的 shim。
	if _, err := vm.RunString("var module = {exports:{}}; var exports = module.exports;"); err != nil {
		return nil, fmt.Errorf("cjs shim: %w", err)
	}
	// 最小宿主子集：只给纯函数与只读元信息，不给任何 I/O / 子进程 / 网络能力。
	_ = vm.Set("count_tokens", func(s string) int {
		// 与 internal/engine 同口径（CJK 按字符、其他按 4 字符/token）
		chars, cjk := 0, 0
		for _, r := range s {
			chars++
			if r >= 0x4E00 && r <= 0x9FFF {
				cjk++
			}
		}
		return cjk + (chars-cjk+3)/4
	})
	_ = vm.Set("time_unix", func() int64 { return time.Now().Unix() })
	_ = vm.Set("log", func(msg string) { log.Printf("policy %s: %s", name, msg) })
	// 持久化 KV（按策略名隔离命名空间）：让策略跨轮记住上次注入时间/基线等小状态。
	state := newPolicyStateWithKey("", name)
	_ = vm.Set("policy_state_get", func(key string) string {
		return state.Get(key)
	})
	_ = vm.Set("policy_state_set", func(key, value string) bool {
		return state.Set(key, value)
	})
	// 只读遥测指标（最近窗口），供策略基于真实缓存命中率/压缩失败率自演化。
	_ = vm.Set("metrics_query", func(limit int) string {
		tel := NewTelemetry("")
		evs, err := tel.Recent(limit)
		if err != nil {
			return `{"samples":0}`
		}
		s := ComputeSummary(evs)
		b, _ := json.Marshal(s)
		return string(b)
	})
	return vm, nil
}

func compilePolicy(name, path string, modTime time.Time, src []byte, sum string) (*Policy, error) {
	js, err := compileCandidateJS(path, src)
	if err != nil {
		return nil, err
	}
	vm, err := newPolicyVM(name)
	if err != nil {
		return nil, err
	}
	if _, err := vm.RunString(js); err != nil {
		return nil, fmt.Errorf("执行失败: %w", err)
	}
	return &Policy{
		Name: name, File: path, ModTime: modTime, Size: int64(len(src)), Sum: sum,
		Version: parseVersion(string(src)), vm: vm,
	}, nil
}

// callWithTimeout 用 goja 的中断机制确保策略不会死循环卡住主循环。
func callWithTimeout(vm *goja.Runtime, fn goja.Callable, ctxJSON string) (string, error) {
	done := make(chan struct{})
	var res goja.Value
	var callErr error
	go func() {
		defer func() {
			if r := recover(); r != nil {
				callErr = fmt.Errorf("panic: %v", r)
			}
			close(done)
		}()
		res, callErr = fn(goja.Undefined(), vm.ToValue(ctxJSON))
	}()
	// 策略调用由 Manager.mu 串行化，同一 vm 不会并发；但超时后必须中断正在跑的 vm，
	// 否则后台 goroutine 仍占用该 vm，后续调用会串台。
	timer := time.AfterFunc(policyCallTimeout, func() { vm.Interrupt("policy timeout") })
	defer timer.Stop()
	<-done
	if callErr != nil {
		return "", callErr
	}
	if res == nil || goja.IsUndefined(res) || goja.IsNull(res) {
		return "", nil
	}
	return res.String(), nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func jsonUnmarshalDecision(raw string, d *Decision) error {
	return json.Unmarshal([]byte(raw), d)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
