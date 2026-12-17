package llm

// respond 工具调用（原生 tool_calls）的流式透传。
//
// 背景（2026-12-17 实测）：agent 循环允许模型用原生 tool_calls 调 respond 作答，
// 参数形如 {"text":"..."}。这时 SSE 的 delta.content 全程为空，正文全在
// delta.tool_calls[].function.arguments 里 —— 而 OnLLMStream 只转发 Content，
// 于是 UI / IM 网关收不到任何增量，整段回答只能在本轮结束时一次性弹出
// （现象：飞书里让写长故事，最后一下子刷出一整段）。
//
// 做法：把 respond 的 arguments 增量重组成协议回复增量
// `{"action":"reply","text":"..."}`，喂给既有的 StreamTextExtractor 通路 ——
// TUI / WebUI / Server / IM 网关的消费代码一行都不用改。

import "strings"

// respondStream 把 respond 工具的参数正文转成协议回复增量。
//
// 每次喂「目前累计的完整 arguments」（而不是增量），天然免疫分片顺序问题：
// 名字可能比参数晚到，那时已有参数会被一次性补发。
type respondStream struct {
	started bool // 已开始透传（协议前缀已发）
	emitted int  // 已透传的转义正文字符数
	rawLen  int  // 上次喂进来的原文长度（没变就跳过）
}

// feed 传入累计 arguments，返回本次可透传的协议 JSON 片段（可能为空）。
func (rs *respondStream) feed(fullArgs string) string {
	if len(fullArgs) <= rs.rawLen {
		return ""
	}
	rs.rawLen = len(fullArgs)
	body := respondTextRaw(fullArgs)
	if body == "" {
		return ""
	}
	var out strings.Builder
	if !rs.started {
		rs.started = true
		out.WriteString(`{"action":"reply","text":"`)
	}
	if len(body) > rs.emitted {
		out.WriteString(body[rs.emitted:])
		rs.emitted = len(body)
	}
	return out.String()
}

// finish 收尾：闭合协议 JSON。没开始过（非 respond 调用）返回空串。
func (rs *respondStream) finish() string {
	if !rs.started {
		return ""
	}
	return `"}`
}

// respondTextRaw 从（可能半截的）respond arguments JSON 里取出 text 字段的
// **转义原文**（不解码 —— 原样塞进协议 JSON 的字符串里，由下游 StreamTextExtractor 解码）。
// 没见到 text 字段返回 ""。
func respondTextRaw(raw string) string {
	p := strings.Index(raw, `"text"`)
	if p < 0 {
		return ""
	}
	p += len(`"text"`)
	// 跳过空白与冒号，找开引号
	for p < len(raw) && (raw[p] == ' ' || raw[p] == '\t' || raw[p] == '\n' || raw[p] == '\r' || raw[p] == ':') {
		p++
	}
	if p >= len(raw) || raw[p] != '"' {
		return "" // 值还没开始到
	}
	p++ // 跳过开引号
	start := p
	for p < len(raw) {
		if raw[p] == '\\' {
			p += 2 // 跳过被转义的下一个字符
			continue
		}
		if raw[p] == '"' {
			return raw[start:p] // 字段结束
		}
		p++
	}
	return raw[start:] // 未闭合：到流末尾
}
