// 斜杠命令支持：插件导出 command_<name> 函数，注册为 Agent 可调用的
// 交互命令（/name args）。与 tool_* 同一套收集/热重载机制。
package plugins

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"mizar/internal/engine"
)

// Command 是注册到 Agent 的一个斜杠命令。
type Command struct {
	Name        string // 如 model（调用为 /model）
	Description string // 帮助文本
	PluginFile  string // 来源插件文件
	Run         func(args string) (string, error)
	Timeout     time.Duration // 执行超时；0=沿用调用方默认
	Ack         string        // 执行前的即时提示；空=不提示
	// ArgComplete 参数 Tab 补全候选（来自命令注释里的 @complete 注解，见 parseCmdMeta）。
	// 签名与 agent.Command.ArgComplete 一致：入参是命令名之后已输入的原文。
	ArgComplete func(args string) []string
}

// defaultPluginCmdTimeout 插件命令的默认执行超时。
// 插件命令常常访问网络（搜索、下载、调 API），沿用 TUI 侧 5s 默认值不够用；
// 插件可在函数注释里用「@timeout 30s」显式覆盖。
const defaultPluginCmdTimeout = 60 * time.Second

// collectCommands 从引擎收集 command_* 函数。
func (m *Manager) collectCommands(filename string, vm *engine.Engine) []Command {
	var cmds []Command
	names, err := vm.GlobalNames()
	if err != nil {
		return nil
	}
	src := m.pluginSourceText(filename)
	for _, name := range names {
		if !strings.HasPrefix(name, "command_") {
			continue
		}
		if !vm.Has(name) {
			continue
		}
		cmdName := strings.TrimPrefix(name, "command_")
		comment := pluginFuncComment(src, name)
		timeout, ack, complete := parseCmdMeta(comment, defaultPluginCmdTimeout)
		cmd := Command{
			Name:        cmdName,
			Description: describePluginFunc(src, name),
			PluginFile:  filename,
			Timeout:     timeout,
			Ack:         ack,
			ArgComplete: complete,
		}
		cmd.Run = func(args string) (string, error) {
			// 命令声明的 @timeout（如 /market 的 300s）传导到引擎调用层：
			// 否则外层 DispatchAsync 给了 300s，内层 goja 30s 就 Interrupt，
			// 批量安装这类慢命令照样被掐死（"call timed out"）。
			res, err := vm.CallWithTimeout(cmd.Timeout, name, args)
			if err != nil {
				return "", err
			}
			if res == nil {
				return "", nil
			}
			return fmt.Sprintf("%v", res), nil
		}
		cmds = append(cmds, cmd)
	}
	return cmds
}

// parseCmdMeta 从命令函数注释里解析元注解：
//
//	@timeout 30s   —— 执行超时（Go duration 或纯秒数）
//	@ack 正在搜索…  —— 执行前的即时提示（长耗时命令避免"卡住没反应"）
//	@complete peers discover inbox   —— 第一个参数的 Tab 补全候选
//	@complete project: add use del   —— 已输入 project 后，下一个参数的候选
//
// @complete 可写多行，累加候选；行内以第一个 ":" 区分「子命令前缀」与候选（无 ":" 即第一层）。
func parseCmdMeta(comment []string, defTimeout time.Duration) (time.Duration, string, func(args string) []string) {
	timeout := defTimeout
	ack := ""
	spec := newCmdCompleteSpec()
	for _, ln := range comment {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), "*"))
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "@timeout ") {
			v := strings.TrimSpace(t[len("@timeout "):])
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				timeout = d
			} else if secs, err2 := strconv.Atoi(v); err2 == nil && secs > 0 {
				timeout = time.Duration(secs) * time.Second
			}
			continue
		}
		if strings.HasPrefix(low, "@ack ") {
			ack = strings.TrimSpace(t[len("@ack "):])
		}
		if strings.HasPrefix(low, "@complete ") {
			spec.add(strings.TrimSpace(t[len("@complete "):]))
		}
	}
	return timeout, ack, spec.completer()
}

// cmdCompleteSpec 是插件命令 @complete 注解的解析结果（静态候选表）。
type cmdCompleteSpec struct {
	first []string
	sub   map[string][]string // 已输入的子命令 → 下一位置候选
}

func newCmdCompleteSpec() *cmdCompleteSpec {
	return &cmdCompleteSpec{sub: map[string][]string{}}
}

// add 解析一条 @complete 声明：`a b c`（第一层）或 `sub: a b c`（sub 之后的下一层）。
func (s *cmdCompleteSpec) add(body string) {
	key := ""
	cands := body
	if i := strings.Index(body, ":"); i >= 0 {
		key = strings.TrimSpace(body[:i])
		cands = body[i+1:]
	}
	words := strings.Fields(cands)
	if len(words) == 0 {
		return
	}
	if key == "" {
		s.first = append(s.first, words...)
		return
	}
	s.sub[key] = append(s.sub[key], words...)
}

// completer 生成 ArgComplete 函数；没有声明任何候选时返回 nil。
func (s *cmdCompleteSpec) completer() func(args string) []string {
	if len(s.first) == 0 && len(s.sub) == 0 {
		return nil
	}
	return func(args string) []string {
		done, _ := splitCmdArgs(args)
		switch len(done) {
		case 0:
			return s.first
		case 1:
			return s.sub[done[0]]
		}
		return nil
	}
}

// splitCmdArgs 把已输入的参数文本拆成「已完成的 token」与「正在输入的 token」。
// 与 cmd/mizar/cmdcomplete.go 的 splitArgs 同语义：末尾空白表示在补新 token。
func splitCmdArgs(args string) (done []string, cur string) {
	if strings.TrimSpace(args) == "" {
		return nil, ""
	}
	fields := strings.Fields(args)
	if strings.HasSuffix(args, " ") || strings.HasSuffix(args, "\t") {
		return fields, ""
	}
	return fields[:len(fields)-1], fields[len(fields)-1]
}

// removeCommandsLocked 移除某插件注册的所有命令。
func (m *Manager) removeCommandsLocked(filename string) {
	for k, c := range m.commands {
		if c.PluginFile == filename {
			delete(m.commands, k)
		}
	}
}

// Commands 返回当前所有命令（按名排序）。
func (m *Manager) Commands() []Command {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Command, 0, len(m.commands))
	for _, c := range m.commands {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GetCommand 按名取命令。
func (m *Manager) GetCommand(name string) (Command, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.commands[name]
	return c, ok
}

// CallCommand 执行命令（带超时）。
func (m *Manager) CallCommand(name, args string) (string, error) {
	c, ok := m.GetCommand(name)
	if !ok {
		return "", fmt.Errorf("command %q not found", name)
	}
	type res struct {
		out string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		// 兜底 recover（同 Manager.Call）：命令实现 panic 不能杀进程。
		defer func() {
			if rec := recover(); rec != nil {
				ch <- res{"", fmt.Errorf("command %q panicked: %v", name, rec)}
			}
		}()
		out, err := c.Run(args)
		ch <- res{out, err}
	}()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-time.After(m.maxExec):
		return "", errors.New("command execution timeout: " + name)
	}
}
