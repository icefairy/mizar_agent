package main

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// TestDupKeyEnabledFor 默认只在 Windows 开启，环境变量可强制开关。
func TestDupKeyEnabledFor(t *testing.T) {
	none := func(string) string { return "" }
	if !dupKeyEnabledFor("windows", none) {
		t.Fatal("windows 应默认开启重复按键抑制")
	}
	if dupKeyEnabledFor("linux", none) {
		t.Fatal("linux 不应默认开启")
	}
	on := func(string) string { return "1" }
	off := func(string) string { return "0" }
	if !dupKeyEnabledFor("linux", on) {
		t.Fatal("MIZAR_KEY_DEDUP=1 应强制开启")
	}
	if dupKeyEnabledFor("windows", off) {
		t.Fatal("MIZAR_KEY_DEDUP=0 应强制关闭")
	}
}

// TestDupKeyGuard：几毫秒内的同键同字符判为重复投递；正常连按（≥50ms）与不同字符放行。
func TestDupKeyGuard(t *testing.T) {
	m := &tuiModel{keyDedup: true}
	a := tcell.NewEventKey(tcell.KeyRune, 'a', tcell.ModNone)
	b := tcell.NewEventKey(tcell.KeyRune, 'b', tcell.ModNone)
	enter := tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone)
	t0 := time.Now()

	if m.dupKeyGuard(a, t0) {
		t.Fatal("第一个按键不应被吞")
	}
	if !m.dupKeyGuard(a, t0.Add(500*time.Microsecond)) {
		t.Fatal("同一按键 0.5ms 后重复到达应被吞")
	}
	if !m.dupKeyGuard(a, t0.Add(1*time.Millisecond)) {
		t.Fatal("三次重复投递也应被吞")
	}
	if m.dupKeyGuard(b, t0.Add(2*time.Millisecond)) {
		t.Fatal("不同字符不应被吞")
	}
	if m.dupKeyGuard(b, t0.Add(80*time.Millisecond)) {
		t.Fatal("人手连按（间隔 78ms）不应被吞")
	}
	// Enter 同样抑制（一次回车提交两次是最恶劣的形态）
	if m.dupKeyGuard(enter, t0.Add(200*time.Millisecond)) {
		t.Fatal("第一次 Enter 不应被吞")
	}
	if !m.dupKeyGuard(enter, t0.Add(200*time.Millisecond+300*time.Microsecond)) {
		t.Fatal("重复的 Enter 应被吞")
	}
	// 带修饰键的按键不参与去重（快捷键不能丢）
	alt := tcell.NewEventKey(tcell.KeyRune, 'k', tcell.ModAlt)
	if m.dupKeyGuard(alt, t0.Add(400*time.Millisecond)) {
		t.Fatal("Alt+字符 不应被吞")
	}
	if m.dupKeyGuard(alt, t0.Add(400*time.Millisecond+100*time.Microsecond)) {
		t.Fatal("Alt+字符 重复到达也不归本机制管")
	}
	// 关掉开关后一律放行
	m2 := &tuiModel{}
	if m2.dupKeyGuard(a, t0) || m2.dupKeyGuard(a, t0.Add(time.Microsecond)) {
		t.Fatal("keyDedup=false 时不应吞任何按键")
	}
}

// TestInsertedRuneOffset：由前后文本推算插入位置；有歧义时返回 false。
func TestInsertedRuneOffset(t *testing.T) {
	cases := []struct {
		name    string
		before  string
		after   string
		r       rune
		wantOff int
		wantOK  bool
	}{
		{"中间插入 CJK", "abcd", "ab中cd", '中', 2, true},
		{"末尾插入 CJK", "abcd", "abcd中", '中', 4, true},
		{"开头插入", "abcd", "中abcd", '中', 0, true},
		{"ASCII 中间插入", "abcd", "abXcd", 'X', 2, true},
		{"未插入（长度不变）", "abcd", "abcd", 'X', 0, false},
		{"重复字串有歧义", "aaaa", "aaaaa", 'a', 0, false},
		{"插入了别的内容", "abcd", "abXYcd", '中', 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			off, ok := insertedRuneOffset(c.before, c.after, c.r)
			if ok != c.wantOK || (ok && off != c.wantOff) {
				t.Fatalf("got (%d,%v) want (%d,%v)", off, ok, c.wantOff, c.wantOK)
			}
		})
	}
}

// newCaretTestModel 造一个只有输入框的最小 TUI 模型（模拟屏幕已绘制过一次）。
func newCaretTestModel(t *testing.T) (*tuiModel, tcell.SimulationScreen) {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 5)
	ta := tview.NewTextArea().SetLabel("> ").SetWordWrap(true)
	ta.SetRect(0, 0, 40, 5)
	ta.Draw(scr) // 让 tview 记下 lastWidth/lastHeight
	m := &tuiModel{inputField: ta, caretFixDrawn: true}
	return m, scr
}

// TestRepairInputCaret：tview 把光标复位到文本末尾后，下一次按键前能拨回插入点。
//
// 复现的是「输入法在文本中间插入中文词，第一个字在原位、后续字全跑到末尾」：
// 修好后，插入词的第二字仍落在第一个字后面。
func TestRepairInputCaret(t *testing.T) {
	m, scr := newCaretTestModel(t)
	ta := m.inputField
	h := ta.InputHandler()
	send := func(k tcell.Key, r rune) {
		h(tcell.NewEventKey(k, r, tcell.ModNone), func(tview.Primitive) {})
		ta.Draw(scr)
	}
	ta.SetText("abcd", true)
	ta.Draw(scr)
	send(tcell.KeyLeft, 0)
	send(tcell.KeyLeft, 0) // 光标落在 b 与 c 之间

	m.snapshotBeforeKey('中')
	send(tcell.KeyRune, '中') // 第一个字：原位插入
	if got := ta.GetText(); got != "ab中cd" {
		t.Fatalf("第一个字未原位插入: %q", got)
	}
	// 模拟 tview 的故障状态：findCursor 走到底，光标被复位成「文本末尾」
	total := ta.GetTextLength()
	ta.Select(total, total)

	m.repairInputCaret()
	send(tcell.KeyRune, '文') // 第二个字应紧跟「中」之后
	if got := ta.GetText(); got != "ab中文cd" {
		t.Fatalf("第二个字跑到了末尾: got %q want %q", got, "ab中文cd")
	}
}

// TestRepairInputCaretNoop：光标本来就正确时纠偏是无害的空操作。
func TestRepairInputCaretNoop(t *testing.T) {
	m, scr := newCaretTestModel(t)
	ta := m.inputField
	h := ta.InputHandler()
	send := func(k tcell.Key, r rune) {
		h(tcell.NewEventKey(k, r, tcell.ModNone), func(tview.Primitive) {})
		ta.Draw(scr)
	}
	ta.SetText("abcd", true)
	ta.Draw(scr)
	send(tcell.KeyLeft, 0)
	send(tcell.KeyLeft, 0)
	m.snapshotBeforeKey('中')
	send(tcell.KeyRune, '中')
	m.repairInputCaret()
	send(tcell.KeyRune, '文')
	if got := ta.GetText(); got != "ab中文cd" {
		t.Fatalf("正常路径被纠偏打乱: %q", got)
	}
	m.repairInputCaret() // 没有快照时不该 panic
}

// TestInsertedTextOffset：多字符（输入法一次提交 / 粘贴突发落盘）同样能推算插入位置。
func TestInsertedTextOffset(t *testing.T) {
	if off, ok := insertedTextOffset("abcd", "ab中文cd", "中文"); !ok || off != 2 {
		t.Fatalf("中间插入多字: got (%d,%v) want (2,true)", off, ok)
	}
	if off, ok := insertedTextOffset("abcd", "abcd你好", "你好"); !ok || off != 4 {
		t.Fatalf("末尾插入多字: got (%d,%v) want (4,true)", off, ok)
	}
	if _, ok := insertedTextOffset("aaaa", "aaaaaa", "aa"); ok {
		t.Fatal("重复字串有歧义时应返回 false")
	}
	if _, ok := insertedTextOffset("abcd", "abXYcd", "中文"); ok {
		t.Fatal("插入内容不匹配时应返回 false")
	}
}
