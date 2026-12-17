//go:build windows

package gateway

// Windows 侧的重启原语：没有 supervisor/systemctl，只能自己拉起新进程再退出。

import (
	"fmt"
	"os"
	"os/exec"
)

// runRestartCommand Windows 上没有这些守护者工具，直接报错让用户手工处理。
func runRestartCommand(bin string, args ...string) error {
	return fmt.Errorf("Windows 上不支持 %s（用 /restart force 走自重启，或手工重启 mizar）", bin)
}

// execSelf Windows 没有 exec 语义：起一个 detached 新进程，然后自己退出。
//
// 用 `cmd /c start` 是为了让新进程脱离当前控制台/作业对象，否则父进程退出
// 时子进程可能被一起带走。
func execSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("取自身路径失败: %w", err)
	}
	args := append([]string{"/c", "start", "", exe}, os.Args[1:]...)
	cmd := exec.Command("cmd", args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("拉起新进程失败: %w", err)
	}
	os.Exit(0)
	return nil
}
