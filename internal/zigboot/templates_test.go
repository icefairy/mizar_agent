package zigboot

import (
	"os"
	"strings"
	"testing"
)

func TestNewMCPServerTemplate(t *testing.T) {
	dir := t.TempDir()
	p, exists, err := NewMCPServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("首次生成不应报已存在")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"tools/call", "tools/list", "initialize", "callTool"} {
		if !strings.Contains(s, want) {
			t.Errorf("模板缺少 %q", want)
		}
	}
	// 二次生成不覆盖
	_, exists2, err := NewMCPServer(dir)
	if err != nil || !exists2 {
		t.Fatalf("二次生成应返回 exists=true, err=%v exists=%v", err, exists2)
	}
}
