package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkDirsSetSyncsChdirAgentsAndCallback(t *testing.T) {
	old, _ := os.Getwd()
	defer func() {
		_ = os.Chdir(old)
		workDirs.Init(old)
	}()

	target := t.TempDir()
	// t.TempDir 在 GOTMPDIR 符号链接下，统一 EvalSymlinks 与 os.Getwd 对齐
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	// 避免与上层测试并发污染全局单例：重置登记与回调
	workDirs.mu.Lock()
	workDirs.agents = map[*Agent]struct{}{}
	workDirs.onChange = nil
	workDirs.mu.Unlock()

	a1 := &Agent{WorkDir: old}
	a2 := &Agent{WorkDir: old}
	workDirs.RegisterAgent(a1)
	workDirs.RegisterAgent(a2)

	var notified string
	workDirs.SetOnChange(func(dir string) { notified = dir })

	got, err := workDirs.Set(target)
	if err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	if got != target {
		t.Fatalf("Set 返回 %q，want %q", got, target)
	}
	cwd, _ := os.Getwd()
	if cwd != target {
		t.Fatalf("进程 cwd = %q，want %q", cwd, target)
	}
	if a1.WorkDir != target || a2.WorkDir != target {
		t.Fatalf("Agent.WorkDir 未同步: %q / %q", a1.WorkDir, a2.WorkDir)
	}
	if notified != target {
		t.Fatalf("回调未触发: %q", notified)
	}

	// 同目录再 Set 不重复通知
	notified = ""
	if _, err := workDirs.Set(target); err != nil {
		t.Fatalf("重复 Set 失败: %v", err)
	}
	if notified != "" {
		t.Fatalf("同目录 Set 不应重复触发回调")
	}

	// 注销后不再同步
	workDirs.UnregisterAgent(a2)
	other := t.TempDir()
	if _, err := workDirs.Set(other); err != nil {
		t.Fatalf("Set(other) 失败: %v", err)
	}
	if a1.WorkDir != other {
		t.Fatalf("已登记 Agent 未同步到新目录")
	}
	if a2.WorkDir != target {
		t.Fatalf("已注销 Agent 不应被同步: %q", a2.WorkDir)
	}
}

func TestWorkDirsResolve(t *testing.T) {
	old, _ := os.Getwd()
	defer func() { _ = os.Chdir(old); workDirs.Init(old) }()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	workDirs.Init(root)
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(root, "f.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := workDirs.Resolve("sub")
	if err != nil || got != sub {
		t.Fatalf("相对路径 Resolve = %q, %v；want %q", got, err, sub)
	}
	if _, err := workDirs.Resolve(""); err == nil {
		t.Fatal("空路径应报错")
	}
	if _, err := workDirs.Resolve(filepath.Join(root, "missing")); err == nil {
		t.Fatal("不存在的目录应报错")
	}
	if _, err := workDirs.Resolve(f); err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("文件应报「不是目录」，got %v", err)
	}
	home, err := os.UserHomeDir()
	if err == nil {
		got, err := workDirs.Resolve("~")
		if err != nil || got != filepath.Clean(home) {
			t.Fatalf("~ Resolve = %q, %v；want %q", got, err, home)
		}
	}
}

func TestWorkDirsSyncsBgReview(t *testing.T) {
	old, _ := os.Getwd()
	defer func() {
		_ = os.Chdir(old)
		workDirs.Init(old)
		workDirs.mu.Lock()
		workDirs.agents = map[*Agent]struct{}{}
		workDirs.onChange = nil
		workDirs.mu.Unlock()
	}()
	target := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	br := NewBackgroundReview(BackgroundReviewConfig{WorkDir: old})
	a := &Agent{WorkDir: old, BgReview: br}
	workDirs.mu.Lock()
	workDirs.agents = map[*Agent]struct{}{}
	workDirs.onChange = nil
	workDirs.mu.Unlock()
	workDirs.RegisterAgent(a)
	if _, err := workDirs.Set(target); err != nil {
		t.Fatal(err)
	}
	if br.cfg.WorkDir != target {
		t.Fatalf("BgReview.WorkDir = %q，want %q", br.cfg.WorkDir, target)
	}
}
