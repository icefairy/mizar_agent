package agent

import (
	"strings"
	"testing"
)

// 「水位钉死」是实测里最贵的一类缓存断裂：上游返回的命中 token 数**原地不动**，
// 而 prompt 还在涨。典型成因是同一会话被路由到了另一台实例/账号，那边只有
// 更早某轮的 KV 快照（如 hit 恒等于 15616 / 46208），新增的前缀一个都用不上。
//
// 这类断裂的每步跌幅往往不到 30 个百分点，原有的「单步跌幅 ≥30pp」判据抓不到，
// 于是整段会话命中率一路下滑却一次提示都没有。这组用例锁住新增的绝对水位判据。
func TestCacheMissDetectsFrozenHitWatermark(t *testing.T) {
	enableCacheMiss(t)
	d := NewCacheMissDetector()
	// 正常递进：hit 跟着 prompt 涨
	d.Observe(&Usage{PromptTokens: 60000, CachedTokens: 59000})
	d.Observe(&Usage{PromptTokens: 63000, CachedTokens: 62000})
	// 掉档：hit 冻结在 15616，prompt 已到 62077（rate 从 98% 跌到 25%，单步跌幅足够）
	got := d.Observe(&Usage{PromptTokens: 62077, CachedTokens: 15616})
	if got == "" {
		t.Fatal("水位钉死应产生提示")
	}
}

// 关键场景：钉死之后 hit 一直不动、prompt 缓慢增长，每步跌幅都很小。
// 首次掉档没被判定（这里用一次性大跳变已覆盖），后续「原地不动」必须被识别。
func TestCacheMissDetectsStalledWhileGrowing(t *testing.T) {
	enableCacheMiss(t)
	d := NewCacheMissDetector()
	d.Observe(&Usage{PromptTokens: 46000, CachedTokens: 45900}) // 基线 99.8%
	// 一次轻微掉档，跌幅 < 30pp，不触发原判据
	if got := d.Observe(&Usage{PromptTokens: 46208, CachedTokens: 40000}); got != "" {
		t.Fatalf("跌幅不足不应提示，得到 %q", got)
	}
	// 之后 hit 原地不动（钉死），prompt 持续增长 —— 前缀一个都没接上
	var got string
	for i, pt := range []int{48000, 52000, 56000, 60000} {
		if got = d.Observe(&Usage{PromptTokens: pt, CachedTokens: 40000}); got != "" {
			if i == 0 {
				t.Fatalf("首次原地不动不算钉死（可能是缓存未及时写入），第 1 次就提示了: %q", got)
			}
			break
		}
	}
	if got == "" {
		t.Fatal("hit 原地不动而 prompt 持续增长，应提示水位钉死")
	}
	if !strings.Contains(got, "缓存") {
		t.Fatalf("提示应说明是缓存问题: %q", got)
	}
}

// hit 原地不动但 prompt 几乎没涨（本轮只是重复同一前缀）不算断裂，不应提示。
func TestCacheMissNoStallWhenPromptFlat(t *testing.T) {
	enableCacheMiss(t)
	d := NewCacheMissDetector()
	d.Observe(&Usage{PromptTokens: 46000, CachedTokens: 45900})
	for i := 0; i < 5; i++ {
		if got := d.Observe(&Usage{PromptTokens: 46100, CachedTokens: 40000}); got != "" {
			t.Fatalf("prompt 未增长不应判钉死，第 %d 次得到 %q", i, got)
		}
	}
}

// 钉死提示同样受 notified/cooldown 约束：同一段钉死只提示一次，不刷屏。
func TestCacheMissStallNoticesOnce(t *testing.T) {
	enableCacheMiss(t)
	d := NewCacheMissDetector()
	d.Observe(&Usage{PromptTokens: 46000, CachedTokens: 45900})
	d.Observe(&Usage{PromptTokens: 46208, CachedTokens: 40000})
	var first string
	for _, pt := range []int{48000, 52000, 56000, 60000, 70000} {
		if got := d.Observe(&Usage{PromptTokens: pt, CachedTokens: 40000}); got != "" && first == "" {
			first = got
		}
	}
	if first == "" {
		t.Fatal("应至少提示一次")
	}
	// 已经提示过，后续同一段钉死不再重复
	if got := d.Observe(&Usage{PromptTokens: 74000, CachedTokens: 40000}); got != "" {
		t.Fatalf("同一段钉死不应重复提示，得到 %q", got)
	}
}
