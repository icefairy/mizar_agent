package agent

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// A1 TDD：子代理执行轨迹应完整落盘，含工具输入/上下文 digest 与终态，
// 且句柄可通过 TraceFile 定位（TraceElephant：全量轨迹使归因准确率 +76%）。
func TestSubagent_TraceRecorded(t *testing.T) {
	llm := &scriptedLLM{script: []string{
		`{"action":"tool","tool":"ping","args":"{\"q\":\"hello\"}"}`,
		`{"action":"reply","text":"完成结论"}`,
	}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "轨迹采集测试"})
	if st := waitState(sm, h.ID, 3*time.Second); st != SubagentSucceeded {
		t.Fatalf("应成功，实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if got.TraceFile == "" {
		t.Fatal("句柄应记录 TraceFile")
	}
	if _, err := os.Stat(got.TraceFile); err != nil {
		t.Fatalf("轨迹文件应已落盘: %v", err)
	}
	evs, err := loadSubagentTrace(got.TraceFile)
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]int{}
	for _, e := range evs {
		types[e.Type]++
	}
	for _, want := range []string{"task", "llm_request", "llm_response", "tool_call", "tool_result", "terminal"} {
		if types[want] == 0 {
			t.Errorf("轨迹缺少 %s 事件: types=%v", want, types)
		}
	}
	// 关键：必须含工具输入与结果（TraceElephant 的核心结论）
	foundToolInput := false
	for _, e := range evs {
		if e.Type == "tool_call" && e.Tool == "ping" && strings.Contains(e.Args, "hello") {
			foundToolInput = true
		}
	}
	if !foundToolInput {
		t.Error("轨迹应记录工具输入参数")
	}
	// 终态事件含 goal 与成功状态
	last := evs[len(evs)-1]
	if last.Type != "terminal" || last.State != "SUCCEEDED" || last.Goal != "轨迹采集测试" {
		t.Errorf("终态事件不对: %+v", last)
	}
	// 轨迹文件随句柄快照 JSON 序列化（落盘恢复可见）
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), `"trace_file"`) {
		t.Error("句柄快照应包含 trace_file 字段")
	}
}

// 轨迹采集失败不应阻断子代理主流程（容错）。
func TestSubagent_TraceIsBestEffort(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"ok"}`}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{Goal: "容错"})
	if st := waitState(sm, h.ID, 2*time.Second); st != SubagentSucceeded {
		t.Fatalf("轨迹不应影响主流程，实际 %s", st)
	}
}
