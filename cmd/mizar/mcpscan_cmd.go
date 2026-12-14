package main

// mcpscan_cmd.go —— /mcp scan 与 /mcp import 的命令逻辑（与 TUI 交互解耦，便于单测）。
//
// /mcp scan   扫描其它客户端（Claude Code / Claude Desktop / Cursor / Windsurf /
//             VS Code / Gemini CLI / Codex / opencode）的 MCP 配置并列出候选。
// /mcp import 无参数：TUI 下弹多选选择器（见 mcpimport_picker.go）；非 TUI 打印清单。
//             带参数：/mcp import 1,3 | all | <name> [--overwrite] 直接导入。

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"mizar/internal/config"
	"mizar/internal/engine"
)

// scanMCPCandidates 扫描常见客户端的 MCP 配置。
func scanMCPCandidates() []config.MCPCandidate {
	return config.ScanMCPCandidates(config.ScanOptions{})
}

// mcpScanText 渲染候选清单（带 1 基序号，供 /mcp import <序号> 使用）。
func mcpScanText(cands []config.MCPCandidate) string {
	var sb strings.Builder
	if len(cands) == 0 {
		sb.WriteString("未发现可导入的 MCP 配置。\n")
		sb.WriteString("已检查：~/.claude.json、.mcp.json、Claude Desktop、~/.cursor/mcp.json、Windsurf、\n")
		sb.WriteString("        .vscode/mcp.json、~/.gemini/settings.json、~/.codex/config.toml、opencode.json\n")
		sb.WriteString(fmt.Sprintf("也可以直接 /mcp add <name> <url|command> 或编辑 %s", config.MCPPath()))
		return sb.String()
	}
	fmt.Fprintf(&sb, "发现 %d 个 MCP server 配置（来自其它客户端）：\n", len(cands))
	// 列宽按内容自适应
	nameW, addrW := 0, 0
	names := make([]string, len(cands))
	addrs := make([]string, len(cands))
	for i, c := range cands {
		names[i] = c.Conf.Name
		addrs[i] = mcpCandidateAddr(c.Conf)
		if len(names[i]) > nameW {
			nameW = len(names[i])
		}
		if len(addrs[i]) > addrW {
			addrW = len(addrs[i])
		}
	}
	if nameW > 24 {
		nameW = 24
	}
	if addrW > 64 {
		addrW = 64
	}
	for i, c := range cands {
		transport := "stdio"
		if c.Conf.URL != "" {
			transport = "http "
		}
		note := ""
		if c.Exists {
			note = "  [已存在]"
		}
		fmt.Fprintf(&sb, "  %2d. %-*s %s %-*s  ← %s%s\n",
			i+1, nameW, truncRunes(names[i], nameW), transport, addrW, truncRunes(addrs[i], addrW),
			strings.Join(shortenMCPPaths(c.Sources), ", "), note)
	}
	sb.WriteString("导入: /mcp import 1,3 ｜ /mcp import all ｜ TUI 下直接 /mcp import 弹多选（空格勾选，a 全选，Enter 导入）\n")
	sb.WriteString("同名已存在默认跳过，加 --overwrite 覆盖（会替换 ~/.mizar/mcp.json 里的同名配置）。")
	return sb.String()
}

// mcpCandidateAddr 候选的一行地址摘要（URL 或 command + args）。
func mcpCandidateAddr(conf engine.MCPServerConf) string {
	if conf.URL != "" {
		return conf.URL
	}
	s := conf.Command
	if len(conf.Args) > 0 {
		s += " " + strings.Join(conf.Args, " ")
	}
	return s
}

// shortenMCPPaths 把来源里的 HOME 前缀缩写成 ~，便于展示。
func shortenMCPPaths(sources []string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return sources
	}
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = strings.Replace(s, home, "~", 1)
	}
	return out
}

// truncRunes 按显示宽度截断（简单按 rune 数，超长加 …）。
func truncRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

// parseMCPImportArgs 解析 /mcp import 的参数：--overwrite（或 -f / --force）与选择项。
func parseMCPImportArgs(fields []string) (overwrite bool, sel []string) {
	for _, f := range fields {
		switch f {
		case "--overwrite", "-overwrite", "--force", "-f":
			overwrite = true
		default:
			// 支持 1,3 这种逗号分隔写法
			for _, part := range strings.Split(f, ",") {
				part = strings.TrimSpace(part)
				if part != "" {
					sel = append(sel, part)
				}
			}
		}
	}
	return overwrite, sel
}

// resolveMCPImportPicks 把选择项（1 基序号 / server 名 / all）解析为候选下标。
func resolveMCPImportPicks(cands []config.MCPCandidate, sel []string) ([]int, error) {
	if len(cands) == 0 {
		return nil, fmt.Errorf("未发现可导入的 MCP 配置")
	}
	var picks []int
	seen := map[int]bool{}
	addPick := func(i int) {
		if !seen[i] {
			seen[i] = true
			picks = append(picks, i)
		}
	}
	for _, s := range sel {
		if strings.EqualFold(s, "all") {
			for i := range cands {
				addPick(i)
			}
			continue
		}
		if n, err := strconv.Atoi(s); err == nil {
			if n < 1 || n > len(cands) {
				return nil, fmt.Errorf("序号 %d 超出范围（共 %d 个候选，可用 /mcp scan 查看）", n, len(cands))
			}
			addPick(n - 1)
			continue
		}
		// 按名字匹配（精确优先，其次唯一前缀）
		hit := -1
		for i, c := range cands {
			if c.Conf.Name == s {
				hit = i
				break
			}
		}
		if hit < 0 {
			for i, c := range cands {
				if strings.HasPrefix(c.Conf.Name, s) {
					if hit >= 0 {
						hit = -2 // 歧义
						break
					}
					hit = i
				}
			}
		}
		switch {
		case hit >= 0:
			addPick(hit)
		case hit == -2:
			return nil, fmt.Errorf("名字前缀 %q 匹配到多个候选，请写全名或用序号", s)
		default:
			return nil, fmt.Errorf("未找到候选 %q（可用 /mcp scan 查看）", s)
		}
	}
	// 按候选顺序输出，便于展示
	sort.Ints(picks)
	return picks, nil
}

// mcpImportPlan 计算导入结果（纯逻辑，便于单测）：
// 把 picks 选中的候选合并进 servers；同名且 overwrite=false 的记入 skipped。
// 返回的新切片不修改入参（写盘前只在这里合并）。
func mcpImportPlan(servers []engine.MCPServerConf, cands []config.MCPCandidate, picks []int, overwrite bool) (merged []engine.MCPServerConf, imported []string, skipped []string) {
	merged = append([]engine.MCPServerConf{}, servers...)
	idx := map[string]int{}
	for i, s := range merged {
		idx[s.Name] = i
	}
	for _, p := range picks {
		if p < 0 || p >= len(cands) {
			continue
		}
		conf := cands[p].Conf
		if i, ok := idx[conf.Name]; ok {
			if !overwrite {
				skipped = append(skipped, conf.Name)
				continue
			}
			merged[i] = conf
			imported = append(imported, conf.Name)
			continue
		}
		idx[conf.Name] = len(merged)
		merged = append(merged, conf)
		imported = append(imported, conf.Name)
	}
	return merged, imported, skipped
}

// mcpImportResultText 导入完成后的提示。
func mcpImportResultText(imported, skipped []string, path string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✓ 已导入 %d 个 MCP server（%s）：", len(imported), path)
	for _, n := range imported {
		fmt.Fprintf(&sb, "\n  + %s", n)
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&sb, "\n跳过同名 %d 个: %s（加 --overwrite 覆盖）", len(skipped), strings.Join(skipped, ", "))
	}
	sb.WriteString("\n下一步: /mcp test <name> 验证连接；HTTP 且需要授权的 server 用 /mcp auth <name>。")
	return sb.String()
}
