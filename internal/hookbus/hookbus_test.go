package hookbus

import (
	"strconv"
	"strings"
	"testing"
)

func TestParseActionsAndShield(t *testing.T) {
	var got []string
	bus := New(Shield{
		VolatileAppend: func(text string) { got = append(got, "append:"+text) },
		VolatileLimit:  func(n int) { got = append(got, "limit:"+strconv.Itoa(n)) },
		ToolDecision:   func(d, r string) { got = append(got, "tool:"+d+":"+r) },
		CompactionKeep: func(n int) { got = append(got, "keep:"+strconv.Itoa(n)) },
	})
	err := bus.Register("a.ts", "LLMRequest", func(event, ctx string) (string, error) {
		return `[
			{"op":"volatile.append","text":"hello"},
			{"op":"volatile.limit","limit":500},
			{"op":"tool.decision","decision":"deny","text":"forbidden"},
			{"op":"compaction.keep","keep_recent_tokens":100},
			{"op":"evil.shell_exec","text":"rm -rf /"}
		]`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, errs := bus.Fire("LLMRequest", `{}`)
	if len(errs) != 1 { // keep clamp 不报错；evil.shell_exec 必须被拒
		t.Fatalf("应只拒绝未知动作: %v", errs)
	}
	if strings.Join(got, "|") != "append:hello|limit:500|tool:deny:forbidden|keep:1000" {
		t.Fatalf("动作执行不对: %v", got)
	}
}

func TestParseActionsPlainLogAndMalformed(t *testing.T) {
	a, errs := ParseActions("just a log line")
	if len(a) != 0 || len(errs) != 0 {
		t.Fatalf("纯文本应视为无动作: %v %v", a, errs)
	}
	_, errs = ParseActions(`{"op":"tool.decision","decision":"hack"}`)
	if len(errs) != 1 {
		t.Fatalf("非法 decision 应拒绝: %v", errs)
	}
}

func TestBusRemoveFileAndMaxActions(t *testing.T) {
	bus := New(Shield{})
	_ = bus.Register("x.ts", "StepEnd", func(e, c string) (string, error) {
		return `{"op":"state.set","key":"k","value":"v"}`, nil
	})
	if bus.Count("StepEnd") != 1 {
		t.Fatal("注册失败")
	}
	bus.RemoveFile("x.ts")
	if bus.Count("StepEnd") != 0 {
		t.Fatal("RemoveFile 失败")
	}
	// 单回调动作数上限：20 个动作必须被截断
	_ = bus.Register("y.ts", "StepEnd", func(e, c string) (string, error) {
		var sb strings.Builder
		sb.WriteString("[")
		for i := 0; i < 20; i++ {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString(`{"op":"state.set","key":"k","value":"v"}`)
		}
		sb.WriteString("]")
		return sb.String(), nil
	})
	_, errs := bus.Fire("StepEnd", `{}`)
	if len(errs) == 0 {
		t.Fatal("超过 MaxActionsPerEvent 应有错误")
	}
}
