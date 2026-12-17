package systask

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"mizar/internal/profile"
)

// Entry 系统调度器中的一条已注册任务。
type Entry struct {
	Name     string
	Schedule string
	Command  string
	Detail   string
}

// Backend 系统调度器后端（Linux: crontab；Windows: schtasks）。
type Backend interface {
	// Name 后端名称（展示用）。
	Name() string
	// List 列出由 mizar 注册的任务。
	List() ([]Entry, error)
	// Register 注册/覆盖一条任务，command 为要执行的完整命令行。
	Register(name string, spec Spec, command string) error
	// Remove 删除一条任务（不存在时不应报错）。
	Remove(name string) error
}

// ExecutablePath 返回当前二进制的绝对路径（注册到系统调度器时使用）。
func ExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Abs(exe)
}

// commandFor 生成调度器要执行的命令行。
// Linux 由 shell 解析，Windows 直接 CreateProcess（引号规则不同）。
//
// 关键：把当前 profile 用环境变量 MIZAR_PROFILE 带进 cron 行。
// 任务书在 profile 目录下（~/.mizar/profiles/dev/taskbooks/）时，cron 拉起的
// mizar 若不指定 profile 就会用默认 ~/.mizar 的 config/gateway/sessions ——
// 模型、飞书凭据、会话历史全跑偏。用环境变量而不是 -profile 参数：
// 少一处引号拼接，且对 Windows 也一样生效。
func commandFor(tb *TaskBook, exe string) string {
	name := profile.Name()
	envPrefix := ""
	if name != "" {
		envPrefix = "MIZAR_PROFILE=" + shellQuote(name) + " "
	}
	if runtime.GOOS == "windows" {
		cmd := fmt.Sprintf("\"%s\" -taskbook \"%s\"", exe, tb.Path)
		if name != "" {
			cmd = fmt.Sprintf("cmd /c set MIZAR_PROFILE=%s&& %s", name, cmd)
		}
		return cmd
	}
	logDir := filepath.Join(RunsDir(), tb.Name)
	_ = os.MkdirAll(logDir, 0o755)
	logPath := filepath.Join(logDir, "scheduler.log")
	prefix := envPrefix
	if tb.Workdir != "" {
		// cd 之后仍然带 env（顺序：先 cd 再设 env 再跑命令）
		prefix = "cd " + shellQuote(tb.Workdir) + " && " + envPrefix
	}
	return fmt.Sprintf("%s%s -taskbook %s >> %s 2>&1", prefix, shellQuote(exe), shellQuote(tb.Path), shellQuote(logPath))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// RunCommand 执行外部命令并返回合并输出（测试可替换）。
var RunCommand = func(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}
