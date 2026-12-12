package agent

import (
	"encoding/json"
	"fmt"
)

// Usage 模型 token 用量（从 LLM 响应提取，供 TUI 状态栏展示）。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
}

// UnmarshalJSON 解析 usage，并把「缓存命中 token 数」从各家的不同字段名归一化
// 到 CachedTokens。
//
// 为什么需要：CachedTokens 的 tag 只认顶层 cached_tokens，但实际上游几乎都不用它——
//   - deepseek 系 / 璇玑网关：prompt_cache_hit_tokens（同时顶层 cached_tokens 恒为 0）
//   - OpenAI 标准嵌套：prompt_tokens_details.cached_tokens
//   - 少数（如 Anthropic 协议转换）：cache_read_input_tokens
//
// 不兜底的后果是 mizar 侧 cached 恒 0：日志里 `cached=0`、TUI footer 恒显示「缓存: -」、
// CacheMissDetector 的命中率恒 0 于是「命中率下跌提示」永远不触发——命中率完全不可观测，
// 只能事后翻网关数据库反推。
//
// 优先级：顶层 cached_tokens > prompt_cache_hit_tokens > prompt_tokens_details.cached_tokens
// > cache_read_input_tokens（取第一个 > 0 的；全为 0 时保持 0，不猜）。
func (u *Usage) UnmarshalJSON(b []byte) error {
	// 别名类型避免递归调用本方法
	type plain Usage
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*u = Usage(p)

	if u.CachedTokens > 0 {
		return nil
	}
	// 只解析兜底字段，避免为常走路径引入额外结构开销
	var extra struct {
		PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
		PromptTokensDetails  *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CacheReadInputTokens int `json:"cache_read_input_tokens"`
	}
	if err := json.Unmarshal(b, &extra); err != nil {
		// 兜底字段解析失败不影响主体：usage 已经拿到了，命中数保持 0 即可
		return nil //nolint:nilerr
	}
	switch {
	case extra.PromptCacheHitTokens > 0:
		u.CachedTokens = extra.PromptCacheHitTokens
	case extra.PromptTokensDetails != nil && extra.PromptTokensDetails.CachedTokens > 0:
		u.CachedTokens = extra.PromptTokensDetails.CachedTokens
	case extra.CacheReadInputTokens > 0:
		u.CachedTokens = extra.CacheReadInputTokens
	}
	return nil
}

// UsageTracker 可选接口：如果 LLM 实现此接口，Agent 会记录每次调用的用量。
type UsageTracker interface {
	LastUsage() *Usage
}

// StatsSession 会话级统计（由 Agent 维护，TUI 读取）
type StatsSession struct {
	CumulativePromptTokens     int
	CumulativeCompletionTokens int
	CumulativeTotalTokens      int
	CumulativeCachedTokens     int
	LastPromptTokens           int
	LastCompletionTokens       int
	LastTotalTokens            int
	LastCachedTokens           int
	LastResponseDuration       float64
	LastSpeedTokensPerSec      float64
}

// CompactionInfo 压缩状态
type CompactionInfo struct {
	EstCurrentTokens int
	ContextWindow    int
	ReserveTokens    int
	CompactionLimit  int
	ProximityPct     float64
}

// ToolUsageEntry 工具使用条目（放在 agent 包避免循环 import）。
type ToolUsageEntry struct {
	Name  string
	Count int
}

// StatsDataRef 会话统计引用。
type StatsDataRef struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	EstCostUSD       float64
	RunCount         int
	AvgTurns         float64
	TopTools         []ToolUsageEntry
}

// ToInsightsData 转换为 insights 工具所需的接口。
func (s *StatsDataRef) ToInsightsData() insightsDataWrapper {
	return insightsDataWrapper{s}
}

type insightsDataWrapper struct{ s *StatsDataRef }

func (w insightsDataWrapper) TotalPromptTokens() int     { return w.s.PromptTokens }
func (w insightsDataWrapper) TotalCompletionTokens() int { return w.s.CompletionTokens }
func (w insightsDataWrapper) TotalTokens() int           { return w.s.TotalTokens }
func (w insightsDataWrapper) CachedTokens() int          { return w.s.CachedTokens }
func (w insightsDataWrapper) EstCostUSD() float64        { return w.s.EstCostUSD }
func (w insightsDataWrapper) RunCount() int              { return w.s.RunCount }
func (w insightsDataWrapper) AvgTurns() float64          { return w.s.AvgTurns }
func (w insightsDataWrapper) TopToolsText() []string {
	out := make([]string, len(w.s.TopTools))
	for i, t := range w.s.TopTools {
		out[i] = fmt.Sprintf("%s: %d calls", t.Name, t.Count)
	}
	return out
}
