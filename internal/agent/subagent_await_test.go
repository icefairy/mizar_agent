package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mizar/internal/plugins"
)

// P1-3：await_subagents 屏障——一次等齐同批子任务，避免主代理反复 get_subagent 轮询。
func TestAwaitSubagents_BatchBarrier(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"done"}`}}
	sm := newTestManager(llm, &safeNotes{})
	hs, err := sm.LaunchBatch([]SubagentLaunchRequest{
		{Goal: "任务A"}, {Goal: "任务B"},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	batch := hs[0].Batch
	tool := AwaitSubagentsTool(sm)
	out, err := tool.Run(`{"batch":"` + batch + `","timeout_seconds":5}`)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Batch     string           `json:"batch"`
		Count     int              `json:"count"`
		Completed int              `json:"completed"`
		TimedOut  bool             `json:"timed_out"`
		Handles   []SubagentHandle `json:"handles"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("await 返回非 JSON: %s (%v)", out, err)
	}
	if res.Batch != batch || res.Count != 2 || res.Completed != 2 || res.TimedOut {
		t.Fatalf("await 结果不对: %+v", res)
	}
	for _, h := range res.Handles {
		if h.State != SubagentSucceeded {
			t.Errorf("批内子任务应全部成功: %s=%s", h.ID, h.State)
		}
	}
}

// 超时返回部分完成状态与 timed_out=true，不挂死。
func TestAwaitSubagents_Timeout(t *testing.T) {
	bl := &blockingLLM{entered: make(chan struct{})}
	pm := plugins.NewManager("", nil)
	pm.RegisterBuiltin(plugins.Tool{Name: "ping", Run: func(string) (string, error) { return "", nil }})
	sm := NewSubagentManager(SubagentConfig{ParentLLM: bl, ParentSys: "sys", Plugins: pm})
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "阻塞任务", TimeoutSecs: 60})
	<-bl.entered
	out, err := AwaitSubagentsTool(sm).Run(`{"batch":"` + h.Batch + `","timeout_seconds":0.2}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"timed_out":true`) {
		t.Fatalf("超时应标 timed_out=true: %s", out)
	}
	sm.Cancel(h.ID)
}

// list_subagents 支持 batch 过滤。
func TestListSubagents_BatchFilter(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"done"}`}}
	sm := newTestManager(llm, nil)
	h1, _ := sm.Launch(SubagentLaunchRequest{Goal: "批1任务"})
	waitState(sm, h1.ID, 2*time.Second)
	h2, _ := sm.LaunchBatch([]SubagentLaunchRequest{{Goal: "批2任务A"}, {Goal: "批2任务B"}}, 1)
	waitState(sm, h2[0].ID, 2*time.Second)
	waitState(sm, h2[1].ID, 2*time.Second)

	out, err := ListSubagentsTool(sm).Run(`{"batch":"` + h2[0].Batch + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "批1任务") || !strings.Contains(out, "批2任务A") || !strings.Contains(out, "批2任务B") {
		t.Fatalf("batch 过滤结果不对: %s", out)
	}
	// 不带 batch 时返回全部
	all, _ := ListSubagentsTool(sm).Run(`{}`)
	if !strings.Contains(all, "批1任务") {
		t.Fatalf("无过滤应返回全部: %s", all)
	}
}

// delegate_task action=await 与 await_subagents 等价（工具描述里承诺的入口）。
func TestDelegateTool_AwaitAction(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"done"}`}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "等待目标"})
	waitState(sm, h.ID, 2*time.Second)
	out, err := DelegateTool(sm).Run(`{"action":"await","batch":"` + h.Batch + `"}`)
	if err != nil || !strings.Contains(out, `"completed":1`) {
		t.Fatalf("delegate await 应返回完成数 1: %s err=%v", out, err)
	}
}

// 实测模型在 action=await 时漏传 batch（或把整段参数塞进 args 字符串），
// 不应整轮报 "await_subagents: batch required"；缺 batch 时按最近批次推断。
func TestAwaitBatch_TolerantArgs(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"done"}`}}
	sm := newTestManager(llm, nil)
	hs, err := sm.LaunchBatch([]SubagentLaunchRequest{{Goal: "任务A"}, {Goal: "任务B"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	batch := hs[0].Batch
	waitState(sm, hs[0].ID, 2*time.Second)
	waitState(sm, hs[1].ID, 2*time.Second)

	cases := []struct {
		name string
		args string
	}{
		{"缺 batch", `{"action":"await","timeout_seconds":5}`},
		{"args 字符串壳且缺 batch", `{"action":"await","args":"{\"timeout_seconds\":5}"}`},
		{"args 字符串壳带 batch", `{"action":"await","args":"{\"batch\":\"` + batch + `\"}"}`},
		{"batch_id 别名", `{"action":"await","batch_id":"` + batch + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := DelegateTool(sm).Run(tc.args)
			if err != nil {
				t.Fatalf("应容错成功: %s err=%v", tc.args, err)
			}
			var res struct {
				Batch     string `json:"batch"`
				Completed int    `json:"completed"`
			}
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatalf("返回非 JSON: %s (%v)", out, err)
			}
			if res.Batch != batch || res.Completed != 2 {
				t.Fatalf("await 结果不对: %+v (out=%s)", res, out)
			}
		})
	}
}
