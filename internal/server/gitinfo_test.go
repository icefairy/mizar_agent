package server

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// runGitIn 必须有超时：一个卡住的 git（index.lock / NFS / 超大仓库）会把
// /web/api/status 的 handler goroutine 永久挂住（前端每 1.5s 又再打一次）。
func TestRunGitInTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("依赖 sh 假 git 脚本")
	}
	// 假 git：睡 10 秒（模拟卡住的 git）
	fake := t.TempDir()
	script := filepath.Join(fake, "git")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))

	old := gitCmdTimeout
	gitCmdTimeout = 200 * time.Millisecond
	defer func() { gitCmdTimeout = old }()

	start := time.Now()
	if _, err := runGitIn(t.TempDir(), "status"); err == nil {
		t.Fatal("卡住的 git 应超时报错")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("runGitIn 未按超时返回，耗时 %v", d)
	}
}

// git 正常时行为不变（仍能拿到输出）。
func TestRunGitInNormal(t *testing.T) {
	out, err := runGitIn(t.TempDir(), "--version")
	if err != nil {
		t.Skipf("环境无 git: %v", err)
	}
	if out == "" {
		t.Fatal("git --version 无输出")
	}
}
