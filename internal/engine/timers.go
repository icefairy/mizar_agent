package engine

import (
	"fmt"
	"time"

	"github.com/dop251/goja"
)

// every(ms, cb) -> timerID   —— 周期回调（goja 没有事件循环，周期行为只能由 Go 侧驱动）
// clear_every(timerID)       —— 停止一个周期回调
//
// 设计要点：
//   - 回调在独立 goroutine 里执行，**必须持引擎 vmMu**（goja Runtime 非并发安全），
//     走 invokeJS 统一入口（超时中断 + panic 隔离 + ClearInterrupt）。
//   - 每个 Engine 独立持有定时器表，Engine.Close()（插件热重载/卸载）时全部停止，
//     不留残余 goroutine。
//   - 最小周期 minEveryMs 兜底：毫秒级回调会把 VM 锁占满，其他调用全被饿死。
const minEveryMs = 50

// jsTimer 是一次 every() 注册的周期回调。
type jsTimer struct {
	id     string
	ticker *time.Ticker
	stop   chan struct{}
}

// StartEvery 注册周期回调：每 ms 毫秒在 VM 锁内调用 fn 一次。
// 返回 timerID（用 clear_every 停止）。
func (e *Engine) StartEvery(ms int, fn goja.Callable) (string, error) {
	if fn == nil {
		return "", fmt.Errorf("every: 第二个参数必须是函数")
	}
	if ms <= 0 {
		ms = 1000
	}
	if ms < minEveryMs {
		ms = minEveryMs
	}
	e.timerMu.Lock()
	if e.timers == nil {
		e.timers = make(map[string]*jsTimer)
	}
	e.nextTimer++
	id := fmt.Sprintf("ev%d", e.nextTimer)
	t := &jsTimer{
		id:     id,
		ticker: time.NewTicker(time.Duration(ms) * time.Millisecond),
		stop:   make(chan struct{}),
	}
	e.timers[id] = t
	e.timerMu.Unlock()

	go func() {
		for {
			select {
			case <-t.stop:
				return
			case <-t.ticker.C:
				// 引擎已关闭（插件热重载/卸载）→ 直接退出循环
				if e.IsClosed() {
					return
				}
				// invokeJS 内部持 vmMu + 超时中断 + panic 隔离
				_, _ = e.invokeJS("every", fn, e.callTimeout)
			}
		}
	}()
	return id, nil
}

// StopEvery 停止指定 timerID 的周期回调。
func (e *Engine) StopEvery(id string) error {
	e.timerMu.Lock()
	t, ok := e.timers[id]
	if ok {
		delete(e.timers, id)
	}
	e.timerMu.Unlock()
	if !ok {
		return fmt.Errorf("clear_every: 未找到定时器 %q", id)
	}
	t.ticker.Stop()
	close(t.stop)
	return nil
}

// stopAllTimers 停止本引擎的全部周期回调（Engine.Close 调用）。
func (e *Engine) stopAllTimers() {
	e.timerMu.Lock()
	ts := e.timers
	e.timers = nil
	e.timerMu.Unlock()
	for _, t := range ts {
		t.ticker.Stop()
		close(t.stop)
	}
}
