package main

// handoff.go — /handoff 斜杠命令的实现（固化进程序，非插件）。
//
// 用法:
//   /handoff [备注/下一步]
// 效果: 在当前工作目录生成 handoff.md，供新会话无缝续接。
//
// 内容分两层（此前只有第一层，导致「连当前正在做的任务都没写入」）：
//  1. 一手环境证据：git 分支/状态/提交记录
//  2. **会话上下文**：当前任务、最近对话、已执行的工具调用与结果、todo 清单、
//     会话目标、后续步骤备注
//
// 第二层才是交接文档真正有用的部分——没有它，新会话只知道「代码处于什么状态」，
// 不知道「刚才在干什么、试过什么、下一步该做什么」。

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"mizar/internal/agent"
	"mizar/internal/builtins"
)

// handoffHistoryLimit 纳入交接文档的最近消息条数（太长反而淹没重点）。
const handoffHistoryLimit = 40

// handoffMsgCap 单条消息在文档中的最大字符数（工具输出可能极长）。
const handoffMsgCap = 600

// handoffRejectedLimit 「已否决的路径」最多列几条（太多说明这条会话本身有问题）。
const handoffRejectedLimit = 15

// gitOut 跑一条 git 只读命令，失败返回空串（非 git 目录不致命）。
// 参数分开传不经 shell，避免注入。
func gitOut(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// writeHandoff 生成 handoff.md，返回用户提示文本。
// a 用于读取会话上下文（当前任务、历史、目标）；可为 nil（降级为仅环境证据）。
func writeHandoff(wd, note string, a *agent.Agent) string {
	now := time.Now()
	ts := now.Format("2006-01-02 15:04:05")

	var sb strings.Builder
	sb.WriteString("# Handoff\n\n")
	fmt.Fprintf(&sb, "- 时间: %s\n", ts)

	// ---------- 1. 会话上下文（最重要，放最前） ----------
	if a != nil {
		writeSessionContext(&sb, a)
	}

	// ---------- 2. 环境证据 ----------
	branch := gitOut(wd, "rev-parse", "--abbrev-ref", "HEAD")
	gitOk := branch != ""
	status := gitOut(wd, "status", "--short")
	log := gitOut(wd, "log", "--oneline", "-10")

	sb.WriteString("## 环境\n\n")
	if gitOk {
		fmt.Fprintf(&sb, "- 分支: `%s`\n", branch)
	} else {
		sb.WriteString("- 分支: (非 git 目录)\n")
	}
	fmt.Fprintf(&sb, "- 工作目录: `%s`\n\n", wd)
	if gitOk {
		sb.WriteString("### 工作区状态 (git status --short)\n\n")
		if status == "" {
			sb.WriteString("(干净)\n")
		} else {
			sb.WriteString("```\n" + status + "\n```\n")
		}
		sb.WriteString("\n### 最近提交 (git log -10)\n\n")
		if log == "" {
			sb.WriteString("(无)\n")
		} else {
			sb.WriteString("```\n" + log + "\n```\n")
		}
		sb.WriteString("\n")
	}

	// ---------- 3. 用户备注 ----------
	if note = strings.TrimSpace(note); note != "" {
		sb.WriteString("## 备注 / 下一步\n\n")
		sb.WriteString(note)
		sb.WriteString("\n\n")
	}

	// ---------- 4. 续接方式 ----------
	sb.WriteString("## 续接方式\n\n")
	sb.WriteString("新会话首条消息: @handoff.md 继续\n")

	path := wd + "/handoff.md"
	md := sb.String()
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		return "handoff.md 写入失败: " + err.Error()
	}
	suffix := ""
	if note != "" {
		suffix = "，含备注"
	}
	return fmt.Sprintf("已生成 handoff.md (%d 字符)%s。新会话: mizar 启动后首条消息输入 `@handoff.md 继续`",
		len([]rune(md)), suffix)
}

// writeSessionContext 写会话上下文：当前任务、目标、todo、最近对话、工具轨迹。
func writeSessionContext(sb *strings.Builder, a *agent.Agent) {
	sb.WriteString("## 会话上下文\n\n")

	// 当前/最近任务：这是交接文档最关键的一行
	if task := strings.TrimSpace(a.CurrentTask()); task != "" {
		sb.WriteString("### 当前任务\n\n")
		sb.WriteString("> " + oneLine(task, handoffMsgCap) + "\n\n")
	}

	// 会话目标（若有）
	if gs := a.GoalService; gs != nil {
		if g := gs.Get(); g != nil {
			fmt.Fprintf(sb, "### 会话目标\n\n- 目标: %s\n- 状态: %s\n- 轮次: %d\n\n",
				g.Objective, g.Phase, g.RoundsStarted)
		}
	}

	// todo 清单（pi 式）
	if todos := builtins.PiTodoList(); len(todos) > 0 {
		sb.WriteString("### 待办清单\n\n")
		for _, t := range todos {
			mark := "[ ]"
			if t.Done {
				mark = "[x]"
			}
			fmt.Fprintf(sb, "- %s #%d %s\n", mark, t.ID, t.Text)
		}
		sb.WriteString("\n")
	}

	// 已否决的路径（文章《边界比能力更早决定 Agent 的成败》：不写「否决了什么」，
	// 接手方会把已经否决过的方案再试一遍——这是多 Agent 间最大的浪费来源）。
	writeRejected(sb, a)

	// 最近对话 + 工具轨迹
	hist := a.Initial
	if len(hist) == 0 {
		sb.WriteString("### 最近对话\n\n(无历史)\n\n")
		return
	}
	if len(hist) > handoffHistoryLimit {
		hist = hist[len(hist)-handoffHistoryLimit:]
	}
	sb.WriteString("### 最近对话与工具轨迹\n\n")
	sb.WriteString("（按时间顺序，含工具调用与结果）\n\n")
	for _, m := range hist {
		switch m.Kind {
		case agent.KindToolCall:
			fmt.Fprintf(sb, "- 🔧 **%s** `%s`\n", m.ToolName, oneLine(m.ToolArgs, 200))
		case agent.KindToolResult:
			fmt.Fprintf(sb, "  - ↳ %s\n", oneLine(toolResultSummary(m.Content), handoffMsgCap))
		case agent.KindSummary:
			fmt.Fprintf(sb, "- 📝 (压缩摘要) %s\n", oneLine(m.Content, handoffMsgCap))
		default:
			who := "👤 用户"
			if m.Role == agent.RoleAssistant {
				who = "🤖 助手"
			}
			fmt.Fprintf(sb, "- %s: %s\n", who, oneLine(m.Content, handoffMsgCap))
		}
	}
	sb.WriteString("\n")
}

// writeRejected 写「已否决的路径」段：把本会话被权限门禁拒绝、被用户拒绝、
// 以及被循环守卫判定为空转的工具调用挑出来，供接手方直接避开。
//
// 为什么值得单独一段（而不是让接手方自己去翻「最近对话与工具轨迹」）：
// 轨迹是一条条平铺的消息，读者看不出哪一条是被否掉的路；而「被否决」这件事
// 事后翻日志才发现成本很高——复制粘贴回子 Agent 又能烧掉几万 token。
//
// 断言边界：这里只做**文本识别**（拒绝文案由 permission.go / guard.go 固定生成），
// 不做语义推断。识别不到就写「(无)」，不能编。
func writeRejected(sb *strings.Builder, a *agent.Agent) {
	if a == nil || len(a.Initial) == 0 {
		return
	}
	type rejected struct {
		tool   string
		args   string
		reason string
	}
	var items []rejected
	// pending 记录最近的工具调用，供后续的工具结果配对。
	pending := map[string]rejected{}
	var pendingOrder []string
	for _, m := range a.Initial {
		switch m.Kind {
		case agent.KindToolCall:
			pending[m.ToolCallID] = rejected{tool: m.ToolName, args: m.ToolArgs}
			pendingOrder = append(pendingOrder, m.ToolCallID)
		case agent.KindToolResult:
			reason := rejectedReason(m.Content)
			if reason == "" {
				continue
			}
			r := pending[m.ToolCallID]
			if r.tool == "" {
				// 结果没有配对的调用（压缩过历史/tool_call_id 丢失）：只留原因，不猜工具名
				r.tool = "(未知工具)"
			}
			r.reason = reason
			items = append(items, r)
		}
	}
	sb.WriteString("### 已否决的路径\n\n")
	if len(items) == 0 {
		sb.WriteString("(无：本会话没有被权限门禁/用户拒绝或被判定空转的调用)\n\n")
		return
	}
	sb.WriteString("（接手方请勿重复以下路径，除非有新证据）\n\n")
	if len(items) > handoffRejectedLimit {
		items = items[len(items)-handoffRejectedLimit:]
	}
	for _, it := range items {
		fmt.Fprintf(sb, "- ❌ **%s** `%s` — %s\n",
			it.tool, oneLine(it.args, 200), oneLine(it.reason, 200))
	}
	sb.WriteString("\n")
}

// rejectedReason 判断一条工具结果是否表示「这条路被否掉」，返回原因摘要（空串 = 不是）。
// 识别的三类固定文案：
//   - 权限门禁拒绝（permission.go buildDenyMsg / buildNoAskDenyMsg）
//   - 用户拒绝（permission.go buildUserDenyMsg）
//   - 重复调用守卫（guard.go gentleReminder / detailedReminder：空转，说明这条路没有进展）
func rejectedReason(content string) string {
	switch {
	case strings.Contains(content, "权限门禁拒绝"):
		return firstLineWith(content, "权限门禁拒绝")
	case strings.Contains(content, "用户拒绝了本次调用"):
		return firstLineWith(content, "用户拒绝了本次调用")
	case strings.Contains(content, "重复工具调用检测"),
		strings.Contains(content, "重复调用同一个工具"):
		return "循环守卫：同一工具+相同参数连续重复，判定为空转"
	}
	return ""
}

// firstLineWith 返回 content 里含 needle 的第一行（截断到 handoffMsgCap）。
func firstLineWith(content, needle string) string {
	for _, ln := range strings.Split(content, "\n") {
		if strings.Contains(ln, needle) {
			return oneLine(ln, handoffMsgCap)
		}
	}
	return oneLine(content, handoffMsgCap)
}

// toolResultSummary 从「工具结果: {...}」里取出便于阅读的摘要。
func toolResultSummary(content string) string {
	const prefix = "工具结果: "
	s := content
	if strings.HasPrefix(s, prefix) {
		s = s[len(prefix):]
	}
	if out, ok := extractToolOutput(s); ok {
		return out
	}
	return s
}

// oneLine 折叠换行并截断，避免单条消息毁掉文档结构。
func oneLine(s string, max int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " ⏎ ")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
