package main

// 终端兜底复原：TUI 运行时会把终端切进一堆「终端模拟器侧」的私有模式
// ——备用屏(?1049)、隐藏光标(?25l)、鼠标上报(?1000/1002/1003/1006)、
// bracketed paste(?2004)，以及 tcell 的键盘增强协议
// \e[>4;2m(modifyOtherKeys=2) + \e[>1u(kitty CSI-u) + \e[?9001h(win32-input-mode)，
// 外加 raw termios。这些状态只有 tcell 的 Fini()/disengage() 发出的 disable
// 序列才能复原。
//
// 而 Go 对 SIGHUP/SIGTERM/SIGQUIT 的默认动作是「直接终止进程」——tcell 的
// Fini() 根本没机会执行。于是终端被留在脏状态里：最典型的是 SSH 断开
// （远端收 SIGHUP）之后，本地终端的 win32-input-mode 还开着，它把每次按键
// 编码成 `CSI Vk;Sc;Uc;Kd;Cs;Rc _` 而不是单个字节，shell 收不到 0x03/0x04，
// Ctrl+C / Ctrl+D 全部失效，屏幕上只剩一串 `[16;42;0;1;56;1_` 之类的上报，
// 用户只能强杀窗口。
//
// 这里在 app.Run() 之前挂上信号兜底：收到这些信号时先 Fini() 复原终端再退出。
//
// 边界（重要）：这只治得住「连接还在、进程被杀」的场景（kill/TERM、终端窗口
// 被关、OOM 之外的自杀式退出等）。SSH 真断线时远端输出已经发不出去，补发
// disable 序列也没人收——那种情况只能靠远端跑 tmux 隔离，或关掉本地那个 tab。

import (
	"os"
	"os/signal"
	"syscall"

	"mizar/internal/diag"
)

// fatalSignals 列出「必须先把终端交还再退出」的终止类信号。
// 不含 SIGINT：交互式中断由 tview 自己按按键事件处理（Ctrl+C 不该被动接管）。
var fatalSignals = []os.Signal{syscall.SIGHUP, syscall.SIGTERM, syscall.SIGQUIT}

// installTerminalGuard 挂上终端复原兜底，返回的函数负责卸载（正常退出时 defer 调用）。
//
// fini 应当幂等（tcell 的 Screen.Fini 自带 once 保护），因为主流程退出路径
// 可能同时也在调它；exit 参数化以便测试，生产传 os.Exit。
func installTerminalGuard(fini func(), exit func(int)) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, fatalSignals...)
	stopCh := make(chan struct{})
	go func() {
		select {
		case sig := <-ch:
			// 先把终端交还（复 termios + 发 disable 序列），再按 128+n 惯例退出。
			diag.Logf("tui", "收到信号 %v，复原终端后退出", sig)
			fini()
			exit(exitCodeFor(sig))
		case <-stopCh:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(stopCh)
	}
}

// exitCodeFor 按 Unix 惯例把信号映射成 128+n 退出码（SIGHUP→129、SIGTERM→143…）。
func exitCodeFor(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 1
}
