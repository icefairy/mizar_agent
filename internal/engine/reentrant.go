package engine

import (
	"bytes"
	"runtime"
	"sync"
	"sync/atomic"
)

// reentrantMutex 是可重入互斥锁（按 goroutine 判定持有者）。
//
// 为什么需要：goja Runtime 非并发安全，必须用 vmMu 串行化所有 JS 调用；
// 但 JS 执行期间可能同步回调回 Go 宿主函数，宿主函数又可能再次进入 JS
// （例如 hook_on 的回调在宿主函数里被同步触发、或 JS 调宿主函数再调 JS 回调）。
// 普通 sync.Mutex 在这里会自锁死。
//
// 实现：记录持有者 goroutine id + 重入深度。非持有者等待；持有者再 Lock
// 只加深度。Unlock 深度归零时才真正释放。
type reentrantMutex struct {
	mu    sync.Mutex
	owner atomic.Uint64
	depth int
}

// Lock 获取锁（持有者重入时只加深度）。
func (m *reentrantMutex) Lock() {
	g := goroutineID()
	if m.owner.Load() == g {
		m.depth++
		return
	}
	m.mu.Lock()
	m.owner.Store(g)
	m.depth = 1
}

// Unlock 释放锁（深度归零才真正放行）。
func (m *reentrantMutex) Unlock() {
	g := goroutineID()
	if m.owner.Load() != g {
		panic("reentrantMutex: Unlock of unlocked mutex")
	}
	m.depth--
	if m.depth == 0 {
		m.owner.Store(0)
		m.mu.Unlock()
	}
}

// goroutineID 从 runtime.Stack 的首行解析当前 goroutine id。
// 格式： "goroutine 123 [running]:"
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	b := buf[:n]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	if i := bytes.IndexByte(b, ' '); i > 0 {
		b = b[:i]
	}
	var id uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}
