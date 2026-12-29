// Package uistatus 是插件向状态栏写「命名段」的共享注册表。
//
// 场景：插件（如 A2A peer 发现）想在状态栏常驻显示 "peer 3 msg 2"，
// 并且这个数字变化时界面要立刻刷新。TUI（projBar 第一行）与 WebUI
// （/web/api/status 的 status_items）读同一份注册表。
//
// 语义：
//   - Set(key, text)：写入/覆盖一个命名段；text 为空 = 删除该段。
//   - List()：按 key 排序返回（TUI 拼接、WebUI JSON 用）。
//   - OnChange(fn)：段变化时回调（TUI 注册 → QueueUpdateDraw 重绘）。
//
// 进程级全局（TUI 单会话；WebUI 多会话共享一份，插件段是机器级信息，
// 不属于某个会话——与「peer N」这种全局事实一致）。
package uistatus

import (
	"sort"
	"sync"
)

// Item 是状态栏上的一个命名段。
type Item struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

var (
	mu       sync.Mutex
	items    = map[string]string{}
	onChange []func()
)

// Set 写入一个命名段（text 为空 = 删除）。返回是否发生了变化。
func Set(key, text string) bool {
	if key == "" {
		return false
	}
	mu.Lock()
	old, ok := items[key]
	if text == "" {
		if !ok {
			mu.Unlock()
			return false
		}
		delete(items, key)
	} else {
		if ok && old == text {
			mu.Unlock()
			return false
		}
		items[key] = text
	}
	fns := append([]func(){}, onChange...)
	mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return true
}

// Get 读一个命名段。
func Get(key string) string {
	mu.Lock()
	defer mu.Unlock()
	return items[key]
}

// List 按 key 排序返回当前全部段。
func List() []Item {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Item, 0, len(items))
	for k, v := range items {
		out = append(out, Item{Key: k, Text: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Line 返回拼成一行的文本（TUI 状态栏直接拼在 projBar 末尾用），无段时返回空串。
func Line() string {
	its := List()
	if len(its) == 0 {
		return ""
	}
	s := ""
	for i, it := range its {
		if i > 0 {
			s += " | "
		}
		s += it.Text
	}
	return s
}

// OnChange 注册段变化回调（TUI 启动时注册一次）。回调在调用 Set 的 goroutine 里执行，
// 实现方自己负责投递回 UI 线程（TUI 用 app.QueueUpdateDraw）。
func OnChange(fn func()) {
	if fn == nil {
		return
	}
	mu.Lock()
	onChange = append(onChange, fn)
	mu.Unlock()
}
