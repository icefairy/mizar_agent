package engine

import (
	"sync"
	"testing"
	"time"
)

// TestEngineCallConcurrentSafe goja Runtime 非并发安全：serve/gui 模式下插件
// 管理器进程级共享、多会话并发调用同一插件工具时，两个 goroutine 会在同一个
// Runtime 上并发执行 JS。vmMu 互斥后必须串行执行且各自拿到正确结果。
func TestEngineCallConcurrentSafe(t *testing.T) {
	e, _ := New(nil)
	defer e.Close()
	// 注册一个「干活要一会儿」的 JS 函数：累加并返回，内部用循环占住 VM。
	src := `
	function tool_slow(args) {
		var s = 0;
		for (var i = 0; i < 200000; i++) { s += i; }
		return String(s) + ":" + args;
	}`
	if err := e.RunScript("slow.js", src); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	outs := make([]any, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			outs[i], errs[i] = e.Call("tool_slow", "a"+string(rune('0'+i)))
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("并发调用 #%d 失败: %v", i, errs[i])
		}
		// 每个调用的结果必须完整且带自己的参数（没被别的调用串台/打断）
		s, ok := outs[i].(string)
		if !ok {
			t.Fatalf("并发调用 #%d 返回类型异常: %T", i, outs[i])
		}
		if want := ":a" + string(rune('0'+i)); len(s) < len(want) || s[len(s)-len(want):] != want {
			t.Fatalf("并发调用 #%d 结果串台: %q", i, s)
		}
	}
}

// TestCallWithTimeoutRespectsLongTimeout 命令声明的 @timeout（如 300s）必须
// 传导到引擎调用层：默认 30s 会 Interrupt，抬高后慢调用应正常返回。
func TestCallWithTimeoutRespectsLongTimeout(t *testing.T) {
	e, _ := New(nil)
	defer e.Close()
	e.SetCallTimeout(200 * time.Millisecond) // 模拟引擎默认 30s 太短的场景
	// JS 侧睡 1 秒（busy loop）再返回
	src := `function tool_sleepy() { var t = Date.now(); while (Date.now() - t < 1000) {} return "done"; }`
	if err := e.RunScript("sleepy.js", src); err != nil {
		t.Fatal(err)
	}
	// 默认超时：应被 Interrupt
	if _, err := e.Call("tool_sleepy"); err == nil {
		t.Fatal("默认超时下慢调用应失败")
	}
	// 抬高到 5s：应正常返回
	res, err := e.CallWithTimeout(5*time.Second, "tool_sleepy")
	if err != nil {
		t.Fatalf("CallWithTimeout(5s) 不该被 200ms 默认超时掐死: %v", err)
	}
	if s, _ := res.(string); s != "done" {
		t.Fatalf("结果异常: %v", res)
	}
}