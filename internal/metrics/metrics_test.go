package metrics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 聚合是纯函数：步数分布、重试率、同动作重复率、成本离群都要算出来。
func TestAggregate(t *testing.T) {
	recs := []RunRecord{
		{Steps: 3, LLMCalls: 4, LLMRetries: 1, ToolCalls: 4, RepeatedToolCalls: 2, PromptTokens: 100, CompletionTokens: 10, OK: true},
		{Steps: 10, LLMCalls: 10, ParseFailures: 2, ToolCalls: 8, PermissionDenies: 1, PromptTokens: 9000, CompletionTokens: 500, OK: true},
		{Steps: 20, LLMCalls: 20, ToolCalls: 18, GuardTerminated: true, PromptTokens: 1000, OK: false, ErrKind: "loop_guard"},
		{Steps: 5, LLMCalls: 6, ToolCalls: 5, PromptTokens: 200, OK: true},
	}
	// 再补 6 条正常量级的 run：离群判定要求样本够多（4 条里最大那条不算离群，
	// p90 就是最大值本身，阈值会把它自己吃掉）。这里凑到 10 条让 p90 有区分度。
	for i := 0; i < 6; i++ {
		recs = append(recs, RunRecord{
			Steps: 4, LLMCalls: 5, ToolCalls: 4, PromptTokens: 150, CompletionTokens: 20, OK: true,
		})
	}
	s := Aggregate(recs)
	if s.Runs != 10 {
		t.Fatalf("runs = %d", s.Runs)
	}
	if s.StepMax != 20 || s.StepP50 < 3 || s.StepP90 < 10 {
		t.Fatalf("步数分布不符: %+v", s)
	}
	if s.GuardTerminated != 1 || s.PermissionDenied != 1 {
		t.Fatalf("守卫终止/权限拒绝计数不符: %+v", s)
	}
	if s.FailRate != 0.1 {
		t.Fatalf("fail_rate = %v", s.FailRate)
	}
	// 重试率 = 1/70；重复率 = 2/59；解析失败率 = 2/70
	if diff := s.RetryRate - 1.0/70.0; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("retry_rate = %v", s.RetryRate)
	}
	if diff := s.RepeatRate - 2.0/59.0; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("repeat_rate = %v", s.RepeatRate)
	}
	if diff := s.ParseFailRate - 2.0/70.0; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("parse_fail_rate = %v", s.ParseFailRate)
	}
	// 第 2 条 9500 tokens 应判为成本离群（> p90 且 > 3×中位数）
	if s.CostOutliers == 0 {
		t.Fatalf("应识别出成本离群 run: %+v", s)
	}
	if s.MaxTokens != 9500 {
		t.Fatalf("max_tokens = %d", s.MaxTokens)
	}
}

// 空输入不能崩，也不该瞎算。
func TestAggregateEmpty(t *testing.T) {
	s := Aggregate(nil)
	if s.Runs != 0 {
		t.Fatalf("runs = %d", s.Runs)
	}
	if !strings.Contains(s.Text(), "还没有行为指标记录") {
		t.Fatalf("空数据文案不符: %s", s.Text())
	}
}

// 落盘 + 读取闭环，坏行要跳过（半行不能让整份统计崩）。
func TestLogAppendRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run-metrics.jsonl")
	l := NewLog(path)
	l.Append(RunRecord{Steps: 2, LLMCalls: 2, OK: true, Model: "m"})
	l.Append(RunRecord{Steps: 7, LLMCalls: 7, OK: false, ErrKind: "llm_error"})

	// 手工塞一条坏行（模拟写到一半断电）
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{not json\n")
	f.Close()

	recs, err := Read(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("坏行应被跳过，应读到 2 条，实际 %d", len(recs))
	}
	if recs[0].Model != "m" || recs[1].ErrKind != "llm_error" {
		t.Fatalf("内容不符: %+v", recs)
	}
	// Time 为空时自动补，便于按窗口统计
	if recs[0].Time.IsZero() {
		t.Fatal("Append 应补上时间戳")
	}
	if NewLog("") != nil {
		t.Fatal("空路径应返回 nil（= 不采集）")
	}
}

// 记录渲染要含四个关键指标（步数分布/重试率/同动作重复率/成本离群）。
func TestSummaryText(t *testing.T) {
	s := Aggregate([]RunRecord{{Steps: 4, LLMCalls: 4, ToolCalls: 3, OK: true, PromptTokens: 100}})
	txt := s.Text()
	for _, want := range []string{"步数分布", "重试率", "同动作重复率", "单任务成本", "离群"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("汇报缺 %q:\n%s", want, txt)
		}
	}
}

// 记录时间戳默认 UTC；Duration 由 runStats 填，这里只验字段可序列化。
func TestRunRecordTotalTokens(t *testing.T) {
	r := RunRecord{PromptTokens: 10, CompletionTokens: 5, Time: time.Now()}
	if r.TotalTokens() != 15 {
		t.Fatalf("total = %d", r.TotalTokens())
	}
}
