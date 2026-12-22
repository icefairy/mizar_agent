// 影子评估（自演化闭环的门禁）：候选策略不直接生效，先在历史遥测上回放，
// 与当前基线对比，达标才允许 promote。
//
// 设计取舍（大道至简）：
//   - 不做 LLM 级回放（贵且不确定）：基于 policy-telemetry.jsonl 的真实样本，
//     用候选策略的 policy_llm_request 决策模拟「每步会注入多少 volatile 文本」，
//     结合历史命中率做保守估计 + 不变量硬门禁。
//   - 硬门禁优先于收益：宁可保守拒绝，也不能让坏策略把缓存前缀打崩。
package policy

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

// ShadowReport 一次影子评估的结论。
type ShadowReport struct {
	Candidate     string   `json:"candidate"`
	Samples       int      `json:"samples"`
	BaselineHit   float64  `json:"baseline_hit_rate"`
	ProjectedHit  float64  `json:"projected_hit_rate"`
	BaselineFails int      `json:"baseline_compact_fails"`
	DeltaVolatile int      `json:"delta_volatile_chars"` // 候选相对基线新增的 volatile 字符总和
	Passed        bool     `json:"passed"`
	Reasons       []string `json:"reasons"`
	Warnings      []string `json:"warnings"`
}

const (
	// 候选策略相对基线的命中率允许波动下限（低于此直接拒绝，防缓存断裂）。
	shadowMinHitRateDelta = -0.01
	// 单步 volatile 注入突变阈值：超过此值提示「可能破坏 volatile 前缀稳定性」。
	shadowVolatileJitterWarn = 200
)

// EvaluateShadow 在给定历史遥测上对候选策略做影子评估。
// baseline 当前生效的 Manager（可为 nil，表示无基线 = 默认行为）；
// candidate 独立编译的候选策略（不会放入 baseline，不影响线上）。
func EvaluateShadow(baseline *Manager, candidatePath string, candidateSrc []byte, events []TelemetryEvent) (*ShadowReport, error) {
	// 编译候选策略（隔离 VM，不注册进 baseline）
	js, err := compileCandidateJS(candidatePath, candidateSrc)
	if err != nil {
		return nil, err
	}
	vm, err := newPolicyVM("shadow:" + candidatePath)
	if err != nil {
		return nil, err
	}
	if _, err := vm.RunString(js); err != nil {
		return nil, fmt.Errorf("候选策略执行失败: %w", err)
	}
	fn, hasFn := goja.AssertFunction(vm.Get("policy_llm_request"))

	rep := &ShadowReport{Candidate: candidatePath}
	base := ComputeSummary(events)
	rep.BaselineHit = base.AvgHitRate
	rep.BaselineFails = base.CompactFails
	rep.Samples = base.Samples

	var baseVolatile, candVolatile int
	prevLen := -1
	for _, e := range events {
		if e.Event != "llm_usage" {
			continue
		}
		baseVolatile += e.VolatileExtraLen
		if !hasFn {
			candVolatile += e.VolatileExtraLen
			continue
		}
		ctxJSON := fmt.Sprintf(`{"event":"LLMRequest","step":%d,"prompt_tokens":%d,"cached_tokens":%d,"hit_rate":%.4f}`,
			e.Step, e.PromptTokens, e.CachedTokens, e.HitRate)
		raw, err := callWithTimeout(vm, fn, ctxJSON)
		if err != nil {
			rep.Reasons = append(rep.Reasons, fmt.Sprintf("候选策略调用失败: %v", err))
			return rep, nil
		}
		var d Decision
		if strings.TrimSpace(raw) != "" && jsonUnmarshalDecision(raw, &d) == nil {
			extra := truncateRunes(d.VolatileExtra, maxVolatileExtraChars)
			candVolatile += len([]rune(extra))
			if prevLen >= 0 && absInt(len([]rune(extra))-prevLen) > shadowVolatileJitterWarn {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("step %d volatile 注入长度突变 %d→%d，可能破坏前缀稳定",
					e.Step, prevLen, len([]rune(extra))))
			}
			prevLen = len([]rune(extra))
		}
	}
	rep.DeltaVolatile = candVolatile - baseVolatile

	// 保守估计：volatile 增加越多，前缀失效风险越高（按字符数线性扣减，封顶 10%）。
	penalty := float64(maxInt(0, rep.DeltaVolatile)) / 100000.0
	if penalty > 0.1 {
		penalty = 0.1
	}
	rep.ProjectedHit = base.AvgHitRate - penalty
	if base.Samples == 0 {
		rep.Reasons = append(rep.Reasons, "历史遥测样本不足（0 条 llm_usage），无法评估")
		return rep, nil
	}
	if rep.ProjectedHit-base.AvgHitRate < shadowMinHitRateDelta {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("预计命中率下降 %.1f%%（%.1f%% → %.1f%%），超过容忍下限",
			(base.AvgHitRate-rep.ProjectedHit)*100, base.AvgHitRate*100, rep.ProjectedHit*100))
	}
	// 硬门禁：候选策略不得导致 volatile 每次调用都大幅抖动（前缀稳定性）
	if len(rep.Warnings) > 2 {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("volatile 注入长度突变 %d 次，前缀缓存稳定性不足", len(rep.Warnings)))
	}
	// 压缩失败基线高时给出警告（候选策略若同时改压缩阈值需人工审视）
	if base.CompactFails > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("历史压缩失败 %d 次，建议同时检查压缩策略", base.CompactFails))
	}
	rep.Passed = len(rep.Reasons) == 0
	if rep.Passed {
		rep.Reasons = append(rep.Reasons, "通过影子评估（命中率稳定、volatile 前缀无剧烈抖动）")
	}
	_ = baseline
	sort.Strings(rep.Warnings)
	return rep, nil
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
