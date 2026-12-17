package plugins

import (
	"os"
	"path/filepath"
	"testing"
)

// 插件版本号：从源码前 40 行的 @version 注解提取。
func TestParsePluginVersion(t *testing.T) {
	src := "// anysearch.ts — 搜索插件\n// @version 2.1.0\n// 其它说明\n\nexport function tool_x(a: string) { return a; }\n"
	if got := ParsePluginVersion(src); got != "2.1.0" {
		t.Fatalf("应解析出 2.1.0，实际 %q", got)
	}
	// 没有 @version → 空串（不编造）
	if got := ParsePluginVersion("// 没有版本号\nconst x = 1;\n"); got != "" {
		t.Fatalf("未标注应返回空串: %q", got)
	}
	// 第 40 行之后的不算（避免代码里字符串误判）
	deep := "// 说明\n"
	for i := 0; i < 60; i++ {
		deep += "// filler\n"
	}
	deep += "// @version 9.9.9\n"
	if got := ParsePluginVersion(deep); got != "" {
		t.Fatalf("超过扫描窗口的 @version 不该被当元数据: %q", got)
	}
}

// Manager.PluginVersion 从磁盘读并解析。
func TestManagerPluginVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.ts"),
		[]byte("// @version 0.3.1\nexport function tool_a(){return 1;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir, nil)
	if got := m.PluginVersion("a.ts"); got != "0.3.1" {
		t.Fatalf("PluginVersion = %q, want 0.3.1", got)
	}
	if got := m.PluginVersion("missing.ts"); got != "" {
		t.Fatalf("不存在的插件应返回空串: %q", got)
	}
}
