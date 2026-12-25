package builtins

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// 防止 mizar 的 bash 工具执行 attach 自身进程的调试命令：
// strace -f -p <mizar_pid> 会让 Go runtime 全部线程 ptrace_stop，
// 60s 超时定时器与 TUI 事件循环一并冻结，用户无法输入任何内容自救。
func TestIsSelfPtrace(t *testing.T) {
	const self = 12345
	cases := []struct {
		name string
		cmd  string
		want bool
	}{
		{"复现命令：timeout+strace -f -p 自身 + 2>&1 > 文件",
			"timeout 4 strace -f -p 12345 -tt -e trace=nanosleep,futex,epoll_pwait 2>&1 > /tmp/tr.txt; python3 - <<'EOF'\nprint(1)\nEOF", true},
		{"直接 strace -p 自身", "strace -p 12345", true},
		{"-p 紧贴数字", "timeout 3 strace -f -p12345 -o /tmp/tr.txt", true},
		{"$PPID（子 shell 的父进程即 mizar）", "timeout 3 strace -f -p $PPID -o /tmp/tr.txt", true},
		{"${PPID}", "strace -p ${PPID}", true},
		{"pidof mizar", "strace -f -p $(pidof mizar) -o /tmp/tr.txt", true},
		{"pgrep -f mizar", "timeout 3 strace -f -p $(pgrep -f mizar) -o /tmp/tr.txt", true},
		{"gdb -p 自身", "gdb -p 12345", true},
		{"lldb -p 自身", "lldb -p 12345", true},
		{"perf record -p 自身", "perf record -p 12345", true},
		{"sudo 包装", "sudo strace -f -p 12345 -o /tmp/tr.txt", true},
		{"分号后的第二段", "echo hi; strace -f -p 12345 -o /tmp/tr.txt", true},
		{"attach 其他 pid 不误伤", "timeout 3 strace -f -p 99999 -o /tmp/tr.txt", false},
		{"无 -p 的 strace 不误伤", "strace -o /tmp/tr.txt -e trace=write ls", false},
		{"普通命令里提到 strace 不误伤", "echo strace -p 12345", false},
		{"grep 日志不误伤", "grep strace /tmp/tr.txt", false},
		{"空命令", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSelfPtrace(tc.cmd, self); got != tc.want {
				t.Fatalf("isSelfPtrace(%q, %d) = %v, want %v", tc.cmd, self, got, tc.want)
			}
		})
	}
}

// 真实 PID 下 toolBash 必须直接拒绝，不启动子进程（否则会冻结本测试进程）。
func TestToolBashRejectsSelfPtrace(t *testing.T) {
	pid := os.Getpid()
	cmd := fmt.Sprintf("timeout 4 strace -f -p %d -tt -e trace=nanosleep,futex,epoll_pwait 2>&1 > /tmp/tr.txt", pid)
	out, err := toolBash().Run(`{"command": ` + strconv.Quote(cmd) + `}`)
	if err == nil || !strings.Contains(err.Error(), "attach 自身") && !strings.Contains(out, "attach 自身") {
		t.Fatalf("应拒绝 attach 自身，got out=%q err=%v", out, err)
	}
}
