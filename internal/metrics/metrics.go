// Package metrics 收集「每次 Run 一行」的行为指标（run-metrics.jsonl）。
//
// 为什么需要（第三种 Agent 失效）：主机活着、进程没崩、日志全绿，
// 却在错误方向上空转——这是传统监控**完全看不到**的一类失败。
// 能看见它的只有行为指标：每任务步数分布、重试率、同动作重复率、
// 单任务成本的离群值。这些数据 mizar 一直在产生（Step/Guard/Tuner/Permission
// 都有计数），但从没被**跨任务**地汇总过，所以「最近是不是越来越绕」
// 只能靠人肉翻对话。
//
// 设计取舍（以简驭繁，照抄 internal/policy/telemetry.go 的路子）：
//   - append-only JSONL，落在 ~/.mizar/logs/run-metrics.jsonl；
//     写失败静默，绝不影响主循环（指标不能把任务搞挂）。
//   - 只记锚点数字，不记内容（不存 task 全文与工具参数）——指标文件
//     不需要可读性，需要的是隐私安全与体积可控。
//   - 聚合是**纯函数** Aggregate(records)，便于单测，不依赖文件/时间。
package metrics

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RunRecord 是一次 Agent.Run 的行为摘要（一行 JSON）。
type RunRecord struct {
	Time     time.Time `json:"time"`
	Session  string    `json:"session,omitempty"`
	Model    string    `json:"model,omitempty"`
	Steps    int       `json:"steps"`
	LLMCalls int       `json:"llm_calls"`
	// LLMRetries LLM 层重试次数（Tuner.LLMFailed 触发）。
	LLMRetries int `json:"llm_retries,omitempty"`
	// ParseFailures 模型输出解析失败次数（JSON 解析不动）。
	ParseFailures int `json:"parse_failures,omitempty"`
	// ToolCalls / RepeatedToolCalls 工具调用总数与「与上一次同工具同参数」的次数。
	// 后者/前者即「同动作重复率」——空转最直接的信号。
	ToolCalls         int `json:"tool_calls,omitempty"`
	RepeatedToolCalls int `json:"repeated_tool_calls,omitempty"`
	// GuardReminders / GuardTerminated 循环守卫提醒次数与是否被它终止。
	GuardReminders  int  `json:"guard_reminders,omitempty"`
	GuardTerminated bool `json:"guard_terminated,omitempty"`
	// PermissionDenies 权限门禁拒绝次数（被拒即一次「模型走错方向」的外部回执）。
	PermissionDenies int  `json:"permission_denies,omitempty"`
	PromptTokens     int  `json:"prompt_tokens,omitempty"`
	CompletionTokens int  `json:"completion_tokens,omitempty"`
	Truncated        bool `json:"truncated,omitempty"`
	MaxStepsExceeded bool `json:"max_steps_exceeded,omitempty"`
	// OK 本次 Run 是否无错结束（err == nil）。
	OK bool `json:"ok"`
	// ErrKind 错误类别（不记全文：可能是超长堆栈）。
	ErrKind  string `json:"err_kind,omitempty"`
	Duration int    `json:"duration_ms,omitempty"`
	// Source 触发来源（cli / webui / subagent …），便于分层看指标。
	Source string `json:"source,omitempty"`
}

// TotalTokens 本次 Run 的 token 总量。
func (r RunRecord) TotalTokens() int { return r.PromptTokens + r.CompletionTokens }

// Log 是 JSONL 追加写器（进程级单例，路径可覆盖）。
type Log struct {
	mu   sync.Mutex
	path string
}

// NewLog 创建写入器。path 为空时返回 nil（= 不采集）。
func NewLog(path string) *Log {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return &Log{path: path}
}

// Path 返回文件路径。
func (l *Log) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Append 追加一条记录（best-effort，失败静默）。
func (l *Log) Append(rec RunRecord) {
	if l == nil {
		return
	}
	if rec.Time.IsZero() {
		rec.Time = time.Now().UTC()
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Read 读取全部记录（跳过坏行：指标文件不该因为半行就把整份统计搞崩）。
func Read(path string) ([]RunRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []RunRecord
	sc := bufio.NewScanner(f)
	// 单行可能较长（但有界：只有锚点数字 + 短字符串），1MB 足够。
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec RunRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out, sc.Err()
}

// Summary 聚合结果。
type Summary struct {
	Runs int `json:"runs"`
	// StepDist 步数分布：p50/p90/p99/max。看的是「尾巴有没有变长」。
	StepP50      int     `json:"step_p50"`
	StepP90      int     `json:"step_p90"`
	StepP99      int     `json:"step_p99"`
	StepMax      int     `json:"step_max"`
	AvgSteps     float64 `json:"avg_steps"`
	AvgToolCalls float64 `json:"avg_tool_calls"`
	// RetryRate LLM 重试率 = 重试次数 / LLM 调用次数。
	RetryRate float64 `json:"retry_rate"`
	// RepeatRate 同动作重复率 = 重复调用 / 工具调用总数。
	RepeatRate float64 `json:"repeat_rate"`
	// ParseFailRate 模型输出解析失败次数 / LLM 调用次数。
	ParseFailRate float64 `json:"parse_fail_rate"`
	// FailRate 有错结束的 Run 占比。
	FailRate float64 `json:"fail_rate"`
	// GuardTerminated 被循环守卫终止的 Run 数（空转到失控）。
	GuardTerminated int `json:"guard_terminated"`
	// PermissionDenied 被权限门禁拒绝的总次数。
	PermissionDenied int `json:"permission_denied"`
	// AvgTokens / MaxTokens 单任务 token 成本。
	AvgTokens float64 `json:"avg_tokens"`
	MaxTokens int     `json:"max_tokens"`
	// CostOutliers 成本离群 Run（> p90 且 > 3× 中位数）的条数。
	CostOutliers int `json:"cost_outliers"`
}

// Aggregate 从记录切片算指标（纯函数）。
//
// 「离群」定义刻意简单且可解释：total tokens > max(p90, 3×median)。
// 不引入统计库，也不需要人工调参——离群值的作用是「指出来让人看」，
// 不是自动判死。
func Aggregate(recs []RunRecord) Summary {
	s := Summary{Runs: len(recs)}
	if len(recs) == 0 {
		return s
	}
	steps := make([]int, 0, len(recs))
	tokens := make([]int, 0, len(recs))
	var llmCalls, llmRetries, parseFailures, toolCalls, repeated int
	var fails int
	var sumSteps, sumTools, sumTokens float64
	for _, r := range recs {
		steps = append(steps, r.Steps)
		tokens = append(tokens, r.TotalTokens())
		llmCalls += r.LLMCalls
		llmRetries += r.LLMRetries
		parseFailures += r.ParseFailures
		toolCalls += r.ToolCalls
		repeated += r.RepeatedToolCalls
		sumSteps += float64(r.Steps)
		sumTools += float64(r.ToolCalls)
		sumTokens += float64(r.TotalTokens())
		if !r.OK {
			fails++
		}
		if r.GuardTerminated {
			s.GuardTerminated++
		}
		s.PermissionDenied += r.PermissionDenies
		if r.TotalTokens() > s.MaxTokens {
			s.MaxTokens = r.TotalTokens()
		}
	}
	sort.Ints(steps)
	sort.Ints(tokens)
	s.StepP50 = percentile(steps, 0.50)
	s.StepP90 = percentile(steps, 0.90)
	s.StepP99 = percentile(steps, 0.99)
	s.StepMax = steps[len(steps)-1]
	s.AvgSteps = sumSteps / float64(len(recs))
	s.AvgToolCalls = sumTools / float64(len(recs))
	s.AvgTokens = sumTokens / float64(len(recs))
	s.FailRate = float64(fails) / float64(len(recs))
	if llmCalls > 0 {
		s.RetryRate = float64(llmRetries) / float64(llmCalls)
		s.ParseFailRate = float64(parseFailures) / float64(llmCalls)
	}
	if toolCalls > 0 {
		s.RepeatRate = float64(repeated) / float64(toolCalls)
	}
	// 成本离群阈值：必须同时高于 p90 与 3× 中位数，避免小样本噪声误报。
	med := percentile(tokens, 0.50)
	thresh := percentile(tokens, 0.90)
	if triple := med * 3; triple > thresh {
		thresh = triple
	}
	for _, t := range tokens {
		if t > thresh {
			s.CostOutliers++
		}
	}
	return s
}

// percentile 取已排序切片的第 p 分位（最近秩法，整数返回值）。
func percentile(sorted []int, p float64) int {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	idx := int(p*float64(len(sorted)-1) + 0.5)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// Text 渲染成人读汇报（/metrics 命令用）。
func (s Summary) Text() string {
	if s.Runs == 0 {
		return "（还没有行为指标记录：跑过几轮任务后再看）"
	}
	var sb strings.Builder
	sb.WriteString("📊 行为指标（最近 " + itoa(s.Runs) + " 次 Run）\n")
	sb.WriteString("  步数分布   p50=" + itoa(s.StepP50) + "  p90=" + itoa(s.StepP90) +
		"  p99=" + itoa(s.StepP99) + "  max=" + itoa(s.StepMax) + "\n")
	sb.WriteString("  平均步数   " + ftoa(s.AvgSteps, 1) + "   平均工具调用 " + ftoa(s.AvgToolCalls, 1) + "\n")
	sb.WriteString("  LLM 重试率 " + pct(s.RetryRate) + "   解析失败率 " + pct(s.ParseFailRate) + "\n")
	sb.WriteString("  同动作重复率 " + pct(s.RepeatRate) + "（空转最直接的信号）\n")
	sb.WriteString("  失败率     " + pct(s.FailRate) + "   守卫终止 " + itoa(s.GuardTerminated) +
		" 次   权限拒绝 " + itoa(s.PermissionDenied) + " 次\n")
	sb.WriteString("  单任务成本 平均 " + itoa(int(s.AvgTokens)) + " tokens  最大 " + itoa(s.MaxTokens) +
		"  离群 " + itoa(s.CostOutliers) + " 次\n")
	return sb.String()
}

func itoa(v int) string { return strconv.Itoa(v) }

func ftoa(v float64, prec int) string { return strconv.FormatFloat(v, 'f', prec, 64) }

func pct(v float64) string {
	if v == 0 {
		return "0%"
	}
	// 0.001 以下仍然显示 <0.1%，避免「看着像 0 其实有问题」
	if v < 0.001 {
		return "<0.1%"
	}
	return ftoa(v*100, 1) + "%"
}
