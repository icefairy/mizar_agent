package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// gitInfo 工作目录的版本控制状态（供 Web UI 状态栏展示，对齐 TUI 项目行）。
type gitInfo struct {
	IsGit  bool   `json:"is_git"`
	Branch string `json:"branch,omitempty"` // detached 时为短 SHA
	Dirty  int    `json:"dirty,omitempty"`  // 未提交改动条数
}

// gitCache 给 collectGitInfo 加个短 TTL 缓存：/web/api/status 每 1.5s 被前端轮询
// （多标签页还在放大），每次都 fork 2-3 个 git 进程太浪费（2026-12-30 审计）。
var gitCache struct {
	mu    sync.Mutex
	at    time.Time
	dir   string
	value gitInfo
}

const gitCacheTTL = 3 * time.Second

// collectGitInfo 采集工作目录的 git 状态（带 3s 缓存）。非仓库或 git 不可用时返回零值。
func collectGitInfo(dir string) gitInfo {
	gitCache.mu.Lock()
	if gitCache.dir == dir && time.Since(gitCache.at) < gitCacheTTL {
		v := gitCache.value
		gitCache.mu.Unlock()
		return v
	}
	gitCache.mu.Unlock()
	g := collectGitInfoUncached(dir)
	gitCache.mu.Lock()
	gitCache.dir, gitCache.at, gitCache.value = dir, time.Now(), g
	gitCache.mu.Unlock()
	return g
}

func collectGitInfoUncached(dir string) gitInfo {
	var g gitInfo
	if dir == "" || !isDir(dir) {
		return g
	}
	out, err := runGitIn(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return g // 非 git 仓库 / 无 git
	}
	g.IsGit = true
	branch := strings.TrimSpace(out)
	if branch == "HEAD" {
		if sha, err2 := runGitIn(dir, "rev-parse", "--short", "HEAD"); err2 == nil {
			branch = strings.TrimSpace(sha)
		}
	}
	g.Branch = branch
	if st, err := runGitIn(dir, "status", "--porcelain"); err == nil {
		if st = strings.TrimSpace(st); st != "" {
			g.Dirty = len(strings.Split(st, "\n"))
		}
	}
	return g
}

// shortDirPath 只保留路径末两级（对齐 TUI 项目行，避免长路径挤满一行）。
func shortDirPath(p string) string {
	trimmed := strings.TrimRight(p, "/\\")
	if trimmed == "" {
		return p
	}
	parent := filepath.Base(filepath.Dir(trimmed))
	base := filepath.Base(trimmed)
	if parent == "." || parent == base || parent == string(filepath.Separator) {
		return base
	}
	return parent + "/" + base
}

// gitCmdTimeout 单次 git 命令的执行上限。
//
// /web/api/status 每 1.5s 被前端（多标签页还在放大）轮询，3s 缓存只是降频；
// 原实现用 exec.Command 无超时，一个卡住的 git（index.lock、NFS 卡顿、超大仓库）
// 会把 handler goroutine 永久挂住——每次轮询多挂一个。
// 用变量而非 const：单测里缩短它以免拖慢测试。
var gitCmdTimeout = 3 * time.Second

// runGitIn 执行 git 命令，带硬超时。
//
// 为什么光用 exec.CommandContext 不够：git 会 fork 子进程（分页器/钩子/包装脚本），
// context 只能 kill 直接子进程，孙进程仍持有 stdout 管道 → cmd.Output() 会一直等到
// 管道关闭（实测假 git `sh -c "sleep 10"` 让 200ms 的超时拖成 10s）。
// 所以再加一层 select：超时立刻返回错误（handler 不被挂住），同时 cancel 尽力 kill，
// 悬空的 goroutine 会在 git 真正退出后自行收尾。
func runGitIn(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	type res struct {
		out string
		err error
	}
	ch := make(chan res, 1) // 带缓冲：超时后 goroutine 仍能写入并退出，不泄漏
	go func() {
		out, err := cmd.Output()
		ch <- res{string(out), err}
	}()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-ctx.Done():
		return "", fmt.Errorf("git %s 超时（%s）", strings.Join(args, " "), gitCmdTimeout)
	}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
