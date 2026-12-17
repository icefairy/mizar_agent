package config

import "testing"

// TestToolInjectIsIndexDefault 工具注入默认 index（2026-12-17 从 full 改默认）。
// 与 SkillInjectIsIndex 同口径：只有显式写 "full" 才全量注入。
func TestToolInjectIsIndexDefault(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{"空值默认 index", "", true},
		{"显式 index", "index", true},
		{"大小写归一", "INDEX", true},
		{"显式 full 才全量", "full", false},
		{"FULL 也全量", "Full", false},
		{"垃圾值回退 index", "bogus", true},
	}
	for _, c := range cases {
		cfg := &Config{ToolInjectMode: c.val}
		if got := cfg.ToolInjectIsIndex(); got != c.want {
			t.Errorf("%s: ToolInjectIsIndex()=%v want %v", c.name, got, c.want)
		}
	}
	// nil 配置也按默认 index 处理（与 skill 注入一致，避免失败回退 full）
	var nilCfg *Config
	if !nilCfg.ToolInjectIsIndex() {
		t.Error("nil Config 应回退 index")
	}
}
