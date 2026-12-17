package agent

import (
	"fmt"
	"sort"
	"strings"

	"mizar/internal/context"
	"mizar/internal/shell"
)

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
	return a.sysAdmit.frozen
}

// SystemUpdatePrompt 返回「系统提示更新」文本（无更新时为空）。
func (a *Agent) SystemUpdatePrompt() string {
	if a.sysAdmit == nil {
		return ""
	}
	return a.sysAdmit.update
}
