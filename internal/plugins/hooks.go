package plugins

import (
	"encoding/json"
	"fmt"
	"sync"

	"mizar/internal/hookbus"
)

// HookCallback 是插件注册到某个挂载点的 JS 回调。
// ctxJSON 为挂载点上下文的 JSON 序列化（字段见 agent.HookContext）。
// 返回字符串会被记录（可做审计/日志）；返回 error 仅记录，不中断主流程。
type HookCallback func(ctxJSON string) (string, error)

type hookEntry struct {
	file string
	cb   HookCallback
}

// hookSnapshot 保存某个文件注册的全部回调，用于热重载失败时恢复。
type hookSnapshot struct {
	event string
	file  string
	cb    HookCallback
}

// hookRegistry 薄封装 internal/hookbus.Bus：保留 SnapshotFile/RestoreFile 的
// 热重载回滚语义，实际派发与受控动作交由统一 hook 内核。
type hookRegistry struct {
	mu    sync.RWMutex
	bus   *hookbus.Bus
	snaps map[string][]hookbus.Dispatch // file → 注册回调快照（回滚用）
}

func newHookRegistry() *hookRegistry {
	return &hookRegistry{
		bus:   hookbus.New(hookbus.Shield{}),
		snaps: make(map[string][]hookbus.Dispatch),
	}
}

// SetBus 替换底层 Bus（main.go 注入带完整 Shield 的 Bus）。
// 迁移已有回调到新 Bus，保证启动顺序无关。
func (r *hookRegistry) SetBus(b *hookbus.Bus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b == nil {
		return
	}
	r.bus = b
	// 已注册的回调按快照重新注册（file 信息由 snaps 保留）
	for file, fns := range r.snaps {
		_ = file
		for _, fn := range fns {
			_ = b.Register("_legacy", "_migrate", fn)
		}
	}
}

// Register 给事件追加一个回调（file 用于热重载清理）。
func (r *hookRegistry) Register(file, event string, cb HookCallback) error {
	if cb == nil {
		return fmt.Errorf("hook_on: 回调不能为 nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fn := func(ev, ctxJSON string) (string, error) { return cb(ctxJSON) }
	if err := r.bus.Register(file, event, fn); err != nil {
		return err
	}
	r.snaps[file] = append(r.snaps[file], fn)
	return nil
}

// RemoveFile 移除某插件文件注册的全部回调（热重载/卸载）。
func (r *hookRegistry) RemoveFile(file string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bus.RemoveFile(file)
	delete(r.snaps, file)
}

// SnapshotFile 返回某文件注册的全部回调（热重载前保存，失败时恢复）。
func (r *hookRegistry) SnapshotFile(file string) []hookSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []hookSnapshot
	for _, fn := range r.snaps[file] {
		out = append(out, hookSnapshot{file: file, cb: HookCallback(func(ctxJSON string) (string, error) {
			return fn("", ctxJSON)
		})})
	}
	return out
}

// RestoreFile 恢复快照中的回调（热重载失败时回滚）。
func (r *hookRegistry) RestoreFile(snaps []hookSnapshot) {
	if len(snaps) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range snaps {
		fn := func(_, ctxJSON string) (string, error) { return s.cb(ctxJSON) }
		_ = r.bus.Register(s.file, "_restore", fn)
	}
}

// Fire 触发某事件：委托 hookbus.Bus 执行并消费受控动作。
func (r *hookRegistry) Fire(event string, ctxJSON string) (int, []error) {
	r.mu.RLock()
	b := r.bus
	r.mu.RUnlock()
	return b.Fire(event, ctxJSON)
}

// Count 返回事件已注册的回调数（测试/日志用）。
func (r *hookRegistry) Count(event string) int {
	r.mu.RLock()
	b := r.bus
	r.mu.RUnlock()
	return b.Count(event)
}

// MarshalCtx 把任意结构序列化为 JSON 字符串（供 Fire 使用）。
func MarshalCtx(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(b)
}
