package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"mizar/internal/plugins"
)

// ============================================================================
// P0-1：超时 / 步数耗尽保留部分产出（partial result）
// ----------------------------------------------------------------------------
// 背景（HMEM 实战教训）：子代理超时 != 失败，它已经做完的工作（已落盘文件、
// 已得出的结论）仍然有效。原实现把 Result 清空，主代理只能拿到一句「执行超时」，
// 被迫扫描磁盘猜缺口或整批重跑。现在把「最后一个有效 assistant 进展 + 已完成
// 工具调用」作为 partial result 保留在句柄里，随完成通知回灌。
// ============================================================================

// partialLLM 按脚本返回；耗尽后阻塞在 enter 信号（只有显式放开才结束）。
type partialLLM struct {
	mu      sync.Mutex
	script  []string
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (p *partialLLM) Chat(msgs []Message) (string, error) { return p.next() }
func (p *partialLLM) ChatWithTools(msgs []Message, tools []plugins.Tool) (string, error) {
	return p.next()
}

func (p *partialLLM) next() (string, error) {
	p.mu.Lock()
	i := p.calls
	p.calls++
	p.mu.Unlock()
	if i < len(p.script) {
		return p.script[i], nil
	}
	if p.entered != nil {
		select {
		case p.entered <- struct{}{}:
		default:
		}
	}
	if p.release != nil {
		<-p.release
	}
	return "", context.Canceled
}

func TestSubagent_TimeoutKeepsPartialResult(t *testing.T) {
	llm := &partialLLM{
		script: []string{
			`{"action":"tool","tool":"ping","args":"{\"n\":1}","reason":"已写完第1-3章，可用正文见 output/ch1.md"}`,
		},
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	sm := newTestManager(llm, nil)
	h, err := sm.Launch(SubagentLaunchRequest{Goal: "长篇批量写作", TimeoutSecs: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 等第二轮进入阻塞后过 1s 超时
	select {
	case <-llm.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("子代理未进入阻塞")
	}
	if st := waitState(sm, h.ID, 4*time.Second); st != SubagentCancelled {
		t.Fatalf("超时应为 CANCELLED，实际 %s", st)
	}
	close(llm.release) // 放行 goroutine，避免泄漏
	got, _ := sm.Get(h.ID)
	if !strings.Contains(got.Error, "执行超时") {
		t.Errorf("错误应说明执行超时: %q", got.Error)
	}
	if got.Result == "" {
		t.Fatal("超时后应保留部分产出，Result 不应为空")
	}
	if !strings.Contains(got.Result, "已写完第1-3章") {
		t.Errorf("应保留最后一个有效 assistant 进展: %q", got.Result)
	}
	if !strings.Contains(got.Result, "ping") {
		t.Errorf("应列出已完成的工具调用清单: %q", got.Result)
	}
	if !strings.Contains(got.Result, "部分产出") {
		t.Errorf("应标注这是部分产出: %q", got.Result)
	}
	if got.StepsUsed < 1 {
		t.Errorf("StepsUsed 应记录实际步数，实际 %d", got.StepsUsed)
	}
	if !got.Partial {
		t.Error("Partial 标记应为 true")
	}
}

// 步数耗尽（MaxSteps=1，第一轮只调工具）也应保留工具调用记录，而不是空 Result。
func TestSubagent_MaxStepsKeepsPartialResult(t *testing.T) {
	llm := &scriptedLLM{script: []string{
		`{"action":"tool","tool":"ping","args":"{\"step\":1}"}`,
		`{"action":"reply","text":"本不该执行"}`,
	}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "步数耗尽测试", MaxSteps: 1})
	if st := waitState(sm, h.ID, 3*time.Second); st != SubagentFailed {
		t.Fatalf("步数耗尽应为 FAILED，实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if !strings.Contains(got.Error, "max steps") && !strings.Contains(got.Error, "步") {
		t.Errorf("错误应说明步数耗尽: %q", got.Error)
	}
	if got.Result == "" || !strings.Contains(got.Result, "ping") {
		t.Errorf("应保留已完成的工具调用作为部分产出: %q", got.Result)
	}
	if !got.Partial {
		t.Error("步数耗尽也应标记 Partial")
	}
}

// 用户主动 Cancel 不应误标为「部分产出超时」——Cancel 语义仍是取消。
func TestSubagent_UserCancelDoesNotFabricatePartialResult(t *testing.T) {
	bl := &blockingLLM{entered: make(chan struct{})}
	sm := newTestManager(bl, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "用户取消", TimeoutSecs: 60})
	select {
	case <-bl.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("未进入阻塞")
	}
	if err := sm.Cancel(h.ID); err != nil {
		t.Fatal(err)
	}
	if st := waitState(sm, h.ID, 2*time.Second); st != SubagentCancelled {
		t.Fatalf("应为 CANCELLED，实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if got.Error != "subagent: cancelled by user" {
		t.Errorf("取消原因应精确: %q", got.Error)
	}
	if got.Result != "" {
		t.Errorf("用户取消不应伪造部分产出: %q", got.Result)
	}
	if got.Partial {
		t.Error("用户取消不应标记 Partial")
	}
}

// 完成通知里要带上部分产出的线索（方便主代理直接汇总，不必先 get_subagent）。
func TestSubagent_NotifyIncludesPartialResult(t *testing.T) {
	llm := &partialLLM{
		script: []string{
			`{"action":"tool","tool":"ping","args":"{\"n\":1}","reason":"阶段性结论：找到关键文件 subagent.go:415"}`,
		},
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	notes := &safeNotes{}
	sm := newTestManager(llm, notes)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "阶段结论", TimeoutSecs: 1})
	select {
	case <-llm.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("未进入阻塞")
	}
	waitState(sm, h.ID, 4*time.Second)
	close(llm.release)
	lines := notes.snapshot()
	if len(lines) == 0 {
		t.Fatal("应有一条完成通知")
	}
	if !strings.Contains(lines[0], "部分产出") || !strings.Contains(lines[0], "阶段性结论") {
		t.Errorf("通知应包含部分产出线索: %q", lines[0])
	}
}
