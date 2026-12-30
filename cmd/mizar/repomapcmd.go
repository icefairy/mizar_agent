package main

// repomapcmd.go —— 内置 /repomap 命令：在 TUI / 经典 REPL 里直接看仓库地图。
//
// 背景：repo_map 一直是「只有 LLM 能调的 tool」，用户自己想看一眼仓库结构
// 反而要绕道让模型去调。这里补一个同源的斜杠命令，走同一套 repo.Build，
// 保证「人看到的」与「模型看到的」是同一份地图。
//
// 用法：
//
//	/repomap                    # 当前目录，列最多 20 个顶层目录
//	/repomap <dir>              # 指定目录
//	/repomap <dir> <maxDirs>    # 指定目录与顶层目录上限
//	/repomap <maxDirs>          # 只给数字 = 当前目录 + 上限

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mizar/internal/agent"
	"mizar/internal/repo"
)

// newRepoMapCommand 构造 /repomap 命令。独立函数便于单测。
func newRepoMapCommand() agent.Command {
	return agent.Command{
		Name: "repomap",
		Description: "查看仓库地图（顶层目录统计 + 重要文件）：/repomap ｜ /repomap <dir> ｜ /repomap <dir> <maxDirs> ｜ " +
			"/repomap [dir] -- <query>（符号级相关度地图，按 token 预算截断）",
		Timeout: 60 * time.Second,
		Run: func(args string) (string, error) {
			return runRepoMap(".", args)
		},
	}
}

// runRepoMap 解析参数并渲染仓库地图。base 为相对路径解析基准（通常是 cwd）。
//
// 参数语法：
//
//	/repomap                      当前目录 + 结构视图（最多 20 个顶层目录）
//	/repomap <dir> [maxDirs]      指定目录 / 顶层目录上限
//	/repomap [dir] -- <query>     符号级相关度地图（token 预算 = repo 默认 1500）
func runRepoMap(base, args string) (string, error) {
	dir := "."
	maxFiles := 20
	query := ""
	if i := strings.Index(args, "--"); i >= 0 {
		query = strings.TrimSpace(args[i+2:])
		args = args[:i]
	}
	for _, f := range strings.Fields(args) {
		if n, err := strconv.Atoi(f); err == nil && n > 0 {
			maxFiles = n
			continue
		}
		dir = f
	}
	if !filepath.IsAbs(dir) && base != "" {
		dir = filepath.Join(base, dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("repomap: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("repomap: %s: %v", dir, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("repomap: %s 不是目录", dir)
	}
	rm, err := repo.Build(abs)
	if err != nil {
		return "", fmt.Errorf("repomap: build: %w", err)
	}
	if query != "" {
		rm.LoadSymbols(true)
		return rm.RenderQuery(query, 0), nil
	}
	return rm.Render(maxFiles), nil
}

// registerRepoMapCommand 在 Agent 初始化时挂上 /repomap。
func registerRepoMapCommand(a *agent.Agent) {
	if a == nil || a.Commands == nil {
		return
	}
	a.Commands.Register(newRepoMapCommand())
}
