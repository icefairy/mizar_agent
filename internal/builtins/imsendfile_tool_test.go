package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// im_send_file：参数校验（不碰网络）。
func TestIMSendFileToolArgValidation(t *testing.T) {
	tool := IMSendFileTool("")
	if tool.Name != "im_send_file" {
		t.Fatalf("工具名应为 im_send_file: %s", tool.Name)
	}
	if _, err := tool.Run(`not json`); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	if _, err := tool.Run(`{"path":""}`); err == nil {
		t.Fatal("空 path 应报错")
	}
	if _, err := tool.Run(`{"path":"/no/such/file/xyz"}`); err == nil {
		t.Fatal("不存在的文件应报错")
	}

	// 有文件但配置不存在 → 报「没凭据」，不是 panic
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := os.Getenv("MIZAR_GW_CONFIG")
	os.Setenv("MIZAR_GW_CONFIG", filepath.Join(dir, "nope.json"))
	defer os.Setenv("MIZAR_GW_CONFIG", old)
	if _, err := tool.Run(`{"path":"` + f + `"}`); err == nil {
		t.Fatal("没有凭据应报错")
	} else if !strings.Contains(err.Error(), "gw-scan") {
		t.Fatalf("错误信息应提示 -gw-scan: %v", err)
	}
}
