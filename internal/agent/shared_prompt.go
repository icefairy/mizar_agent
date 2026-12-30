package agent

import "sync"

// sharedText 一份可被母体与克隆实例共享的文本（带读写锁）。
//
// 为什么需要它：Agent 克隆（WebUI 每会话一个、网关每会话一个）原本是**值拷贝**
// SkillsPrompt / MemoryPrompt。母体在 /skills disable|enable、后台复盘、记忆写入
// 之后更新了字段，已存在的克隆仍持旧串 —— 于是「禁用了技能，老会话里还在」
// 「新记的事实，老会话看不到」。改成共享盒子后，母体一改，所有克隆立刻读到新值。
//
// 兼容：盒子默认是 nil（测试/嵌入式构造的 Agent 直接读字段，行为不变）；
// 只有 main 启动时调 EnableSharedPrompts() 才启用共享。
type sharedText struct {
	mu sync.RWMutex
	v  string
}

func (s *sharedText) get() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.v
}

func (s *sharedText) set(v string) { s.mu.Lock(); s.v = v; s.mu.Unlock() }

// EnableSharedPrompts 启用「技能/记忆提示段」在母体与克隆之间的共享。
// 由 main 在装配完 Agent 后调一次；此后 SetSkillsPrompt / SetMemoryPrompt 的写入
// 对所有克隆实例同时生效（否则克隆只在创建那一刻拿到一份值拷贝，之后永不更新）。
func (a *Agent) EnableSharedPrompts() {
	if a.skillsBox == nil {
		b := &sharedText{}
		b.set(a.SkillsPrompt)
		a.skillsBox = b
	}
	if a.memBox == nil {
		b := &sharedText{}
		b.set(a.MemoryPrompt)
		a.memBox = b
	}
}

// SetSkillsPrompt 更新技能索引/正文段（共享盒子已启用时，克隆实例同时看到新值）。
func (a *Agent) SetSkillsPrompt(s string) {
	a.SkillsPrompt = s
	if a.skillsBox != nil {
		a.skillsBox.set(s)
	}
}

// skillsPromptText 取当前生效的技能索引/正文段。
func (a *Agent) skillsPromptText() string {
	if a.skillsBox != nil {
		return a.skillsBox.get()
	}
	return a.SkillsPrompt
}

// memoryPromptText 取当前生效的结构化记忆注入段。
func (a *Agent) memoryPromptText() string {
	if a.memBox != nil {
		return a.memBox.get()
	}
	return a.MemoryPrompt
}
