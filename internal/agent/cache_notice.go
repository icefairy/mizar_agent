package agent

import (
	"fmt"
	"sync/atomic"
	"time"
)

// 显著 prompt 缓存未命中提示（对齐 pi 0.80.4 的 showCacheMissNotices）。
//
// 背景：缓存命中率下跌时用户只看到"变慢了、变贵了"，却不知道原因
// （system prompt 变更、工具列表变化、切点变化都会让前缀失效）。
// 这里在单次请求命中率显著下跌时给一行提示，帮助定位。
//
// 设计要点：
//   - 需要基线：首次观测不提示（没有对比就没有"下跌"）
//   - 小 prompt 不提示：token 太少时比率噪音大（如 100 token 全 miss 无意义）
//   - 每次下跌只提示一次，恢复后再次下跌可再次提示（避免刷屏）
type CacheMissDetector struct {
	lastHitRate    float64 // 上一次命中率（0~1），-1 表示无基线
	notified       bool    // 当前这轮下跌是否已提示
	haveBase       bool
	lastNoticeTime time.Time     // 上次提示时间
	cooldown       time.Duration // 提示冷却时间（默认 60s），避免频繁刷屏

	// 水位钉死检测（2026-12-12）：命中 token 数原地不动而 prompt 还在涨。
	lastCached  int // 上一次命中的 token 数
	lastPrompt  int // 上一次的 prompt token 数
	stallStreak int // 连续「hit 冻结 + prompt 增长」的次数
}

const (
	// cacheMissMinPromptTokens 低于此 token 数的请求不参与判定（噪音大）。
	cacheMissMinPromptTokens = 5000
	// cacheMissDropThreshold 命中率下跌超过此幅度视为"显著"。
	cacheMissDropThreshold = 0.3
	// cacheMissLowRate 命中率低于此值才算问题（高位小幅波动不提示）。
	cacheMissLowRate = 0.5

	// cacheStallMinGrowth 判定「prompt 仍在增长」的最小增量。
	// 增量太小（同前缀重试）时 hit 不变是正常的，不算钉死。
	cacheStallMinGrowth = 1000
	// cacheStallFireStreak 连续多少次「hit 冻结 + prompt 增长」才提示。
	// 取 2：第一次冻结可能只是上游缓存写入延迟，连续两次才说明前缀真的接不上。
	cacheStallFireStreak = 2
)

// cacheMissNoticeEnabled 进程级开关（WebUI 设置 / config 控制）。
// 默认关闭——命中率提示只在显式开启时出现，避免噪音。
var cacheMissNoticeEnabled atomic.Bool

// SetCacheMissNoticeEnabled 设置缓存未命中提示的全局开关。
func SetCacheMissNoticeEnabled(on bool) { cacheMissNoticeEnabled.Store(on) }

// CacheMissNoticeEnabled 报告全局开关状态。
func CacheMissNoticeEnabled() bool { return cacheMissNoticeEnabled.Load() }

// NewCacheMissDetector 创建检测器。
func NewCacheMissDetector() *CacheMissDetector {
	return &CacheMissDetector{
		cooldown: 60 * time.Second,
	}
}

// Observe 观测一次请求用量；命中率显著下跌时返回提示文本，否则返回空串。
func (d *CacheMissDetector) Observe(u *Usage) string {
	if d == nil || u == nil || u.PromptTokens < cacheMissMinPromptTokens {
		return ""
	}
	// 全局开关（WebUI 设置 / TUI config）关闭时不做任何判定
	if !CacheMissNoticeEnabled() {
		return ""
	}
	rate := float64(u.CachedTokens) / float64(u.PromptTokens)

	// 水位钉死：命中 token 数原地不动，而 prompt 还在明显增长。
	//
	// 这类断裂的每步跌幅常常不足 30 个百分点（如 46k→48k 时 hit 冻结在 15k，
	// 比率从 99% 掉到 33% 后才被下面的绝对跌幅判据抓住；但若冻结发生在高水位，
	// 例如 hit 卡在 165504 而 prompt 从 168k 涨到 210k，每步跌幅只有几个点，
	// 整段会话命中率缓慢下滑却一次提示都没有）。所以单独用「hit 完全不变 +
	// prompt 在涨」做判据，连续 cacheStallFireStreak 次才报。
	stalled := false
	if d.haveBase && u.CachedTokens == d.lastCached && u.PromptTokens-d.lastPrompt >= cacheStallMinGrowth {
		d.stallStreak++
		if d.stallStreak >= cacheStallFireStreak {
			stalled = true
		}
	} else if u.CachedTokens != d.lastCached {
		d.stallStreak = 0
	}
	d.lastCached = u.CachedTokens
	d.lastPrompt = u.PromptTokens

	if !d.haveBase {
		d.haveBase = true
		d.lastHitRate = rate
		return ""
	}

	prev := d.lastHitRate
	d.lastHitRate = rate

	dropped := prev-rate >= cacheMissDropThreshold && rate < cacheMissLowRate
	if !dropped && !stalled {
		// 命中率恢复：允许下次下跌再提示
		if rate >= cacheMissLowRate {
			d.notified = false
		}
		return ""
	}
	if d.notified && time.Since(d.lastNoticeTime) < d.cooldown {
		return ""
	}
	d.notified = true
	d.lastNoticeTime = time.Now()
	if stalled && !dropped {
		return fmt.Sprintf("⚠️ 缓存命中卡在 %d tokens 不动（本次 prompt %d tokens）——本轮前缀未能接上上游缓存，更慢更贵",
			u.CachedTokens, u.PromptTokens)
	}
	return fmt.Sprintf("⚠️ 缓存命中率从 %.0f%% 跌到 %.0f%%（本次 prompt %d tokens）——上下文前缀已失效，本轮更慢更贵",
		prev*100, rate*100, u.PromptTokens)
}

// ---------------------------------------------------------------- 命中率下跌归因

// perturbationWindow 归因窗口：超过这个时间的扰动不再算到本次未命中头上。
const perturbationWindow = 2 * time.Minute

// PrefixPerturbation 是一次「可能让 prompt 前缀失效」的事件（原因 + 时间）。
type PrefixPerturbation struct {
	Reason string
	At     time.Time
}

// NotePerturbation 记录一次可能让 prompt 前缀失效的扰动（工具/技能/系统提示变更、
// 上下文压缩、tool_search 加载新工具…），供缓存未命中提示归因——
// 命中率下跌时告诉用户「大概是谁干的」，而不是只有一句「前缀已失效」。
func (a *Agent) NotePerturbation(reason string) {
	if a == nil || reason == "" {
		return
	}
	a.perturbMu.Lock()
	a.perturbations = append(a.perturbations, PrefixPerturbation{Reason: reason, At: time.Now()})
	if vs := a.affinityGuard().Violations(); len(vs) > 0 {
		last := vs[len(vs)-1]
		if time.Since(last.At) <= perturbationWindow {
			a.perturbations = append(a.perturbations, PrefixPerturbation{
				Reason: "缓存亲和违规：" + last.Reason, At: last.At,
			})
		}
	}
	if len(a.perturbations) > 8 {
		a.perturbations = a.perturbations[len(a.perturbations)-8:]
	}
	a.perturbMu.Unlock()
}

// RecentPerturbation 返回归因窗口内最近一次扰动的原因（无则空串）。
func (a *Agent) RecentPerturbation() string {
	if a == nil {
		return ""
	}
	a.perturbMu.Lock()
	defer a.perturbMu.Unlock()
	now := time.Now()
	reason := ""
	for _, p := range a.perturbations {
		if now.Sub(p.At) <= perturbationWindow {
			reason = p.Reason
		}
	}
	return reason
}
