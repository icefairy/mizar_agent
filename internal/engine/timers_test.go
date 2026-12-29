package engine

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestEveryFires 验证 every(ms, cb) 周期回调真的会多次触发，且 clear_every 能停掉。
func TestEveryFires(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	var n int32
	if err := e.RunScript("every.js", `
		var n = 0;
		var tid = every(60, function() { n++; });
		function getN() { return n; }
		function stopIt() { clear_every(tid); }
	`); err != nil {
		t.Fatal(err)
	}
	_ = n
	time.Sleep(400 * time.Millisecond)
	got, err := e.Call("getN")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := got.(int64); !ok || v < 2 {
		t.Fatalf("every 应至少触发 2 次，got %v (%T)", got, got)
	}
	// 停掉后不再增长
	if _, err := e.Call("stopIt"); err != nil {
		t.Fatal(err)
	}
	before, _ := e.Call("getN")
	time.Sleep(250 * time.Millisecond)
	after, _ := e.Call("getN")
	if before != after {
		t.Fatalf("clear_every 后仍在触发: %v -> %v", before, after)
	}
}

// TestEveryStopsOnEngineClose 引擎 Close（插件热重载）后定时器必须自动停止，
// 不留残余 goroutine 去碰已关闭的 VM。
func TestEveryStopsOnEngineClose(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.RunScript("every2.js", `
		var n = 0;
		every(60, function() { n++; });
		function getN() { return n; }
	`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	// 关掉引擎后模拟「插件已卸载」：再等一会，IsClosed 应让 goroutine 退出。
	// 这里只断言不 panic 且已关闭（真正的 goroutine 退出由 close(stop) 保证）。
	e.Close()
	if !e.IsClosed() {
		t.Fatal("IsClosed 应为 true")
	}
	time.Sleep(200 * time.Millisecond)
}

// TestEveryMinInterval 毫秒级周期被夹到 50ms 以上（防 VM 锁饿死其他调用）。
func TestEveryMinInterval(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.RunScript("every3.js", `
		var n = 0;
		every(1, function() { n++; });
		function getN() { return n; }
	`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	got, err := e.Call("getN")
	if err != nil {
		t.Fatal(err)
	}
	v, _ := got.(int64)
	if v > 30 { // 1ms 间隔 300ms 会到 ~300 次；夹到 50ms 后最多 ~6 次
		t.Fatalf("every(1) 未被夹到最小间隔，触发 %d 次", v)
	}
	if v == 0 {
		t.Fatal("every(1) 应该至少触发一次")
	}
}

// TestEveryClearUnknown 停一个不存在的 id 要报错（而不是静默成功）。
func TestEveryClearUnknown(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err := e.Call("clear_every", "nope"); err == nil {
		t.Fatal("clear_every 未知 id 应报错")
	}
}

// TestEveryCallbackPanicIsolated 周期回调里抛异常不能把进程带崩，后续 tick 仍继续。
func TestEveryCallbackPanicIsolated(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.RunScript("every4.js", `
		var n = 0;
		every(60, function() { n++; if (n === 1) { throw new Error("boom"); } });
		function getN() { return n; }
	`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	got, err := e.Call("getN")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.(int64); v < 2 {
		t.Fatalf("panic 后周期回调应继续触发，got %v", got)
	}
}

// TestEveryDoesNotRaceWithCall every 回调与正常 Call 共享 VM 锁：并发下不能出
// goja 的 "concurrent map" / 串台，且回调计数最终正确。
func TestEveryDoesNotRaceWithCall(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.RunScript("every5.js", `
		var n = 0;
		every(50, function() { n++; });
		function bump(x) { return x + 1; }
		function getN() { return n; }
	`); err != nil {
		t.Fatal(err)
	}
	var ok int32
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func() {
			for j := 0; j < 50; j++ {
				if _, err := e.Call("bump", j); err == nil {
					atomic.AddInt32(&ok, 1)
				}
				time.Sleep(5 * time.Millisecond)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	if atomic.LoadInt32(&ok) == 0 {
		t.Fatal("并发 Call 全部失败")
	}
	got, err := e.Call("getN")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.(int64); v == 0 {
		t.Fatal("every 回调一次都没跑")
	}
}

// TestClearStaleInterrupt 验证「超时后中断标志被清掉」：
// 一次超时的 Call 之后，紧接着的正常 Call 不该被残留的中断标志误杀。
func TestClearStaleInterrupt(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.SetCallTimeout(200 * time.Millisecond)
	if err := e.RunScript("int.js", `
		function hang() { while (true) {} }
		function ok() { return "fine"; }
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call("hang"); err == nil {
		t.Fatal("hang 应超时")
	}
	// 关键断言：超时后的下一次调用必须正常
	res, err := e.Call("ok")
	if err != nil {
		t.Fatalf("超时后下一次调用被残留中断标志误杀: %v", err)
	}
	if s, _ := res.(string); !strings.Contains(s, "fine") {
		t.Fatalf("got %v", res)
	}
}
