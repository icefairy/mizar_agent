package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
)

func TestDeriveTitle(t *testing.T) {
	msgs := []agent.Message{
		{Role: agent.RoleSystem, Content: "你是 Agent"},
		{Role: agent.RoleUser, Content: "帮我写一个 Go 函数计算平方根"},
		{Role: agent.RoleAssistant, Content: "好的，我来写..."},
	}
	got := DeriveTitle(msgs)
	want := "帮我写一个 Go 函数计算平方根"
	if got != want {
		t.Fatalf("title want %q got %q", want, got)
	}
}

func TestDeriveTitleTruncate(t *testing.T) {
	long := ""
	for i := 0; i < 100; i++ {
		long += "x"
	}
	msgs := []agent.Message{{Role: agent.RoleUser, Content: long}}
	got := DeriveTitle(msgs)
	if len(got) > 63 { // 60 + "…"
		t.Fatalf("truncated title too long: %d chars", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatal("should end with ellipsis")
	}
}

func TestDeriveTitleNoUser(t *testing.T) {
	msgs := []agent.Message{
		{Role: agent.RoleSystem, Content: "system"},
	}
	if got := DeriveTitle(msgs); got != "" {
		t.Fatalf("empty title want '', got %q", got)
	}
}

func TestTitleCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	tc, err := NewTitleCache(dir)
	if err != nil {
		t.Fatalf("NewTitleCache: %v", err)
	}
	if got := tc.Get("id1"); got != "" {
		t.Fatalf("unset want '', got %q", got)
	}
	if err := tc.Set("id1", "首条消息标题"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := tc.Get("id1"); got != "首条消息标题" {
		t.Fatalf("Get want '首条消息标题', got %q", got)
	}
	// 持久化：重载后仍存在
	tc2, err := NewTitleCache(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := tc2.Get("id1"); got != "首条消息标题" {
		t.Fatalf("reload Get want '首条消息标题', got %q", got)
	}
	// 删除
	if err := tc.Set("id1", ""); err != nil {
		t.Fatalf("Set empty: %v", err)
	}
	if got := tc.Get("id1"); got != "" {
		t.Fatalf("after delete want '', got %q", got)
	}
	// 验证 titles.json 被写入
	data, err := os.ReadFile(filepath.Join(dir, "titles.json"))
	if err != nil {
		t.Fatalf("titles.json read: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("titles.json should not be empty after a Set")
	}
}

// TestTitleCacheExpandsHomeDir 锁定「~/... 必须展开成真实家目录」这条契约。
// 回归背景：调用方把 flag 默认值 "~/.mizar/sessions" 原样传进来时，
// filepath.Join 得到相对路径，titles.json 会被静默写进
// <当前工作目录>/~/.mizar/sessions/（各仓库里真的冒出过 `~` 目录），
// 而真正的 ~/.mizar/sessions/titles.json 永远不存在——标题跨会话全部丢失。
func TestTitleCacheExpandsHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows 的 UserHomeDir 读这个

	work := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWD) }()

	tc, err := NewTitleCache("~/.mizar/sessions")
	if err != nil {
		t.Fatalf("NewTitleCache: %v", err)
	}
	if err := tc.Set("sess-1", "标题一"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := filepath.Join(home, ".mizar", "sessions", "titles.json")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("标题应写入 %s，实际不存在: %v", want, err)
	}
	// 关键断言：当前工作目录下不得出现字面量 "~" 目录
	if _, err := os.Stat(filepath.Join(work, "~")); !os.IsNotExist(err) {
		t.Fatalf("工作目录下出现了字面量 `~` 目录（err=%v）——~ 没有被展开", err)
	}

	// 重新加载应能读回（持久化闭环）
	again, err := NewTitleCache("~/.mizar/sessions")
	if err != nil {
		t.Fatalf("NewTitleCache(2): %v", err)
	}
	if got := again.Get("sess-1"); got != "标题一" {
		t.Fatalf("重新加载标题 = %q，期望 %q", got, "标题一")
	}
}

// TestExpandHomeDir 覆盖展开函数的边界：非 ~ 开头原样返回，~ 单独返回家目录。
func TestExpandHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if got := expandHomeDir("/abs/path"); got != "/abs/path" {
		t.Fatalf("绝对路径被改动: %q", got)
	}
	if got := expandHomeDir("rel/path"); got != "rel/path" {
		t.Fatalf("相对路径被改动: %q", got)
	}
	if got := expandHomeDir("~"); got != home {
		t.Fatalf("expandHomeDir(~) = %q，期望 %q", got, home)
	}
	if got, want := expandHomeDir("~/x/y"), filepath.Join(home, "x", "y"); got != want {
		t.Fatalf("expandHomeDir(~/x/y) = %q，期望 %q", got, want)
	}
}
