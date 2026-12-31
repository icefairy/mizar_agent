// Package plugins 实现插件加载器：扫描 extensions/ 目录的 .ts 文件，
// esbuild 编译为 JS，goja 执行并注册导出的 tool_* 函数。
package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mizar/internal/caps"
	"mizar/internal/engine"
	"mizar/internal/hookbus"
)

// Tool 是注册到 Agent 的一个工具。
type Tool struct {
	Name        string // 如 disk_watch
	Description string // 从插件 meta 或注释读取
	PluginFile  string // 来源插件文件
	// Run 在引擎内执行；args 是字符串参数。
	Run func(args string) (string, error)
	// RunInDir 可选：需要「按调用方指定工作目录」执行的内置工具填这个（见 Manager.CallInDir）。
	// 为空时 CallInDir 退回 Run，JS 插件工具因此零改动。
	RunInDir func(cwd, args string) (string, error)
	// Terminate 声明：工具执行成功后以返回值作为最终回答，不再发起 follow-up LLM 调用
	// （对齐 pi 0.69.0 的 `terminate: true`）。适合“任务到此结束”类工具（如 exit_plan_mode、
	// 自定义 finish 工具）。执行失败时忽略此声明——错误需回填给模型让它纠正。
	// 注意：respond 工具由循环特判处理，不依赖本字段。
	Terminate bool
	// NoTimeout 声明：本工具执行不受 maxExec 限制，一直等到 Run 返回。
	// 适合「阻塞等待人类回答」类工具（如 ask_user_question）——用户可能几分钟
	// 才回来看一眼，30s 的默认超时会让提问还没等人作答就整轮失败。
	NoTimeout bool
	// TimeoutFor 可选：按本次调用参数决定执行上限，覆盖 maxExec（返回 0 表示沿用 maxExec）。
	// 适合「自己的超时由参数决定」的工具（如内置 bash 的 timeout 参数）：
	// 否则 maxExec(30s) 会抢在工具自己的超时之前把它判死——命令输出全丢、
	// 子进程还在后台跑，而工具描述里「pass timeout to override」形同虚设。
	// 实现约定：返回的上限应比工具自身超时略大（留出收尾/落盘时间），
	// 这样工具自己先超时并清理（kill 进程树）后还能带着已收集的输出返回。
	TimeoutFor func(args string) time.Duration
}

// 插件生命周期钩子：插件导出 plugin_init() 在加载成功后调用（初始化），
// plugin_cleanup() 在卸载/热重载替换前调用（反初始化，如关闭连接/释放端口）。
const (
	pluginInitFn    = "plugin_init"
	pluginCleanupFn = "plugin_cleanup"
)

// Manager 管理插件加载、热重载与工具注册。
type Manager struct {
	mu         sync.RWMutex
	dir        string
	host       *engine.HostFuncs
	engines    map[string]*engine.Engine // 每个插件独立引擎（隔离）
	tools      map[string]Tool
	commands   map[string]Command   // 斜杠命令（command_* 导出）
	rpcMethods map[string]RPCMethod // 自定义 JSON-RPC 方法（rpc_* 导出）
	prompts    map[string]Prompt    // 动态上下文片段（prompt_* 导出）
	modTime    map[string]time.Time
	maxExec    time.Duration     // 单次插件执行超时
	onTool     func(name string) // 工具调用回调（技能统计用）
	disabled   map[string]bool   // 禁用的工具（不注册、不可调用，不影响提示词）
	disabledPl map[string]bool   // 禁用的插件文件（不加载；热重载时跳过）
	// enabledPl 用户显式启用的插件文件（覆盖 defaultDisabledPlugins 的默认禁用）。
	//
	// 为什么需要它：部分内置插件按作者意图「默认禁用」（memory_hmem.ts 需自建服务、
	// time_context.ts 会增加 volatile 变化），但老用户机上的 .disabled.json 常被
	// 自己改过（/plugins enable|disable 会落盘），资产同步为保护用户改动会跳过覆盖
	// —— 光靠 .disabled.json 兜不住「默认禁用」。所以默认禁用名单在 Go 侧也记一份
	// （defaultDisabledPlugins），用户显式启用后进 enabledPl 覆盖它，重启仍生效。
	enabledPl map[string]bool

	// LSP 提供者注册跟踪（按文件名，热重载时清理用）
	lspDiagNames map[string][]string // filename → registered diagnostic provider names
	lspCompNames map[string][]string // filename → registered completion provider names
	// 当前正在加载的插件（供 host func 包装使用）
	loadFile string
	// 当前加载的 LSP 注册计数（用于判定 LSP-only 插件）
	lspRegCount int

	// 活跃 HTTP 服务器跟踪（host_listen 用）
	// pluginFile → 该插件启动的服务器列表
	activeServers map[string][]*http.Server

	// Hook 回调注册表（hook_on 宿主函数收集，Agent 触发挂载点时 Fire）
	hookReg *hookRegistry
}

// NewManager 创建插件管理器。
func NewManager(dir string, host *engine.HostFuncs) *Manager {
	m := &Manager{
		dir:           dir,
		host:          host,
		engines:       make(map[string]*engine.Engine),
		tools:         make(map[string]Tool),
		commands:      make(map[string]Command),
		rpcMethods:    make(map[string]RPCMethod),
		prompts:       make(map[string]Prompt),
		modTime:       make(map[string]time.Time),
		disabled:      make(map[string]bool),
		disabledPl:    make(map[string]bool),
		enabledPl:     make(map[string]bool),
		maxExec:       30 * time.Second,
		lspDiagNames:  make(map[string][]string),
		lspCompNames:  make(map[string][]string),
		activeServers: make(map[string][]*http.Server),
		hookReg:       newHookRegistry(),
	}
	// 包装 LSP 宿主函数，跟踪文件名
	if host != nil {
		origD := host.LSPRegisterDiagnostic
		origC := host.LSPRegisterCompletion
		host.LSPRegisterDiagnostic = func(name string, fn func(uri string) string) error {
			m.mu.Lock()
			m.lspDiagNames[m.loadFile] = append(m.lspDiagNames[m.loadFile], name)
			m.lspRegCount++
			m.mu.Unlock()
			if origD != nil {
				return origD(name, fn)
			}
			return nil
		}
		host.LSPRegisterCompletion = func(name string, fn func(uri string, line, col int) string) error {
			m.mu.Lock()
			m.lspCompNames[m.loadFile] = append(m.lspCompNames[m.loadFile], name)
			m.lspRegCount++
			m.mu.Unlock()
			if origC != nil {
				return origC(name, fn)
			}
			return nil
		}
		// HookOn：插件 hook_on() → Manager.hookReg 收集（按文件跟踪，热重载清理）
		host.HookOn = func(event string, cb func(ctxJSON string) (string, error)) error {
			if cb == nil {
				return fmt.Errorf("hook_on: 回调不能为 nil")
			}
			m.mu.Lock()
			file := m.loadFile
			m.mu.Unlock()
			return m.hookReg.Register(file, event, cb)
		}
		// host_listen：Manager 接管 HTTP 服务器创建，实现追踪和热重载关闭
		host.HostListen = func(addr string, handler func(string) string) (string, error) {
			m.mu.Lock()
			file := m.loadFile
			m.mu.Unlock()

			srv := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				reqMap := map[string]any{
					"method":  r.Method,
					"path":    r.URL.Path,
					"query":   r.URL.RawQuery,
					"body":    string(body),
					"headers": r.Header,
				}
				reqJSON, _ := json.Marshal(reqMap)
				respStr := handler(string(reqJSON))
				var resp struct {
					Status  int               `json:"status"`
					Body    string            `json:"body"`
					Headers map[string]string `json:"headers,omitempty"`
				}
				if err := json.Unmarshal([]byte(respStr), &resp); err != nil {
					http.Error(w, "handler 返回无效 JSON", 500)
					return
				}
				if resp.Status == 0 {
					resp.Status = 200
				}
				for k, v := range resp.Headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(resp.Status)
				w.Write([]byte(resp.Body))
			})}

			m.mu.Lock()
			m.activeServers[file] = append(m.activeServers[file], srv)
			m.mu.Unlock()

			go func() {
				if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					fmt.Fprintf(os.Stderr, "host_listen: %s: %v\n", addr, err)
				}
			}()
			return fmt.Sprintf("HTTP 服务器已启动: http://%s", addr), nil
		}
	}
	return m
}

// SetMaxExec 设置插件单次执行超时（默认 30s）。
func (m *Manager) SetMaxExec(d time.Duration) { m.maxExec = d }

// SetHookBus 把统一 hook 内核注入插件管理器（main.go 启动时调用）。
// 后续 hook_on 注册的回调直接走 hookbus.Dispatch，返回值中的受控动作会生效。
func (m *Manager) SetHookBus(b *hookbus.Bus) {
	m.hookReg.SetBus(b)
}

// FireHook 触发某挂载点事件：向所有注册该事件的插件回调分发 ctxJSON。
// 供 Agent 的 Hooks 桥接调用（见 cmd/mizar/main.go 的 On* 注册）。
// 返回 (成功数, 错误列表)；无回调时返回 (0, nil)。
func (m *Manager) FireHook(event string, ctxJSON string) (int, []error) {
	return m.hookReg.Fire(event, ctxJSON)
}

// HookCount 返回某事件已注册的回调数（测试/日志用）。
func (m *Manager) HookCount(event string) int {
	return m.hookReg.Count(event)
}

// LoadAll 扫描目录，加载/重载所有 .ts 插件。返回新增与失败的插件名。
func (m *Manager) LoadAll() (loaded []string, failed map[string]error) {
	return m.loadAll(false)
}

// ReloadAll 强制重载所有插件（忽略 modTime，用于 host 函数注入后同步）。
func (m *Manager) ReloadAll() (loaded []string, failed map[string]error) {
	return m.loadAll(true)
}

func (m *Manager) loadAll(force bool) (loaded []string, failed map[string]error) {
	failed = make(map[string]error)
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		failed["<dir>"] = err
		return nil, failed
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".ts") || strings.HasSuffix(e.Name(), ".js") {
			// 被禁用的插件文件：跳过加载（若已加载则卸载）
			if m.isPluginDisabled(e.Name()) {
				m.unloadPlugin(e.Name())
				continue
			}
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for _, f := range files {
		info, err := os.Stat(filepath.Join(m.dir, f))
		if err != nil {
			failed[f] = err
			continue
		}
		m.mu.Lock()
		old := m.modTime[f]
		m.mu.Unlock()
		if !force && !info.ModTime().After(old) && old.IsZero() == false {
			continue // 未变化
		}
		if err := m.loadPlugin(f); err != nil {
			failed[f] = err
		} else {
			loaded = append(loaded, f)
		}
	}
	// 清理已删除的插件（文件消失 → 调 plugin_cleanup + 注销工具/命令/RPC/hook/服务器）
	for f := range m.pluginFilesLocked() {
		if _, ok := filesSet(files)[f]; !ok {
			m.unloadPlugin(f)
		}
	}
	return loaded, failed
}

// filesSet 把文件名切片转成集合（删除检测用）。
func filesSet(files []string) map[string]bool {
	s := make(map[string]bool, len(files))
	for _, f := range files {
		s[f] = true
	}
	return s
}

// pluginFilesLocked 返回当前已加载插件的文件名集合。
func (m *Manager) pluginFilesLocked() map[string]struct{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]struct{}, len(m.engines))
	for f := range m.engines {
		out[f] = struct{}{}
	}
	return out
}

// unloadPlugin 卸载插件：调 plugin_cleanup + 注销全部注册项 + 关闭引擎。
func (m *Manager) unloadPlugin(filename string) {
	m.mu.Lock()
	if old, ok := m.engines[filename]; ok {
		delete(m.engines, filename)
		delete(m.modTime, filename)
		m.removeToolsLocked(filename)
		m.removeCommandsLocked(filename)
		m.removeRPCLocked(filename)
		m.removePromptsLocked(filename)
		m.removeLSPLocked(filename)
		m.removeServersLocked(filename)
		m.hookReg.RemoveFile(filename)
		m.mu.Unlock()
		// 生命周期回调（锁外）
		if old.Has(pluginCleanupFn) {
			if _, err := old.Call(pluginCleanupFn); err != nil {
				log.Printf("plugin_cleanup %s: %v", filename, err)
			}
		}
		old.Close()
		return
	}
	m.mu.Unlock()
}

// 纯 JS 插件直接执行（跳过 esbuild 编译），TS 才需要转译。
func (m *Manager) loadPlugin(filename string) error {
	path := filepath.Join(m.dir, filename)
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var js string
	if strings.HasSuffix(filename, ".ts") {
		js, err = engine.CompileTS(filename, string(src))
		if err != nil {
			return err
		}
	} else {
		js = string(src)
	}
	vm, err := engine.New(m.host)
	if err != nil {
		return err
	}

	// 设置当前加载文件名，以便 LSP/hook 宿主函数跟踪注册
	// 先快照并清理旧 hook（RunScript 会注册新 hook，须先移除旧文件残留）
	oldHooks := m.hookReg.SnapshotFile(filename)
	m.hookReg.RemoveFile(filename)
	m.mu.Lock()
	m.loadFile = filename
	m.lspRegCount = 0
	m.mu.Unlock()

	err = vm.RunScript(filename, js)

	m.mu.Lock()
	m.loadFile = ""
	lspRegs := m.lspRegCount
	m.mu.Unlock()

	if err != nil {
		vm.Close()
		m.hookReg.RestoreFile(oldHooks) // 回滚旧 hook
		return fmt.Errorf("exec %s: %w", filename, err)
	}

	// 收集导出的 tool_* 函数与 command_* 命令、rpc_* 方法、prompt_* 上下文片段
	tools := m.collectTools(filename, vm)
	cmds := m.collectCommands(filename, vm)
	rpcs := m.collectRPC(filename, vm)
	prompts := m.collectPrompts(filename, vm)

	if len(tools) == 0 && len(cmds) == 0 && len(rpcs) == 0 && len(prompts) == 0 && lspRegs == 0 {
		vm.Close()
		return fmt.Errorf("plugin %s: no tool_*, command_*, rpc_*, prompt_* exports or LSP providers found", filename)
	}
	// 原子替换：先收集再提交
	m.mu.Lock()
	// 移除旧引擎里属于该文件的工具、命令、RPC、prompt、LSP 提供者、Hook 回调
	m.removeToolsLocked(filename)
	m.removeCommandsLocked(filename)
	m.removeRPCLocked(filename)
	m.removePromptsLocked(filename)
	m.removeLSPLocked(filename)
	m.removeServersLocked(filename) // 关闭旧 HTTP 服务器，释放端口
	for _, t := range tools {
		// 工具名冲突检测：不同插件导出同名工具时警告（后者覆盖前者）。
		// 典型场景：memory.ts（本地 SQLite）与 memory_hmem.ts（HMEM 服务端）都导出 mem_*，
		// 二者应二选一（用 /disable_plugin 切换），不应同时启用。
		if exist, ok := m.tools[t.Name]; ok && exist.PluginFile != filename && exist.PluginFile != "" {
			log.Printf("⚠ 工具名冲突: %q 同时由 %s 与 %s 导出，后者生效（请用 /disable_plugin 禁用其一）",
				t.Name, exist.PluginFile, filename)
		}
		m.tools[t.Name] = t
	}
	for _, c := range cmds {
		m.commands[c.Name] = c
	}
	for _, r := range rpcs {
		m.rpcMethods[r.Name] = r
	}
	for _, p := range prompts {
		m.prompts[p.Name] = p
	}
	var old *engine.Engine
	if old, _ = m.engines[filename]; old != nil {
		delete(m.engines, filename) // 先移出，plugin_cleanup 失败也不阻塞替换
	}
	m.engines[filename] = vm
	if info, err := os.Stat(path); err == nil {
		m.modTime[filename] = info.ModTime()
	}
	m.mu.Unlock()

	// 生命周期回调（锁外执行，插件内可自由调宿主函数）：
	// 1) 旧引擎 plugin_cleanup —— 热重载反初始化
	if old != nil {
		if old.Has(pluginCleanupFn) {
			if _, err := old.Call(pluginCleanupFn); err != nil {
				return fmt.Errorf("plugin_cleanup %s: %w", filename, err)
			}
		}
		old.Close()
	}
	// 2) 新引擎 plugin_init —— 加载初始化
	if vm.Has(pluginInitFn) {
		if _, err := vm.Call(pluginInitFn); err != nil {
			return fmt.Errorf("plugin_init %s: %w", filename, err)
		}
	}
	return nil
}

// pluginSourceText 读取插件源码文本（用于提取工具/命令描述）。读取失败返回空串。
func (m *Manager) pluginSourceText(filename string) string {
	b, err := os.ReadFile(filepath.Join(m.dir, filename))
	if err != nil {
		return ""
	}
	return string(b)
}

// describePluginFunc 从插件源码提取函数用途描述，让模型无需读源码即可理解工具/命令。
// 收集函数定义前紧邻的注释块（支持 // 行注释与 /** JSDoc 块），遇空行或代码行即止；
// 无注释时返回兜底说明。
func describePluginFunc(src, funcName string) string {
	fallback := "插件提供的能力，直接调用（参数为 JSON 字符串，如有疑问可 /help 查看）"
	var kept []string
	for _, ln := range pluginFuncComment(src, funcName) {
		if strings.HasPrefix(ln, "@") {
			continue // 注解行（@timeout/@ack/...）不进描述
		}
		kept = append(kept, ln)
	}
	if len(kept) == 0 {
		return fallback
	}
	return strings.Join(kept, " ")
}

// pluginFuncComment 收集函数定义紧邻上方的注释行（含 @ 开头的注解行）。
// 允许函数上方 1 个空行的留白（常见风格），但已收集到注释后遇到空行即截止，
// 避免跨块合并（如插件头部说明把每个工具注释都吞掉）。
func pluginFuncComment(src, funcName string) []string {
	if src == "" {
		return nil
	}
	lines := strings.Split(src, "\n")
	needle := "function " + funcName + "("
	for i, ln := range lines {
		if !strings.Contains(ln, needle) {
			continue
		}
		// 头插保证顺序与源码一致。
		var block []string
		skippedBlank := false
		// 回溯上限 40 行：注释块本身可能很长 —— a2a 的 command_a2a 注释有 16 行
		// （@timeout + 十几条 @complete），原先 i-12 的窗口会把**最上面几行截掉**，
		// 表现是「第一层子命令没有 Tab 补全候选」（子命令级候选在靠下几行，反而能读到）。
		for j := i - 1; j >= 0 && j >= i-40; j-- {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				if len(block) > 0 || skippedBlank {
					break
				}
				skippedBlank = true
				continue
			}
			if strings.HasPrefix(t, "*/") {
				continue // JSDoc 结束行，继续向上找起点
			}
			if strings.HasPrefix(t, "/**") || strings.HasPrefix(t, "/*") {
				body := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(t, "/**"), "/*"))
				if body != "" {
					block = append([]string{body}, block...)
				}
				break
			}
			if strings.HasPrefix(t, "*") { // JSDoc 中间行
				body := strings.TrimSpace(strings.TrimPrefix(t, "*"))
				if body != "" {
					block = append([]string{body}, block...)
				}
				continue
			}
			if strings.HasPrefix(t, "//") {
				content := strings.TrimSpace(strings.TrimPrefix(t, "//"))
				if content != "" {
					block = append([]string{content}, block...)
				}
				continue
			}
			break // 其他代码行结束注释块
		}
		return block
	}
	return nil
}

func (m *Manager) collectTools(filename string, vm *engine.Engine) []Tool {
	var tools []Tool
	// 通过 JS 侧枚举全局函数名
	names, err := vm.GlobalNames()
	if err != nil {
		return nil
	}
	src := m.pluginSourceText(filename)
	for _, name := range names {
		if !strings.HasPrefix(name, "tool_") {
			continue
		}
		if !vm.Has(name) {
			continue
		}
		toolName := strings.TrimPrefix(name, "tool_")
		tools = append(tools, Tool{
			Name:        toolName,
			Description: describePluginFunc(src, name),
			PluginFile:  filename,
			Run: func(args string) (string, error) {
				res, err := vm.Call(name, args)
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
	return tools
}

func (m *Manager) removeToolsLocked(filename string) {
	for k, t := range m.tools {
		if t.PluginFile == filename {
			delete(m.tools, k)
		}
	}
}

// removeLSPLocked 移除某插件注册的所有 LSP 提供者。
func (m *Manager) removeLSPLocked(filename string) {
	for _, name := range m.lspDiagNames[filename] {
		if m.host != nil && m.host.LSPUnregisterDiagnostic != nil {
			m.host.LSPUnregisterDiagnostic(name)
		}
	}
	for _, name := range m.lspCompNames[filename] {
		if m.host != nil && m.host.LSPUnregisterCompletion != nil {
			m.host.LSPUnregisterCompletion(name)
		}
	}
	delete(m.lspDiagNames, filename)
	delete(m.lspCompNames, filename)
}

// removeServersLocked 关闭某插件启动的所有 HTTP 服务器（热重载时调用）。
func (m *Manager) removeServersLocked(filename string) {
	for _, srv := range m.activeServers[filename] {
		if srv != nil {
			// 优雅关闭：等待现有连接完成（最多 2s），强制关闭监听
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(ctx)
			cancel()
		}
	}
	delete(m.activeServers, filename)
}

// Tools 返回当前所有工具（按名排序，排除禁用的）。
func (m *Manager) Tools() []Tool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Tool, 0, len(m.tools))
	for _, t := range m.tools {
		if m.isToolDisabled(t.Name) {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SetDisabledTools 设置禁用的工具集合。
// 支持精确名与 glob 通配符（对齐 pi 1.0.4）：如 "bash"、"mcp__redis__*"、"*"。
// 禁用只影响工具注册表（LLM 看不到、调不到），不影响 System prompt ——
// 提示词保持字节稳定，前缀缓存不破坏。
func (m *Manager) SetDisabledTools(names []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range names {
		m.disabled[n] = true
	}
}

// isToolDisabled 判断工具是否被禁用（精确名或 glob 模式匹配）。
func (m *Manager) isToolDisabled(name string) bool {
	if m.disabled[name] {
		return true
	}
	for pat := range m.disabled {
		if !strings.ContainsAny(pat, "*?[") {
			continue // 无通配符的精确名已在上面命中
		}
		if ok, err := path.Match(pat, name); err == nil && ok {
			return true
		}
	}
	return false
}

// ---------- 插件级启用/禁用 ----------

// isPluginDisabled 判断某插件文件是否被禁用。
func (m *Manager) isPluginDisabled(filename string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.disabledPl[filename]
}

// PluginDisabled 导出判断（供命令层查询）。
func (m *Manager) PluginDisabled(filename string) bool { return m.isPluginDisabled(filename) }

// SetPluginDisabled 启用/禁用某个插件文件。
// 禁用会立即卸载该插件（注销其工具/命令/RPC/hook/服务器）；
// 启用需要调用方随后 LoadAll/ReloadAll 才能加载进来。
func (m *Manager) SetPluginDisabled(filename string, disabled bool) {
	m.mu.Lock()
	if disabled {
		m.disabledPl[filename] = true
		delete(m.enabledPl, filename)
	} else {
		delete(m.disabledPl, filename)
		// 显式启用要留痕：覆盖 defaultDisabledPlugins 的默认禁用（重启后仍启用）
		m.enabledPl[filename] = true
	}
	m.mu.Unlock()
	if disabled {
		m.unloadPlugin(filename)
	}
	m.saveDisabledPlugins()
}

// disabledPluginsPath 禁用清单持久化路径（插件目录下的隐藏文件）。
func (m *Manager) disabledPluginsPath() string {
	return filepath.Join(m.dir, ".disabled.json")
}

// saveDisabledPlugins 把禁用/显式启用清单落盘（幂等，失败仅日志）。
func (m *Manager) saveDisabledPlugins() {
	list := m.DisabledPlugins()
	m.mu.RLock()
	enabled := make([]string, 0, len(m.enabledPl))
	for f := range m.enabledPl {
		enabled = append(enabled, f)
	}
	m.mu.RUnlock()
	sort.Strings(enabled)
	payload := map[string]any{"disabled": list}
	if len(enabled) > 0 {
		payload["enabled"] = enabled
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(m.disabledPluginsPath(), data, 0o644)
}

// defaultDisabledPlugins 是「默认禁用」的内置插件（用户可 /plugins enable 开启）。
//
// 与 assets 里的 .disabled.json 双保险：老用户机的 .disabled.json 若被改过，
// 资产同步会跳过覆盖（保护用户改动），光靠文件兜不住默认禁用。
// 只对「目录里确实存在该文件」的插件生效（见 LoadDisabledPlugins）。
var defaultDisabledPlugins = []string{
	"memory_hmem.ts",  // 需自建 HMEM 服务；SQLite 版 memory.ts 为默认后端
	"time_context.ts", // 时间感知：按间隔注入当前时间，默认关闭（注入会扰动 volatile 缓存）
	"a2a.ts",          // 局域网 P2P 协作：开 UDP 组播端口，默认关闭（避免被安全软件误判为扫描）
}

// LoadDisabledPlugins 从插件目录的 .disabled.json 读入禁用清单（启动时调用）。
// 优先级：defaultDisabledPlugins（默认禁用） < .disabled.json 的 disabled < enabled（显式启用）。
func (m *Manager) LoadDisabledPlugins() {
	m.mu.Lock()
	for _, n := range defaultDisabledPlugins {
		// 只对确实存在的插件文件生效，避免不存在也进禁用清单（/plugins 列出一堆幽灵项）
		if _, err := os.Stat(filepath.Join(m.dir, n)); err == nil {
			m.disabledPl[n] = true
		}
	}
	m.mu.Unlock()

	data, err := os.ReadFile(m.disabledPluginsPath())
	if err != nil {
		return
	}
	var f struct {
		Disabled []string `json:"disabled"`
		Enabled  []string `json:"enabled"`
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	m.mu.Lock()
	for _, n := range f.Disabled {
		m.disabledPl[n] = true
		delete(m.enabledPl, n)
	}
	for _, n := range f.Enabled {
		delete(m.disabledPl, n)
		m.enabledPl[n] = true
	}
	m.mu.Unlock()
}

// DisabledPlugins 返回当前被禁用的插件文件名列表（排序）。
func (m *Manager) DisabledPlugins() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.disabledPl))
	for f := range m.disabledPl {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// PluginFiles 返回目录中全部插件文件名（排序），含已禁用与加载失败的。
func (m *Manager) PluginFiles() []string {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".ts") || strings.HasSuffix(e.Name(), ".js") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// LoadedPlugins 返回当前已成功加载的插件文件名（排序）。
func (m *Manager) LoadedPlugins() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.engines))
	for f := range m.engines {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// Dir 返回插件目录路径。
func (m *Manager) Dir() string { return m.dir }

// Get 按名取工具（禁用的返回 false）。
func (m *Manager) Get(name string) (Tool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tools[name]
	if ok && m.isToolDisabled(name) {
		return t, false
	}
	return t, ok
}

// SetOnToolCall 注册工具调用回调（每次工具被调用都会触发，用于技能统计）。
func (m *Manager) SetOnToolCall(fn func(name string)) {
	m.mu.Lock()
	m.onTool = fn
	m.mu.Unlock()
}

// Call 执行工具（带超时）。
func (m *Manager) Call(name, args string) (string, error) {
	return m.CallInDir(name, args, "")
}

// CallInDir 与 Call 同构，但把 cwd 作为「本次调用」的参数传给工具（per-call cwd）。
//
// 为什么 cwd 必须是参数而不是 Manager 字段：Manager 是进程级共享的，多个 Web
// 会话并发运行时若把 cwd 存到 m.cwd 会互相覆盖，又退回全局状态陷阱。
// 工具没填 RunInDir（JS 插件工具、非文件类内置工具）时退回 Run，行为不变。
func (m *Manager) CallInDir(name, args, cwd string) (string, error) {
	t, ok := m.Get(name)
	if !ok {
		return "", fmt.Errorf("tool %q not found（若刚创建了实现该工具的插件文件，请先调用 reload_plugins 工具加载后再试"+"；/xxx 斜杠命令不能作为工具调用）", name)
	}
	// 统计回调（技能每次使用 +1）
	m.mu.RLock()
	cb := m.onTool
	m.mu.RUnlock()
	if cb != nil {
		cb(name)
	}
	type res struct {
		out string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		// 工具实现（内置与插件）可能 panic（如第三方解析库遇到畸形文件）。
		// 这里兜底 recover，避免单个工具 panic 直接终止整个进程。
		defer func() {
			if r := recover(); r != nil {
				ch <- res{"", fmt.Errorf("tool %q panicked: %v", name, r)}
			}
		}()
		var out string
		var err error
		if cwd != "" && t.RunInDir != nil {
			out, err = t.RunInDir(cwd, args)
		} else {
			out, err = t.Run(args)
		}
		ch <- res{out, err}
	}()
	// NoTimeout 工具（如 ask_user_question）不设上限，一直等到 Run 返回。
	if t.NoTimeout {
		r := <-ch
		return clampToolOutput(name, r.out), r.err
	}
	// 本次调用的执行上限：默认 maxExec，工具可用 TimeoutFor 按参数放宽/收紧
	// （内置 bash 用它把上限对齐到自己的 timeout 参数）。
	limit := m.maxExec
	if t.TimeoutFor != nil {
		if d := t.TimeoutFor(args); d > 0 {
			limit = d
		}
	}
	select {
	case r := <-ch:
		return clampToolOutput(name, r.out), r.err
	case <-time.After(limit):
		return "", toolTimeoutErr(name, limit)
	}
}

// toolTimeoutErr 工具执行超时的错误文案。
//
// 只说「超时」会让模型误以为这次调用「什么都没发生」而原地重试——而已放弃的
// 调用底层可能仍在后台继续（写了一半的文件、还在跑的进程、已发出的请求），
// 盲重试会造成重复副作用（依据 2026-12 arXiv 2612.46686 对 coding-agent
// harness 报告中断调用的实证研究）。所以文案里明确写出：调用已放弃、
// 副作用可能已发生、先检查状态再决定。
func toolTimeoutErr(name string, limit time.Duration) error {
	return fmt.Errorf("tool execution timeout: %s（%s 内未返回；本次调用已放弃，但底层执行可能仍在后台继续，副作用可能已发生——不要盲目重试同一调用，先检查状态（文件/进程/服务）再决定）",
		name, limit)
}

// maxToolOutputBytes 单个工具结果的兜底体量上限（64KB）。
const maxToolOutputBytes = 64 << 10

// clampToolOutput 兜底限制工具输出体量：超过上限就截头部，并把完整内容落盘到
// 临时文件，在结果里带上路径。
//
// 为什么要有这层兜底：bash / read / grep 各自会截断自己的输出，但工具不止这几个
// （插件工具、find、ls、image_* …），任何一个返回几 MB 文本都会把整轮上下文撑爆。
// 历史教训：grep 加 context 扫到二进制文件，一条 3.4MB 的输出进了会话（≈98 万
// token），不但每次请求都贵，压缩时还因为它「占满 KeepRecent」压不下去。
func clampToolOutput(name, out string) string {
	if len(out) <= maxToolOutputBytes {
		return out
	}
	head := out[:maxToolOutputBytes]
	// 尽量在换行处切，别把一行切成两半（半行看着像坏了）
	if i := strings.LastIndexByte(head, '\n'); i > maxToolOutputBytes/2 {
		head = head[:i]
	}
	if path, err := dumpToolOutput(out); err == nil {
		return fmt.Sprintf("%s\n\n[%s 输出 %d 字节，超过 %d 字节上限已截断。完整输出已落盘: %s —— 用 read 分段查看或 grep 该文件]",
			head, name, len(out), maxToolOutputBytes, path)
	}
	return fmt.Sprintf("%s\n\n[%s 输出 %d 字节，超过 %d 字节上限已截断（落盘失败）]",
		head, name, len(out), maxToolOutputBytes)
}

// dumpToolOutput 把超限的工具输出落盘到临时文件，返回路径。
// 目录用 caps 探测到的可写临时目录（Android / 精简容器里 /tmp 可能不存在）。
func dumpToolOutput(content string) (string, error) {
	f, err := os.CreateTemp(caps.Get().TempDir, "mizar-tool-*.log")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// PluginNames 返回已加载插件名。
func (m *Manager) PluginNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.engines))
	for f := range m.engines {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// RegisterBuiltin 注册内置工具（Go 侧实现，来源标记 <builtin>，不受插件热重载影响）。
func (m *Manager) RegisterBuiltin(t Tool) {
	if t.PluginFile == "" {
		t.PluginFile = "<builtin>"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tools[t.Name] = t
}

// RemoveBuiltin 移除内置工具。
func (m *Manager) RemoveBuiltin(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tools, name)
}
