package config

// mcpscan.go —— 扫描其它客户端（Claude Code / Claude Desktop / Cursor / Windsurf /
// VS Code / Gemini CLI / Codex / opencode）的 MCP 配置，供 /mcp scan 与
// /mcp import 使用。只读不写：真正落盘发生在 /mcp import 里（调用方用
// SaveMCPServers 写入 ~/.mizar/mcp.json）。
//
// 各客户端格式大同小异：核心字段都是 command/args/env 或 url/headers，差别在
// 根键名（mcpServers / servers / mcp）与少量别名（environment、http_headers、
// command 写成数组等）。这里统一归一成 engine.MCPServerConf。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"mizar/internal/engine"
)

// MCPCandidate 一条扫描到的可导入 MCP server 候选。
type MCPCandidate struct {
	Conf engine.MCPServerConf
	// Sources 发现该配置的来源（文件路径，可解析出多个来源指向同一份配置）。
	Sources []string
	// Exists 当前 ~/.mizar/mcp.json 中已有同名 server（默认跳过，--overwrite 才覆盖）。
	Exists bool
}

// ScanOptions 控制扫描范围；零值字段使用当前环境默认值（便于单测注入临时目录）。
type ScanOptions struct {
	Home    string
	Cwd     string
	GOOS    string
	AppData string // Windows 的 %APPDATA%
}

func (o ScanOptions) withDefaults() ScanOptions {
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Cwd == "" {
		o.Cwd, _ = os.Getwd()
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.AppData == "" {
		o.AppData = os.Getenv("APPDATA")
	}
	return o
}

// ScanMCPCandidates 扫描常见客户端的 MCP 配置，按发现顺序返回去重后的候选。
// 同名但配置不同的候选只保留先发现的一条（目标 mcp.json 以名字为键，无法并存）。
func ScanMCPCandidates(opts ScanOptions) []MCPCandidate {
	o := opts.withDefaults()
	existing := mcpServerNames()

	var out []MCPCandidate
	index := map[string]int{}
	add := func(conf engine.MCPServerConf, source string) {
		conf.Name = strings.TrimSpace(conf.Name)
		if conf.Name == "" || (conf.Command == "" && conf.URL == "") {
			return
		}
		if i, ok := index[conf.Name]; ok {
			out[i].Sources = appendUnique(out[i].Sources, source)
			return
		}
		index[conf.Name] = len(out)
		out = append(out, MCPCandidate{
			Conf:    conf,
			Sources: []string{source},
			Exists:  existing[conf.Name],
		})
	}

	// 1. Claude Code 用户级：~/.claude.json（根 mcpServers + 当前项目的 mcpServers）
	claudePath := filepath.Join(o.Home, ".claude.json")
	if f, ok := readJSONMap(claudePath); ok {
		collectServerMap(f["mcpServers"], claudePath, add)
		if proj := objectAt(f, "projects", o.Cwd); proj != nil {
			collectServerMap(proj["mcpServers"], claudePath, add)
		}
	}
	// 2. Claude Code 项目级：<cwd>/.mcp.json
	scanJSONServers(filepath.Join(o.Cwd, ".mcp.json"), []string{"mcpServers"}, add)

	// 3. Claude Desktop
	scanJSONServers(claudeDesktopPath(o), []string{"mcpServers"}, add)

	// 4. Cursor：用户级 + 项目级
	scanJSONServers(filepath.Join(o.Home, ".cursor", "mcp.json"), []string{"mcpServers"}, add)
	scanJSONServers(filepath.Join(o.Cwd, ".cursor", "mcp.json"), []string{"mcpServers"}, add)

	// 5. Windsurf
	scanJSONServers(filepath.Join(o.Home, ".codeium", "windsurf", "mcp_config.json"), []string{"mcpServers"}, add)

	// 6. VS Code：项目级 .vscode/mcp.json + 用户级 mcp.json（根键是 servers）
	scanJSONServers(filepath.Join(o.Cwd, ".vscode", "mcp.json"), []string{"servers", "mcpServers"}, add)
	scanJSONServers(vscodeUserMCPPath(o), []string{"servers", "mcpServers"}, add)

	// 7. Gemini CLI：~/.gemini/settings.json
	scanJSONServers(filepath.Join(o.Home, ".gemini", "settings.json"), []string{"mcpServers"}, add)

	// 8. Codex：~/.codex/config.toml 的 [mcp_servers.<name>]
	scanCodexTOML(filepath.Join(o.Home, ".codex", "config.toml"), add)

	// 9. opencode：用户级 + 项目级 opencode.json（mcp.local / mcp.remote）
	scanJSONServers(filepath.Join(o.Home, ".config", "opencode", "opencode.json"), []string{"mcp"}, add)
	scanJSONServers(filepath.Join(o.Cwd, "opencode.json"), []string{"mcp"}, add)

	return out
}

// claudeDesktopPath Claude Desktop 配置文件路径（按平台）。
func claudeDesktopPath(o ScanOptions) string {
	switch o.GOOS {
	case "darwin":
		return filepath.Join(o.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	case "windows":
		return filepath.Join(o.AppData, "Claude", "claude_desktop_config.json")
	default:
		return filepath.Join(o.Home, ".config", "Claude", "claude_desktop_config.json")
	}
}

// vscodeUserMCPPath VS Code 用户级 mcp.json 路径（按平台）。
func vscodeUserMCPPath(o ScanOptions) string {
	switch o.GOOS {
	case "darwin":
		return filepath.Join(o.Home, "Library", "Application Support", "Code", "User", "mcp.json")
	case "windows":
		return filepath.Join(o.AppData, "Code", "User", "mcp.json")
	default:
		return filepath.Join(o.Home, ".config", "Code", "User", "mcp.json")
	}
}

// mcpServerNames 当前 mizar 已配置的 MCP server 名集合（读取失败视为空）。
func mcpServerNames() map[string]bool {
	out := map[string]bool{}
	list, _, err := LoadMCPServers()
	if err != nil {
		return out
	}
	for _, s := range list {
		out[s.Name] = true
	}
	return out
}

// scanJSONServers 读一份 JSON 配置，按给定根键收集 server 定义。
func scanJSONServers(path string, keys []string, add func(engine.MCPServerConf, string)) {
	f, ok := readJSONMap(path)
	if !ok {
		return
	}
	for _, k := range keys {
		collectServerMap(f[k], path, add)
	}
}

func readJSONMap(path string) (map[string]any, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, false
	}
	return m, true
}

// objectAt 取嵌套对象 f[key1][key2]，不存在返回 nil。
func objectAt(f map[string]any, key1, key2 string) map[string]any {
	inner, ok := f[key1].(map[string]any)
	if !ok {
		return nil
	}
	out, _ := inner[key2].(map[string]any)
	return out
}

// collectServerMap 把 {"名字": {server 定义}} 收集为候选。
func collectServerMap(v any, source string, add func(engine.MCPServerConf, string)) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	// 名字排序后遍历：候选顺序必须稳定（/mcp import 按序号选择）。
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		dm, ok := m[name].(map[string]any)
		if !ok {
			continue
		}
		if conf, ok := mcpConfFromMap(name, dm); ok {
			add(conf, source)
		}
	}
}

// mcpConfFromMap 把一份客户端 server 定义归一成 engine.MCPServerConf。
// 覆盖格式：
//   - Claude Code / Desktop / Cursor / Windsurf / Gemini：command/args/env 或 url/headers
//   - VS Code：type stdio/http + command/url
//   - opencode：type local/remote，command 为数组，环境变量键叫 environment
func mcpConfFromMap(name string, m map[string]any) (engine.MCPServerConf, bool) {
	conf := engine.MCPServerConf{Name: name}
	switch cmd := m["command"].(type) {
	case string:
		conf.Command = expandMCPVars(cmd)
		conf.Args = expandArgs(m["args"])
	case []any:
		// opencode：command: ["npx", "-y", "..."]
		parts := toStringList(cmd)
		if len(parts) > 0 {
			conf.Command = expandMCPVars(parts[0])
			conf.Args = expandList(parts[1:])
		}
	}
	if conf.Command == "" {
		if u := firstString(m, "url", "serverUrl"); u != "" {
			conf.URL = expandMCPVars(u)
		}
	}
	if env := firstMap(m, "env", "environment"); len(env) > 0 {
		conf.Env = make(map[string]string, len(env))
		for k, v := range env {
			conf.Env[k] = expandMCPVars(anyToString(v))
		}
	}
	if h := firstMap(m, "headers", "http_headers", "httpHeaders"); len(h) > 0 {
		conf.Headers = make(map[string]string, len(h))
		for k, v := range h {
			conf.Headers[k] = expandMCPVars(anyToString(v))
		}
	}
	// Codex 的 bearer_token_env_var：从环境变量取 Bearer token 拼 Authorization。
	if k := firstString(m, "bearer_token_env_var"); k != "" && conf.Headers["Authorization"] == "" {
		if v := os.Getenv(k); v != "" {
			if conf.Headers == nil {
				conf.Headers = map[string]string{}
			}
			conf.Headers["Authorization"] = "Bearer " + v
		}
	}
	// VS Code 的 ${input:xxx} 占位需要用户交互填写，导入后也跑不起来，直接跳过。
	for _, v := range append(append([]string{conf.Command, conf.URL}, conf.Args...), mapValues(conf.Env)...) {
		if strings.Contains(v, "${input:") {
			return conf, false
		}
	}
	return conf, conf.Command != "" || conf.URL != ""
}

// scanCodexTOML 读取 ~/.codex/config.toml 的 [mcp_servers.<name>]。
func scanCodexTOML(path string, add func(engine.MCPServerConf, string)) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var f struct {
		MCPServers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &f); err != nil {
		return
	}
	names := make([]string, 0, len(f.MCPServers))
	for name := range f.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if conf, ok := mcpConfFromMap(name, f.MCPServers[name]); ok {
			add(conf, path)
		}
	}
}

var mcpVarRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandMCPVars 展开 ${VAR}（Claude Code 等客户端的写法）；变量未定义时原样保留，
// 让用户导入后在配置里一眼看出缺哪个环境变量。
func expandMCPVars(s string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	return mcpVarRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[2 : len(m)-1]
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return m
	})
}

func expandArgs(v any) []string {
	switch t := v.(type) {
	case []any:
		return expandList(toStringList(t))
	case string:
		return expandList(strings.Fields(t))
	}
	return nil
}

func expandList(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = expandMCPVars(s)
	}
	return out
}

func toStringList(v []any) []string {
	out := make([]string, 0, len(v))
	for _, e := range v {
		out = append(out, anyToString(e))
	}
	return out
}

func anyToString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(mustJSON(v)), `"`))
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func firstMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if mm, ok := m[k].(map[string]any); ok && len(mm) > 0 {
			return mm
		}
	}
	return nil
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func appendUnique(list []string, v string) []string {
	for _, e := range list {
		if e == v {
			return list
		}
	}
	return append(list, v)
}
