package agent

// workdir.go —— 进程级工作目录的在线切换（/cd）。
//
// 背景：Mizar 的终端提示、AGENTS.md 查找、技能项目注入、后台复盘项目名、
// 文件工具相对路径基准、bash 的 cwd 都以「启动时的工作目录」为准。飞书网关
// 常从 /root 启动，用户在聊天里明确提到 /data/codes/xxx 时若不能切过去，
// 就会在 /root 下干活、复盘沉淀出 project-root 这种错配技能。
//
// 设计：用一个进程级单例保存当前目录与回调，任何入口（TUI / WebUI / 网关）
// 的 /cd 命令都走这里，做到一处切换、多处同步：
//   - os.Chdir（进程 cwd，bash / 插件 / Getwd 跟随）
//   - 所有存活 Agent 实例的 WorkDir（文件工具相对路径、系统提示「当前工作目录」）
//   - BgReview.SetWorkDir（项目技能沉淀名）
//   - OnWorkDirChange 回调（TUI 刷新项目行、WebUI 状态栏自然跟随）
//
// 并发：WebUI/网关是多会话并发的，os.Chdir 会影响整个进程，因此用互斥锁串行化
// 切换；读当前目录用独立锁保护 currentDir 字符串。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// WorkDirManager 管理进程级工作目录与所有 Agent 实例的同步。
type WorkDirManager struct {
	mu      sync.Mutex
	current string
	agents  map[*Agent]struct{}
	onChange func(dir string)
}

var workDirs = &WorkDirManager{agents: map[*Agent]struct{}{}}

// RegisterAgent 把一个 Agent 实例纳入 /cd 同步范围（克隆实例也登记，
// 用指针作 key；Agent 实例生命周期随会话，消融由 UnregisterAgent 处理）。
func (m *WorkDirManager) RegisterAgent(a *Agent) {
	if m == nil || a == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agents == nil {
		m.agents = map[*Agent]struct{}{}
	}
	m.agents[a] = struct{}{}
	if m.current != "" {
		a.WorkDir = m.current
	}
}

// UnregisterAgent 会话释放时注销，避免长期累积失效指针。
func (m *WorkDirManager) UnregisterAgent(a *Agent) {
	if m == nil || a == nil {
		return
	}
	m.mu.Lock()
	delete(m.agents, a)
	m.mu.Unlock()
}

// SetOnChange 注册目录变更回调（TUI 用它刷新项目行状态栏）。
func (m *WorkDirManager) SetOnChange(fn func(dir string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

// Current 返回当前生效的工作目录（未调用过 Set 时回退 os.Getwd）。
func (m *WorkDirManager) Current() string {
	if m != nil {
		m.mu.Lock()
		cur := m.current
		m.mu.Unlock()
		if cur != "" {
			return cur
		}
	}
	wd, _ := os.Getwd()
	return wd
}

// Resolve 展开 ~ 与相对路径、校验是存在的目录，返回绝对路径。
func (m *WorkDirManager) Resolve(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("用法: /cd <目录路径>（/cd 查看当前目录）")
	}
	// 支持 ~ 与 ~/ 前缀（跨平台与 pluginEnv 的 HOME 兜底一致）
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("无法定位 HOME: %w", err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	// 相对路径以当前生效目录（而非进程 cwd）为基准，避免两者短暂不一致时解析错。
	if !filepath.IsAbs(p) {
		base := m.Current()
		if base == "" {
			base, _ = os.Getwd()
		}
		p = filepath.Join(base, p)
	}
	abs := filepath.Clean(p)
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("目录不存在或不可访问: %s (%v)", abs, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("不是目录: %s", abs)
	}
	return abs, nil
}

// Set 切换工作目录：os.Chdir + 同步所有已登记 Agent 的 WorkDir + BgReview + 回调。
// 若目录未变化，只返回当前目录，不重复触发 Chdir 与回调。
func (m *WorkDirManager) Set(raw string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("工作目录管理器未初始化")
	}
	abs, err := m.Resolve(raw)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == abs {
		return abs, nil
	}
	if err := os.Chdir(abs); err != nil {
		return "", fmt.Errorf("切换目录失败: %w", err)
	}
	m.current = abs
	for a := range m.agents {
		a.WorkDir = abs
		// 换目录＝换项目：重画仓库地图摘要（/cd 后模型立刻知道新项目长什么样）
		a.RepoMapPrompt = RepoMapSummary(abs)
		a.ReloadTools() // 让系统提示更新段里「当前工作目录」与 AGENTS.md 即时生效
		if a.BgReview != nil {
			a.BgReview.SetWorkDir(abs)
		}
	}
	if m.onChange != nil {
		m.onChange(abs)
	}
	return abs, nil
}

// Init 初始化进程级工作目录（启动时调用，仅记录，不 Chdir）。
func (m *WorkDirManager) Init(dir string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.current = filepath.Clean(dir)
	m.mu.Unlock()
}

// WorkDirs 返回进程级工作目录管理器（包名直观：agent.WorkDirs.Set(...)）。
func WorkDirs() *WorkDirManager { return workDirs }
