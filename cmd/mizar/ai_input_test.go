package main

import "testing"

// TestEmitAIInputFanout 宿主函数 ai_input 的扇出语义：
// 文本 trim 后投给所有已注册接收端，mode 归一化（默认 steer，只认 queue），
// 有任一接收端接了就算 handled；空文本不投。
func TestEmitAIInputFanout(t *testing.T) {
	aiInputSinks.mu.Lock()
	old := aiInputSinks.fns
	aiInputSinks.fns = nil
	aiInputSinks.mu.Unlock()
	defer func() {
		aiInputSinks.mu.Lock()
		aiInputSinks.fns = old
		aiInputSinks.mu.Unlock()
	}()

	// 没有接收端 → false（插件据此回落成 notify_user 提示）
	if emitAIInput("hi", "steer") {
		t.Fatal("没有接收端时应返回 false")
	}

	var gotText, gotMode string
	registerAIInput(func(text, mode string) bool {
		gotText, gotMode = text, mode
		return true
	})

	if !emitAIInput("  hi  ", "") {
		t.Fatal("有接收端时应返回 true")
	}
	if gotText != "hi" { // 前后空白要 trim
		t.Errorf("文本应 trim，实际 %q", gotText)
	}
	if gotMode != "steer" { // 缺省 = 插话
		t.Errorf("缺省 mode 应为 steer，实际 %q", gotMode)
	}

	emitAIInput("x", "QUEUE") // 大小写不敏感
	if gotMode != "queue" {
		t.Errorf("queue 应被识别，实际 %q", gotMode)
	}
	emitAIInput("x", "乱写")
	if gotMode != "steer" {
		t.Errorf("非法 mode 应回落 steer，实际 %q", gotMode)
	}

	// 空文本（含全空白）不该投
	before := gotText
	if emitAIInput("   ", "steer") {
		t.Error("空文本应返回 false")
	}
	if gotText != before {
		t.Error("空文本不该投给接收端")
	}

	// 两个接收端都返回 false：都调但 handled=false
	aiInputSinks.mu.Lock()
	aiInputSinks.fns = nil
	aiInputSinks.mu.Unlock()
	calls := 0
	registerAIInput(func(string, string) bool { calls++; return false })
	registerAIInput(func(string, string) bool { calls++; return false })
	if emitAIInput("again", "steer") {
		t.Error("所有接收端都返回 false 时应返回 false")
	}
	if calls != 2 {
		t.Errorf("两个新增接收端都应被调用，实际 %d 次", calls)
	}
}
