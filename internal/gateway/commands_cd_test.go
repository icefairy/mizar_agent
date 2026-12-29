package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
)

func TestGatewayCmdCd(t *testing.T) {
	old, _ := os.Getwd()
	defer func() {
		_ = os.Chdir(old)
		agent.WorkDirs().Init(old)
		agent.WorkDirs().SetOnChange(nil)
	}()
	agent.WorkDirs().Init(old)
	agent.WorkDirs().SetOnChange(nil)

	target := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	cfgPath := filepath.Join(t.TempDir(), "gateway.json")
	g := &Gateway{cfg: &Config{}, cfgPath: cfgPath}
	s := &chatSession{g: g, ag: &agent.Agent{WorkDir: old}}

	r := g.cmdCd(s, target)
	if !r.Handled || !strings.Contains(r.Text, target) {
		t.Fatalf("cmdCd 结果异常: %+v", r)
	}
	if cwd, _ := os.Getwd(); cwd != target {
		t.Fatalf("进程 cwd = %q，want %q", cwd, target)
	}
	if s.ag.WorkDir != target {
		t.Fatalf("会话 Agent.WorkDir = %q，want %q", s.ag.WorkDir, target)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil || cfg.WorkDir != target {
		t.Fatalf("gateway.json 未写回 workdir: %q, %v", cfg.WorkDir, err)
	}
	if r := g.cmdCd(s, ""); !strings.Contains(r.Text, target) {
		t.Fatalf("/cd 空参应显示当前目录，got %q", r.Text)
	}
}

func TestGatewayHelpMentionsCd(t *testing.T) {
	g := &Gateway{cfg: &Config{}}
	if txt := g.helpText(); !strings.Contains(txt, "/cd <路径>") {
		t.Fatalf("/help 缺少 /cd 说明:\n%s", txt)
	}
}
