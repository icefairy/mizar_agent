package agent

import (
	"errors"
	"testing"

	"mizar/internal/engine"
	"mizar/internal/plugins"
)

// newOverflowTestAgent 建一个最小 Agent（带空插件管理器——New 里会去读 pm.Commands()）。
func newOverflowTestAgent(t *testing.T, llm LLM) *Agent {
	t.Helper()
	pm := plugins.NewManager(t.TempDir(), &engine.HostFuncs{})
	return New(llm, pm)
}

// spontaneous400LLM 模拟上游「假超限 400」：第一次请求报 prompt is too long，
// 一模一样的请求重试就成功（线上 13:05:09→13:05:35、14:31:18→14:31:43 就是这个形态，
// 两次 200 的 prompt_tokens 完全相同）。
type spontaneous400LLM struct {
	calls int
	first string
}

func (m *spontaneous400LLM) Chat(msgs []Message) (string, error) {
	m.calls++
	if m.calls == 1 {
		return "", errors.New(m.first)
	}
	return `{"action":"reply","text":"重试成功"}`, nil
}

func (m *spontaneous400LLM) ModelName() string { return "deepseek-flash" }

// 上游假报超限时，先原样重试一次就该成功——不要因为一次假 400 就去压缩历史
// （那会白丢上下文，还把模板里的假上限当真的学走）。
func TestOverflowStubRetriedWithoutTrimming(t *testing.T) {
	llm := &spontaneous400LLM{first: `llm status 400: {"error":{"message":"prompt is too long: 100001 tokens > 100000 maximum"}}`}
	a := newOverflowTestAgent(t, llm)
	a.MaxSteps = 3
	// 压缩器存在但不该被用到：一旦走压缩，摘要调用会消耗一次 LLM 调用
	summaryCalls := 0
	a.Compactor = DefaultCompactor(func(msgs []Message) (string, error) {
		summaryCalls++
		return "摘要", nil
	})
	a.Initial = []Message{
		{Role: RoleUser, Content: "历史问题"},
		{Role: RoleAssistant, Content: "历史回答"},
	}

	reply, err := a.Run("继续")
	if err != nil {
		t.Fatalf("假 400 应重试成功，实际: %v", err)
	}
	if reply != "重试成功" {
		t.Fatalf("答复不对: %q", reply)
	}
	if summaryCalls != 0 {
		t.Fatalf("假 400 不该触发压缩（白丢上下文），实际摘要 %d 次", summaryCalls)
	}
	if llm.calls != 2 {
		t.Fatalf("应恰好重试一次，实际调用 %d 次", llm.calls)
	}
	if len(a.Initial) != 2 {
		t.Fatalf("历史不该被改写: %d 条", len(a.Initial))
	}
	if a.HistoryTrimmed() {
		t.Fatal("没裁剪过，HistoryTrimmed 应为 false")
	}
}

// 真超限（N >> M）：重试一次仍失败后必须裁剪，并且裁剪成果写回 Initial +
// HistoryTrimmed()=true，让调用方把新历史落盘（否则下一轮又从原样历史重建请求）。
func TestRealOverflowTrimsHistoryAndReportsIt(t *testing.T) {
	a := newOverflowTestAgent(t, &spontaneous400LLM{first: "x"})
	a.MaxSteps = 2
	// 用一个永远报真超限的模型：任何请求都 400（N 远大于 M）
	overflow := errAlways{err: errors.New(`llm status 400: prompt is too long: 900000 tokens > 100000 maximum`)}
	a.LLM = overflow
	a.Compactor = DefaultCompactor(func(msgs []Message) (string, error) {
		return "【历史摘要】", nil
	})
	a.Compactor.TuneForWindow(200_000)

	a.Initial = nil
	for i := 0; i < 200; i++ {
		a.Initial = append(a.Initial, Message{Role: RoleUser, Content: "历史内容历史内容历史内容"})
		a.Initial = append(a.Initial, Message{Role: RoleAssistant, Content: "回答回答回答回答"})
	}
	before := len(a.Initial)

	_, err := a.Run("本轮问题")
	if err == nil {
		// 走到这里说明裁剪后那次请求「成功」了，但我们的模型永远报错，
		// 所以 err 必然非 nil；这条断言只是防御。
		t.Fatal("永远报错的模型不该成功")
	}
	if !a.HistoryTrimmed() {
		t.Fatal("真超限裁剪过历史，HistoryTrimmed 必须为 true（否则调用方不会落盘）")
	}
	if len(a.Initial) >= before {
		t.Fatalf("Initial 未被裁短: before=%d after=%d", before, len(a.Initial))
	}
}

type errAlways struct{ err error }

func (e errAlways) Chat([]Message) (string, error) { return "", e.err }
func (e errAlways) ModelName() string              { return "deepseek-flash" }

// 模板文案判定：N == M+1 是字面量假报；N >> M 才是真超限。
func TestIsSpuriousOverflow(t *testing.T) {
	cases := []struct {
		err  string
		want bool
	}{
		{`llm status 400: {"msg":"prompt is too long: 100001 tokens > 100000 maximum"}`, true},
		{`prompt is too long: 200001 tokens > 200000 maximum`, true},
		{`prompt is too long: 1778695 tokens > 1048576 maximum`, false},
		{`maximum context length is 128000 tokens. However, your messages resulted in 300000 tokens.`, false},
		{`network timeout`, false},
	}
	for _, c := range cases {
		if got := isSpuriousOverflow(errors.New(c.err)); got != c.want {
			t.Errorf("isSpuriousOverflow(%q) = %v, want %v", c.err, got, c.want)
		}
	}
	if isSpuriousOverflow(nil) {
		t.Error("nil 不该判定为假报")
	}
}
