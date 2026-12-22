package agent

import (
	"strings"
	"testing"
	"time"

	"mizar/internal/plugins"
)

// A2 TDD：全量轨迹能定位「首个决定性错误步」并给 MAST 分类，证据含工具输入。
func TestDiagnoseSubagent_FirstBadStep(t *testing.T) {
	llm := &scriptedLLM{script: []string{
		`{"action":"tool","tool":"ping","args":"{\"ok\":1}"}`,
		`{"action":"tool","tool":"ping","args":"{\"bad\":1}"}`,
		`{"action":"reply","text":"收尾"}`,
	}}
	pm := plugins.NewManager("", nil)
	pm.RegisterBuiltin(plugins.Tool{
		Name: "ping", Description: "test",
		Run: func(args string) (string, error) {
			if strings.Contains(args, "bad") {
				return "exit status 1: boom", nil
			}
			return "pong", nil
		},
	})
	notes := &safeNotes{}
	sm := NewSubagentManager(SubagentConfig{ParentLLM: llm, ParentSys: "sys", Plugins: pm,
		JobNotify: func(n string) { notes.add(n) }})
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "归因测试"})
	waitState(sm, h.ID, 3*time.Second)

	res, err := sm.DiagnoseSubagent(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.EventsTotal < 5 {
		t.Fatalf("轨迹事件过少: %+v", res)
	}
	if res.FirstBadEvent == nil || res.FirstBadEvent.Step < 1 {
		t.Fatalf("应定位到第 2 步（step=1）的错误: %+v", res)
	}
	if res.FirstBadEvent.Tool != "ping" || !strings.Contains(res.FirstBadEvent.Args, "bad") {
		t.Errorf("证据应含工具输入: %+v", res.FirstBadEvent)
	}
	if len(res.Evidence) == 0 {
		t.Error("应附证据窗口")
	}
	if res.MASTCategory == "" {
		t.Error("应给出 MAST 分类")
	}
	// 工具接口可用
	tool := DiagnoseSubagentTool(sm)
	out, err := tool.Run(`{"id":"` + h.ID + `"}`)
	if err != nil || !strings.Contains(out, `"first_bad_step"`) {
		t.Fatalf("diagnose_subagent 工具输出不对: %s err=%v", out, err)
	}
}

// 超时子代理应归类为 system_design（调度/预算问题）。
func TestDiagnoseSubagent_TimeoutCategory(t *testing.T) {
	llm := &partialLLM{
		script:  []string{`{"action":"tool","tool":"ping","args":"{}"}`},
		entered: make(chan struct{}, 1), release: make(chan struct{}),
	}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "超时归因", TimeoutSecs: 1})
	<-llm.entered
	waitState(sm, h.ID, 4*time.Second)
	close(llm.release)
	res, err := sm.DiagnoseSubagent(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.MASTCategory != "system_design" || !strings.Contains(res.Summary, "超时") {
		t.Errorf("超时应归类 system_design: %+v", res)
	}
}

// 未知 id 返回明确错误。
func TestDiagnoseSubagent_NotFound(t *testing.T) {
	sm := newTestManager(&scriptedLLM{}, nil)
	if _, err := sm.DiagnoseSubagent("sub-999-1"); err == nil {
		t.Fatal("未知 id 应报错")
	}
}
