package main

import (
	"strings"
	"testing"

	"github.com/rivo/tview"

	"mizar/internal/agent"
)

// 构造一个未跑 Run 的 tuiModel（只需 flex/textView/queueView/inputField/statusBar/app）
func newTUIForQueueTest() *tuiModel {
	a := &agent.Agent{}
	m := &tuiModel{
		agent:     a,
		lines:     []chatLine{{role: "system", content: banner()}},
		userColor: "white",
		aiColor:   "green",
	}
	m.textView = tview.NewTextView().SetDynamicColors(true).SetScrollable(true).SetWordWrap(true)
	m.queueView = tview.NewTextView().SetDynamicColors(true)
	m.autoComplete = tview.NewTextView().SetDynamicColors(true)
	m.inputField = tview.NewTextArea()
	m.statusBar = tview.NewTextView().SetDynamicColors(true)
	m.app = tview.NewApplication()
	m.flex = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(m.textView, 0, 1, true).
		AddItem(m.queueView, 0, 0, false).
		AddItem(m.autoComplete, 1, 0, false).
		AddItem(m.inputField, 5, 0, false).
		AddItem(m.statusBar, 1, 0, false)
	return m
}

// TestQueueRenderVisible 排队后 queueView 应有可见高度且文本含标题。
// 回归：旧代码 AddItem(queueView, 0, 0) 恒为 0 高度，排队消息永远不可见。
func TestQueueRenderVisible(t *testing.T) {
	m := newTUIForQueueTest()
	m.queue = []string{"任务一", "任务二"}
	m.renderQueue()
	if !m.queueVisible {
		t.Fatal("queue should be visible after renderQueue")
	}
	// queueView 应仍注册在 flex 中（ResizeItem 只改尺寸不增删项）
	if m.flex.GetItemCount() != 5 {
		t.Fatalf("flex item count = %d, want 5", m.flex.GetItemCount())
	}
	txt := m.queueView.GetText(true)
	if !strings.Contains(txt, "排队") || !strings.Contains(txt, "任务一") {
		t.Fatalf("queueView text missing header/item: %q", txt)
	}
}

// TestQueueRenderEmpty 队列空时：queueView 收回 0 高度隐藏。
func TestQueueRenderEmpty(t *testing.T) {
	m := newTUIForQueueTest()
	m.queue = nil
	m.renderQueue()
	if m.queueVisible {
		t.Fatal("queue should be hidden when empty")
	}
}

// TestQueueRenderThenClear 先排队后清空：状态正确切换（可见→隐藏）。
func TestQueueRenderThenClear(t *testing.T) {
	m := newTUIForQueueTest()
	m.queue = []string{"任务一"}
	m.renderQueue()
	if !m.queueVisible {
		t.Fatal("queue should be visible")
	}
	m.queue = nil
	m.renderQueue()
	if m.queueVisible {
		t.Fatal("queue should be hidden after clear")
	}
}

// TestStopDropsQueue /stop 应清空排队消息并停止（无任务时给出提示而非静默）。
// 回归：停止后排队消息又被 setLoadingAsync 自动补发，等于「停不下来」。
func TestStopDropsQueue(t *testing.T) {
	m := newTUIForQueueTest()
	m.queue = []string{"被丢弃的任务"}
	m.stopCurrentTask() // 未在运行 → 只提示，不应崩
	if len(m.queue) != 1 {
		t.Fatalf("/stop 在无运行任务时不应清空队列, got %v", m.queue)
	}
}

// TestStopClearsSteerAndQueue 运行中 /stop：清 steer + 清 queue + 置取消态。
func TestStopClearsSteerAndQueue(t *testing.T) {
	m := newTUIForQueueTest()
	m.loading = true
	m.queue = []string{"排队1", "排队2"}
	m.agent.Steer("残留纠正")
	m.stopCurrentTask()
	if m.agent.PendingSteer() {
		t.Fatal("/stop 后应清空待注入的 steer")
	}
	if len(m.queue) != 0 {
		t.Fatalf("/stop 后应清空排队消息, got %v", m.queue)
	}
	if m.loading {
		t.Fatal("/stop 后 loading 应为 false")
	}
	if !m.canceling.Load() {
		t.Fatal("/stop 后应置 canceling（阻止新任务抢跑）")
	}
}

// TestParseQueueCommand /queue 命令行的识别与正文提取。
func TestParseQueueCommand(t *testing.T) {
	cases := []struct {
		in    string
		text  string
		isCmd bool
	}{
		{"/queue 看看日志", "看看日志", true},
		{"/queue", "", true},
		{"/queue   多个  空格 ", "多个  空格", true},
		{"/queue\t制表符", "制表符", true},
		{"/queued 不是命令", "", false},
		{"/data/codes/x 看看", "", false},
		{"普通消息", "", false},
	}
	for _, c := range cases {
		text, isCmd := parseQueueCommand(c.in)
		if text != c.text || isCmd != c.isCmd {
			t.Fatalf("parseQueueCommand(%q) = (%q,%v), want (%q,%v)", c.in, text, isCmd, c.text, c.isCmd)
		}
	}
}

// TestQueueCommandQueuesWhileLoading 运行中 /queue：入队而不是 steer（插嘴）。
// 这是本功能的核心差异：直接发消息 → agent.Steer；/queue 消息 → m.queue。
func TestQueueCommandQueuesWhileLoading(t *testing.T) {
	m := newTUIForQueueTest()
	m.loading = true
	m.submitInput("/queue 等这轮跑完再看这个")
	if len(m.queue) != 1 || m.queue[0] != "等这轮跑完再看这个" {
		t.Fatalf("运行中 /queue 应入队, got %v", m.queue)
	}
	if m.agent.PendingSteer() {
		t.Fatal("/queue 不应 steer 进当前循环（那是插嘴行为）")
	}
	if !m.loading {
		t.Fatal("排队不应改变任务的运行状态")
	}
}

// TestQueueCommandQueuesWhileCanceling 取消中 /queue：同样入队（steer 已无意义）。
func TestQueueCommandQueuesWhileCanceling(t *testing.T) {
	m := newTUIForQueueTest()
	m.canceling.Store(true)
	m.submitInput("/queue 取消后再说")
	if len(m.queue) != 1 || m.queue[0] != "取消后再说" {
		t.Fatalf("取消中 /queue 应入队, got %v", m.queue)
	}
	if m.agent.PendingSteer() {
		t.Fatal("/queue 不应 steer")
	}
}

// TestQueuePopFIFO 队列按输入顺序发送（先排的先发）。
func TestQueuePopFIFO(t *testing.T) {
	m := newTUIForQueueTest()
	m.queue = []string{"第一条", "第二条"}
	if got := m.popQueue(); got != "第一条" {
		t.Fatalf("popQueue 应取队首, got %q", got)
	}
	if got := m.popQueue(); got != "第二条" {
		t.Fatalf("popQueue 第二次应取第二条, got %q", got)
	}
	if got := m.popQueue(); got != "" {
		t.Fatalf("队列空时应返回空串, got %q", got)
	}
}

// TestQueueCommandNoArgs 无参数的 /queue：空队列给用法，有队列列出内容。
func TestQueueCommandNoArgs(t *testing.T) {
	m := newTUIForQueueTest()
	m.handleQueueCommand("")
	last := m.lines[len(m.lines)-1]
	if !strings.Contains(last.content, "用法") {
		t.Fatalf("空队列时应给用法提示, got %q", last.content)
	}

	m.queue = []string{"A", "B"}
	m.handleQueueCommand("")
	last = m.lines[len(m.lines)-1]
	if !strings.Contains(last.content, "排队 2 条") || !strings.Contains(last.content, "B") {
		t.Fatalf("有队列时应列出内容, got %q", last.content)
	}
}
