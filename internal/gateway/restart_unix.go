//go:build !windows

package gateway

// 非 Windows 平台的重启原语：跑 supervisorctl/systemctl，或原地 re-exec。

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// runRestartCommand 执行一条「让守护者重启我们」的命令。
//
// 注意：supervisorctl/systemctl restart 会**杀掉当前进程**，所以这条命令
// 往往等不到正常返回（进程被 SIGTERM 收走）。因此这里不把「命令没跑完」
// 当失败：只要命令能启动起来就算成功，真正的结果看重启后进程还在不在。
func runRestartCommand(bin string, args ...string) error {
	path, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("找不到 %s（%w）——可能不是用 %s 拉起的，试试 /restart force 或手工重启",
			bin, err, bin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// 进程被守护者收走属于预期（我们自己就是被重启的那个），不算失败
		if ctx.Err() != nil || len(out) > 0 {
			return nil
		}
		return fmt.Errorf("%s %v 失败: %v（输出: %s）", bin, args, err, string(out))
	}
	return nil
}

// execSelf 原地换映像：用磁盘上的当前二进制 + 原参数重新执行。
//
// 适用于「没有守护者」的场景（手动 `mizar -gateway` 起的）：syscall.Exec
// 直接把当前进程映像替换掉，PID 不变，但跑的是磁盘上的新二进制。
func execSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("取自身路径失败: %w", err)
	}
	argv := append([]string{exe}, os.Args[1:]...)
	if err := syscall.Exec(exe, argv, os.Environ()); err != nil {
		return fmt.Errorf("re-exec 失败: %w", err)
	}
	return nil // 不会到这里
}
