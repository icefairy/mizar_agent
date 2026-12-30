package server

import (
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

func runGitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
