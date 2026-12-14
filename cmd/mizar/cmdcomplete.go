package main

// cmdcomplete.go —— 内部命令（斜杠命令）的 Tab 补全。
//
// 背景（用户诉求）：/config 的设置项越来越多，" /config cont " 敲完还得手打
// context_window；希望所有内部命令都像文件路径那样能 Tab 补全。
//
// 分工（谁负责什么）：
//   - agent.Command.ArgComplete 声明「该命令在此参数位置有哪些候选」（各自最近的
//     地方声明，加字段不牵动别处）；
//   - completeCommandToken 把整行拆成 head + 候选，TUI 与经典 REPL 共用同一份逻辑，
//     保证两边行为一致；
//   - 没有候选的命令回退显示 Description（hint）——「按 Tab 一定给反应」，不至于
//     像以前那样参数位置按 Tab 毫无动静。
//
// 补全顺序：命令名 → 命令参数 → （非命令行）@ 路径/工具/命令，见 tui.go / interactive.go。

import (
	"sort"
	"strings"

	"mizar/internal/agent"
)

// 常用枚举值（补全用；与各命令 Run 内接受的值保持一致）。
var (
	thinkLevelArgs = []string{"auto", "off", "low", "medium", "high", "xhigh", "max", "cycle"}
	chatColorArgs  = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white", "grey", "default"}
	permissionArgs = []string{"auto", "default", "acceptEdits", "plan", "reset"}
	mouseArgs      = []string{"on", "off", "toggle", "status"}
	memoryCatArgs  = []string{"user", "feedback", "project", "reference"}
	learnArgs      = []string{"graph", "reflect", "json"}
	trustArgs      = []string{"list", "reset", "path"}
	goalArgs       = []string{"status", "pause", "resume", "complete", "clear", "blocked", "gate", "subgoal"}
	providerArgs   = []string{"list", "add", "use", "del"}
	pluginsSubArgs = []string{"list", "info", "enable", "disable", "reload"}
	skillsSubArgs  = []string{"list", "stats", "enable", "disable"}
	mcpSubArgs     = []string{"list", "add", "scan", "import", "auth", "unauth", "remove", "test", "verify", "reload"}
	zigSubArgs     = []string{"init", "path", "clean", "new-mcp", "new-wasm"}
	sessionSubArgs = []string{"new", "current"}
	memorySubArgs  = []string{"add", "rm", "clear", "list"}
	optBoolArgs    = []string{"on", "off", "default"} // 可选布尔型配置项取值（default=清除）
)

// cmdCompleteDeps 汇总各命令补全器需要的运行时数据。
//
// 用函数而不是现成切片：会话、插件、技能、MCP server 都可能随时变（新建会话、
// 热重载插件），补全必须看到最新状态。
type cmdCompleteDeps struct {
	configFields []cfgField
	templates    func() []string // prompt 模板名
	plugins      func() []string // 插件文件名
	sessions     func() []string // 会话 ID
	skills       func() []string // 技能名
	mcpServers   func() []string // MCP server 名
	tasks        func() []string // 任务书名
	shells       func() []string // 可选 shell 名（auto 由补全器补）
	models       func() []string // 模型清单（来自 /model 执行时的缓存，不发网络请求）
}

// completeCommandToken 对以 "/" 开头的输入做 Tab 补全。
//
// 返回：
//
//	head  当前正在补的 token 之前的整行前缀（替换 token 时保留）
//	cands 当前 token 的候选（已按已输入前缀过滤、去重、排序）
//	tail  当前 token 之后的文本（TUI 只在行尾补，恒为空；留给 liner 的 head/list/tail 协议）
//	hint  无候选时的兜底提示（命令用法描述）
//
// 非命令行输入（如 "/data/codes 看看" 这类路径消息）返回全零值，调用方跳过。
func completeCommandToken(line string, cmds []agent.Command) (head string, cands []string, tail string, hint string) {
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, "/") {
		return "", nil, "", ""
	}
	lead := line[:len(line)-len(trimmed)]
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return lead, commandNameArgs(cmds), "", ""
	}
	cmdWord := fields[0]

	// 命令名补全（还没输空格：正在敲命令名）
	if len(fields) == 1 && !endsWithSpace(trimmed) {
		return lead, filterPrefix(commandNameArgs(cmds), cmdWord), "", ""
	}

	name := strings.TrimPrefix(cmdWord, "/")
	c, ok := findCommand(cmds, name)
	if !ok {
		// 不是注册命令：交给上层（可能是路径/普通消息），不插手
		return "", nil, "", ""
	}
	// 参数补全：argsText 保留末尾空白（用于判断是否在补新 token）
	argsText := strings.TrimLeft(trimmed[len(cmdWord):], " \t")
	_, cur := splitArgs(argsText)
	head = line[:len(line)-len(cur)]
	if c.ArgComplete == nil {
		return head, nil, "", flattenOneLine(c.Description)
	}
	if cands = filterPrefix(c.ArgComplete(argsText), cur); len(cands) == 0 {
		return head, nil, "", flattenOneLine(c.Description)
	}
	return head, cands, "", ""
}

// newCommandCompleters 内置命令 → 参数补全器。
//
// 只登记「参数有确定候选」的命令；纯自由文本命令（/chat、/search、/handoff…）
// 不登记，入口自动回退显示用法描述。
func newCommandCompleters(d cmdCompleteDeps) map[string]func(args string) []string {
	m := map[string]func(string) []string{}

	// /config <键> [值]：键名 → 枚举/开关取值
	m["config"] = func(args string) []string {
		done, _ := splitArgs(args)
		switch len(done) {
		case 0:
			return configKeys(d.configFields)
		case 1:
			return configValueArgs(d.configFields, done[0])
		}
		return nil
	}

	m["think"] = staticArgs(thinkLevelArgs...)
	m["permission"] = staticArgs(permissionArgs...)
	m["mouse"] = staticArgs(mouseArgs...)
	m["learn"] = staticArgs(learnArgs...)
	m["goal"] = staticArgs(goalArgs...)
	m["zig"] = staticArgs(zigSubArgs...)
	m["provider"] = staticArgs(providerArgs...)
	m["trust"] = staticArgs(trustArgs...)

	m["color"] = subArgs([]string{"user", "ai", "reset"}, func(done []string) []string {
		if len(done) == 1 && done[0] != "reset" {
			return chatColorArgs
		}
		return nil
	})

	m["shell"] = func(string) []string {
		out := []string{"auto"}
		if d.shells != nil {
			out = append(out, d.shells()...)
		}
		return out
	}
	m["plugins"] = subArgs(pluginsSubArgs, func(done []string) []string {
		if len(done) == 1 && d.plugins != nil {
			switch done[0] {
			case "enable", "disable", "info":
				return d.plugins()
			}
		}
		return nil
	})
	// 旧命令名的兼容别名：参数直接是插件名
	pluginNameOnly := func(string) []string {
		if d.plugins == nil {
			return nil
		}
		return d.plugins()
	}
	m["enable_plugin"] = pluginNameOnly
	m["disable_plugin"] = pluginNameOnly

	m["skills"] = subArgs(skillsSubArgs, func(done []string) []string {
		if len(done) == 1 && d.skills != nil {
			switch done[0] {
			case "enable", "disable":
				return d.skills()
			}
		}
		return nil
	})

	m["mcp"] = subArgs(mcpSubArgs, func(done []string) []string {
		if len(done) == 1 && done[0] == "import" {
			return []string{"all", "--overwrite"}
		}
		if len(done) != 1 || d.mcpServers == nil {
			return nil
		}
		switch done[0] {
		case "auth", "unauth", "remove", "test", "verify":
			return d.mcpServers()
		}
		return nil
	})

	m["memory"] = subArgs(memorySubArgs, func(done []string) []string {
		if len(done) == 1 && done[0] != "list" {
			return memoryCatArgs
		}
		return nil
	})

	m["session"] = subArgs(sessionSubArgs, func(done []string) []string {
		if len(done) == 0 || d.sessions == nil {
			return nil
		}
		// 第 1 个参数是会话 ID（支持前缀匹配，见 /session 实现）
		return d.sessions()
	})

	// /model：候选取自最近一次 /model 执行时缓存的清单（未执行过则回退显示用法）
	m["model"] = func(string) []string {
		if d.models == nil {
			return nil
		}
		return d.models()
	}

	m["template"] = func(string) []string {
		if d.templates == nil {
			return nil
		}
		return d.templates()
	}
	m["tasks"] = func(string) []string {
		if d.tasks == nil {
			return nil
		}
		return d.tasks()
	}
	return m
}

// attachCommandCompleters 把补全器挂到已注册命令上。
//
// 命令分散在 main() 各处注册，统一在这里挂载补全器：加新补全只改 newCommandCompleters，
// 不必回到每处注册点补一行。
func attachCommandCompleters(reg *agent.CommandRegistry, table map[string]func(args string) []string) {
	for name, fn := range table {
		if fn == nil {
			continue
		}
		c, ok := reg.Get(name)
		if !ok {
			continue
		}
		c.ArgComplete = fn
		reg.Register(c)
	}
}

// staticArgs 固定候选表补全器。
func staticArgs(words ...string) func(string) []string {
	return func(string) []string { return words }
}

// subArgs 生成「子命令 + 位置参数」补全器：第 1 个 token 给 subs，
// 之后的 token 交给 rest（rest 自行按 done[0] 判断该位置有哪些候选）。
func subArgs(subs []string, rest func(done []string) []string) func(string) []string {
	return func(args string) []string {
		done, _ := splitArgs(args)
		if len(done) == 0 {
			return subs
		}
		if rest == nil {
			return nil
		}
		return rest(done)
	}
}

// splitArgs 把参数文本拆成「已输入的 token」与「正在输入的 token」。
//
// 末尾是空白 = 正在补新 token（cur 为空，done 包含此前全部 token）。
func splitArgs(args string) (done []string, cur string) {
	if strings.TrimSpace(args) == "" {
		return nil, ""
	}
	fields := strings.Fields(args)
	if endsWithSpace(args) {
		return fields, ""
	}
	return fields[:len(fields)-1], fields[len(fields)-1]
}

// endsWithSpace 判断末尾是否为空白。
func endsWithSpace(s string) bool {
	if s == "" {
		return false
	}
	c := s[len(s)-1]
	return c == ' ' || c == '\t'
}

// filterPrefix 保留以 cur 开头的候选（去重 + 排序，输出稳定）。
func filterPrefix(cands []string, cur string) []string {
	out := make([]string, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		if c == "" || seen[c] || !strings.HasPrefix(c, cur) {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// commandNameArgs 返回全部命令名（带斜杠）。
func commandNameArgs(cmds []agent.Command) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, "/"+c.Name)
	}
	return out
}

// findCommand 按名字查命令（commands.List 是排序切片，命令数不多，线性即可）。
func findCommand(cmds []agent.Command, name string) (agent.Command, bool) {
	for _, c := range cmds {
		if c.Name == name {
			return c, true
		}
	}
	return agent.Command{}, false
}

// configKeys 返回可补全的配置键（hidden 的除外）。
func configKeys(fields []cfgField) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if !f.hidden {
			out = append(out, f.key)
		}
	}
	sort.Strings(out)
	return out
}

// configValueArgs 返回某个配置项的取值候选（枚举项与开关项；其余类型无候选）。
func configValueArgs(fields []cfgField, key string) []string {
	f := findField(fields, key)
	if f == nil {
		return nil
	}
	switch f.typ {
	case "enum":
		return f.enum
	case "bool":
		return []string{"on", "off"}
	case "optbool":
		return optBoolArgs
	}
	return nil
}

// flattenOneLine 把多行描述压成一行（提示条只占一行）。
func flattenOneLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.Join(strings.Fields(s), " ")
}
