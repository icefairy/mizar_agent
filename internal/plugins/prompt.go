// 动态上下文片段：插件导出 prompt_<name> 函数，每轮 Run 构建 volatile 层时
// 被问一次「现在想往上下文里塞什么」，返回非空文本就被追加进 volatile 消息。
// 与 tool_* / command_* 同一套收集/热重载机制。
//
// 与 hook_on 的区别：hook 回调的返回值只被记日志，改不了发给 LLM 的消息；
// 想让插件的**动态内容进入上下文**（典型：按间隔注入当前时间），走这里。
package plugins

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"mizar/internal/engine"
)

// Prompt 是插件导出的「动态上下文片段」（prompt_* 导出函数）。
//
// 典型用例：时间感知插件按间隔注入当前时间（assets/extensions/time_context.ts）。
//
// 缓存纪律：片段被拼进 volatile 层（本轮 turn 之后的 user 消息，不进会话历史），
// 所以片段变化只会让 volatile 这一条失效，不动 system + 历史 + turn 的前缀。
// 插件自己负责「间隔没到就返回空串」——等价于本轮不注入。
type Prompt struct {
	Name       string // prompt_ 之后的部分（如 time_context）
	PluginFile string // 来源插件文件
	Run        func() (string, error)
}

// collectPrompts 从引擎收集 prompt_* 函数。
func (m *Manager) collectPrompts(filename string, vm *engine.Engine) []Prompt {
	var out []Prompt
	names, err := vm.GlobalNames()
	if err != nil {
		return nil
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "prompt_") {
			continue
		}
		if !vm.Has(name) {
			continue
		}
		fn := name // 闭包捕获：goja 侧按名调用
		out = append(out, Prompt{
			Name:       strings.TrimPrefix(fn, "prompt_"),
			PluginFile: filename,
			Run: func() (string, error) {
				res, err := vm.Call(fn)
				if err != nil {
					return "", err
				}
				if res == nil {
					return "", nil
				}
				return fmt.Sprintf("%v", res), nil
			},
		})
	}
	return out
}

// removePromptsLocked 移除某插件注册的所有动态上下文片段（调用方持锁）。
func (m *Manager) removePromptsLocked(filename string) {
	for k, p := range m.prompts {
		if p.PluginFile == filename {
			delete(m.prompts, k)
		}
	}
}

// PromptContext 收集所有 prompt_* 插件本轮想注入的上下文文本（按名排序拼接）。
//
// 单个插件返回空串 = 本轮不注入；返回 error 只记日志，不影响其它插件与主流程。
// 空返回值表示「本轮没有动态上下文」，调用方据此不追加任何内容。
func (m *Manager) PromptContext() string {
	m.mu.RLock()
	list := make([]Prompt, 0, len(m.prompts))
	for _, p := range m.prompts {
		list = append(list, p)
	}
	m.mu.RUnlock()
	if len(list) == 0 {
		return ""
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

	var parts []string
	for _, p := range list {
		out, err := p.Run()
		if err != nil {
			log.Printf("prompt_%s (%s): %v", p.Name, p.PluginFile, err)
			continue
		}
		if s := strings.TrimSpace(out); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// PromptNames 返回当前已注册的动态上下文片段名（诊断/测试用，按名排序）。
func (m *Manager) PromptNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.prompts))
	for k := range m.prompts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
