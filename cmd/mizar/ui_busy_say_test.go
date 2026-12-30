package main

import "testing"

// TestEmitUIBusyFanout is_busy() 的扇出语义：任一接收端说忙即忙；无接收端 = 空闲。
func TestEmitUIBusyFanout(t *testing.T) {
	uiBusySinks.mu.Lock()
	old := uiBusySinks.fns
	uiBusySinks.fns = nil
	uiBusySinks.mu.Unlock()
	defer func() {
		uiBusySinks.mu.Lock()
		uiBusySinks.fns = old
		uiBusySinks.mu.Unlock()
	}()

	if emitUIBusy() {
		t.Fatal("没有接收端时应当作空闲（false）")
	}
	registerUIBusy(func() bool { return false })
	if emitUIBusy() {
		t.Fatal("唯一接收端空闲时应返回 false")
	}
	registerUIBusy(func() bool { return true })
	if !emitUIBusy() {
		t.Fatal("任一接收端忙时应返回 true")
	}
}

// TestEmitUISayFanout ui_say(text) 的扇出语义：trim 后投给所有接收端，有任一显示即 true。
func TestEmitUISayFanout(t *testing.T) {
	uiSaySinks.mu.Lock()
	old := uiSaySinks.fns
	uiSaySinks.fns = nil
	uiSaySinks.mu.Unlock()
	defer func() {
		uiSaySinks.mu.Lock()
		uiSaySinks.fns = old
		uiSaySinks.mu.Unlock()
	}()

	if emitUISay("hi") {
		t.Fatal("没有接收端时应返回 false")
	}
	if emitUISay("   ") {
		t.Error("空文本应返回 false")
	}
	var got string
	registerUISay(func(text string) bool { got = text; return false })
	if emitUISay("  hello  ") {
		t.Error("接收端都返回 false 时应返回 false")
	}
	if got != "hello" {
		t.Errorf("文本应 trim，实际 %q", got)
	}
	registerUISay(func(text string) bool { return true })
	if !emitUISay("hello") {
		t.Error("有接收端显示时应返回 true")
	}
}
