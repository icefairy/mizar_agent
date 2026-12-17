package plugins

import (
	"regexp"
	"strings"
)

// 从 Tool.Description 中解析 Args 模式生成 JSON Schema，供 OpenAI function calling 使用。
// Description 约定格式（对模型友好，同时可编程解析）：
//
//	"Args: {command: string, timeout?: number(seconds)}"
//
// 支持：
//   - 字段名: string/number/integer/boolean/array/object/any
//   - 可选字段：名后加 ?（如 timeout?）
//   - 可读注释：(seconds)、(number) 等括号内容作为 description 补充
//   - 顶层参数名省略时的隐式 {args: ...} 兜底
//
// 前缀同时认「Args:」与中文「参数:」——内置工具两种写法混用（mcp_call 写的是
// 「参数: {server: string, tool: string, args?: object}」），只认英文前缀会让
// 这些工具退化到 {args: string} 兜底 schema，模型据此把参数包一层 args 传进来，
// 工具实现解析不到字段就整轮失败（实测 mcp_call 反复报「需要 server 与 tool」）。

var argsRe = regexp.MustCompile(`(?s)(?:Args|参数)\s*[:：]\s*\{([^}]*)\}`)

// typeHintRe 匹配「名字: 类型(注释)」这种标准写法（保留给其它调用方/文档用）。
var typeHintRe = regexp.MustCompile(`^\s*(\w+)\??\s*:\s*(\w+)(?:\(([^)]*)\))?\s*$`)

// fieldNameRe 字段名必须是标识符（`name?|driver?+dsn?` 这类说明文字不算字段）。
var fieldNameRe = regexp.MustCompile(`^\w+$`)

// parseField 解析 Args 模式里的单个字段，兼容内置工具里混用的几种写法：
//
//	timeout?: number(seconds)      带类型 + 括号注释
//	query: string 关键词            带类型 + 行尾说明
//	names?: [string] 精确工具名     方括号数组类型
//	kind: 'after'|'at'|'every'      引号联合类型 → string
//	id / text / command            省略类型（只有字段名）
//	where: {...}                   花括号 → object
//
// 解析不出字段名时 ok=false（调用方跳过该段）。
//
// 为什么不能只靠 typeHintRe：很多内置工具的描述写成 `Args: {id}`、
// `参数: {names?: [string] 精确工具名, ...}`，正则匹配不上 → props 为空 →
// 整个工具退化成 `{args: string}` 兜底 schema。模型照着自己包一层
// `{"args":"{...}"}` 传进来，而工具实现是按扁平字段 Unmarshal 的 ——
// tool_search 因此整轮报「需要 names 或 query」，index 模式的唯一门闩失效。
func parseField(part string) (name, typ, note string, optional, ok bool) {
	s := strings.TrimSpace(part)
	if s == "" {
		return
	}
	head, rest := s, ""
	if i := strings.IndexAny(s, ":："); i >= 0 {
		sep := 1
		if strings.HasPrefix(s[i:], "：") {
			sep = len("：")
		}
		head, rest = s[:i], strings.TrimSpace(s[i+sep:])
	}
	head = strings.TrimSpace(head)
	if strings.HasSuffix(head, "?") {
		optional = true
		head = strings.TrimSpace(strings.TrimSuffix(head, "?"))
	}
	if !fieldNameRe.MatchString(head) {
		return
	}
	name, ok = head, true
	switch {
	case rest == "":
		typ = "string"
	case strings.HasPrefix(rest, "{"):
		typ = "object"
	case strings.HasPrefix(rest, "["):
		typ = "array" // [string] 精确工具名
	default:
		tok := rest
		if i := strings.IndexAny(rest, " \t\n("); i >= 0 {
			tok = rest[:i]
		}
		typ = normType(tok)
		note = strings.TrimSpace(rest[len(tok):])
		note = strings.TrimSpace(strings.Trim(note, "()"))
	}
	return
}

// normType 归一化类型写法：string[] / [string] → array，引号联合 → string。
func normType(tok string) string {
	t := strings.TrimSpace(tok)
	if t == "" {
		return "string"
	}
	if strings.HasSuffix(t, "[]") || (strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]")) {
		return "array"
	}
	if strings.ContainsAny(t, `"'|`) {
		return "string"
	}
	return jsonType(t)
}

// ArgsSchema 从 Description 提取 Args JSON Schema；解析失败返回 nil。
func (t Tool) ArgsSchema() map[string]any {
	m := argsRe.FindStringSubmatch(t.Description)
	if len(m) < 2 {
		return nil
	}
	inner := m[1]
	if strings.TrimSpace(inner) == "" {
		// 「参数: {}」这类无参工具：返回 nil，让调用方用 additionalProperties: true，
		// 而不是退化成必填的 {args: string} 壳。
		return nil
	}
	props := map[string]any{}
	var required []string
	for _, part := range splitTopLevel(inner) {
		name, typ, note, optional, ok := parseField(part)
		if !ok {
			continue
		}
		props[name] = map[string]any{
			"type":        typ,
			"description": fieldDesc(name, note),
		}
		if !optional {
			required = append(required, name)
		}
	}
	if len(props) == 0 {
		// Args 段匹配到了但一个字段都解析不出（如 `参数: {name?|driver?+dsn?}`
		// 这种说明性写法）：返回 nil，让调用方用 additionalProperties: true。
		// **不要**退回 {args: string} 壳——那会诱导模型把参数包一层 args，
		// 而工具实现是按扁平字段 Unmarshal 的，必然整轮报错。
		return nil
	}
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	} else {
		out["additionalProperties"] = true
	}
	return out
}

func jsonType(t string) string {
	switch strings.ToLower(t) {
	case "string", "str", "text", "path", "pattern", "command":
		return "string"
	case "number", "float", "double":
		return "number"
	case "integer", "int", "limit", "offset", "count":
		return "integer"
	case "boolean", "bool":
		return "boolean"
	case "array", "list", "[]":
		return "array"
	case "object", "json", "map":
		return "object"
	default:
		return "string"
	}
}

func fieldDesc(name, note string) string {
	if note != "" {
		return strings.TrimSpace(note)
	}
	return "Parameter " + name
}

// splitTopLevel 按顶层逗号分割（不含括号内的逗号）
func splitTopLevel(s string) []string {
	var parts []string
	depth := 0
	var cur strings.Builder
	for _, r := range s {
		switch r {
		case '{', '(':
			depth++
		case '}', ')':
			depth--
		}
		if r == ',' && depth == 0 {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
