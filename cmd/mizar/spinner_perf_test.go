package main

import (
	"testing"

	"mizar/internal/agent"
)

// TestStreamTextVisible 流式动画让位判定：仅在流式激活且已有可见文本时为真，
// 此时 spinnerLoop 不再重复排队重绘（状态栏已隐藏 spinner，由 flushStream 接管）。
func TestStreamTextVisible(t *testing.T) {
	m := newTuiModel(&agent.Agent{}, nil, "bench", nil)
	if m.streamTextVisible() {
		t.Fatal("未激活流式时不应可见")
	}
	m.streamMu.Lock()
	m.streamActive = true
	m.extr.Feed(`{"action":"reply","text":"hello"}`)
	m.streamMu.Unlock()
	if !m.streamTextVisible() {
		t.Fatal("已有可见文本时应为真")
	}
	m.streamMu.Lock()
	m.extr.Reset()
	m.streamMu.Unlock()
	if m.streamTextVisible() {
		t.Fatal("流式已开始但尚无可见文本时不应为真")
	}
	m.streamMu.Lock()
	m.streamActive = false
	m.streamMu.Unlock()
	if m.streamTextVisible() {
		t.Fatal("流式结束后不应为真")
	}
}
