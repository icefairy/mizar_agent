package config

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfigSaveLoad 配置持久化往返。
func TestConfigSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := &Config{
		BaseURL:       "http://127.0.0.1:3002/v1",
		APIKey:        "sk-test",
		Model:         "deepseek-flash",
		ThinkingLevel: "high",
		ContextWindow: 1000000,
	}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != c.BaseURL || got.Model != c.Model || got.ThinkingLevel != "high" || got.ContextWindow != 1000000 {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

// TestLoadMissing 文件不存在返回默认配置（不报错）。
func TestLoadMissing(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("missing file should not error: %v", err)
	}
	if got.Model != "" {
		t.Fatalf("default model should be empty: %+v", got)
	}
}

// TestLoadInvalid 损坏文件报错。
func TestLoadInvalid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte("{not json"), 0o644)
	if _, err := Load(p); err == nil {
		t.Fatal("corrupt config should error")
	}
}

// TestListModels 从 /v1/models 拉取模型列表。
func TestListModels(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("auth = %s", r.Header.Get("Authorization"))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "deepseek-flash", "object": "model"},
				{"id": "qwen3-35b", "object": "model"},
			},
		})
	}))
	defer ts.Close()
	models, err := ListModels(ts.URL+"/v1", "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0] != "deepseek-flash" || models[1] != "qwen3-35b" {
		t.Fatalf("models = %v", models)
	}
}

// TestProbeContextWindow 自动探测上下文窗口：
// 优先读 models 元数据，其次查预置表，最后回退默认。
func TestProbeContextWindow(t *testing.T) {
	// 1. 模型带 context_window 元数据
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "big-model", "context_window": 524288},
			},
		})
	}))
	defer ts.Close()
	if got := ProbeContextWindow(ts.URL+"/v1", "big-model", ""); got != 524288 {
		t.Fatalf("meta context = %d, want 524288", got)
	}

	// 2. 预置表命中
	if got := ProbeContextWindow("http://127.0.0.1:1/v1", "deepseek-flash", ""); got != 1000000 {
		t.Fatalf("known model context = %d, want 1000000", got)
	}

	// 3. 未知模型回退默认
	if got := ProbeContextWindow("http://127.0.0.1:1/v1", "unknown-model", ""); got != DefaultContextWindow {
		t.Fatalf("fallback context = %d, want %d", got, DefaultContextWindow)
	}
}

// TestProbeThinking 思考模式探测：带 thinking 参数请求成功 = 支持。
func TestProbeThinking(t *testing.T) {
	// 支持：返回正常 completion
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "hi"}}},
		})
	}))
	defer ts.Close()
	if ok, err := ProbeThinking(ts.URL+"/v1", "sk-test", "test-model", ""); err != nil || !ok {
		t.Fatalf("thinking probe = %v, %v; want true, nil", ok, err)
	}

	// 不支持：400
	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "thinking not supported"}})
	}))
	defer ts2.Close()
	if ok, err := ProbeThinking(ts2.URL+"/v1", "sk-test", "test-model", ""); err != nil || ok {
		t.Fatalf("thinking probe = %v, %v; want false, nil", ok, err)
	}
}

// TestProbesApplyUserAgent 模型清单/上下文/思考探测同样带自定义 UA，
// 避免 /model 列表与探测请求仍以 Go 默认 UA 打到网关。
func TestProbesApplyUserAgent(t *testing.T) {
	const want = "MizarProbe/1.0"
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		if r.URL.Path == "/v1/models" {
			json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "m", "context_window": 8000}},
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "hi"}}},
		})
	}))
	defer ts.Close()

	if _, err := ListModels(ts.URL+"/v1", "k", want); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	_ = ProbeContextWindow(ts.URL+"/v1", "m", want)
	if ok, err := ProbeThinking(ts.URL+"/v1", "k", "m", want); err != nil || !ok {
		t.Fatalf("ProbeThinking = %v, %v", ok, err)
	}
	if len(got) != 3 {
		t.Fatalf("requests = %d, want 3", len(got))
	}
	for i, ua := range got {
		if ua != want {
			t.Errorf("request %d UA = %q, want %q", i, ua, want)
		}
	}
}

// TestConfigUserAgentRoundtrip 自定义 User-Agent 持久化往返（含空格与中文）。
func TestConfigUserAgentRoundtrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	ua := "MyApp/1.0 (contact: me@example.com)"
	if err := Save(path, &Config{UserAgent: ua}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserAgent != ua {
		t.Fatalf("user_agent roundtrip = %q, want %q", got.UserAgent, ua)
	}
}

// TestConfigUserAgentOmitEmpty 未设置时不写 user_agent 字段（保持配置文件干净）。
func TestConfigUserAgentOmitEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, &Config{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "user_agent") {
		t.Fatalf("empty user_agent should be omitted, got %s", raw)
	}
}

// TestContextWindowForModel 按模型的上下文窗口：
// 模型专属（model_context_windows）→ 全局 context_window → DefaultContextWindow。
func TestContextWindowForModel(t *testing.T) {
	c := &Config{
		ContextWindow: 1024000,
		ModelContextWindows: map[string]int{
			"gpt-4o":         128000,
			"deepseek-flash": 1000000,
		},
	}
	// 1. 模型专属命中
	if got := c.ContextWindowFor("gpt-4o"); got != 128000 {
		t.Errorf("gpt-4o = %d, want 128000", got)
	}
	// 2. 未设置的模型 → 回退全局
	if got := c.ContextWindowFor("unknown-model"); got != 1024000 {
		t.Errorf("unknown-model 应回退全局 1024000，got %d", got)
	}
	// 3. 大小写不敏感（模型名大小写各端写法不一）
	if got := c.ContextWindowFor("GPT-4O"); got != 128000 {
		t.Errorf("大小写应归一，got %d", got)
	}
	// 4. 全局也没配 → 默认窗口
	empty := &Config{}
	if got := empty.ContextWindowFor("whatever"); got != DefaultContextWindow {
		t.Errorf("都未设置应回退 DefaultContextWindow=%d，got %d", DefaultContextWindow, got)
	}
	// 5. nil 配置不 panic
	var nilCfg *Config
	if got := nilCfg.ContextWindowFor("x"); got != DefaultContextWindow {
		t.Errorf("nil 配置应回退默认，got %d", got)
	}
	// 6. 空模型名 → 走全局
	if got := c.ContextWindowFor(""); got != 1024000 {
		t.Errorf("空模型名应回退全局，got %d", got)
	}
}

// TestContextWindowForModelZeroValue 映射里写了 0/负数时视为未设置，继续回退。
func TestContextWindowForModelZeroValue(t *testing.T) {
	c := &Config{ContextWindow: 200000, ModelContextWindows: map[string]int{"m": 0, "n": -1}}
	if got := c.ContextWindowFor("m"); got != 200000 {
		t.Errorf("0 应视为未设置，回退全局 200000，got %d", got)
	}
	if got := c.ContextWindowFor("n"); got != 200000 {
		t.Errorf("负数应视为未设置，回退全局 200000，got %d", got)
	}
}

// TestModelContextWindowsPersist model_context_windows 要能存能读。
func TestModelContextWindowsPersist(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	c := &Config{BaseURL: "http://x/v1", Model: "gpt-4o", ContextWindow: 1024000,
		ModelContextWindows: map[string]int{"gpt-4o": 128000}}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelContextWindows["gpt-4o"] != 128000 {
		t.Fatalf("model_context_windows 未持久化: %+v", got.ModelContextWindows)
	}
	if got.ContextWindowFor("gpt-4o") != 128000 || got.ContextWindowFor("other") != 1024000 {
		t.Fatalf("解析错误: %+v", got)
	}
}

// TestEffectiveContextWindow 优先级：模型专属 → provider 覆盖 → 全局 → 默认。
func TestEffectiveContextWindow(t *testing.T) {
	c := &Config{
		ContextWindow:       1024000,
		ModelContextWindows: map[string]int{"gpt-4o": 128000},
		Providers:           []Provider{{Name: "p1", BaseURL: "http://x/v1", ContextWindow: 200000}},
		ActiveProvider:      "p1",
	}
	// 模型专属最优先（压过 provider 与全局）
	if got := c.EffectiveContextWindow("gpt-4o", 200000); got != 128000 {
		t.Errorf("模型专属应最优先，got %d", got)
	}
	// 模型没配 → provider 覆盖
	if got := c.EffectiveContextWindow("other", 200000); got != 200000 {
		t.Errorf("模型未设置应回退 provider 覆盖，got %d", got)
	}
	// provider 也没配 → 全局
	if got := c.EffectiveContextWindow("other", 0); got != 1024000 {
		t.Errorf("provider 未设置应回退全局，got %d", got)
	}
	// 全局也没有 → 默认
	empty := &Config{}
	if got := empty.EffectiveContextWindow("x", 0); got != DefaultContextWindow {
		t.Errorf("都没设置应回退默认，got %d", got)
	}
	// ActiveProviderWindow 取当前 provider 的窗口
	if got := c.ActiveProviderWindow(); got != 200000 {
		t.Errorf("ActiveProviderWindow = %d, want 200000", got)
	}
	if got := (&Config{}).ActiveProviderWindow(); got != 0 {
		t.Errorf("无 active provider 应返回 0，got %d", got)
	}
}

// TestContextWindowSource 来源说明必须与 EffectiveContextWindow 同一套优先级口径。
func TestContextWindowSource(t *testing.T) {
	c := &Config{
		ContextWindow:       1024000,
		ModelContextWindows: map[string]int{"gpt-4o": 128000},
	}
	if got := c.ContextWindowSource("gpt-4o", 200000); !strings.Contains(got, "模型专属") {
		t.Errorf("模型专属应最先，got %q", got)
	}
	if got := c.ContextWindowSource("other", 200000); !strings.Contains(got, "供应商覆盖") {
		t.Errorf("其次provider覆盖，got %q", got)
	}
	if got := c.ContextWindowSource("other", 0); !strings.Contains(got, "全局") {
		t.Errorf("再次全局，got %q", got)
	}
	if got := (&Config{}).ContextWindowSource("x", 0); !strings.Contains(got, "默认") {
		t.Errorf("都没设应回退默认，got %q", got)
	}
	if got := (*Config)(nil).ContextWindowSource("x", 0); got == "" {
		t.Error("nil 配置也应返回非空说明")
	}
}

// TestContextWindowConflictWarning 供应商覆盖窗口与全局不一致时给提示（2026-12-31 线上坑）。
func TestContextWindowConflictWarning(t *testing.T) {
	c := &Config{
		ContextWindow:  1024000,
		Providers:      []Provider{{Name: "p1", ContextWindow: 128000}},
		ActiveProvider: "p1",
	}
	if got := c.ContextWindowConflictWarning("hy4-flash"); !strings.Contains(got, "供应商覆盖") ||
		!strings.Contains(got, "128000") {
		t.Errorf("应提示冲突，got %q", got)
	}
	// 模型专属窗口存在 → 不告警（专属优先，不会打架）
	c.ModelContextWindows = map[string]int{"hy4-flash": 1024000}
	if got := c.ContextWindowConflictWarning("hy4-flash"); got != "" {
		t.Errorf("模型专属存在时不应告警，got %q", got)
	}
	// 两者一致 → 不告警
	c2 := &Config{ContextWindow: 128000, Providers: []Provider{{Name: "p1", ContextWindow: 128000}}, ActiveProvider: "p1"}
	if got := c2.ContextWindowConflictWarning("x"); got != "" {
		t.Errorf("窗口一致时不应告警，got %q", got)
	}
}
