// 非交互单工具执行（`mizar -tool <name>`）—— 让 bash 管道能调用内置工具。
//
// 解决什么：内置工具（grep/read/find/ls/edit…）只能由模型逐轮调用，一次请求
// 一条结果。模型想「对 50 个文件都跑一遍 grep」得发 50 轮工具调用，每轮都要
// 重新上传整个上下文（Programmatic Tool Calling 之所以省 token，就是把 N 轮
// 往返折叠成一轮）。有了这个入口，模型可以写一条 bash：
//
//	for f in $(mizar -tool find -tool-args '{"pattern":"**/*.go"}'); do
//	  mizar -tool grep -tool-args "{\"pattern\":\"TODO\",\"path\":\"$f\"}"
//	done
//
// 于是一轮工具调用完成全部检索，上下文里只留一条结果。
//
// 为什么必须走「轻量初始化」：这个命令会被 bash 循环调几百次，任何多余开销
// 都乘以几百。所以这里刻意**不加载插件、不连 MCP、不解析技能、不释放资产**，
// 只注册内置工具（plugins 包里那批由 builtins.All 提供，纯 Go 实现，零依赖）。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mizar/internal/builtins"
	"mizar/internal/config"
	"mizar/internal/plugins"
	"mizar/internal/shell"
)

// toolCLIFlags 注册 -tool 相关 flag（main 里调用，返回值供判断是否进入该模式）。
type toolCLIFlags struct {
	Name string
	Args string
	List bool
	Cwd  string
}

// runToolCLI 执行 `mizar -tool <name> [-tool-args '<json>']`。
//
// 输出：工具返回的原样文本（不额外加前后缀，方便直接进管道）。
// 退出码：0 成功，1 工具报错，2 用法/工具不存在。
func runToolCLI(f toolCLIFlags) {
	// 技能目录：与主流程同规则（默认 ~/.mizar/skills）。
	skAbs := filepath.Join(config.ConfigDir(), "skills")
	pm := plugins.NewManager("", nil)
	for _, t := range builtins.All(skAbs, nil) {
		pm.RegisterBuiltin(t)
	}
	// bash 工具/相对路径的基准目录：-tool-cwd 优先，否则进程 cwd。
	cwd := f.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	// 恢复 /shell 的选择（bash 工具在 Windows 上用 pwsh 还是 cmd 就靠这个）。
	if scfg, err := config.Load(config.DefaultPath()); err == nil && scfg.Shell != "" {
		shell.Init(scfg.Shell)
	}

	if f.List {
		var names []string
		for _, t := range pm.Tools() {
			desc := t.Description
			if i := strings.IndexAny(desc, "\n"); i >= 0 {
				desc = desc[:i]
			}
			names = append(names, fmt.Sprintf("%-18s %s", t.Name, truncateStr(desc, 90)))
		}
		sort.Strings(names)
		fmt.Println(strings.Join(names, "\n"))
		return
	}

	args := f.Args
	if args == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ 读 stdin 失败: %v\n", err)
			os.Exit(2)
		}
		args = strings.TrimSpace(string(b))
	}
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	// 括号写法：-tool-args 省略时也允许 `-tool 'grep {"pattern":"x"}'` 这种连写。
	if strings.ContainsAny(f.Name, " {") {
		if i := strings.IndexAny(f.Name, " {"); i > 0 {
			name := strings.TrimSpace(f.Name[:i])
			rest := strings.TrimSpace(strings.TrimLeft(f.Name[i:], " "))
			if rest != "" && args == "{}" {
				args = rest
			}
			f.Name = name
		}
	}
	// 参数不是合法 JSON 时给出明确提示（比工具内部的 Unmarshal 报错好懂）。
	if !json.Valid([]byte(args)) {
		fmt.Fprintf(os.Stderr, "✗ -tool-args 不是合法 JSON: %s\n  例: mizar -tool grep -tool-args '{\"pattern\":\"TODO\",\"path\":\".\"}'\n", truncateStr(args, 120))
		os.Exit(2)
	}
	if _, ok := pm.Get(f.Name); !ok {
		fmt.Fprintf(os.Stderr, "✗ 未知工具 %q（mizar -tool list 看可用清单）\n", f.Name)
		os.Exit(2)
	}
	out, err := pm.CallInDir(f.Name, args, cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ %s: %v\n", f.Name, err)
		// 有部分输出也照发到 stdout，管道下游还能拿到已得到的部分。
		if strings.TrimSpace(out) != "" {
			fmt.Println(out)
		}
		os.Exit(1)
	}
	fmt.Println(out)
}

// toolCLIFlagsFrom 从已解析的 flag 组装（便于单测）。
func toolCLIFlagsFrom(name, args, cwd string, list bool) toolCLIFlags {
	return toolCLIFlags{Name: name, Args: args, Cwd: cwd, List: list}
}

// 编译期断言：flag 包在本文件被用到（避免以后删字段后 import 变 unused）。
var _ = flag.String
