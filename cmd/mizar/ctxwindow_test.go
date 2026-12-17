package main

import (
	"testing"

	"mizar/internal/agent"
	"mizar/internal/config"
)

// TestApplyEffectiveWindow 按模型算生效窗口 + 同步压缩器。
func TestApplyEffectiveWindow(t *testing.T) {
	cfg := &config.Config{
		ContextWindow:       1024000,
		ModelContextWindows: map[string]int{"gpt-4o": 128000},
	}
	a := &agent.Agent{Compactor: agent.DefaultCompactor(nil)}
	win := 1024000

	// 1. 模型专属生效
	if got := applyEffectiveWindow(cfg, "gpt-4o", &win, a); got != 128000 {
		t.Errorf("gpt-4o = %d, want 128000", got)
	}
	if win != 128000 || a.Compactor.ContextWindow != 128000 {
		t.Errorf("窗口未同步: win=%d compactor=%d", win, a.Compactor.ContextWindow)
	}
	// 2. 未设置的模型回退全局
	if got := applyEffectiveWindow(cfg, "other", &win, a); got != 1024000 {
		t.Errorf("未设置的模型应回退全局，got %d", got)
	}
	if win != 1024000 {
		t.Errorf("win 应被更新为 1024000，got %d", win)
	}
	// 3. nil Compactor 不 panic
	if got := applyEffectiveWindow(cfg, "gpt-4o", &win, &agent.Agent{}); got != 128000 {
		t.Errorf("nil Compactor 场景 = %d, want 128000", got)
	}
	// 4. nil cfg 走默认值，不 panic
	if got := applyEffectiveWindow(nil, "x", &win, nil); got != config.DefaultContextWindow {
		t.Errorf("nil cfg = %d, want %d", got, config.DefaultContextWindow)
	}
}

// TestApplyModelWindows /config model_context_windows 的解析（设/删/清空/非法）。
func TestApplyModelWindows(t *testing.T) {
	cfg := &config.Config{ContextWindow: 1024000}

	// 设置两项
	if _, err := applyModelWindows(cfg, "gpt-4o=128000, qwen3-235b=262144"); err != nil {
		t.Fatalf("设置失败: %v", err)
	}
	if cfg.ModelContextWindows["gpt-4o"] != 128000 || cfg.ModelContextWindows["qwen3-235b"] != 262144 {
		t.Errorf("未正确写入: %v", cfg.ModelContextWindows)
	}

	// 展示格式可粘回去改
	if got := renderModelWindows(cfg); got != "gpt-4o=128000,qwen3-235b=262144" {
		t.Errorf("renderModelWindows = %q", got)
	}

	// 删除一项（= default）
	if _, err := applyModelWindows(cfg, "gpt-4o=default"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, ok := cfg.ModelContextWindows["gpt-4o"]; ok {
		t.Error("gpt-4o 应被删除")
	}
	if len(cfg.ModelContextWindows) != 1 {
		t.Errorf("剩余项数 = %d, want 1", len(cfg.ModelContextWindows))
	}

	// 非法值被跳过并提示，合法值仍生效
	msg, err := applyModelWindows(cfg, "a=999, b=131072") // 999 太小
	if err != nil {
		t.Fatalf("部分非法应仍成功: %v", err)
	}
	if cfg.ModelContextWindows["b"] != 131072 {
		t.Error("合法项应被写入")
	}
	if _, ok := cfg.ModelContextWindows["a"]; ok {
		t.Error("999 太小不应被写入")
	}
	if msg == "" || !contains(msg, "跳过") {
		t.Errorf("应提示跳过了非法项: %s", msg)
	}

	// 全非法 → 报错
	if _, err := applyModelWindows(cfg, "x=1"); err == nil {
		t.Error("全非法项应报错")
	}

	// 空参数 → 报错（给用法）
	if _, err := applyModelWindows(cfg, "  "); err == nil {
		t.Error("空参数应报错")
	}

	// all 清空
	if _, err := applyModelWindows(cfg, "all"); err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	if len(cfg.ModelContextWindows) != 0 {
		t.Errorf("清空后应无项: %v", cfg.ModelContextWindows)
	}
	if got := renderModelWindows(cfg); !contains(got, "未设置") {
		t.Errorf("空表应提示未设置: %q", got)
	}
}

// TestWindowSource 来源说明（排障时靠它一眼看出窗口从哪来）。
func TestWindowSource(t *testing.T) {
	cfg := &config.Config{ContextWindow: 1024000,
		ModelContextWindows: map[string]int{"gpt-4o": 128000},
		Providers:           []config.Provider{{Name: "p1", BaseURL: "http://x/v1", ContextWindow: 200000}},
		ActiveProvider:      "p1",
	}
	if got := windowSource(cfg, "gpt-4o"); !contains(got, "模型专属") {
		t.Errorf("gpt-4o 来源 = %q", got)
	}
	if got := windowSource(cfg, "other"); !contains(got, "供应商覆盖") {
		t.Errorf("other 来源 = %q", got)
	}
	noProv := &config.Config{ContextWindow: 1024000}
	if got := windowSource(noProv, "any"); !contains(got, "全局") {
		t.Errorf("来源 = %q", got)
	}
	if got := windowSource(&config.Config{}, "any"); !contains(got, "默认") {
		t.Errorf("来源 = %q", got)
	}
	if got := windowSource(nil, "any"); got == "" {
		t.Error("nil cfg 也应给出说明")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
