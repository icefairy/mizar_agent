//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// TestInstallTerminalGuardRestoresOnSIGHUP 锁定核心契约：收到 SIGHUP 时
// 必须先调 fini（复原终端）再退出，且退出码按 128+n 惯例。
// 若兜底失效，进程会被 SIGHUP 直接打死——测不到"没触发"，只会在 CI 里整包崩，
// 所以这里用真实信号 + 带超时的断言。
func TestInstallTerminalGuardRestoresOnSIGHUP(t *testing.T) {
	finiCh := make(chan struct{}, 1)
	exitCh := make(chan int, 1)
	stop := installTerminalGuard(
		func() { finiCh <- struct{}{} },
		func(code int) { exitCh <- code },
	)
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatalf("发送 SIGHUP 失败: %v", err)
	}

	select {
	case <-finiCh:
	case <-time.After(3 * time.Second):
		t.Fatal("SIGHUP 未触发终端复原（fini 未被调用）")
	}

	select {
	case code := <-exitCh:
		if code != 129 {
			t.Fatalf("退出码 = %d，期望 129（128+SIGHUP）", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SIGHUP 未触发退出")
	}
}

// TestStopGuardDetachesGuard 确认卸载后不再占用信号：stop 之后同一进程内
// 再次安装兜底仍能正常工作（避免测试互相干扰、也验证 signal.Stop 生效）。
func TestStopGuardDetachesGuard(t *testing.T) {
	stop := installTerminalGuard(func() {}, func(int) {})
	stop()

	got := make(chan int, 1)
	stop2 := installTerminalGuard(func() {}, func(code int) { got <- code })
	defer stop2()

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("发送 SIGTERM 失败: %v", err)
	}
	select {
	case code := <-got:
		if code != 143 {
			t.Fatalf("退出码 = %d，期望 143（128+SIGTERM）", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("重新安装的兜底未收到 SIGTERM")
	}
}

func TestExitCodeFor(t *testing.T) {
	cases := []struct {
		sig  os.Signal
		want int
	}{
		{syscall.SIGHUP, 129},
		{syscall.SIGTERM, 143},
		{syscall.SIGQUIT, 131},
		{syscall.SIGINT, 130},
	}
	for _, c := range cases {
		if got := exitCodeFor(c.sig); got != c.want {
			t.Fatalf("exitCodeFor(%v) = %d，期望 %d", c.sig, got, c.want)
		}
	}
}
