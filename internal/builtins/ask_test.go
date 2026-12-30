package builtins

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAskUserQuestionNoInteractiveFallsBackToText(t *testing.T) {
	SetAskUser(nil) // 模拟 Server/管道：无交互界面
	tool := toolAskUser()
	out, err := tool.Run(`[{"id":"keep_data","question":"是否保留数据目录？",
"options":[{"label":"保留","description":"只删二进制"},{"label":"一并删除"}]}]`)
	if err != nil {
		t.Fatalf("降级路径不应报错: %v", err)
	}
	// 关键：不能只说「请自行决策」，必须把选项给出来让用户下一条回复选项字母
	for _, want := range []string{"保留", "一并删除", "A)", "B)", "回复选项字母"} {
		if !strings.Contains(out, want) {
			t.Fatalf("降级提示缺少 %q:\n%s", want, out)
		}
	}
}

func TestAskUserQuestionNoInteractiveNoOptions(t *testing.T) {
	SetAskUser(nil)
	out, err := toolAskUser().Run(`[{"id":"a","question":"项目叫什么？"}]`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "项目叫什么") {
		t.Fatalf("应保留原问题文本:\n%s", out)
	}
}

func TestAskUserQuestionWithCallback(t *testing.T) {
	SetAskUser(func(questionsJSON string) (string, error) {
		// 回调收到的问题 JSON 应可解析
		var qs []Question
		if err := json.Unmarshal([]byte(questionsJSON), &qs); err != nil {
			t.Fatalf("回调收到非法 JSON: %v", err)
		}
		if len(qs) != 1 || qs[0].ID != "pick" {
			t.Fatalf("问题传递有误: %+v", qs)
		}
		return `[{"id":"pick","value":"方案B"}]`, nil
	})
	defer SetAskUser(nil)
	out, err := toolAskUser().Run(`[{"id":"pick","question":"选哪个？","options":[{"label":"方案A"},{"label":"方案B"}]}]`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "方案B") {
		t.Fatalf("汇总应包含用户选择:\n%s", out)
	}
}

func TestAskUserQuestionRejectsBadArgs(t *testing.T) {
	SetAskUser(func(string) (string, error) { return `[]`, nil })
	defer SetAskUser(nil)
	if _, err := toolAskUser().Run(`[]`); err == nil {
		t.Fatal("空数组应报错")
	}
	// 缺 id 不再报错：容错补序号 id（id 仅用于回填答案），避免整轮交互失败
	out, err := toolAskUser().Run(`[{"question":"x"}]`)
	if err != nil {
		t.Fatalf("缺 id 应被容错补全，不应报错: %v", err)
	}
	if out == "" {
		t.Fatal("应有回答汇总输出")
	}
	// 缺 question 文本无法弥补，仍应报错
	if _, err := toolAskUser().Run(`[{"id":"a"}]`); err == nil {
		t.Fatal("缺 question 应报错")
	}
}

// 模型传参形状不一定是裸数组：Description 缺 Args 段时 schema 兜底成 {args:string}，
// 实测活体出现过 {"questions":[...]} 与字符串化 JSON。以下用例钉住容错行为。
func TestParseQuestionsAcceptsWrappedShapes(t *testing.T) {
	q := `[{"id":"pick","question":"选哪个？","options":[{"label":"A"}]}]`
	cases := map[string]string{
		"裸数组":         q,
		"questions 键": `{"questions":` + q + `}`,
		"args 键":      `{"args":` + q + `}`,
		"字符串化数组":      `"` + strings.ReplaceAll(strings.ReplaceAll(q, `\`, `\\`), `"`, `\"`) + `"`,
		"双层包装":        `{"args":{"questions":` + q + `}}`,
	}
	for name, in := range cases {
		qs, err := parseQuestions(in)
		if err != nil {
			t.Fatalf("%s: 应解析成功: %v (输入 %s)", name, err, in)
		}
		if len(qs) != 1 || qs[0].ID != "pick" || qs[0].Question != "选哪个？" {
			t.Fatalf("%s: 解析结果不对: %+v", name, qs)
		}
	}
}

func TestParseQuestionsTitleAsQuestion(t *testing.T) {
	qs, err := parseQuestions(`[{"id":"a","title":"项目名？"}]`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if qs[0].Question != "项目名？" {
		t.Fatalf("title 应兼容为 question: %+v", qs[0])
	}
}

func TestAskUserQuestionSchemaDeclaresQuestions(t *testing.T) {
	schema := toolAskUser().ArgsSchema()
	if schema == nil {
		t.Fatal("Description 应含 Args 段，否则 schema 会兜底成 {args:string}")
	}
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["questions"]; !ok {
		t.Fatalf("schema 应声明 questions 属性: %+v", props)
	}
}

func TestRenderPlainQuestionsMulti(t *testing.T) {
	out := RenderPlainQuestions([]Question{
		{ID: "a", Question: "A?", Options: []Option{{Label: "a1"}}},
		{ID: "b", Question: "B?"},
	})
	if !strings.Contains(out, "问题 1/2") || !strings.Contains(out, "问题 2/2") {
		t.Fatalf("多问题应带数字题号:\n%s", out)
	}
	if !strings.Contains(out, "直接回复文字") {
		t.Fatalf("无选项问题应有提示:\n%s", out)
	}
}

// 题号用数字、选项用字母：选项标记必须是 A)/B)，绝不能是 1)/2)。
func TestRenderPlainQuestionsUsesLetterOptions(t *testing.T) {
	out := RenderPlainQuestions([]Question{{
		ID: "pick", Question: "选哪个？",
		Options: []Option{{Label: "甲"}, {Label: "乙"}, {Label: "丙"}},
	}})
	for _, want := range []string{"A) 甲", "B) 乙", "C) 丙"} {
		if !strings.Contains(out, want) {
			t.Fatalf("选项应使用字母标记，缺少 %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"1)", "2)", "3)"} {
		if strings.Contains(out, bad) {
			t.Fatalf("选项不该再用数字标记 %q:\n%s", bad, out)
		}
	}
}

// 多选提示也要用字母（A,C），但旧数字输入仍由各通路兼容层处理。
func TestRenderPlainQuestionsMultiSelectHintUsesLetters(t *testing.T) {
	out := RenderPlainQuestions([]Question{{
		ID: "m", Question: "选哪些？", MultiSelect: true,
		Options: []Option{{Label: "甲"}, {Label: "乙"}, {Label: "丙"}},
	}})
	if !strings.Contains(out, "A,C") {
		t.Fatalf("多选提示应使用字母 A,C:\n%s", out)
	}
}

// 工具描述喂给模型，必须与渲染一致：说字母选项，不再说 number。
func TestAskUserDescriptionMentionsLetterOptions(t *testing.T) {
	desc := toolAskUser().Description
	if !strings.Contains(desc, "letter") {
		t.Fatalf("Description 应说明用字母选项，实际: %s", desc)
	}
	if strings.Contains(desc, "picking a number") || strings.Contains(desc, "replying with the number") {
		t.Fatalf("Description 不该再说 number 选项: %s", desc)
	}
}

// 用户可以在选项之外自由作答（WebUI 的「其他」输入框 / TUI 直接打字）：
// 答案值不等于任何选项标签时，必须原样回传给模型，不能被丢弃或改写成某个选项。
func TestAskUserQuestionFreeFormAnswerPassthrough(t *testing.T) {
	SetAskUser(func(questionsJSON string) (string, error) {
		// 单选：随手写的一句；多选：勾了 A + 自填一句
		return `[{"id":"one","value":"两个都不要，改成方案D"},` +
			`{"id":"many","value":"方案A","values":["方案A","再加一条：要能离线跑"]}]`, nil
	})
	defer SetAskUser(nil)
	out, err := toolAskUser().Run(`[{"id":"one","question":"选哪个？","options":[{"label":"方案A"},{"label":"方案B"}]},` +
		`{"id":"many","question":"要哪些特性？","multi_select":true,"options":[{"label":"方案A"},{"label":"方案B"}]}]`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "两个都不要，改成方案D") {
		t.Fatalf("选项外的自由作答应原样回传:\n%s", out)
	}
	if !strings.Contains(out, "再加一条：要能离线跑") {
		t.Fatalf("多选里自填的一条应原样回传:\n%s", out)
	}
	if !strings.Contains(out, "方案A") {
		t.Fatalf("多选已勾选项应保留:\n%s", out)
	}
}
