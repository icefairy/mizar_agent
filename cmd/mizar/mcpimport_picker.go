package main

// mcpimport_picker.go —— /mcp import 的 TUI 多选选择器。
//
// 交互沿用 /model 的 modelPicker 套路（接管聊天区 TextView 渲染，不引入 tview.Modal）：
//   ↑/↓ 或 k/j   移动光标
//   空格         勾选/取消当前项
//   a            全选 / 全不选
//   Enter        导入勾选项（dispatch "/mcp import <序号...> [--overwrite]"）
//   Esc 或 q     取消
//
// 已存在于 ~/.mizar/mcp.json 的候选默认不勾选；用户手动勾上即视为显式覆盖
// （确认时自动补 --overwrite）。

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"mizar/internal/config"
)

// ---------------------------------------------------------------------------
// 选择器状态机（纯逻辑，便于单测）
// ---------------------------------------------------------------------------

type mcpImportPicker struct {
	cands   []config.MCPCandidate
	checked []bool
	cursor  int
	top     int
	visible int
}

func newMCPImportPicker(cands []config.MCPCandidate, visible int) *mcpImportPicker {
	if visible <= 0 {
		visible = defaultPickerRows
	}
	p := &mcpImportPicker{
		cands:   cands,
		checked: make([]bool, len(cands)),
		visible: visible,
	}
	for i, c := range cands {
		p.checked[i] = !c.Exists // 已存在的同名项默认不勾，避免无意覆盖
	}
	p.clampTop()
	return p
}

// Move 移动光标（越界停在首/末项，不循环）。
func (p *mcpImportPicker) Move(delta int) {
	if len(p.cands) == 0 {
		return
	}
	p.cursor += delta
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor >= len(p.cands) {
		p.cursor = len(p.cands) - 1
	}
	p.clampTop()
}

// Toggle 勾选/取消当前项。
func (p *mcpImportPicker) Toggle() {
	if p.cursor < 0 || p.cursor >= len(p.checked) {
		return
	}
	p.checked[p.cursor] = !p.checked[p.cursor]
}

// ToggleAll 全选 / 全不选：只要还有未勾选的项就全选，否则全不选。
func (p *mcpImportPicker) ToggleAll() {
	allChecked := true
	for _, c := range p.checked {
		if !c {
			allChecked = false
			break
		}
	}
	for i := range p.checked {
		p.checked[i] = !allChecked
	}
}

// Selected 返回已勾选的候选下标（升序）；无勾选时返回 nil。
func (p *mcpImportPicker) Selected() []int {
	var out []int
	for i, c := range p.checked {
		if c {
			out = append(out, i)
		}
	}
	return out
}

// Lines 返回可见窗口 [lo, hi)。
func (p *mcpImportPicker) Lines() (int, int) {
	if len(p.cands) == 0 {
		return 0, 0
	}
	hi := p.top + p.visible
	if hi > len(p.cands) {
		hi = len(p.cands)
	}
	return p.top, hi
}

func (p *mcpImportPicker) clampTop() {
	n := len(p.cands)
	if n == 0 {
		p.top = 0
		return
	}
	if p.cursor < p.top {
		p.top = p.cursor
	}
	if p.cursor >= p.top+p.visible {
		p.top = p.cursor - p.visible + 1
	}
	if p.top < 0 {
		p.top = 0
	}
	if p.top > n-1 {
		p.top = n - 1
	}
}

// ---------------------------------------------------------------------------
// TUI 接线
// ---------------------------------------------------------------------------

// openMCPImportPicker 扫描常见客户端配置并进入多选选择器（在事件循环内调用）。
func (m *tuiModel) openMCPImportPicker() {
	cands := scanMCPCandidates()
	if len(cands) == 0 {
		m.addChatLine(chatLine{role: "cmd", content: mcpScanText(cands), ts: time.Now()})
		return
	}
	rows := defaultPickerRows
	if _, _, _, h := m.textView.GetInnerRect(); h > 6 {
		rows = h - 3
	}
	m.mcpImportPickerActive = newMCPImportPicker(cands, rows)
	m.inputField.SetText("", true)
	m.renderMCPImportPicker()
}

// handleMCPImportPickerKey 处理选择器打开时的按键（返回 handled=true 时事件已处理）。
// 与其他选择器一致，调用位置必须在 InputCapture 的所有 Enter/↑↓ 处理之前。
func (m *tuiModel) handleMCPImportPickerKey(event *tcell.EventKey) (bool, *tcell.EventKey) {
	if m.mcpImportPickerActive == nil {
		return false, event
	}
	p := m.mcpImportPickerActive
	switch {
	case event.Key() == tcell.KeyCtrlC:
		return false, event // 保留 Ctrl+C 退出能力
	case event.Key() == tcell.KeyUp:
		p.Move(-1)
	case event.Key() == tcell.KeyDown:
		p.Move(1)
	case event.Key() == tcell.KeyRune && event.Rune() == 'k':
		p.Move(-1)
	case event.Key() == tcell.KeyRune && event.Rune() == 'j':
		p.Move(1)
	case event.Key() == tcell.KeyRune && event.Rune() == ' ':
		p.Toggle()
	case event.Key() == tcell.KeyRune && event.Rune() == 'a':
		p.ToggleAll()
	case event.Key() == tcell.KeyEnter:
		m.confirmMCPImportPicker()
		return true, nil
	case event.Key() == tcell.KeyEsc,
		event.Key() == tcell.KeyRune && event.Rune() == 'q':
		m.closeMCPImportPicker()
		return true, nil
	default:
		return true, nil // 其余按键吞掉，避免落到输入框里打字
	}
	m.renderMCPImportPicker()
	return true, nil
}

// closeMCPImportPicker 退出选择器并恢复普通视图。
func (m *tuiModel) closeMCPImportPicker() {
	m.mcpImportPickerActive = nil
	m.renderAllDirect()
}

// confirmMCPImportPicker 确认勾选：异步执行 /mcp import <序号...> [--overwrite]。
// 走命令分发而不是直接调导入函数：参数解析/判重/写盘/重载只有命令这一份实现。
func (m *tuiModel) confirmMCPImportPicker() {
	p := m.mcpImportPickerActive
	if p == nil {
		return
	}
	picks := p.Selected()
	m.mcpImportPickerActive = nil
	m.inputField.SetText("", true)
	if len(picks) == 0 {
		m.addChatLine(chatLine{role: "err", content: "未勾选任何 MCP server（空格勾选、a 全选）", ts: time.Now()})
		m.renderAllDirect()
		return
	}
	nums := make([]string, 0, len(picks))
	needOverwrite := false
	for _, i := range picks {
		nums = append(nums, strconv.Itoa(i+1))
		if p.cands[i].Exists {
			needOverwrite = true // 用户显式勾了已存在项 = 同意覆盖
		}
	}
	arg := "/mcp import " + strings.Join(nums, ",")
	if needOverwrite {
		arg += " --overwrite"
	}
	cmds := m.agent.Commands
	if cmds == nil {
		m.addChatLine(chatLine{role: "err", content: "命令注册表不可用，无法导入 MCP", ts: time.Now()})
		m.renderAllDirect()
		return
	}
	m.addChatLine(chatLine{role: "system", content: "正在导入 MCP server…", ts: time.Now()})
	go func() {
		_, out, err := cmds.Dispatch(arg)
		m.app.QueueUpdateDraw(func() {
			if err != nil {
				m.addChatLine(chatLine{role: "err", content: err.Error(), ts: time.Now()})
			} else if out != "" {
				m.addChatLine(chatLine{role: "cmd", content: out, ts: time.Now()})
			}
		})
	}()
}

// renderMCPImportPicker 把多选清单渲染进聊天区。
func (m *tuiModel) renderMCPImportPicker() {
	p := m.mcpImportPickerActive
	if p == nil {
		return
	}
	var sb strings.Builder
	sb.WriteString(sgrColor("yellow", "〔MCP 导入〕↑↓/j·k 移动 · 空格 勾选 · a 全选/全不选 · Enter 导入 · Esc/q 取消") + "[-:-:-:-]\n\n")
	lo, hi := p.Lines()
	if lo > 0 {
		sb.WriteString(sgrColor("gray", fmt.Sprintf("  ↑ 还有 %d 个\n", lo)))
	}
	for i := lo; i < hi; i++ {
		c := p.cands[i]
		box := "[ ]"
		if p.checked[i] {
			box = "[x]"
		}
		line := fmt.Sprintf("%d. %s %-16s %s  ← %s",
			i+1, box, truncRunes(c.Conf.Name, 16), truncRunes(mcpCandidateAddr(c.Conf), 48),
			strings.Join(shortenMCPPaths(c.Sources), ", "))
		if c.Exists {
			line += "  [已存在]"
		}
		if i == p.cursor {
			sb.WriteString("[black:white]▸ " + tview.Escape(line) + " [-:-:-:-]\n")
		} else {
			sb.WriteString("  " + tview.Escape(line) + "\n")
		}
	}
	if hi < len(p.cands) {
		sb.WriteString(sgrColor("gray", fmt.Sprintf("  ↓ 还有 %d 个\n", len(p.cands)-hi)))
	}
	m.textView.SetText(sb.String()).SetDynamicColors(true)
	if offset := p.cursor - (hi-lo)/2; offset > 0 {
		m.textView.ScrollTo(offset, 0)
	} else {
		m.textView.ScrollTo(0, 0)
	}
	note := sgrColor("yellow", "〔MCP 导入〕空格 勾选 · a 全选 · Enter 导入 · Esc 取消")
	m.statusBar.SetText(note)
	m.syncStatusBarHeight(note)
}
