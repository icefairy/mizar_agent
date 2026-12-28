package gateway

// 出站消息的 markdown 渲染。
//
// 飞书的 `text` 消息不渲染 markdown（用户看到的是原始 `**bold**`、`| a | b |`）。
// 要渲染得用 `post` 消息里的 `md` 元素：
//
//	{"zh_cn":{"content":[[{"tag":"md","text":"# 标题\n**粗体** ..."}]]}}
//
// 与 Hermes（plugins/platforms/feishu/adapter.py 的 _build_markdown_post_rows）
// 同一套做法，并且同样把围栏代码块切成独立的 row——因为飞书的 md 渲染器在一个
// 大元素里遇到 ``` 时会把后面的内容吞掉，逐围栏切行才能保证代码块前后的正文都可见。

import (
	"encoding/json"
	"strings"
)

// markdownCardContent 把文本包成飞书卡片（interactive 消息，JSON 2.0 结构）的 content。
//
// 为什么用 2.0 结构：卡片 1.0 的富文本组件不支持标题/表格语法，2.0 的 markdown
// 组件才支持（回复里常带表格与标题）。config.update_multi=true 是 PATCH 原地
// 更新卡片的前提（2.0 仅支持共享卡片，即必须为 true）。
// 围栏代码块各自成一个 markdown 组件（沿用 post 的切分：避免围栏后的正文被吞）。
func markdownCardContent(text string) string {
	elements := make([]map[string]any, 0, 2)
	for _, row := range markdownPostRows(text) {
		var sb strings.Builder
		for _, part := range row {
			sb.WriteString(part["text"])
		}
		seg := sb.String()
		if strings.TrimSpace(seg) == "" {
			continue
		}
		elements = append(elements, map[string]any{"tag": "markdown", "content": seg})
	}
	if len(elements) == 0 {
		elements = append(elements, map[string]any{"tag": "markdown", "content": text})
	}
	payload := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "fill",
		},
		"body": map[string]any{"elements": elements},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// markdownPostContent 把 markdown 文本包成飞书 post 消息的 content（JSON 字符串）。
// 卡片发送被服务端拒绝时的降级形态。
func markdownPostContent(text string) string {
	payload := map[string]any{
		"zh_cn": map[string]any{
			"content": markdownPostRows(text),
		},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// markdownPostRows 把文本切成 post 的 row 列表；围栏代码块各自成一行。
func markdownPostRows(text string) [][]map[string]string {
	rows := [][]map[string]string{}
	if text == "" {
		return append(rows, []map[string]string{{"tag": "md", "text": ""}})
	}
	if !strings.Contains(text, "```") {
		return append(rows, []map[string]string{{"tag": "md", "text": text}})
	}
	var cur []string
	inFence := false
	flush := func() {
		if seg := strings.Join(cur, "\n"); strings.TrimSpace(seg) != "" {
			rows = append(rows, []map[string]string{{"tag": "md", "text": seg}})
		}
		cur = nil
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		isFence := false
		if inFence {
			isFence = trimmed == "```"
		} else {
			isFence = strings.HasPrefix(trimmed, "```") && !strings.Contains(trimmed[3:], "`")
		}
		if isFence && !inFence {
			flush() // 围栏前的正文自成一行
		}
		cur = append(cur, line)
		if isFence {
			inFence = !inFence
			if !inFence {
				flush() // 代码块自成一行
			}
		}
	}
	flush()
	if len(rows) == 0 {
		return append(rows, []map[string]string{{"tag": "md", "text": text}})
	}
	return rows
}

// looksMarkdown 判断一段文本是否含 markdown 语法（决定用 post 还是 text）。
//
// 误判代价不对称：把纯文本当 markdown 也能正常显示（md 渲染器对纯文本无害），
// 反过来才是用户看到一堆星号竖线。所以判断保守偏松。
func looksMarkdown(text string) bool {
	if strings.Contains(text, "```") || strings.Contains(text, "`") {
		return true
	}
	if strings.Contains(text, "**") || strings.Contains(text, "~~") || strings.Contains(text, "<u>") {
		return true
	}
	if strings.Contains(text, "| ---") || strings.Contains(text, "|---") {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasPrefix(t, "#"):
			return true
		case strings.HasPrefix(t, "- "), strings.HasPrefix(t, "* "), strings.HasPrefix(t, "+ "):
			return true
		case strings.HasPrefix(t, "> "), strings.HasPrefix(t, "---"):
			return true
		case strings.HasPrefix(t, "|") && strings.HasSuffix(t, "|") && strings.Count(t, "|") >= 3:
			return true
		}
		// 有序列表：1. xxx
		if i := numberedPrefix(t); i > 0 {
			return true
		}
	}
	return false
}

// numberedPrefix 行首是「数字.」或「数字)」时返回匹配长度，否则 0。
func numberedPrefix(s string) int {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(s) {
		return 0
	}
	if s[i] == '.' || s[i] == ')' {
		if i+1 < len(s) && (s[i+1] == ' ' || s[i+1] == '\t') {
			return i + 1
		}
	}
	return 0
}
