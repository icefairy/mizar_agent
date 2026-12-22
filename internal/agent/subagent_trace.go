// 子代理全量执行轨迹（A1，对齐 TraceElephant / AgentLocate：失败归因需要完整
// 输入与上下文，只留终态快照或输出会让约 76% 的归因线索丢失）。
//
// 设计取舍（大道至简）：
//   - 不往句柄内存里堆全量轨迹（工具结果动辄几十 KB，200 个句柄会撑爆内存）；
//     直接边跑边追加写 JSONL 文件，路径记在 SubagentHandle.TraceFile。
//   - 每条事件带 step / 类型 / 内容，结果类字段做长度上限，避免单条撑爆；
//     文件按批次/句柄命名，落盘在 ~/.mizar/logs/subagent-traces/（可配置）。
//   - 与现有 subagent-state 标记消息解耦：后者只承担会话内句柄恢复，
//     轨迹文件承担事后诊断与失败归因，互不污染 LLM 上下文。
package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mizar/internal/config"
)

// SubagentTraceEvent 一条可归因的执行事件。
type SubagentTraceEvent struct {
	Seq       int       `json:"seq"`
	Step      int       `json:"step"`
	Time      time.Time `json:"time"`
	Type      string    `json:"type"` // llm_request | llm_response | tool_call | tool_result | terminal
	Role      string    `json:"role,omitempty"`
	Tool      string    `json:"tool,omitempty"`
	Args      string    `json:"args,omitempty"`
	Result    string    `json:"result,omitempty"`
	Content   string    `json:"content,omitempty"`
	Err       string    `json:"err,omitempty"`
	State     string    `json:"state,omitempty"` // terminal 时的句柄状态
	Goal      string    `json:"goal,omitempty"`
	PromptLen int       `json:"prompt_len,omitempty"` // llm_request 输入规模（估算上下文）
}

const (
	traceMaxFieldChars  = 8000 // 单条事件字段上限（保留归因所需输入与结果头部）
	traceMaxEvents      = 2000 // 单个子任务最多事件数（防异常循环撑爆磁盘）
	traceMaxPromptChars = 12000
)

// subagentTraceDir 返回轨迹落盘目录（优先 ~/.mizar/logs/subagent-traces）。
func subagentTraceDir() string {
	return filepath.Join(config.ConfigDir(), "logs", "subagent-traces")
}

// subagentTrace 线程安全的轨迹记录器：每行一个 JSON 事件，边跑边落盘。
type subagentTrace struct {
	mu    sync.Mutex
	path  string
	file  *os.File
	seq   int
	count int
}

func newSubagentTrace(id, goal string) (*subagentTrace, error) {
	dir := subagentTraceDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	// 文件名带 id，避免并发撞名；清理 id 中的路径分隔字符以防目录穿越。
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(id)
	path := filepath.Join(dir, safeID+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return nil, err
	}
	t := &subagentTrace{path: path, file: f}
	// 首条事件记 goal，保证单文件自描述（归因时知道这个子代理被派了什么）。
	t.add(0, "task", SubagentTraceEvent{Content: goal, Goal: goal})
	return t, nil
}

func (t *subagentTrace) add(step int, typ string, ev SubagentTraceEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file == nil || t.count >= traceMaxEvents {
		return
	}
	t.seq++
	t.count++
	ev.Seq = t.seq
	ev.Step = step
	ev.Time = time.Now().UTC()
	ev.Type = typ
	ev.Args = truncate(ev.Args, traceMaxFieldChars)
	ev.Result = truncate(ev.Result, traceMaxFieldChars)
	ev.Content = truncate(ev.Content, traceMaxFieldChars)
	ev.Err = truncate(ev.Err, traceMaxFieldChars)
	ev.Goal = truncate(ev.Goal, traceMaxFieldChars)
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = t.file.Write(append(b, '\n'))
}

func (t *subagentTrace) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file != nil {
		_ = t.file.Close()
		t.file = nil
	}
}

// loadSubagentTrace 读取轨迹文件（供 diagnose_subagent 与测试用）。
func loadSubagentTrace(path string) ([]SubagentTraceEvent, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []SubagentTraceEvent
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev SubagentTraceEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue // 容错：单行损坏不阻断归因
		}
		out = append(out, ev)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// tracePromptDigest 保存发给 LLM 的上下文规模与末尾输入摘要（不落全量消息，
// 避免把整段历史重复写进轨迹；末尾消息通常含最新任务/工具结果，最有助于归因）。
func tracePromptDigest(msgs []Message) (int, string) {
	if len(msgs) == 0 {
		return 0, ""
	}
	total := 0
	for _, m := range msgs {
		total += len(m.Content) + len(m.ToolArgs)
	}
	last := msgs[len(msgs)-1]
	return total, truncate(last.Content, traceMaxPromptChars)
}

func tracePathForID(id string) string {
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(id)
	return filepath.Join(subagentTraceDir(), safeID+".jsonl")
}

func traceFileLabel(id string) string {
	return fmt.Sprintf("%s.jsonl", strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(id))
}
