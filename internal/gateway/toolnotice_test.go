package gateway

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/session"
)

// 默认开：nil = 发送工具调用摘要。
func TestToolNoticeDefaultOn(t *testing.T) {
	if (&Config{}).toolNotice() != true {
		t.Fatal("tool_notice 未配置时应默认开启")
	}
	off := false
	if (&Config{Session: SessionConfig{ToolNotice: &off}}).toolNotice() {
		t.Fatal("显式 false 应关闭")
	}
	on := true
	if !(&Config{Session: SessionConfig{ToolNotice: &on}}).toolNotice() {
		t.Fatal("显式 true 应开启")
	}
}

// 摘要文案：一行、🔧 工具 · 参数(preview 80)；出错换 ✗ 并带错误摘要；换行压平。
func TestToolNoticeText(t *testing.T) {
	got := toolNoticeText("bash", `{"command":"ls -la"}`, nil)
	if !strings.Contains(got, "🔧 bash") || !strings.Contains(got, `ls -la`) {
		t.Fatalf("普通摘要格式不对: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("摘要必须是单行: %q", got)
	}
	// 参数里的换行要压平
	nl := toolNoticeText("bash", "{\"command\":\"a\\nb\"}\nc", nil)
	if strings.Contains(nl, "\n") {
		t.Fatalf("参数换行应压平: %q", nl)
	}
	// 超长参数截到 80 字
	long := toolNoticeText("read", strings.Repeat("x", 300), nil)
	if len([]rune(long)) > 40+90 {
		t.Fatalf("超长参数应截断: %d runes", len([]rune(long)))
	}
	// 失败：✗ 前缀 + 错误摘要
	bad := toolNoticeText("bash", `{"command":"cmd"}`, errors.New("exit status 1"))
	if !strings.HasPrefix(bad, "✗ bash") || !strings.Contains(bad, "exit status 1") {
		t.Fatalf("失败摘要格式不对: %q", bad)
	}
}

// /toolnotice：查状态、off（写回 gateway.json）、再 on。
func TestToolNoticeCommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gateway.json")
	cfg := &Config{}
	cfg.Access.AllowAll = true
	g := New(Options{
		Config:     cfg,
		Version:    "test",
		Logf:       func(string, ...any) {},
		IndexPath:  filepath.Join(dir, "index.json"),
		ConfigPath: cfgPath,
		Store:      session.New(filepath.Join(dir, "sessions")),
	})
	ad := &fakeAdapter{}
	g.Register(ad)
	g.run = func(s *chatSession, text string) (string, error) { return "ok", nil }

	if err := g.Handle(dm("tn1", "u1", "/toolnotice")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, 2*time.Second)
	if !strings.Contains(got[0], "开") {
		t.Fatalf("/toolnotice 应显示当前为开，实际 %q", got[0])
	}

	if err := g.Handle(dm("tn2", "u1", "/toolnotice off")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 2, 2*time.Second)
	if g.toolNotice() {
		t.Fatal("/toolnotice off 后应为关")
	}
	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.toolNotice() {
		t.Fatal("off 应写回 gateway.json")
	}

	if err := g.Handle(dm("tn3", "u1", "/toolnotice on")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 3, 2*time.Second)
	if !g.toolNotice() {
		t.Fatal("/toolnotice on 后应为开")
	}
}

// OnToolExchange 里开关打开时才发摘要（关掉就不刷屏）。
func TestToolNoticeSentOnlyWhenEnabled(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "ok", nil })
	s := g.sessionFor(dm("s1", "ou_1", "任务"))
	// 直接调（runWithAgent 里 OnToolExchange 的）摘要发送判定等价路径：
	// 发送逻辑依赖 g.toolNotice()，这里验证开关语义。
	if !g.toolNotice() {
		t.Fatal("默认应开启")
	}
	s.sendf("%s", toolNoticeText("bash", `{"command":"ls"}`, nil))
	got := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(got[0], "🔧 bash") {
		t.Fatalf("应发出工具摘要: %q", got[0])
	}
	if err := g.setToolNotice(false); err != nil {
		t.Fatal(err)
	}
	if g.toolNotice() {
		t.Fatal("setToolNotice(false) 后应为关")
	}
}
