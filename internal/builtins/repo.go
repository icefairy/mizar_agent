package builtins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"mizar/internal/plugins"
	"mizar/internal/repo"
)

// toolRepoMap 仓库地图工具：扫描项目文件结构，生成可读的 repo 地图。
func toolRepoMap() plugins.Tool {
	const desc = "生成仓库地图。Args: {path?: string, maxFiles?: number, query?: string, tokens?: number}。" +
		"不带 query = 结构视图（默认 path 当前目录）：只列顶层目录的文件数统计 + 重要文件（README/Makefile/入口等），" +
		"不逐个列文件；maxFiles 为顶层目录列出上限（默认 20）。" +
		"带 query = 按相关度排序的符号级地图（文件名/函数名/类型名 + 行号区间 + 签名），" +
		"按 tokens 预算截断（默认 1500）。何时用：先看骨架用结构视图，找「哪些文件/函数跟这个任务相关」用 query。"
	run, runInDir := dualRun(func(cwd, args string) (string, error) {
		var p struct {
			Path     string `json:"path"`
			MaxFiles int    `json:"maxFiles"`
			Query    string `json:"query"`
			Tokens   int    `json:"tokens"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil {
			// 允许纯字符串路径
			p.Path = args
		}
		if p.Path == "" {
			p.Path = "."
		}
		var rerr error
		if p.Path, rerr = resolvePath(cwd, p.Path); rerr != nil {
			return "", fmt.Errorf("repo_map: %w", rerr)
		}
		abs, err := filepath.Abs(p.Path)
		if err != nil {
			return "", fmt.Errorf("repo_map: abs: %w", err)
		}
		stat, err := os.Stat(abs)
		if err != nil {
			return "", fmt.Errorf("repo_map: %s: %v", p.Path, err)
		}
		if !stat.IsDir() {
			return "", fmt.Errorf("repo_map: %s is not a directory", p.Path)
		}
		if p.MaxFiles <= 0 {
			p.MaxFiles = 20
		}
		rm, err := repo.Build(abs)
		if err != nil {
			return "", fmt.Errorf("repo_map: build: %w", err)
		}
		// 带 query → 符号级相关度地图（走符号缓存，只重算改过的文件）
		if strings.TrimSpace(p.Query) != "" {
			rm.LoadSymbols(true)
			return rm.RenderQuery(p.Query, p.Tokens), nil
		}
		return rm.Render(p.MaxFiles), nil
	})
	return plugins.Tool{Name: "repo_map", Description: desc, Run: run, RunInDir: runInDir}
}
