// 批量屏障工具（P1-3）：一次等齐同批子任务，避免主代理反复 get_subagent 轮询烧 token。
//
// 背景：delegate_task 的 tasks[] 批量派发返回 batch id（如 batch-3），
// 主代理此前只能循环调 get_subagent 探测每个句柄是否终态；换个思路，
// 给一个阻塞等待的屏障（有上限 timeout_seconds），超时也返回已完成的快照，
// 与 Anthropic「同步等待形成信息流瓶颈」的取舍不同——这里是显式可选调用，
// 主代理仍可在派发后继续干别的，只在需要汇总时才 await。
package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"mizar/internal/plugins"
)

// AwaitBatch 等待同一批次的所有子任务进入终态（有上限）。
// 返回 (已完成的句柄快照, 是否超时, 错误)。
func (sm *SubagentManager) AwaitBatch(batch string, timeout time.Duration) ([]SubagentHandle, bool, error) {
	batch = strings.TrimSpace(batch)
	if batch == "" {
		return nil, false, fmt.Errorf("await_subagents: batch required")
	}
	deadline := time.Now().Add(timeout)
	for {
		sm.mu.RLock()
		var hs []*SubagentHandle
		for _, h := range sm.subs {
			if h.Batch == batch {
				hs = append(hs, h)
			}
		}
		snaps := make([]SubagentHandle, 0, len(hs))
		allDone := len(hs) > 0
		for _, h := range hs {
			snaps = append(snaps, h.snapshot())
			switch h.State {
			case SubagentSucceeded, SubagentFailed, SubagentCancelled:
			default:
				allDone = false
			}
		}
		sm.mu.RUnlock()
		if len(snaps) == 0 {
			return nil, false, fmt.Errorf("await_subagents: batch %q not found", batch)
		}
		if allDone {
			return snaps, false, nil
		}
		if time.Now().After(deadline) {
			return snaps, true, nil
		}
		sleep := 20 * time.Millisecond
		if rem := time.Until(deadline); rem < sleep {
			sleep = rem
		}
		time.Sleep(sleep)
	}
}

// AwaitSubagentsTool 注册为独立工具 + delegate_task 的 action=await 共用同一实现。
func AwaitSubagentsTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "await_subagents",
		Description: "等待同一批次子任务全部完成并汇总结果。Args: {batch, timeout_seconds?}。batch 来自 delegate_task 返回的 handles[].batch；超时返回 timed_out=true 与已完成快照。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			return sm.awaitBatchJSON(args)
		},
	}
}

func (sm *SubagentManager) awaitBatchJSON(args string) (string, error) {
	var p struct {
		Batch          string  `json:"batch"`
		TimeoutSeconds float64 `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(args), &p); err != nil || strings.TrimSpace(p.Batch) == "" {
		return `{"error": "batch required"}`, fmt.Errorf("await_subagents: batch required")
	}
	timeout := time.Duration(p.TimeoutSeconds * float64(time.Second))
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	hs, timedOut, err := sm.AwaitBatch(p.Batch, timeout)
	if err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error()), err
	}
	completed := 0
	for _, h := range hs {
		switch h.State {
		case SubagentSucceeded, SubagentFailed, SubagentCancelled:
			completed++
		}
	}
	b, _ := json.Marshal(map[string]interface{}{
		"batch":     p.Batch,
		"count":     len(hs),
		"completed": completed,
		"timed_out": timedOut,
		"handles":   hs,
	})
	return string(b), nil
}
