package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mizar/internal/agent"
)

// writeWindowCfg 覆盖测试 HOME 下的 config.json（newProviderTestServer 已把 HOME 指到 TempDir）。
func writeWindowCfg(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(os.Getenv("HOME"), ".mizar", "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestWebStatusCtxWindowSource 状态栏 context 段要带 window / window_source：
// 2026-12-31 线上「明明设了 1M 却在 11 万就压缩」—— 根因是供应商条目的旧
// context_window=128000 压住了全局 context_window。状态栏把来源亮出来，
// 排障时一眼看出是谁卡的。
func TestWebStatusCtxWindowSource(t *testing.T) {
	srv, ts, cookies := newProviderTestServer(t)
	srv.agent.Compactor = agent.DefaultCompactor(func(ms []agent.Message) (string, error) {
		return "摘要", nil
	})
	srv.agent.Compactor.TuneForWindow(128000)

	writeWindowCfg(t, `{"model":"mock","context_window":1024000,
		"providers":[{"name":"p","base_url":"http://x/v1","model":"mock","context_window":128000}],
		"active_provider":"p"}`)

	got := getWithCookies(t, ts.URL+"/web/api/status", cookies)
	if got.code != 200 {
		t.Fatalf("status: %d %s", got.code, got.body)
	}
	var out struct {
		Context struct {
			Window       int    `json:"window"`
			WindowSource string `json:"window_source"`
			Limit        int    `json:"limit"`
		} `json:"context"`
	}
	if err := json.Unmarshal([]byte(got.body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, got.body)
	}
	if out.Context.Window != 128000 {
		t.Errorf("window=%d, want 128000（compactor 当前窗口）", out.Context.Window)
	}
	if !strings.Contains(out.Context.WindowSource, "供应商覆盖") {
		t.Errorf("window_source=%q, 应说明来自供应商覆盖", out.Context.WindowSource)
	}
	if out.Context.Limit <= 0 || out.Context.Limit >= 128000 {
		t.Errorf("limit=%d 应为 window-reserve", out.Context.Limit)
	}
}

// TestWebSettingsWindowConflictWarning 供应商覆盖窗口与全局 context_window 不一致时，
// 保存设置要回一条 warning（纯提示，不阻断保存）。
func TestWebSettingsWindowConflictWarning(t *testing.T) {
	_, ts, cookies := newProviderTestServer(t)

	// 冲突：全局 1024000 vs 供应商覆盖 128000，且当前模型（mock）无专属窗口。
	writeWindowCfg(t, `{"model":"mock","context_window":1024000,
		"providers":[{"name":"p","base_url":"http://x/v1","model":"mock","context_window":128000}],
		"active_provider":"p"}`)

	res := postJSON(t, ts.URL+"/web/api/settings", map[string]any{"thinking": "high"}, cookies)
	if res.code != 200 {
		t.Fatalf("settings POST: %d %s", res.code, res.body)
	}
	var out struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(res.body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, res.body)
	}
	if len(out.Warnings) == 0 || !strings.Contains(strings.Join(out.Warnings, " "), "供应商覆盖") {
		t.Fatalf("应返回窗口冲突 warning，got %v", out.Warnings)
	}

	// 不冲突：给当前模型配了专属窗口 → 没有 warning。
	writeWindowCfg(t, `{"model":"mock","context_window":1024000,
		"model_context_windows":{"mock":1024000},
		"providers":[{"name":"p","base_url":"http://x/v1","model":"mock","context_window":128000}],
		"active_provider":"p"}`)
	res = postJSON(t, ts.URL+"/web/api/settings", map[string]any{"thinking": "high"}, cookies)
	if res.code != 200 {
		t.Fatalf("settings POST: %d %s", res.code, res.body)
	}
	out.Warnings = nil
	if err := json.Unmarshal([]byte(res.body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, res.body)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("模型专属窗口存在时不应告警，got %v", out.Warnings)
	}
}
