package main

import (
	"encoding/json"
	"testing"
)

// mcp_call 的参数里有个真正叫 args 的字段（转发给远端工具），
// 模型容易把整份参数再包一层 {"args": "..."}，导致顶层没有 server/tool。
// unwrapMCPArgs 应在顶层缺 server 时剥掉这层壳，正常调用不误伤。
func TestUnwrapMCPArgs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "正常调用不动",
			in:   `{"server":"hmem","tool":"memory_search","args":{"query":"x"}}`,
			want: `{"server":"hmem","tool":"memory_search","args":{"query":"x"}}`,
		},
		{
			name: "args 里塞 JSON 字符串（多包一层）",
			in:   `{"args":"{\"server\":\"hmem\",\"tool\":\"memory_search\",\"args\":{\"query\":\"x\"}}"}`,
			want: `{"server":"hmem","tool":"memory_search","args":{"query":"x"}}`,
		},
		{
			name: "args 里塞对象（多包一层）",
			in:   `{"args":{"server":"hmem","tool":"memory_stats","args":{}}}`,
			want: `{"server":"hmem","tool":"memory_stats","args":{}}`,
		},
		{
			name: "缺 server/tool 且无内层 server/tool：原样返回（交上层报错）",
			in:   `{"query":"x"}`,
			want: `{"query":"x"}`,
		},
		{
			name: "非 JSON 原样返回",
			in:   `oops`,
			want: `oops`,
		},
	}
	for _, c := range cases {
		if got := unwrapMCPArgs(c.in); got != c.want {
			t.Fatalf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

// args 字段被模型传成 JSON 字符串（而非对象）时，透传给 engine 会在
// json.Unmarshal 到 map[string]any 时报「cannot unmarshal string into Go
// value of type map[string]interface {}」。mcpArgsToString 应解一层引号。
func TestMCPArgsToString(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"对象直传", `{"query":"x"}`, `{"query":"x"}`},
		{"JSON 字符串解一层", `"{\"query\":\"x\"}"`, `{"query":"x"}`},
		{"空", ``, `{}`},
		{"null", `null`, `{}`},
		{"数组保持", `[1,2]`, `[1,2]`},
	}
	for _, c := range cases {
		if got := mcpArgsToString(json.RawMessage(c.in)); got != c.want {
			t.Fatalf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}
