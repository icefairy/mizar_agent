package builtins

// self_ptrace.go：拦截 bash 工具里「attach 自身进程」的调试命令。
//
// 背景：strace/gdb/lldb -p <mizar_pid> 会把 mizar 的全部线程置为 ptrace_stop，
// Go runtime 停摆 → toolBash 的 60s 超时定时器、TUI 事件循环、按键读取全部冻结，
// 用户无法输入任何内容自救（外部 strace 子进程又会卡在 mizar 持有的 stderr 管道上）。
// 因此必须在启动子进程之前直接拒绝，auto 权限模式也不放行。
//
// 判定只针对「命令位置是调试器 + -p 指向自身」这一种高确定性形态，
// attach 其他 pid、不带 -p 的 strace 均不误伤。

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

var ptraceDebuggers = map[string]bool{
	"strace": true,
	"gdb":    true,
	"lldb":   true,
	"perf":   true,
}

// 常见外层包装器：跳过它们后才是真正的命令位置。
var ptraceWrappers = map[string]bool{
	"sudo": true, "doas": true, "timeout": true, "nohup": true,
	"env": true, "nice": true, "ionice": true, "setsid": true,
	"stdbuf": true, "time": true, "command": true, "exec": true,
}

// isSelfPtrace 判断 cmd 是否会让调试器 attach 到 selfPID（mizar 自身）。
func isSelfPtrace(cmd string, selfPID int) bool {
	normalized := collapseSubshells(cmd)
	for _, seg := range splitShellSegments(normalized) {
		tokens := strings.Fields(seg)
		if len(tokens) == 0 {
			continue
		}
		// 跳过包装器及其参数，定位命令本体。
		i := 0
		for i < len(tokens) && ptraceWrappers[filepath.Base(tokens[i])] {
			i++
			for i < len(tokens) && (strings.HasPrefix(tokens[i], "-") ||
				strings.Contains(tokens[i], "=") || isDecimal(tokens[i])) {
				i++
			}
		}
		if i >= len(tokens) || !ptraceDebuggers[filepath.Base(tokens[i])] {
			continue
		}
		for j := i + 1; j < len(tokens); j++ {
			pidArg, ok := pidFlagValue(tokens[j], tokens, j)
			if !ok {
				continue
			}
			if pidArgTargetsSelf(pidArg, selfPID) {
				return true
			}
		}
	}
	return false
}

// pidFlagValue 识别 -p <val> / -p<val> / --pid=<val> 形式，返回目标参数。
func pidFlagValue(tok string, tokens []string, idx int) (string, bool) {
	if tok == "-p" || tok == "--pid" {
		if idx+1 < len(tokens) {
			return tokens[idx+1], true
		}
		return "", false
	}
	for _, prefix := range []string{"-p=", "--pid="} {
		if strings.HasPrefix(tok, prefix) {
			return strings.TrimPrefix(tok, prefix), true
		}
	}
	if strings.HasPrefix(tok, "-p") && len(tok) > 2 && !strings.HasPrefix(tok, "--") {
		return tok[2:], true
	}
	return "", false
}

// pidArgTargetsSelf 判断 -p 的目标是否指向 mizar 自身。
func pidArgTargetsSelf(arg string, selfPID int) bool {
	arg = strings.Trim(arg, `"'`)
	if isDecimal(arg) {
		n, err := strconv.Atoi(arg)
		return err == nil && n == selfPID
	}
	// bash 工具以 `bash -c <cmd>` 启动，其 $PPID 就是 mizar 进程。
	if arg == "$PPID" || arg == "${PPID}" {
		return true
	}
	// $(pidof mizar) / $(pgrep -f mizar) / `pidof mizar` 等动态取自身 pid。
	lower := strings.ToLower(arg)
	if strings.Contains(lower, "pidof") || strings.Contains(lower, "pgrep") || strings.Contains(lower, "ps ") {
		if strings.Contains(lower, "mizar") || strings.Contains(lower, "$ppid") || isDecimal(lower) {
			return true
		}
	}
	return false
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// splitShellSegments 按 shell 命令分隔符切段；2>&1 中的 & 也会切开，
// 但 -p 与调试器在同一段内，不影响判定。
func splitShellSegments(cmd string) []string {
	return strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '\n' || r == '\r'
	})
}

// collapseSubshells 把 $(...) 与反引号内的空白折叠成下划线，
// 避免 `$(pidof mizar)` 被 strings.Fields 拆成两个 token。
func collapseSubshells(cmd string) string {
	var b strings.Builder
	runes := []rune(cmd)
	inSub := false
	depth := 0
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if !inSub && r == '$' && i+1 < len(runes) && runes[i+1] == '(' {
			inSub, depth = true, 1
			b.WriteString("$(")
			i++
			continue
		}
		if !inSub && r == '`' {
			inSub = true
			b.WriteRune(r)
			continue
		}
		if inSub {
			if r == '(' && i > 0 && runes[i-1] == '$' {
				depth++
			} else if r == ')' && depth > 0 {
				depth--
				if depth == 0 {
					inSub = false
				}
			} else if r == '`' {
				inSub = false
			}
			if unicode.IsSpace(r) {
				b.WriteByte('_')
				continue
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}
