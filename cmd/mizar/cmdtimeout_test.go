package main

import (
	"testing"
	"time"
)

// 命令超时兜底值不能被改回「几秒」：网络型命令会大面积误报「执行超时」。
func TestDefaultCmdTimeoutIsGenerous(t *testing.T) {
	if defaultCmdTimeout < 30*time.Second {
		t.Fatalf("defaultCmdTimeout 太小（%v）：网络型命令会在慢网下误报超时", defaultCmdTimeout)
	}
}

// 网络 IO 型命令必须自己声明足够的超时，不能落回默认值。
// 背景：/model 无 Timeout、/provider 写 Timeout: 0（0 的语义是「沿用调用方默认」，
// 不是「不限时」）→ 两边的网络请求都被兜底超时抢先判死。
func TestNetworkCommandsDeclareTimeout(t *testing.T) {
	mc := newModelCommand(
		"列出/切换模型",
		func() ([]string, error) { return nil, nil },
		func() string { return "" },
		func(string) (string, error) { return "", nil },
	)
	if mc.Timeout < 30*time.Second {
		t.Fatalf("/model 应声明 >=30s 的超时，实际 %v", mc.Timeout)
	}
	pc := newProviderCommand(nil, nil, nil)
	if pc.Timeout < 30*time.Second {
		t.Fatalf("/provider 应声明 >=30s 的超时，实际 %v", pc.Timeout)
	}
}
