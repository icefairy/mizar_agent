// HookChainAdapter 把 hookchains.Engine 适配到 agent.HookChainEngine 接口，
// 避免 internal/hookchains 反向依赖 internal/agent。
package main

import (
	"time"

	"mizar/internal/agent"
	"mizar/internal/hookchains"
)

type hookChainAdapter struct{ e *hookchains.Engine }

func (a hookChainAdapter) Evaluate(event, outcome, payloadJSON string, now time.Time) []agent.HookChainDecision {
	if a.e == nil {
		return nil
	}
	ds := a.e.Evaluate(event, outcome, payloadJSON, now)
	out := make([]agent.HookChainDecision, 0, len(ds))
	for _, d := range ds {
		out = append(out, agent.HookChainDecision{RuleID: d.RuleID, Actions: d.Actions})
	}
	return out
}
