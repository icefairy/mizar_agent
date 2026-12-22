// 策略层遥测（自演化闭环的数据源）：把每次 LLM 调用的缓存命中率与压缩结果
// 追加写 JSONL 到 ~/.mizar/logs/policy-telemetry.jsonl，供策略 ctxJSON 与
// 影子评估消费。
//
// 设计取舍（以简驭繁）：
//   - 不新增 Go 依赖、不碰 request_log 数据库：JSONL append-only，失败静默、
//     不影响主循环；策略层不需要精确计费，只需要「命中率是否稳、压缩是否有效」。
//   - 字段最小化：step / prompt_tokens / cached_tokens / hit_rate / compact_fail /
//     summary_echo_ratio / volatile_extra_len / policy_version 等。
package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"mizar/internal/config"
)

// TelemetryEvent 一条策略遥测事件。
type TelemetryEvent struct {
	Time             time.Time `json:"time"`
	SessionID        string    `json:"session_id,omitempty"`
	Step             int       `json:"step"`
	Event            string    `json:"event"` // llm_usage | compact | policy_decision
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CachedTokens     int       `json:"cached_tokens,omitempty"`
	HitRate          float64   `json:"hit_rate,omitempty"`
	CompactFail      bool      `json:"compact_fail,omitempty"`
	SummaryEchoRatio float64   `json:"summary_echo_ratio,omitempty"`
	VolatileExtraLen int       `json:"volatile_extra_len,omitempty"`
	KeepRecentTokens int       `json:"keep_recent_tokens,omitempty"`
	PolicyName       string    `json:"policy_name,omitempty"`
	PolicyVersion    string    `json:"policy_version,omitempty"`
	Decision         string    `json:"decision,omitempty"`
}

// Telemetry 线程安全的遥测记录器（追加写 JSONL）。
type Telemetry struct {
	mu   sync.Mutex
	path string
}

// NewTelemetry 创建遥测记录器，默认落盘 ~/.mizar/logs/policy-telemetry.jsonl。
func NewTelemetry(path string) *Telemetry {
	if path == "" {
		path = filepath.Join(config.ConfigDir(), "logs", "policy-telemetry.jsonl")
	}
	return &Telemetry{path: path}
}

// Emit 追加一条事件（best-effort，失败静默）。
func (t *Telemetry) Emit(ev TelemetryEvent) {
	if t == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(t.path), 0755); err != nil {
		return
	}
	f, err := os.OpenFile(t.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Path 返回遥测文件路径。
func (t *Telemetry) Path() string { return t.path }

// Recent 读取最近 limit 条事件（影子评估 / 策略指标查询用），按时间升序。
func (t *Telemetry) Recent(limit int) ([]TelemetryEvent, error) {
	if t == nil {
		return nil, nil
	}
	b, err := os.ReadFile(t.path)
	if err != nil {
		return nil, err
	}
	lines := splitLines(string(b))
	out := make([]TelemetryEvent, 0, len(lines))
	start := 0
	if limit > 0 && len(lines) > limit {
		start = len(lines) - limit
	}
	for _, ln := range lines[start:] {
		var ev TelemetryEvent
		if json.Unmarshal([]byte(ln), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out, nil
}

func splitLines(s string) []string {
	var out []string
	var cur []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			if len(cur) > 0 {
				out = append(out, string(cur))
			}
			cur = cur[:0]
			continue
		}
		cur = append(cur, s[i])
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

// Summary 汇总最近窗口的策略指标（供策略 ctxJSON 与影子评估）。
type Summary struct {
	Samples      int     `json:"samples"`
	AvgHitRate   float64 `json:"avg_hit_rate"`
	MinHitRate   float64 `json:"min_hit_rate"`
	CompactFails int     `json:"compact_fails"`
	AvgEchoRatio float64 `json:"avg_echo_ratio"`
}

// ComputeSummary 从事件切片计算聚合指标（纯函数，便于单测）。
func ComputeSummary(evs []TelemetryEvent) Summary {
	var s Summary
	var hitSum, echoSum float64
	var hitN, echoN int
	s.MinHitRate = 1
	for _, e := range evs {
		if e.Event == "llm_usage" && e.PromptTokens > 0 {
			s.Samples++
			hitSum += e.HitRate
			hitN++
			if e.HitRate < s.MinHitRate {
				s.MinHitRate = e.HitRate
			}
		}
		if e.CompactFail {
			s.CompactFails++
		}
		if e.SummaryEchoRatio > 0 {
			echoSum += e.SummaryEchoRatio
			echoN++
		}
	}
	if hitN > 0 {
		s.AvgHitRate = hitSum / float64(hitN)
	} else {
		s.MinHitRate = 0
	}
	if echoN > 0 {
		s.AvgEchoRatio = echoSum / float64(echoN)
	}
	return s
}
