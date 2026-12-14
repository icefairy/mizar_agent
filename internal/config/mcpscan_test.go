package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile 在临时目录下写文件（自动建目录），返回路径。
func writeScanFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// scanSetup 建临时 HOME 与 cwd，并把 HOME 指过去（让 mcpServerNames 读临时 mcp.json）。
func scanSetup(t *testing.T) (home, cwd string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	cwd = filepath.Join(root, "proj")
	for _, d := range []string{home, cwd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Setenv("HOME", home)
	return home, cwd
}

func findCand(list []MCPCandidate, name string) *MCPCandidate {
	for i := range list {
		if list[i].Conf.Name == name {
			return &list[i]
		}
	}
	return nil
}

func TestScanMCPCandidates_AllSources(t *testing.T) {
	home, cwd := scanSetup(t)

	// 1. Claude Code 用户级：根 mcpServers + 当前项目 mcpServers
	writeScanFile(t, filepath.Join(home, ".claude.json"), `{
	  "mcpServers": {"claude-global": {"command": "npx", "args": ["-y", "srv-a"], "env": {"A_KEY": "v1"}}},
	  "projects": {
	    "`+cwd+`": {"mcpServers": {"claude-proj": {"type": "http", "url": "http://127.0.0.1:9001/mcp", "headers": {"Authorization": "Bearer t"}}}},
	    "/other/dir": {"mcpServers": {"other-proj": {"command": "should-not-appear"}}}
	  }
	}`)
	// 2. 项目级 .mcp.json
	writeScanFile(t, filepath.Join(cwd, ".mcp.json"), `{"mcpServers": {"dot-mcp": {"command": "node", "args": ["srv.js"]}}}`)
	// 3. Claude Desktop（linux 路径）
	writeScanFile(t, filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"),
		`{"mcpServers": {"desktop": {"command": "uvx", "args": ["mcp-desktop"]}}}`)
	// 4. Cursor 用户级 + 项目级
	writeScanFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers": {"cursor-user": {"command": "npx", "args": ["-y", "cur"]}}}`)
	writeScanFile(t, filepath.Join(cwd, ".cursor", "mcp.json"), `{"mcpServers": {"cursor-proj": {"command": "npx", "args": ["-y", "curp"]}}}`)
	// 5. Windsurf
	writeScanFile(t, filepath.Join(home, ".codeium", "windsurf", "mcp_config.json"), `{"mcpServers": {"windsurf": {"command": "npx", "args": ["-y", "ws"]}}}`)
	// 6. VS Code 项目级 .vscode/mcp.json（servers 键，含未填的 input 占位应被跳过）
	writeScanFile(t, filepath.Join(cwd, ".vscode", "mcp.json"), `{"servers": {
	  "vscode-proj": {"type": "stdio", "command": "npx", "args": ["-y", "vsc"]},
	  "vscode-input": {"type": "stdio", "command": "npx", "args": ["-y", "${input:token}"]}
	}}`)
	// 7. Gemini CLI
	writeScanFile(t, filepath.Join(home, ".gemini", "settings.json"), `{"mcpServers": {"gemini": {"command": "npx", "args": ["-y", "gem"]}}}`)
	// 8. Codex TOML
	writeScanFile(t, filepath.Join(home, ".codex", "config.toml"), `
[mcp_servers.codex-stdio]
command = "npx"
args = ["-y", "cdx"]
env = { CDX_KEY = "val" }

[mcp_servers.codex-http]
url = "https://example.com/mcp"
http_headers = { "X-Token" = "abc" }
`)
	// 9. opencode（local 数组命令 + remote）
	writeScanFile(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{"mcp": {
	  "oc-local": {"type": "local", "command": ["npx", "-y", "oc"], "environment": {"OC_KEY": "v"}},
	  "oc-remote": {"type": "remote", "url": "https://oc.example.com/mcp"}
	}}`)

	got := ScanMCPCandidates(ScanOptions{Home: home, Cwd: cwd, GOOS: "linux"})

	want := map[string]bool{
		"claude-global": true, "claude-proj": true, "dot-mcp": true, "desktop": true,
		"cursor-user": true, "cursor-proj": true, "windsurf": true, "vscode-proj": true,
		"gemini": true, "codex-stdio": true, "codex-http": true, "oc-local": true, "oc-remote": true,
	}
	for name := range want {
		if findCand(got, name) == nil {
			t.Errorf("缺少候选 %q；实际: %v", name, candNames(got))
		}
	}
	if findCand(got, "other-proj") != nil {
		t.Error("不相关项目的 projects.<dir>.mcpServers 不应被收集")
	}
	if findCand(got, "vscode-input") != nil {
		t.Error("含 ${input:...} 占位的候选应被跳过")
	}

	if c := findCand(got, "claude-global"); len(c.Sources) != 1 || !strings.HasSuffix(c.Sources[0], ".claude.json") {
		t.Errorf("来源应记录实际配置路径: %v", c.Sources)
	}
	// 字段归一
	if c := findCand(got, "claude-global"); c.Conf.Command != "npx" || len(c.Conf.Args) != 2 || c.Conf.Env["A_KEY"] != "v1" {
		t.Errorf("claude-global 归一错误: %+v", c.Conf)
	}
	if c := findCand(got, "claude-proj"); c.Conf.URL != "http://127.0.0.1:9001/mcp" || c.Conf.Headers["Authorization"] != "Bearer t" {
		t.Errorf("claude-proj 归一错误: %+v", c.Conf)
	}
	if c := findCand(got, "codex-stdio"); c.Conf.Command != "npx" || c.Conf.Env["CDX_KEY"] != "val" {
		t.Errorf("codex-stdio 归一错误: %+v", c.Conf)
	}
	if c := findCand(got, "codex-http"); c.Conf.URL != "https://example.com/mcp" || c.Conf.Headers["X-Token"] != "abc" {
		t.Errorf("codex-http 归一错误: %+v", c.Conf)
	}
	if c := findCand(got, "oc-local"); c.Conf.Command != "npx" || len(c.Conf.Args) != 2 || c.Conf.Args[1] != "oc" || c.Conf.Env["OC_KEY"] != "v" {
		t.Errorf("oc-local 归一错误: %+v", c.Conf)
	}
	if c := findCand(got, "oc-remote"); c.Conf.URL != "https://oc.example.com/mcp" {
		t.Errorf("oc-remote 归一错误: %+v", c.Conf)
	}
}

func candNames(list []MCPCandidate) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = c.Conf.Name
	}
	return out
}

func TestScanMCPCandidates_DedupeAndExists(t *testing.T) {
	home, cwd := scanSetup(t)
	// 同名同配置出现在两个来源：合并来源，只留一条
	writeScanFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers": {"dup": {"command": "npx", "args": ["-y", "dup"]}}}`)
	writeScanFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers": {"dup": {"command": "npx", "args": ["-y", "dup"]}}}`)
	// 已存在于 mizar mcp.json 的 server 标记 Exists
	writeScanFile(t, filepath.Join(home, ".gemini", "settings.json"), `{"mcpServers": {"existing": {"command": "npx", "args": ["-y", "e"]}}}`)
	writeScanFile(t, filepath.Join(home, ".mizar", "mcp.json"), `{"mcp_servers": [{"name": "existing", "command": "npx", "args": ["-y", "e"]}]}`)

	got := ScanMCPCandidates(ScanOptions{Home: home, Cwd: cwd, GOOS: "linux"})

	dup := findCand(got, "dup")
	if dup == nil {
		t.Fatalf("缺少 dup: %v", candNames(got))
	}
	if len(dup.Sources) != 2 {
		t.Errorf("同名同配置应合并为 2 个来源，实际: %v", dup.Sources)
	}
	// 只应有一条 dup
	n := 0
	for _, c := range got {
		if c.Conf.Name == "dup" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("dup 应去重为 1 条，实际 %d 条", n)
	}
	ex := findCand(got, "existing")
	if ex == nil || !ex.Exists {
		t.Errorf("existing 应标记 Exists=true: %+v", ex)
	}
}

func TestScanMCPCandidates_EnvExpansion(t *testing.T) {
	home, cwd := scanSetup(t)
	t.Setenv("MCP_TEST_TOKEN", "secret123")
	writeScanFile(t, filepath.Join(home, ".claude.json"),
		`{"mcpServers": {"exp": {"command": "npx", "args": ["-y", "srv"], "env": {"TOKEN": "${MCP_TEST_TOKEN}", "MISSING": "${MCP_TEST_UNSET}"}}}}`)

	got := ScanMCPCandidates(ScanOptions{Home: home, Cwd: cwd, GOOS: "linux"})
	c := findCand(got, "exp")
	if c == nil {
		t.Fatalf("缺少 exp: %v", candNames(got))
	}
	if c.Conf.Env["TOKEN"] != "secret123" {
		t.Errorf("已定义变量应展开, 实际 %q", c.Conf.Env["TOKEN"])
	}
	if c.Conf.Env["MISSING"] != "${MCP_TEST_UNSET}" {
		t.Errorf("未定义变量应原样保留, 实际 %q", c.Conf.Env["MISSING"])
	}
}

func TestScanMCPCandidates_NoSources(t *testing.T) {
	home, cwd := scanSetup(t)
	got := ScanMCPCandidates(ScanOptions{Home: home, Cwd: cwd, GOOS: "linux"})
	if len(got) != 0 {
		t.Errorf("空环境不应有候选，实际: %v", candNames(got))
	}
}

func TestScanMCPCandidates_WindowsPaths(t *testing.T) {
	home, cwd := scanSetup(t)
	appData := filepath.Join(home, "AppData", "Roaming")
	writeScanFile(t, filepath.Join(appData, "Claude", "claude_desktop_config.json"),
		`{"mcpServers": {"win-desktop": {"command": "npx", "args": ["-y", "d"]}}}`)
	writeScanFile(t, filepath.Join(appData, "Code", "User", "mcp.json"),
		`{"servers": {"win-vscode": {"type": "stdio", "command": "npx", "args": ["-y", "v"]}}}`)

	got := ScanMCPCandidates(ScanOptions{Home: home, Cwd: cwd, GOOS: "windows", AppData: appData})
	if findCand(got, "win-desktop") == nil {
		t.Errorf("Windows Claude Desktop 路径未命中: %v", candNames(got))
	}
	if findCand(got, "win-vscode") == nil {
		t.Errorf("Windows VS Code 用户级路径未命中: %v", candNames(got))
	}
}
