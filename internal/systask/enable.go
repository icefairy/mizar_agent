package systask

// 任务书的启用/禁用（frontmatter 的 enabled: 字段）。
//
// 为什么需要专门的开关：任务书的 enabled 只是「注册时的一道闸」——
// 已经写进 crontab 的任务，把 md 改成 enabled: false 并不会让它停下来，
// 用户还得记得自己 -taskbook-remove。这里把三件事合成一个动作：
//
//	disable → 改 md 的 enabled: false + 从系统调度器注销
//	enable  → 改 md 的 enabled: true  + 重新注册（若已注册则覆盖更新）
//
// 幂等：重复 disable/enable 不报错、不重复写文件。

import (
	"fmt"
	"os"
	"strings"
)

// SetEnabled 切换任务书的启用状态并同步系统调度器。
// exe 为注册时要写入的命令路径（enable 时用；空则取当前可执行文件）。
func SetEnabled(tb *TaskBook, enabled bool, exe string) error {
	if tb == nil {
		return fmt.Errorf("任务书为空")
	}
	if err := writeEnabled(tb.Path, enabled); err != nil {
		return err
	}
	tb.Enabled = enabled
	if !enabled {
		// 注销失败（比如本来就没注册）不算错：目标状态已经达成。
		_ = UnregisterTask(tb.Name)
		return nil
	}
	if exe == "" {
		var err error
		if exe, err = ExecutablePath(); err != nil {
			return fmt.Errorf("定位 mizar 可执行文件失败: %w", err)
		}
	}
	return RegisterTask(tb, exe)
}

// writeEnabled 改写任务书文件里 frontmatter 的 enabled 行。
// 已有 enabled 行就替换，没有就插到 frontmatter 末尾（没有 frontmatter 时报错）。
func writeEnabled(path string, enabled bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")
	crlf := strings.Contains(text, "\r\n")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return fmt.Errorf("任务书 %s 没有 frontmatter，无法设置 enabled", path)
	}
	rest := text[4:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return fmt.Errorf("任务书 %s 的 frontmatter 未闭合", path)
	}
	head, tail := rest[:idx], rest[idx:]

	val := "true"
	if !enabled {
		val = "false"
	}
	lines := strings.Split(head, "\n")
	replaced := false
	for i, ln := range lines {
		k, _, ok := strings.Cut(strings.TrimSpace(ln), ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "enabled") {
			lines[i] = "enabled: " + val
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, "enabled: "+val)
	}
	out := "---\n" + strings.Join(lines, "\n") + tail
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	// 保留原文件权限（0600 之类）
	st, err := os.Stat(path)
	mode := os.FileMode(0o644)
	if err == nil {
		mode = st.Mode().Perm()
	}
	return os.WriteFile(path, []byte(out), mode)
}
