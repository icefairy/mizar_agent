package engine

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestReentrantMutexBasic 基本可重入语义：同 goroutine 二次 Lock 不自锁，Unlock 深度归零才放行。
func TestReentrantMutexBasic(t *testing.T) {
	var m reentrantMutex
	m.Lock()
	m.Lock()
	m.Lock()
	m.Unlock()
	m.Unlock()
	// 还有一层：别的 goroutine 拿不到
	var got int32
	go func() {
		m.Lock()
		atomic.StoreInt32(&got, 1)
		m.Unlock()
	}()
	time.Sleep(50 * time.Millisecond)
	if atomic.LoadInt32(&got) != 0 {
		t.Fatal("仍有重入深度时别的 goroutine 不该拿到锁")
	}
	m.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&got) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&got) == 0 {
		t.Fatal("深度归零后应放行")
	}
}

// TestReentrantMutexMutualExclusion 不同 goroutine 之间仍然互斥。
func TestReentrantMutexMutualExclusion(t *testing.T) {
	var m reentrantMutex
	var inCritical int32
	var overlaps int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				m.Lock()
				if atomic.AddInt32(&inCritical, 1) > 1 {
					atomic.AddInt32(&overlaps, 1)
				}
				atomic.AddInt32(&inCritical, -1)
				m.Unlock()
			}
		}()
	}
	wg.Wait()
	if atomic.LoadInt32(&overlaps) != 0 {
		t.Fatalf("出现并发重叠 %d 次", overlaps)
	}
}

// TestHookOnReentrantJS 验证「JS 执行中同步回调宿主函数、宿主函数又同步调回 JS」
// 不会因为 vmMu 自锁死（原 sync.Mutex 下这个测试会永久挂住）。
func TestHookOnReentrantJS(t *testing.T) {
	host := &HostFuncs{
		HookOn: func(event string, cb func(ctxJSON string) (string, error)) error {
			// 在 JS 正在执行（持 vmMu）的同一 goroutine 里同步回调回 JS
			res, err := cb(`{"x":1}`)
			if err != nil {
				return err
			}
			if res == "" {
				t.Error("hook 回调应返回非空")
			}
			return nil
		},
	}
	e, err := New(host)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.RunScript("re.js", `
		var called = 0;
		function install() { hook_on("X", (ctx) => { called++; return "ok"; }); return "installed"; }
		function getCalled() { return called; }
	`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := e.Call("install"); err != nil {
			t.Errorf("install: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("hook_on 同步回调回 JS 时自锁死了（vmMu 不是可重入锁）")
	}
	if v, err := e.Call("getCalled"); err == nil {
		if n, _ := v.(int64); n != 1 {
			t.Fatalf("回调应执行 1 次，got %v", v)
		}
	}
}
