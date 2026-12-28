package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMarkdownPostSplitsFencedBlock(t *testing.T) {
	md := "前言\n```go\nfmt.Println(1)\n```\n尾注"
	rows := markdownPostRows(md)
	if len(rows) != 3 {
		t.Fatalf("围栏前后应切成 3 个 row，实际 %d: %#v", len(rows), rows)
	}
	if got := rows[1][0]["text"]; !strings.Contains(got, "fmt.Println(1)") {
		t.Fatalf("中间 row 应是代码块，实际 %q", got)
	}
	if rows[0][0]["tag"] != "md" {
		t.Fatalf("row 里的元素 tag 应为 md，实际 %v", rows[0][0]["tag"])
	}
}

func TestMarkdownPostPlainTextIsOneRow(t *testing.T) {
	rows := markdownPostRows("就是一句普通话")
	if len(rows) != 1 || rows[0][0]["text"] != "就是一句普通话" {
		t.Fatalf("纯文本应只有一个 row: %#v", rows)
	}
}

func TestMarkdownPostContentIsValidJSON(t *testing.T) {
	content := markdownPostContent("**粗体** 和 `code`")
	var v map[string]map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil {
		t.Fatalf("post content 不是合法 JSON: %v", err)
	}
	if _, ok := v["zh_cn"]; !ok {
		t.Fatalf("缺 zh_cn 字段: %s", content)
	}
}

func TestLooksMarkdown(t *testing.T) {
	yes := []string{
		"# 标题",
		"- 列表项",
		"1. 有序",
		"**粗体**",
		"看这个 `code`",
		"```\ncode\n```",
		"| a | b |\n|---|---|\n| 1 | 2 |",
		"> 引用",
		"---",
	}
	for _, s := range yes {
		if !looksMarkdown(s) {
			t.Errorf("应识别为 markdown: %q", s)
		}
	}
	no := []string{"你好", "今天天气不错", "mizar -gateway"}
	for _, s := range no {
		if looksMarkdown(s) {
			t.Errorf("不应识别为 markdown: %q", s)
		}
	}
}

func TestOutboundBodyUsesCard(t *testing.T) {
	mt, content := outboundBody("**粗体**")
	if mt != "interactive" {
		t.Fatalf("默认应走卡片 interactive，实际 %s", mt)
	}
	if !strings.Contains(content, `"tag":"markdown"`) {
		t.Fatalf("卡片里应有 markdown 组件: %s", content)
	}
	if !strings.Contains(content, `"schema":"2.0"`) {
		t.Fatalf("卡片应是 JSON 2.0 结构（1.0 不支持表格/标题）: %s", content)
	}
	if !strings.Contains(content, `"update_multi":true`) {
		t.Fatalf("卡片应声明 update_multi:true（PATCH 原地更新的前提）: %s", content)
	}
	mt, content = textBody("**粗体**")
	if mt != "text" || !strings.Contains(content, "**粗体**") {
		t.Fatalf("兜底应退回 text 且保留原文，实际 %s %s", mt, content)
	}
	if mt, _ := postBody("**粗体**"); mt != "post" {
		t.Fatalf("中间降级应为 post，实际 %s", mt)
	}
}
