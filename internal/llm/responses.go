package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"mizar/internal/agent"
	"mizar/internal/diag"
)

// ============================================================================
// OpenAI Responses API 支持（POST /responses）
//
// 默认继续走 Chat Completions（APIMode 为空/"chat"）；只有显式设置
// api_mode=responses（config.json / -api-mode / `/config api_mode responses`）
// 时才切换到 Responses API。
//
// 两条协议在 mizar 内部共用同一套 chatReq / chatResp：
//   - 请求：chatReq → responsesReq（system→instructions，messages→input items，
//     function_call / function_call_output，tools 扁平化，reasoning_effort→reasoning.effort）
//   - 响应：responses 响应对象 / SSE 事件 → chatResp（output items → content + tool_calls + usage）
// 这样 agent 循环、插件 ai_chat、摘要等上层代码无需改动。
// ============================================================================

// SetAPIMode 设置 LLM 接口协议：chat（默认）| responses。未知/空值回退 chat。
func (o *OpenAI) SetAPIMode(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "responses", "response":
		o.APIMode = "responses"
	default:
		o.APIMode = "chat"
	}
}

// APIModeName 返回当前接口协议规范名（chat | responses）。
func (o *OpenAI) APIModeName() string {
	if strings.EqualFold(strings.TrimSpace(o.APIMode), "responses") {
		return "responses"
	}
	return "chat"
}

// responsesMode 当前是否走 Responses API。
func (o *OpenAI) responsesMode() bool { return o.APIModeName() == "responses" }

// ---- 协议结构 ----

type responsesReq struct {
	Model           string              `json:"model"`
	Instructions    string              `json:"instructions,omitempty"`
	Input           []any               `json:"input"`
	Tools           []any               `json:"tools,omitempty"`
	MaxOutputTokens int                 `json:"max_output_tokens,omitempty"`
	Temperature     *float64            `json:"temperature,omitempty"`
	TopP            *float64            `json:"top_p,omitempty"`
	Stream          bool                `json:"stream,omitempty"`
	Reasoning       *responsesReasoning `json:"reasoning,omitempty"`
}

type responsesReasoning struct {
	Effort string `json:"effort"`
}

// responsesItem 是 Responses 响应 output[] 里的一个 item（只取 mizar 用到的字段）。
type responsesItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Role      string `json:"role"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Input     string `json:"input"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesUsageWire struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type responsesResp struct {
	ID                string               `json:"id"`
	Object            string               `json:"object"`
	Status            string               `json:"status"`
	Error             *responsesErr        `json:"error"`
	IncompleteDetails *responsesIncomplete `json:"incomplete_details"`
	Output            []responsesItem      `json:"output"`
	Usage             *responsesUsageWire  `json:"usage"`
}

type responsesErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type responsesIncomplete struct {
	Reason string `json:"reason"`
}

// responsesEvent 是 /responses 流式 SSE 事件的联合结构（按 type 区分）。
type responsesEvent struct {
	Type        string         `json:"type"`
	Delta       string         `json:"delta"`
	Text        string         `json:"text"`
	ItemID      string         `json:"item_id"`
	OutputIndex int            `json:"output_index"`
	Arguments   string         `json:"arguments"`
	Item        *responsesItem `json:"item"`
	Response    *responsesResp `json:"response"`
	Error       *responsesErr  `json:"error"`
	Message     string         `json:"message"`
	Code        string         `json:"code"`
}

// ---- 请求转换 ----

// msgContentText 取 chatMsg.Content 的文本（string 或多模态 parts 里的 text）。
func msgContentText(v any) string {
	switch c := v.(type) {
	case nil:
		return ""
	case string:
		return c
	case []chatContentPart:
		var sb strings.Builder
		for _, p := range c {
			if p.Text != "" {
				sb.WriteString(p.Text)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

// responsesUserContent 把 user 消息内容转为 Responses 的 content part 数组。
// 文本→input_text；图片→input_image；视频（Responses 无对应类型）降级为文字提示。
func responsesUserContent(v any) []any {
	switch c := v.(type) {
	case string:
		return []any{map[string]any{"type": "input_text", "text": c}}
	case []chatContentPart:
		out := make([]any, 0, len(c))
		for _, p := range c {
			switch p.Type {
			case "text":
				out = append(out, map[string]any{"type": "input_text", "text": p.Text})
			case "image_url":
				if p.ImageURL != nil && p.ImageURL.URL != "" {
					out = append(out, map[string]any{"type": "input_image", "image_url": p.ImageURL.URL})
				}
			case "video_url":
				if p.VideoURL != nil && p.VideoURL.URL != "" {
					out = append(out, map[string]any{"type": "input_text", "text": "[video] " + p.VideoURL.URL})
				}
			default:
				if p.Text != "" {
					out = append(out, map[string]any{"type": "input_text", "text": p.Text})
				}
			}
		}
		return out
	}
	return nil
}

// chatReqToResponses 把内部 chatReq 转换为 Responses 请求体。
func (o *OpenAI) chatReqToResponses(req *chatReq, stream bool) *responsesReq {
	out := &responsesReq{
		Model:           req.Model,
		MaxOutputTokens: req.MaxTokens,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		Stream:          stream,
	}
	var sys []string
	for _, m := range req.Messages {
		switch strings.ToLower(m.Role) {
		case "system", "developer":
			if t := msgContentText(m.Content); strings.TrimSpace(t) != "" {
				sys = append(sys, t)
			}
		case "user":
			parts := responsesUserContent(m.Content)
			if len(parts) == 0 {
				parts = []any{map[string]any{"type": "input_text", "text": ""}}
			}
			out.Input = append(out.Input, map[string]any{
				"type": "message", "role": "user", "content": parts,
			})
		case "assistant":
			if t := msgContentText(m.Content); strings.TrimSpace(t) != "" {
				out.Input = append(out.Input, map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": t}},
				})
			}
			for _, tc := range m.ToolCalls {
				out.Input = append(out.Input, map[string]any{
					"type": "function_call", "call_id": tc.ID,
					"name": tc.Function.Name, "arguments": tc.Function.Arguments,
				})
			}
		case "tool":
			out.Input = append(out.Input, map[string]any{
				"type": "function_call_output", "call_id": m.ToolCallID,
				"output": msgContentText(m.Content),
			})
		default:
			if t := msgContentText(m.Content); strings.TrimSpace(t) != "" {
				out.Input = append(out.Input, map[string]any{
					"type": "message", "role": "user", "content": t,
				})
			}
		}
	}
	if len(sys) > 0 {
		out.Instructions = strings.Join(sys, "\n\n")
	}
	for _, t := range req.Tools {
		if t.Function.Name == "" {
			continue
		}
		m := map[string]any{
			"type":       "function",
			"name":       t.Function.Name,
			"parameters": t.Function.Parameters,
		}
		if t.Function.Description != "" {
			m["description"] = t.Function.Description
		}
		out.Tools = append(out.Tools, m)
	}
	// 思考参数：reasoning_effort → reasoning.effort；thinking:{type:disabled} → effort none。
	effort := req.ReasoningEffort
	if effort == "" && req.Thinking != nil && req.Thinking.Type == "disabled" {
		effort = "none"
	}
	if effort != "" {
		out.Reasoning = &responsesReasoning{Effort: effort}
	}
	return out
}

// ---- 响应转换 ----

func responsesUsageToAgent(u *responsesUsageWire) *agent.Usage {
	if u == nil {
		return nil
	}
	au := &agent.Usage{
		PromptTokens:     u.InputTokens,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      u.TotalTokens,
	}
	if au.TotalTokens == 0 {
		au.TotalTokens = au.PromptTokens + au.CompletionTokens
	}
	if u.InputTokensDetails != nil {
		au.CachedTokens = u.InputTokensDetails.CachedTokens
	}
	return au
}

// responsesItemToToolCall 把 function_call / custom_tool_call item 转为内部 toolCall。
func responsesItemToToolCall(it responsesItem) (toolCall, bool) {
	switch it.Type {
	case "function_call":
		tc := toolCall{ID: it.CallID, Type: "function"}
		tc.Function.Name = it.Name
		tc.Function.Arguments = it.Arguments
		return tc, true
	case "custom_tool_call":
		// mizar 的工具都是 function；custom 兜底映射：input → arguments JSON
		tc := toolCall{ID: it.CallID, Type: "function"}
		tc.Function.Name = it.Name
		b, _ := json.Marshal(map[string]string{"input": it.Input})
		tc.Function.Arguments = string(b)
		return tc, true
	}
	return toolCall{}, false
}

// responsesToChatResp 把 Responses 响应对象转为内部 chatResp。
func responsesToChatResp(r *responsesResp) *chatResp {
	out := &chatResp{Usage: responsesUsageToAgent(r.Usage)}
	if r.Error != nil && r.Error.Message != "" {
		out.Error = &chatRespError{Message: r.Error.Message}
	}
	var sb strings.Builder
	var tcs []toolCall
	for _, it := range r.Output {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				if c.Type == "output_text" || c.Type == "text" {
					sb.WriteString(c.Text)
				}
			}
		case "function_call", "custom_tool_call":
			if tc, ok := responsesItemToToolCall(it); ok {
				tcs = append(tcs, tc)
			}
		}
	}
	fr := "stop"
	if len(tcs) > 0 {
		fr = "tool_calls"
	} else if r.Status == "incomplete" || r.Status == "failed" {
		fr = "length"
	}
	out.Choices = []chatRespChoice{{
		Index: 0,
		Message: chatRespMessage{
			Role:      "assistant",
			Content:   sb.String(),
			ToolCalls: tcs,
		},
		FinishReason: fr,
	}}
	return out
}

// responsesChat 发一次非流式 /responses 请求并转回 chatResp。
// Chat / ChatWithToolsCtx / AIChat / SummarizeMessages 在 responses 模式下共用。
func (o *OpenAI) responsesChat(ctx context.Context, req *chatReq, hc *http.Client, extraHeaders map[string]string) (*chatResp, error) {
	rreq := o.chatReqToResponses(req, false)
	body, err := json.Marshal(rreq)
	if err != nil {
		return nil, err
	}
	if hc == nil {
		hc = o.Client
	}
	url := strings.TrimSuffix(o.BaseURL, "/") + "/responses"
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	o.applyUA(httpReq)
	applySessionHeader(ctx, httpReq)
	for k, v := range extraHeaders {
		httpReq.Header.Set(k, v)
	}
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("llm status %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	var rr responsesResp
	if err := json.Unmarshal(raw, &rr); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if rr.Error != nil && rr.Error.Message != "" {
		return nil, fmt.Errorf("llm error: %s", rr.Error.Message)
	}
	out := responsesToChatResp(&rr)
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("llm: no choices")
	}
	return out, nil
}

// ---- 流式 ----

// streamResponsesCtx 走 /responses 的流式实现（语义事件）：
//
//	response.output_text.delta        → onToken(Content)
//	response.reasoning_text.delta     → onToken(Thinking)
//	response.completed / incomplete   → usage + 最终 output（以它为准补全 tool_calls）
//
// 返回值与 streamCoreCtx 完全一致（工具调用 JSON / 包装回复 / 原始 content）。
func (o *OpenAI) streamResponsesCtx(ctx context.Context, req *chatReq, wrapReply bool, onToken func(agent.StreamDelta)) (string, error) {
	rreq := o.chatReqToResponses(req, true)
	body, err := json.Marshal(rreq)
	if err != nil {
		return "", err
	}
	url := strings.TrimSuffix(o.BaseURL, "/") + "/responses"
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	o.applyUA(httpReq)
	applySessionHeader(ctx, httpReq)
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := streamHTTPClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return "", fmt.Errorf("llm status %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}

	var content, thinking strings.Builder
	toolByItem := map[string]*toolCall{}
	var toolOrder []string
	var finalTools []toolCall
	var lastFinish string
	// respond 工具调用的参数正文也要流式透传（同 openai.go 的 chat 路径）。
	respondStreams := map[string]*respondStream{}
	var lastUsage *agent.Usage

	br := bufio.NewReader(resp.Body)
	var chunks int
	for {
		line, rerr := br.ReadString('\n')
		if rerr != nil && line == "" {
			if rerr == io.EOF {
				break
			}
			diag.Logf("llm", "responses 流读取中断: chunks=%d err=%v", chunks, rerr)
			return "", fmt.Errorf("stream read: %w", rerr)
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue // 忽略 event: / 注释 / 心跳
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		chunks++
		var ev responsesEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue // 容忍非标准行
		}
		if ev.Error != nil && ev.Error.Message != "" {
			return "", fmt.Errorf("llm stream error: %s", ev.Error.Message)
		}
		if ev.Type == "error" {
			msg := ev.Message
			if msg == "" {
				msg = "unknown stream error"
			}
			return "", fmt.Errorf("llm stream error: %s", msg)
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" {
				content.WriteString(ev.Delta)
				if onToken != nil {
					onToken(agent.StreamDelta{Content: ev.Delta})
				}
			}
		case "response.reasoning_text.delta":
			if ev.Delta != "" {
				thinking.WriteString(ev.Delta)
				if onToken != nil {
					onToken(agent.StreamDelta{Thinking: ev.Delta})
				}
			}
		case "response.output_item.added":
			if ev.Item != nil {
				if tc, ok := responsesItemToToolCall(*ev.Item); ok {
					id := ev.Item.ID
					if id == "" {
						id = fmt.Sprintf("item-%d", len(toolOrder))
					}
					tcCopy := tc
					toolByItem[id] = &tcCopy
					toolOrder = append(toolOrder, id)
				}
			}
		case "response.function_call_arguments.delta":
			if tc, ok := toolByItem[ev.ItemID]; ok && ev.Delta != "" {
				tc.Function.Arguments += ev.Delta
				if tc.Function.Name == "respond" {
					rs := respondStreams[ev.ItemID]
					if rs == nil {
						rs = &respondStream{}
						respondStreams[ev.ItemID] = rs
					}
					if inc := rs.feed(tc.Function.Arguments); inc != "" && onToken != nil {
						onToken(agent.StreamDelta{Content: inc})
					}
				}
			}
		case "response.function_call_arguments.done":
			if tc, ok := toolByItem[ev.ItemID]; ok && ev.Arguments != "" {
				tc.Function.Arguments = ev.Arguments
				if tc.Function.Name == "respond" {
					rs := respondStreams[ev.ItemID]
					if rs == nil {
						rs = &respondStream{}
						respondStreams[ev.ItemID] = rs
					}
					if inc := rs.feed(tc.Function.Arguments); inc != "" && onToken != nil {
						onToken(agent.StreamDelta{Content: inc})
					}
				}
			}
		case "response.output_item.done":
			if ev.Item != nil {
				if _, ok := toolByItem[ev.Item.ID]; ok {
					if tc, ok2 := responsesItemToToolCall(*ev.Item); ok2 {
						toolByItem[ev.Item.ID] = &tc
					}
				}
			}
		case "response.completed", "response.incomplete", "response.failed":
			if r := ev.Response; r != nil {
				if u := responsesUsageToAgent(r.Usage); u != nil {
					lastUsage = u
					if onToken != nil {
						onToken(agent.StreamDelta{Usage: u})
					}
				}
				if r.Error != nil && r.Error.Message != "" {
					return "", fmt.Errorf("llm stream error: %s", r.Error.Message)
				}
				if r.Status == "incomplete" || r.Status == "failed" || ev.Type == "response.incomplete" {
					lastFinish = "length"
				}
				// 最终 response.output 为权威数据：补全 tool_calls；若没收到文本 delta，用最终文本兜底。
				if len(r.Output) > 0 {
					var tcs []toolCall
					var text strings.Builder
					for _, it := range r.Output {
						switch it.Type {
						case "message":
							for _, c := range it.Content {
								if c.Type == "output_text" || c.Type == "text" {
									text.WriteString(c.Text)
								}
							}
						case "function_call", "custom_tool_call":
							if tc, ok := responsesItemToToolCall(it); ok {
								tcs = append(tcs, tc)
							}
						}
					}
					if len(tcs) > 0 {
						finalTools = tcs
					}
					if content.Len() == 0 && text.Len() > 0 {
						content.WriteString(text.String())
						if onToken != nil {
							onToken(agent.StreamDelta{Content: text.String()})
						}
					}
				}
			}
		}
		if rerr == io.EOF {
			break
		}
	}

	// 汇总工具调用（优先用 response.completed 的最终 output）
	tcs := finalTools
	if len(tcs) == 0 {
		for _, id := range toolOrder {
			if tc := toolByItem[id]; tc != nil {
				tcs = append(tcs, *tc)
			}
		}
	}
	// respond 透传收尾：闭合协议 JSON，下游提取器才能拿到最后一段文本。
	for _, rs := range respondStreams {
		if tail := rs.finish(); tail != "" && onToken != nil {
			onToken(agent.StreamDelta{Content: tail})
		}
	}
	if lastUsage != nil {
		o.lastUsage = lastUsage
	}
	if o.lastUsage != nil {
		diag.Logf("llm", "responses 流结束: events=%d finish=%q content=%d thinking=%d toolCalls=%d prompt=%d cached=%d out=%d",
			chunks, lastFinish, content.Len(), thinking.Len(), len(tcs),
			o.lastUsage.PromptTokens, o.lastUsage.CachedTokens, o.lastUsage.CompletionTokens)
	} else {
		diag.Logf("llm", "responses 流结束: events=%d finish=%q content=%d thinking=%d toolCalls=%d",
			chunks, lastFinish, content.Len(), thinking.Len(), len(tcs))
	}

	if len(tcs) > 0 {
		return toolCallsToText(tcs, content.String()), nil
	}
	if wrapReply {
		o.markTruncated(lastFinish == "length")
		if wrapped := wrapReplyJSON(content.String()); wrapped != "" {
			return withTruncationNotice(wrapped, content.String(), lastFinish), nil
		}
	}
	return content.String(), nil
}
