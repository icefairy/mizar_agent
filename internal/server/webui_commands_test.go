package server

import (
	"strings"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// WebUI 下语义错位的斜杠命令必须被显式拒绝（此前「假成功」：回 ✓ 但历史没变）。
func TestWebUIContextCommandsRejected(t *testing.T) {
	cfg := NewConfig("127.0.0.1:0", "test-token")
	srv := New(cfg, agent.New(&mockLLM{}, testPluginManager(t)), session.New(t.TempDir()))
	if srv.web == nil {
		t.Skip("web ui disabled")
	}
	conv := srv.web.store.create("chat").ID

	for _, c := range []string{"/reset", "/new", "/session abc", "/sessions", "/fork", "/handoff", "/quit", "/mouse", "/color"} {
		out, ok := srv.dispatchWebCommand(c, conv)
		if !ok {
			t.Errorf("%s 应被识别为命令", c)
			continue
		}
		if !strings.Contains(out, "WebUI 不可用") {
			t.Errorf("%s 应被拒绝并指路，got %q", c, out)
		}
	}
	// /apikey <key> 不接受明文密钥（会落进会话历史并随上下文发给模型），只允许查看
	if out, _ := srv.dispatchWebCommand("/apikey sk-secret-123", conv); !strings.Contains(out, "不接受") {
		t.Errorf("/apikey <key> 应被拒绝，got %q", out)
	}
	if out, _ := srv.dispatchWebCommand("/apikey", conv); strings.Contains(out, "不接受") {
		t.Errorf("/apikey（查看）应允许，got %q", out)
	}
	// /queue 指路到输入区开关
	if out, _ := srv.dispatchWebCommand("/queue 你好", conv); !strings.Contains(out, "开关") {
		t.Errorf("/queue 应指路，got %q", out)
	}
	// /stop 无运行时回「没有正在运行的任务」（而不是报错）
	if out, ok := srv.dispatchWebCommand("/stop", conv); !ok || out == "" {
		t.Errorf("/stop 应有反馈，ok=%v out=%q", ok, out)
	}
}
