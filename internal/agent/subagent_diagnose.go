// A2 失败归因（对齐 TraceElephant / AgentLocate / MAST）：
// 基于 A1 的全量执行轨迹，定位「首个决定性错误步」并给出 MAST 三类失败标签。
//
// 设计取舍（以简驭繁）：
//   - 首版用确定性启发式（不额外烧 LLM 调用）：找到第一个工具错误 / 非 0 退出 /
//     连续重试失败的事件，作为「首个可疑错误步」；若全轨迹无工具报错则看终态。
//   - MAST 三类标签（system_design / inter_agent_misalignment / task_verification）
//     由错误形态推断，供 /subagents 与 verify 统计归类。
//   - 结果包含证据事件原文与前后上下文，满足 TraceElephant「全量轨迹才可归因」。
package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"mizar/internal/plugins"
)

// DiagnoseResult 一次失败归因的结构化结论。
type DiagnoseResult struct {
	ID            string               `json:"id"`
	State         string               `json:"state"`
	MASTCategory  string               `json:"mast_category"`
	FirstBadStep  int                  `json:"first_bad_step"`
	FirstBadEvent *SubagentTraceEvent  `json:"first_bad_event,omitempty"`
	Evidence      []SubagentTraceEvent `json:"evidence"`
	EventsTotal   int                  `json:"events_total"`
	ToolsUsed     []string             `json:"tools_used,omitempty"`
	Summary       string               `json:"summary"`
	TraceFile     string               `json:"trace_file,omitempty"`
}

// DiagnoseSubagent 对指定子代理做失败归因；无轨迹文件时退化到句柄信息。
func (sm *SubagentManager) DiagnoseSubagent(id string) (*DiagnoseResult, error) {
	h, ok := sm.Get(id)
	if !ok {
		return nil, fmt.Errorf("subagent: %q not found", id)
	}
	res := &DiagnoseResult{
		ID: id, State: string(h.State), TraceFile: h.TraceFile,
	}

	// 从会话恢复的句柄可能无 TraceFile，但同目录按 id 命名仍可找到（若文件还在）。
	path := h.TraceFile
	if path == "" {
		candidate := tracePathForID(id)
		if _, err := loadSubagentTrace(candidate); err == nil {
			path = candidate
			res.TraceFile = candidate
		}
	}
	if path != "" {
		evs, err := loadSubagentTrace(path)
		if err == nil {
			res.EventsTotal = len(evs)
			seenTools := map[string]bool{}
			for _, e := range evs {
				if e.Type == "tool_call" && e.Tool != "" && !seenTools[e.Tool] {
					seenTools[e.Tool] = true
					res.ToolsUsed = append(res.ToolsUsed, e.Tool)
				}
				// 首个决定性错误步：工具执行报错或工具结果里带明确失败信号
				if res.FirstBadEvent == nil && isBadTraceEvent(e) {
					step := e.Step
					cp := e
					res.FirstBadStep = step
					res.FirstBadEvent = &cp
				}
			}
			// 证据窗口：错误步附近前后各 2 条（含工具输入与结果）
			if res.FirstBadEvent != nil {
				for _, e := range evs {
					if e.Step >= res.FirstBadStep-1 && e.Step <= res.FirstBadStep+1 {
						res.Evidence = append(res.Evidence, e)
					}
				}
			}
		}
	}
	res.MASTCategory, res.Summary = classifyMAST(h, res)
	return res, nil
}

// isBadTraceEvent 判定轨迹中首个「不可逆走偏」线索。
func isBadTraceEvent(e SubagentTraceEvent) bool {
	if e.Type == "tool_result" && e.Err != "" {
		return true
	}
	if e.Type == "tool_result" {
		low := strings.ToLower(e.Result)
		for _, sig := range []string{"permission_deny", "exit status 1", "command not found", "not found", "error:"} {
			if strings.Contains(low, sig) {
				return true
			}
		}
	}
	return false
}

// classifyMAST 按 MAST 三类（系统设计 / 代理间失配 / 任务验证）归类。
func classifyMAST(h *SubagentHandle, res *DiagnoseResult) (string, string) {
	bad := res.FirstBadEvent
	switch {
	case h.State == SubagentCancelled && strings.Contains(h.Error, "执行超时"):
		return "system_design", "执行超时/预算耗尽：调度粒度或 timeout_seconds/max_steps 不匹配，建议缩小批次或调大预算"
	case bad != nil && strings.Contains(strings.ToLower(bad.Err+bad.Result), "permission"):
		return "system_design", fmt.Sprintf("第 %d 步被权限门禁拦截：工具白名单/权限模式与任务不匹配", bad.Step)
	case bad != nil && (strings.Contains(bad.Tool, "delegate") || strings.Contains(bad.Result, "not found")):
		return "inter_agent_misalignment", fmt.Sprintf("第 %d 步协作/寻址失配（%s）：子任务边界或交接契约不清", bad.Step, bad.Tool)
	case h.Partial || strings.Contains(h.Result, "验收未通过"):
		return "task_verification", "产出未通过验证/仅部分完成：建议补 verify 门槛或按磁盘状态补派缺口"
	case bad != nil:
		return "system_design", fmt.Sprintf("第 %d 步工具 %s 出错：%s", bad.Step, bad.Tool, truncate(firstNonEmpty(bad.Err, bad.Result), 160))
	case h.State == SubagentFailed:
		return "system_design", "任务失败且轨迹无工具错误：可能是 LLM/解析层错误，见句柄 error"
	default:
		return "", fmt.Sprintf("未发现明确失败线索（state=%s）；全量轨迹 %d 条，工具 %v", h.State, res.EventsTotal, res.ToolsUsed)
	}
}

// DiagnoseSubagentTool 暴露给主代理用于失败复盘（命令 /subagents 也可复用）。
func DiagnoseSubagentTool(sm *SubagentManager) plugins.Tool {
	return plugins.Tool{
		Name:        "diagnose_subagent",
		Description: "对子代理做失败归因：基于全量执行轨迹定位首个决定性错误步，并给出 MAST 三类标签（system_design/inter_agent_misalignment/task_verification）与证据。Args: {id}。",
		Run: func(args string) (string, error) {
			args = unwrapArgsJSON(args)
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil || strings.TrimSpace(p.ID) == "" {
				return `{"error": "id required"}`, fmt.Errorf("diagnose_subagent: id required")
			}
			res, err := sm.DiagnoseSubagent(p.ID)
			if err != nil {
				return fmt.Sprintf(`{"error": %q}`, err.Error()), err
			}
			b, _ := json.Marshal(res)
			return string(b), nil
		},
	}
}
