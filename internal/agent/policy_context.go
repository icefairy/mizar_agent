package agent

// PolicyContext 策略决策点的只读上下文快照（由 Agent 组装，避免策略蒙眼调参）。
// 只含元信息与聚合指标，不暴露完整消息历史（防策略脚本膨胀/敏感信息外泄）。
type PolicyContext struct {
	Event            string  `json:"event"`
	SessionID        string  `json:"session_id,omitempty"`
	Step             int     `json:"step"`
	EstTokens        int     `json:"est_tokens,omitempty"`
	ContextWindow    int     `json:"context_window,omitempty"`
	Model            string  `json:"model,omitempty"`
	RecentHitRate    float64 `json:"recent_hit_rate,omitempty"`
	CompactFails     int     `json:"compact_fails,omitempty"`
	KeepRecentTokens int     `json:"keep_recent_tokens,omitempty"`
	Tool             string  `json:"tool,omitempty"`
	Args             string  `json:"args,omitempty"`
}
