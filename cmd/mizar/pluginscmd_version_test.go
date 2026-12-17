package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/plugins"
)

// /plugins 列表要带版本号（没标注的显示 -）。
func TestListPluginsShowsVersion(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.ts", "// @version 1.2.3\nexport function tool_a(){return 1;}\n")
	write("b.ts", "// 没有版本\nexport function tool_b(){return 2;}\n")
	pm := plugins.NewManager(dir, nil)
	out := listPlugins(pm)
	if !strings.Contains(out, "v1.2.3") {
		t.Errorf("应显示 a.ts 的版本: %s", out)
	}
	if !strings.Contains(out, "v-") {
		t.Errorf("未标注的应显示 v-: %s", out)
	}
}
