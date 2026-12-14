package plugins

import "testing"

// ArgsSchema 必须同时认英文「Args:」与中文「参数:」两种前缀。
// 内置工具两种写法混用（mcp_call 写「参数: {server: string, tool: string, args?: object}」），
// 只认英文前缀会让这些工具退化成 {args: string} 兜底 schema，
// 模型据此把参数包一层 args 传进来 → 工具实现解析不到字段直接报错。
func TestArgsSchemaChinesePrefix(t *testing.T) {
	cases := []struct {
		desc  string
		field string
	}{
		{"调用工具。参数: {server: string, tool: string, args?: object}；示例: {\"server\":\"x\"}", "server"},
		{"调用工具。Args: {server: string, tool: string, args?: object}", "server"},
		{"调用工具。参数：{query: string}", "query"}, // 全角冒号
	}
	for _, c := range cases {
		schema := Tool{Name: "t", Description: c.desc}.ArgsSchema()
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			t.Fatalf("desc %q: properties missing: %v", c.desc, schema)
		}
		if _, ok := props[c.field]; !ok {
			t.Fatalf("desc %q: 缺少字段 %q，schema=%v", c.desc, c.field, schema)
		}
		if len(props) == 1 {
			if _, only := props["args"]; only && c.field != "args" {
				t.Fatalf("desc %q: 退化成 {args: ...} 兜底，schema=%v", c.desc, schema)
			}
		}
	}
}

// mcp_call 的 schema 应把 server/tool 标为必填、args 标为可选。
func TestArgsSchemaMCPCallShape(t *testing.T) {
	desc := "调用已配置的 MCP server 上的工具。" +
		"参数: {server: string, tool: string, args?: object}；不确定工具名先调 mcp_tools。" +
		"示例: {\"server\":\"ones\",\"tool\":\"ones_whoami\",\"args\":{}}"
	schema := Tool{Name: "mcp_call", Description: desc}.ArgsSchema()
	props, _ := schema["properties"].(map[string]any)
	for _, f := range []string{"server", "tool", "args"} {
		if _, ok := props[f]; !ok {
			t.Fatalf("mcp_call schema 缺少 %q: %v", f, schema)
		}
	}
	req, _ := schema["required"].([]string)
	if len(req) != 2 {
		t.Fatalf("server/tool 应为必填，args 可选，实际 required=%v", req)
	}
}
