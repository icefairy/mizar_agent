package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// im_send：参数校验与「用哪份 gateway.json」的优先级（不碰网络）。
func TestIMSendToolArgValidation(t *testing.T) {
	tool := IMSendTool("")
	if tool.Name != "im_send" {
		t.Fatalf("工具名应为 im_send: %s", tool.Name)
	}
	if _, err := tool.Run(`{"text":""}`); err == nil {
		t.Fatal("空 text 应报错")
	}
	if _, err := tool.Run(`not json`); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	// 没有 gateway.json（配置不存在）时会报「没凭据」，而不是 panic
	dir := t.TempDir()
	old := os.Getenv("MIZAR_GW_CONFIG")
	os.Setenv("MIZAR_GW_CONFIG", filepath.Join(dir, "nope.json"))
	defer os.Setenv("MIZAR_GW_CONFIG", old)
	if _, err := tool.Run(`{"text":"hi"}`); err == nil {
		t.Fatal("没有凭据应报错")
	} else if !strings.Contains(err.Error(), "gw-scan") {
		t.Fatalf("错误信息应提示 -gw-scan: %v", err)
	}
}

// 配置路径优先级：显式参数 > MIZAR_GW_CONFIG > 默认。
func TestResolveGatewayConfigPriority(t *testing.T) {
	old, had := os.LookupEnv("MIZAR_GW_CONFIG")
	os.Setenv("MIZAR_GW_CONFIG", "/env/gw.json")
	defer func() {
		if had {
			os.Setenv("MIZAR_GW_CONFIG", old)
		} else {
			os.Unsetenv("MIZAR_GW_CONFIG")
		}
	}()

	if got := resolveGatewayConfig("/arg/gw.json", "/def/gw.json"); got != "/arg/gw.json" {
		t.Fatalf("显式参数优先: %q", got)
	}
	if got := resolveGatewayConfig("", "/def/gw.json"); got != "/env/gw.json" {
		t.Fatalf("其次环境变量: %q", got)
	}
	os.Unsetenv("MIZAR_GW_CONFIG")
	if got := resolveGatewayConfig("", "/def/gw.json"); got != "/def/gw.json" {
		t.Fatalf("最后是默认值: %q", got)
	}
}

func TestExpandTilde(t *testing.T) {
	home, _ := os.UserHomeDir()
	if got := expandTilde("~/x/gateway.json"); got != filepath.Join(home, "x/gateway.json") {
		t.Fatalf("~ 应展开: %q", got)
	}
	if got := expandTilde("/abs/path.json"); got != "/abs/path.json" {
		t.Fatalf("绝对路径不该改: %q", got)
	}
}
