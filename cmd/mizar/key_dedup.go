package main

// 两个 Windows/输入法相关的输入健壮性工具：
//
//  1. dupKeyGuard —— 「按一下出两个字符」的重复按键抑制。
//     部分 Windows 终端 / ConPTY 组合会把一次按键投递两遍：win32-input-mode
//     的 CSI _ 序列带重复计数（tcell 按 rpt 逐次 post 事件），或者同一按键
//     既以 win32 序列又以普通字符到达。tcell 层面无法区分，于是在这里做一层
//     极短时间窗（dupKeyWindow）的「同键同字符」去重：人手动连按两下的间隔
//     通常 ≥50ms，而重复投递是微秒~毫秒级，因此不会误杀正常输入。
//     默认只在 Windows 开启；MIZAR_KEY_DEDUP=1/0 可强制开关。
//     ⚠ 粘贴不受影响：bracketed paste 支持时粘贴文本走 EventPaste 通路，
//     根本不经过 InputCapture（Windows Terminal 支持）；万一用的老终端不支持
//     bracketed paste 又粘了「111」这种连号，用 MIZAR_KEY_DEDUP=0 关掉即可。
//
//  2. caretSnapshot / repairInputCaret —— 输入法多字提交时的光标纠偏。
//     tview 的 TextArea 在 findCursor 找不到光标位置时会走「文本末尾」分支
//     （cursor.pos = [3]int{1,0,-1}），表现为：在已有文本中间用输入法插入一个
//     中文词，只有第一个字落在原位，后面的字全跑到末尾。对策不改 tview：
//     每次可打印字符插入之前记下输入框文本，下一次按键到来时先比对当前文本，
//     用「唯一插入点」推算出插入位置，再用 Select（tview 的按字节偏移定位）
//     把光标拨回插入点之后。若推算出多个可能位置（重复字串等歧义情况）就
//     放手不管，交给 tview 自己的结果——绝不猜错位置。

import (
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
)

// dupKeyWindow 判为「同一次按键的重复投递」的时间窗。
//
// 取 3ms：重复投递是同一批输入里的相邻事件（微秒~亚毫秒级），而人手动连按
// 同一个键最快也要几十毫秒；留 3ms 足以覆盖调度抖动，又绝不误判手速。
const dupKeyWindow = 3 * time.Millisecond

// dupKeyEnabledFor 判断是否启用重复按键抑制（getenv 便于测试注入）。
func dupKeyEnabledFor(goos string, getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("MIZAR_KEY_DEDUP"))) {
	case "1", "true", "on", "yes":
		return true
	case "0", "false", "off", "no":
		return false
	}
	return goos == "windows"
}

// dupKeyEnabled 生产环境入口。
func dupKeyEnabled() bool {
	return dupKeyEnabledFor(runtime.GOOS, os.Getenv)
}

// dupKeyGuard 判断本次按键是否是上一次按键的重复投递。
// 返回 true 表示应丢弃该事件（调用方 return nil）。
//
// 只针对「无修饰键的普通字符 + Enter」这类必然会插入/提交内容的按键：
// 带 Ctrl/Alt/Meta 的快捷键本来就少按，且重复投递的典型形态是普通字符。
func (m *tuiModel) dupKeyGuard(event *tcell.EventKey, now time.Time) bool {
	if !m.keyDedup || event == nil {
		return false
	}
	key, r, mod := event.Key(), event.Rune(), event.Modifiers()
	// 只处理会写进输入框的按键（普通字符 / Enter）
	if key != tcell.KeyRune && key != tcell.KeyEnter {
		m.dedupLastAt = time.Time{}
		return false
	}
	if key == tcell.KeyRune && mod&(tcell.ModAlt|tcell.ModCtrl|tcell.ModMeta) != 0 {
		m.dedupLastAt = time.Time{}
		return false
	}
	prev := m.dedupLastAt
	same := !prev.IsZero() && m.dedupLastKey == key && m.dedupLastR == r &&
		(m.dedupLastMod&(tcell.ModAlt|tcell.ModCtrl|tcell.ModMeta) == 0)
	gap := now.Sub(prev)
	if same && gap >= 0 && gap < dupKeyWindow {
		// 重复投递：丢弃，但不刷新时间戳——三次以上的连续重复也能继续被吃掉
		return true
	}
	m.dedupLastKey, m.dedupLastR, m.dedupLastMod, m.dedupLastAt = key, r, mod, now
	return false
}

// caretSnapshot 记录一次插入前的输入框状态，用于事后判断插入落在哪儿。
// inserted 可以是单个字符（普通按键），也可以是一整段文本（粘贴突发落盘 /
// 输入法一次提交的多字词）。
type caretSnapshot struct {
	before   string
	inserted string
}

// snapshotBeforeKey 在把可打印字符交给 tview 之前记一份快照。
func (m *tuiModel) snapshotBeforeKey(r rune) {
	if m.inputField == nil {
		return
	}
	m.caretFix = &caretSnapshot{before: m.inputField.GetText(), inserted: string(r)}
}

// insertedTextOffset 由「插入前后的两段文本」和「插入的那段文本」推算插入位置。
//
// 返回 (byteOffset, true)：插入后这段文本占据 after[off:off+len(inserted)]。
// 若有多个位置都讲得通（文本里有重复字串，例如 "aaaa" 里插一个 'a'），
// 返回 false —— 宁可不纠偏，也不能猜错位置把光标挪到别处。
func insertedTextOffset(before, after, inserted string) (int, bool) {
	if inserted == "" || len(after) != len(before)+len(inserted) {
		return 0, false
	}
	hit := -1
	for off := 0; off+len(inserted) <= len(after); off++ {
		if after[off:off+len(inserted)] != inserted {
			continue
		}
		if after[:off]+after[off+len(inserted):] == before {
			if hit >= 0 {
				return 0, false // 有歧义
			}
			hit = off
		}
	}
	if hit < 0 {
		return 0, false
	}
	return hit, true
}

// insertedRuneOffset 是 insertedTextOffset 的单字符便捷版。
func insertedRuneOffset(before, after string, r rune) (int, bool) {
	return insertedTextOffset(before, after, string(r))
}

// repairInputCaret 把输入框光标拨回上一次插入点之后。
//
// 必须在事件循环线程调用（InputCapture 内）。只在输入框已经绘制过
// （lastWidth > 0）时动手——未绘制时 tview 的行缓存还是空的，Select 可能
// 在宽度为 0 的情况下反复展开行，卡死事件循环。
func (m *tuiModel) repairInputCaret() {
	fx := m.caretFix
	if fx == nil {
		return
	}
	m.caretFix = nil
	if !m.caretFixDrawn || m.inputField == nil {
		return
	}
	after := m.inputField.GetText()
	off, ok := insertedTextOffset(fx.before, after, fx.inserted)
	if !ok {
		return
	}
	pos := off + len(fx.inserted)
	if pos < 0 || pos > m.inputField.GetTextLength() {
		return
	}
	// Select(pos,pos) 就是把光标放到该字节偏移（tview 的 index 是字节偏移）。
	// 光标本来就在那儿时它是无害的空操作。
	m.inputField.Select(pos, pos)
}
