package agent

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"mizar/internal/context"
	"mizar/internal/diag"
	"mizar/internal/shell"
)

// 缓存亲和硬约束（对齐 openclaude src/query.ts:1120：system prompt 里任何每轮变化
// 都会作废其后整条前缀缓存）：
//   - 时间、会话 ID、步数等易变值一律不进 system；动态内容只追加在 turn 之后的 volatile 层；
//   - 本节用「准入时快照 + 每轮守卫」把这条纪律变成可执行的不变量，违规不静默放行：
//     测试环境（MIZAR_CACHE_AFFINITY_STRICT=1）直接 panic，生产环境记录诊断日志，
//     并把违规原因喂给缓存未命中归因（RecentPerturbation）。
const (
	cacheAffinityStrictEnv = "MIZAR_CACHE_AFFINITY_STRICT"
	cacheAffinityMaxEvents = 8
	volatileBudgetDefault  = 24000 // volatile 单条 user 消息字符上限（~6K token）
)

// volatileBudgetEnv 是 volatile 预算的独立环境变量。
const volatileBudgetEnv = "MIZAR_VOLATILE_MAX_CHARS"

// VolatileBudget 返回本次会话 volatile 层的字符上限（可由 MIZAR_VOLATILE_MAX_CHARS 覆盖）。
func VolatileBudget() int {
	if n := parseIntEnv(volatileBudgetEnv); n > 0 {
		return n
	}
	return volatileBudgetDefault
}

func parseIntEnv(key string) int {
	s := strings.TrimSpace(os.Getenv(key))
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
		if n > 1<<20 {
			return 0
		}
	}
	return n
}

// CacheAffinityViolation 是一次缓存亲和违规记录。
type CacheAffinityViolation struct {
	Reason string
	At     time.Time
}

// cacheAffinityGuard 守卫 system 前缀与 volatile 层的不变量。
type cacheAffinityGuard struct {
	frozenHash string // 准入时 system 的 FNV-1a 指纹（避免持有全文副本）
	checked    int
	violations []CacheAffinityViolation
}

// affinityHash 计算字符串指纹（FNV-1a 64 位，无外部依赖）。
func affinityHash(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

// freezeSystem 在首次准入 system 时钉住指纹。
func (g *cacheAffinityGuard) freezeSystem(s string) {
	g.frozenHash = fmt.Sprintf("%016x", affinityHash(s))
}

// checkSystem 在每次 Run 组装 messages[0] 时校验：system 必须与准入时逐字节一致。
func (g *cacheAffinityGuard) checkSystem(s string) {
	if g == nil || g.frozenHash == "" {
		return
	}
	if fmt.Sprintf("%016x", affinityHash(s)) == g.frozenHash {
		return
	}
	g.violate("system 前缀在会话内发生变化（会作废其后全部历史缓存）")
}

// checkVolatile 在 volatile 拼装完成后校验：只追加动态内容、且总长受预算约束。
func (g *cacheAffinityGuard) checkVolatile(s string, budget int) string {
	if g == nil || strings.TrimSpace(s) == "" {
		return s
	}
	if budget <= 0 {
		budget = volatileBudgetDefault
	}
	if len([]rune(s)) > budget {
		s = string([]rune(s)[:budget])
		g.violate(fmt.Sprintf("volatile 超出字符预算 %d（已截断；请收敛动态注入）", budget))
	}
	// 易变值守卫：秒级时间戳 / 当前步数 / 会话 ID 若出现在 volatile，
	// 会让每轮缓存必然失效（对齐 openclaude「system/volatile 中不放每轮变化」）。
	if strings.Contains(s, "当前实时时间") || strings.Contains(s, "当前时间：") {
		g.violate("volatile 中出现秒级实时时间（应交给上游网关注入或按间隔刷新）")
	}
	return s
}

func (g *cacheAffinityGuard) violate(reason string) {
	g.checked++
	if len(g.violations) >= cacheAffinityMaxEvents {
		g.violations = g.violations[1:]
	}
	g.violations = append(g.violations, CacheAffinityViolation{Reason: reason, At: time.Now()})
	diag.Logf("cache", "缓存亲和违规: %s", reason)
	if strings.EqualFold(strings.TrimSpace(os.Getenv(cacheAffinityStrictEnv)), "1") {
		panic("cache affinity violation: " + reason)
	}
}

// Violations 返回最近的缓存亲和违规（诊断/测试用）。
func (g *cacheAffinityGuard) Violations() []CacheAffinityViolation {
	if g == nil {
		return nil
	}
	return append([]CacheAffinityViolation(nil), g.violations...)
}

// systemSection 是 system 提示里的一个命名段（按顺序拼起来就是 messages[0]）。
//
// 「准入（admission）」把 system 的各段分开记账，为的是：system 位于 messages[0]，
// 它变一个字节，其后全部历史 + 本轮 turn 的前缀缓存都要作废。所以首次组装的
// system 在会话内**冻结**；之后若某段变化（典型：改了 AGENTS.md / SOUL.md 后
// /reload），不再重写 messages[0]，而是只把**变化的那几段**作为「系统提示更新」
// 追加到 volatile（turn 之后的 user 消息）。这是 dsh 的 system-prompt admission
// 的 mizar 版（对齐「不要重写 node 0，否则作废 provider 前缀」）。
type systemSection struct {
	name string
	text string
}

// systemSections 按用户可见顺序组装 system 提示的各段。
// 分段只影响记账粒度，拼接结果与原 SystemPrompt 的文本逐字节一致。
func (a *Agent) systemSections() []systemSection {
	secs := make([]systemSection, 0, 7)
	// === 1. Stable 层：跨会话不变的 identity + 基础指令 ===
	secs = append(secs, systemSection{name: "基础提示", text: stableBasePrompt})
	// === 2. Context 层：SOUL.md → 用户自定义指令 → 上下文文件 → 工作目录 → 命令行环境 ===
	if a.Soul != "" {
		secs = append(secs, systemSection{
			name: "身份声明（SOUL.md）",
			text: "\n## 身份声明（SOUL.md）\n" + a.Soul + "\n",
		})
	}
	if a.System != "" {
		secs = append(secs, systemSection{name: "用户自定义指令", text: a.System + "\n"})
	}
	// 上下文文件（AGENTS.md / .cursorrules / USER.md），经项目信任过滤（P-5）
	if ctx := context.LoadContextFilesAllowing(a.WorkDir, a.ContextAllow); ctx != "" {
		secs = append(secs, systemSection{name: "上下文文件（AGENTS.md 等）", text: ctx})
	}
	// 工作目录：仅作为相对路径的解析基准和「当前项目」的坐标提示，不是访问边界。
	// 内置文件工具（read/write/edit/ls/grep/find）可读写磁盘上任意绝对路径，
	// 不受此目录限制；明确写出来，避免模型误以为只能在这个目录里操作而拒绝读外部文件。
	if a.WorkDir != "" {
		secs = append(secs, systemSection{
			name: "当前工作目录",
			text: fmt.Sprintf("\n## 当前工作目录\n%s\n（仅作相对路径基准与项目坐标，不是访问边界；read/write/edit/ls/grep/find 可访问磁盘上任意绝对路径，包括但不限于此目录。）\n", a.WorkDir),
		})
	}
	// 命令行环境：bash 工具实际调用的 shell 随平台不同（Windows=PowerShell/cmd，
	// Unix=bash/sh/ash/mksh）。明确告知模型，避免在 Android 上写 bash 专有语法、
	// 或依赖本机缺失的用户态工具（awk 等）导致全挂。
	secs = append(secs, systemSection{
		name: "命令行环境",
		text: fmt.Sprintf("\n## 命令行环境\n%s；bash 工具的 command 会交给它执行，请按其语法书写命令。"+
			"文件读写/搜索优先用内置工具（read/write/edit/grep/find/ls），它们在任何平台行为一致，不依赖本机用户态。\n"+
			"（可用环境变量 MIZAR_SHELL 覆盖，例如指定 Git-Bash 路径。）\n", shell.Current().Hint()),
	})
	// 批量调用内置工具：一次 bash 循环顶几十轮工具调用（省 token 的关键手段）。
	secs = append(secs, systemSection{
		name: "批量调用内置工具",
		text: "\n## 批量调用内置工具（省 token）\n" +
			"内置工具能用命令行单独调用，可以写进 bash 循环里一次跑完，把 N 轮工具往返折叠成一轮：\n" +
			"  mizar -tool grep -tool-args '{\"pattern\":\"TODO\",\"path\":\".\"}'\n" +
			"  mizar -tool list                     # 列出有哪些工具可这样调\n" +
			"  mizar -tool find -tool-args '{\"pattern\":\"*.go\",\"path\":\"internal\"}' | tail -n +2\n" +
			"  for f in $(mizar -tool find -tool-args '{\"pattern\":\"*.go\"}' | tail -n +2); do mizar -tool grep -tool-args \"{\\\"pattern\\\":\\\"TODO\\\",\\\"path\\\":\\\"$f\\\"}\"; done\n" +
			"stdout 只有工具结果本身（可直接进管道），-tool-args 传 `-` 则从 stdin 读参数；相对路径用 -tool-cwd 指定基准。\n" +
			"何时用：同一类工具要反复调 5 次以上（批量检索/批量读文件/批量统计）时用它，别发 N 轮工具调用。\n",
	})
	// === 3. 回复格式：协议语义，不随工具/技能变化 ===
	secs = append(secs, systemSection{name: "回复格式", text: replyFormatSection})
	return secs
}

// systemAdmission 是 system 提示的「准入」状态。
type systemAdmission struct {
	frozen   string            // 首次准入的完整 system 文本（messages[0]，会话内冻结）
	sections map[string]string // 首次准入时各段文本（作 diff 基线）
	update   string            // 由「当前各段 vs 冻结基线」的差异生成的更新文本
}

// refresh 重新组装各段并与冻结基线比较，生成（或清空）更新文本。
func (sa *systemAdmission) refresh(secs []systemSection) {
	var upd strings.Builder
	seen := make(map[string]bool, len(secs))
	for _, s := range secs {
		seen[s.name] = true
		old, ok := sa.sections[s.name]
		if ok && old == s.text {
			continue
		}
		if ok {
			fmt.Fprintf(&upd, "\n### [%s]（已更新，取代之前同名段）\n%s\n", s.name, strings.TrimSpace(s.text))
		} else {
			fmt.Fprintf(&upd, "\n### [%s]（新增段）\n%s\n", s.name, strings.TrimSpace(s.text))
		}
	}
	// 冻结基线里有、当前已没有的段 → 告知模型作废
	var gone []string
	for name := range sa.sections {
		if !seen[name] {
			gone = append(gone, name)
		}
	}
	sort.Strings(gone)
	for _, name := range gone {
		fmt.Fprintf(&upd, "\n之前 system 提示里的「%s」段不再适用，请忽略其内容。\n", name)
	}
	if upd.Len() == 0 {
		sa.update = ""
		return
	}
	sa.update = "\n## 系统提示更新（下列内容变更自最初的 system 提示，请以此为准）\n" + upd.String()
}

// admitSystemPrompt 首次准入：把当前组装结果冻结为 messages[0] 的文本。
// 已准入时直接返回原值（不改写）。
func (a *Agent) admitSystemPrompt() string {
	if a.sysAdmit != nil && a.sysAdmit.frozen != "" {
		return a.sysAdmit.frozen
	}
	secs := a.systemSections()
	var sb strings.Builder
	base := make(map[string]string, len(secs))
	for _, s := range secs {
		sb.WriteString(s.text)
		base[s.name] = s.text
	}
	a.sysAdmit = &systemAdmission{frozen: sb.String(), sections: base}
	if a.affinity == nil {
		a.affinity = &cacheAffinityGuard{}
	}
	a.affinity.freezeSystem(a.sysAdmit.frozen)
	return a.sysAdmit.frozen
}

// affinityGuard 返回 Agent 的缓存亲和守卫（未初始化时懒创建，保证 nil-safe）。
func (a *Agent) affinityGuard() *cacheAffinityGuard {
	if a.affinity == nil {
		a.affinity = &cacheAffinityGuard{}
	}
	return a.affinity
}

// CacheAffinityViolations 返回最近的缓存亲和违规（诊断/测试用）。
func (a *Agent) CacheAffinityViolations() []CacheAffinityViolation {
	return a.affinityGuard().Violations()
}

// SystemUpdatePrompt 返回「系统提示更新」文本（无更新时为空）。
func (a *Agent) SystemUpdatePrompt() string {
	if a.sysAdmit == nil {
		return ""
	}
	return a.sysAdmit.update
}
