package agent

import (
	"encoding/json"
	"strings"

	"mizar/internal/hookbus"
)

// HookActionSink 接口（由 main.go 注入 hookbus.Bus）：
// 让 TS hook_on 返回的受控动作在 main loop 关键决策点生效，无需为每种能力改 Go。
type HookActionSink interface {
	PendingVolatile() (string, int)
	PendingToolAction() (decision, reason, tool, args string)
	PendingCompactionKeep() int
	PendingDelegationLimit() (int, int)
	StateSet(key, value string)
	MetricsQuery(limit int) map[string]any
}

// hookSink 从 Hooks 取动作汇聚器（未接线时返回 nil，零行为变化）。
func (a *Agent) hookSink() HookActionSink {
	if a.Hooks == nil {
		return nil
	}
	s, _ := a.Hooks.HookActionSink.(HookActionSink)
	return s
}

// hookBusForFire 从 Hooks 取统一 hook 内核（供决策点直接 Fire）。
func (a *Agent) hookBusForFire() interface {
	Fire(event, ctxJSON string) (int, []error)
} {
	if a.Hooks == nil {
		return nil
	}
	return a.Hooks.HookBus
}

// fireHookEvent 触发统一 hookbus 事件（带指标查询，异常只记日志不阻断）。
func (a *Agent) fireHookEvent(event, ctxJSON string) {
	b := a.hookBusForFire()
	if b == nil {
		return
	}
	// 注入 metrics 快照到 ctxJSON（只读，不暴露消息历史）
	if sink := a.hookSink(); sink != nil {
		var m map[string]any
		if err := jsonUnmarshalMap(ctxJSON, &m); err == nil {
			m["metrics"] = sink.MetricsQuery(200)
			ctxJSON = mustJSONMap(m)
		}
	}
	if _, errs := b.Fire(event, ctxJSON); len(errs) > 0 {
		a.log("hookbus %s: %v", event, errs)
	}
}

// hookVolatileExtra 消费 hookbus 单次周期内的 volatile 追加与上限。
func (a *Agent) hookVolatileExtra() string {
	sink := a.hookSink()
	if sink == nil {
		return ""
	}
	extra, limit := sink.PendingVolatile()
	if limit > 0 {
		r := []rune(extra)
		if len(r) > limit {
			extra = string(r[:limit])
		}
	}
	return strings.TrimSpace(extra)
}

// hookToolDecision 消费 hookbus 单次周期内的工具裁决/改写动作。
func (a *Agent) hookToolDecision() (decision, reason, tool, args string) {
	if sink := a.hookSink(); sink != nil {
		return sink.PendingToolAction()
	}
	return "", "", "", ""
}

// hookKeep 消费 hookbus 压缩保留 token 收紧建议。
func (a *Agent) hookKeep() int {
	if sink := a.hookSink(); sink != nil {
		return sink.PendingCompactionKeep()
	}
	return 0
}

// 确保 hookbus.Bus 满足 HookActionSink（编译期钉住）。
var _ HookActionSink = (*hookbus.Bus)(nil)

func jsonUnmarshalMap(s string, dst *map[string]any) error {
	return json.Unmarshal([]byte(s), dst)
}

func mustJSONMap(m map[string]any) string {
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}
