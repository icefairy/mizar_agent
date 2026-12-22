package agent

// TelemetryEvent 策略层遥测事件（最小集，不碰 request_log 数据库）。
type TelemetryEvent struct {
	Step             int     `json:"step"`
	Event            string  `json:"event"` // llm_usage | compact
	PromptTokens     int     `json:"prompt_tokens,omitempty"`
	CachedTokens     int     `json:"cached_tokens,omitempty"`
	HitRate          float64 `json:"hit_rate,omitempty"`
	CompactFail      bool    `json:"compact_fail,omitempty"`
	SummaryEchoRatio float64 `json:"summary_echo_ratio,omitempty"`
	KeepRecentTokens int     `json:"keep_recent_tokens,omitempty"`
	VolatileExtraLen int     `json:"volatile_extra_len,omitempty"`
}
