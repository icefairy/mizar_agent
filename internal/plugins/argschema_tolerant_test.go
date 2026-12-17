package plugins

import "testing"

// ArgsSchema 必须能从内置工具里混用的几种简化写法解析出字段。
//
// 2026-12-17（tool_inject_mode 默认 index 之后暴露的阻断问题）：
// 原来只认 `name?: type(note)` 一种写法，`参数: {names?: [string] 精确工具名,
// query?: string 关键词, limit?: int 默认 5}`（tool_search 的原描述）匹配不上
// → props 为空 → 退化成 `{args: string}` 兜底 schema → 模型照着包一层 args →
// tool_search 每轮报「需要 names 或 query」，index 模式的唯一门闩失效。
func TestArgsSchemaTolerantShapes(t *testing.T) {
	cases := []struct {
		name  string
		desc  string
		field string
		typ   string
		req   bool // 是否应出现在 required 里
	}{
		{"方括号数组 + 行尾中文说明", `参数: {names?: [string] 精确工具名, query?: string 关键词, limit?: int 默认 5}`, "names", "array", false},
		{"行尾中文说明", `参数: {query: string 关键词, limit?: int 默认 10}`, "query", "string", true},
		{"只有字段名无类型", `Args: {id}`, "id", "string", true},
		{"多个裸字段", `Args: {id, message}`, "message", "string", true},
		{"引号联合类型", `Args: {kind: 'after'|'at'|'every', prompt: string}`, "kind", "string", true},
		{"花括号 object", `参数: {name?: string, table, where:{...}}`, "where", "object", true},
		{"string[] 写法", `参数: {queries: string[] 查询词}`, "queries", "array", true},
		{"标准写法保持原样", `Args: {command: string, timeout?: number(seconds)}`, "timeout", "number", false},
	}
	for _, c := range cases {
		schema := Tool{Name: "t", Description: c.desc}.ArgsSchema()
		if schema == nil {
			t.Fatalf("%s: schema 为 nil（desc=%q）", c.name, c.desc)
		}
		props, _ := schema["properties"].(map[string]any)
		p, ok := props[c.field]
		if !ok {
			t.Fatalf("%s: 缺少字段 %q，schema=%v", c.name, c.field, schema)
		}
		pm, _ := p.(map[string]any)
		if got, _ := pm["type"].(string); got != c.typ {
			t.Errorf("%s: %s 类型 = %q，want %q", c.name, c.field, got, c.typ)
		}
		req, _ := schema["required"].([]string)
		inReq := false
		for _, r := range req {
			if r == c.field {
				inReq = true
			}
		}
		if inReq != c.req {
			t.Errorf("%s: %s required=%v，want %v（required=%v）", c.name, c.field, inReq, c.req, req)
		}
		// 绝不能退化成 {args: string} 壳
		if len(props) == 1 {
			if _, only := props["args"]; only && c.field != "args" {
				t.Fatalf("%s: 退化成 {args: string} 兜底\n%#v", c.name, schema)
			}
		}
	}
}

// tool_search 的 schema 必须直接给出 names/query/limit 三个字段：
// 它是 index 模式的唯一门闩，退化了整个按需加载就废了。
func TestArgsSchemaToolSearchShape(t *testing.T) {
	desc := "按名称或关键词搜索并加载被延迟注入的工具定义。" +
		"参数: {names?: [string] 精确工具名, query?: string 关键词, limit?: int 默认 5}。加载后本会话保持可用。"
	schema := Tool{Name: "tool_search", Description: desc}.ArgsSchema()
	props, _ := schema["properties"].(map[string]any)
	for f, want := range map[string]string{"names": "array", "query": "string", "limit": "integer"} {
		p, ok := props[f].(map[string]any)
		if !ok {
			t.Fatalf("tool_search schema 缺少 %q: %v", f, schema)
		}
		if p["type"] != want {
			t.Errorf("tool_search.%s 类型 = %v，want %s", f, p["type"], want)
		}
	}
	if req, _ := schema["required"].([]string); len(req) != 0 {
		_ = req
		t.Errorf("三个字段都可选（names 或 query 二选一，由工具实现校验），required=%v", req)
	}
}

// 一个字段都解析不出时必须返回 nil（调用方用 additionalProperties: true），
// 而不是退回 {args: string} 壳——壳会诱导模型多包一层 args。
func TestArgsSchemaUnparsableReturnsNil(t *testing.T) {
	desc := `参数: {name?|driver?+dsn?}`
	schema := (Tool{Name: "t", Description: desc}).ArgsSchema()
	if schema != nil {
		t.Fatalf("解析不出字段应返回 nil（additionalProperties: true），got %#v", schema)
	}
}
