package agent

import (
	"regexp"
	"strconv"
)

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

// CompactFailureEchoRatio 从压缩失败文案里提取「摘要复述原文重合度」（0~1），
// 提取不到返回 0。compactor.go 的失败文案形如「重合度 85%」。
var echoRatioRe = regexp.MustCompile(`重合度\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

func CompactFailureEchoRatio(errMsg string, _ []Message) float64 {
	m := echoRatioRe.FindStringSubmatch(errMsg)
	if len(m) != 2 {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return v / 100.0
}
