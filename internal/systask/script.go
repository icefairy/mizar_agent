package systask

// 脚本模式任务书（frontmatter 的 script: 字段）。
//
// 对齐 Hermes cron 的 no_agent 模式：这类任务不需要 LLM，脚本自己决定输出——
//
//	退出码 0 且有 stdout → 把 stdout 原样当消息推出去
//	退出码 0 且 stdout 为空 → 静默（正常，不推送）
//	退出码非 0 → 报错（把 stderr/stdout 一起推出去）
//
// 为什么要这个模式：hermes dev 里一半的定时任务本来就是纯脚本（硬件健康巡检、
// 璇玑自动提交、书籍转换监控、购彩核对…），写成任务书让 Agent 去「跑个脚本再
// 汇报」要多花一次模型调用，纯粹浪费。

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 脚本默认超时（秒）。脚本里常有 ssh/网络请求，给足时间。
const defaultScriptTimeout = 600

// ScriptResult 一次脚本执行的结果。
type ScriptResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

// OK 是否成功（退出码 0 且没有启动错误）。
func (r ScriptResult) OK() bool { return r.Err == nil && r.ExitCode == 0 }

// Output 要推给用户的消息正文（成功=stdout；失败=退出码+stderr+stdout）。
//
// 与 Hermes 的 scheduler_script 同口径：空 stdout 表示「无事发生」，调用方据此静默。
func (r ScriptResult) Output() string {
	if r.OK() {
		return strings.TrimSpace(r.Stdout)
	}
	parts := []string{}
	if r.Err != nil {
		parts = append(parts, fmt.Sprintf("脚本执行失败: %v", r.Err))
	} else {
		parts = append(parts, fmt.Sprintf("Script exited with code %d", r.ExitCode))
	}
	if s := strings.TrimSpace(r.Stderr); s != "" {
		parts = append(parts, "stderr:\n"+s)
	}
	if s := strings.TrimSpace(r.Stdout); s != "" {
		parts = append(parts, "stdout:\n"+s)
	}
	return strings.Join(parts, "\n\n")
}

// ResolveScriptPath 解析脚本路径。
//
//   - 绝对路径 / 含目录分隔符 / ~ 开头：按原样（展开 ~）用；
//   - 裸文件名：先找 <配置根>/scripts/（mizar 侧惯例），再找任务书所在目录。
//
// 找不到返回错误（把找过的路径列出来，便于排查）。
func ResolveScriptPath(tb *TaskBook) (string, error) {
	ref := strings.TrimSpace(tb.Script)
	if ref == "" {
		return "", fmt.Errorf("任务书 %s 没有 script 字段", tb.Name)
	}
	check := func(p string) (string, bool) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
		return "", false
	}
	if strings.HasPrefix(ref, "~") || filepath.IsAbs(ref) || strings.ContainsAny(ref, `/\`) {
		expanded := expandHome(ref)
		if r, ok := check(expanded); ok {
			return r, nil
		}
		return "", fmt.Errorf("脚本不存在: %s", expanded)
	}
	var tried []string
	cands := []string{
		filepath.Join(configRootDir(), "scripts", ref),
		filepath.Join(filepath.Dir(tb.Path), ref),
		filepath.Join(filepath.Dir(tb.Path), "scripts", ref),
	}
	for _, c := range cands {
		if r, ok := check(c); ok {
			return r, nil
		}
		tried = append(tried, c)
	}
	return "", fmt.Errorf("找不到脚本 %q（找过: %s）", ref, strings.Join(tried, ", "))
}

// RunScript 执行任务书的脚本并按 frontmatter 的 timeout（秒）超时。
func RunScript(tb *TaskBook) ScriptResult {
	path, err := ResolveScriptPath(tb)
	if err != nil {
		return ScriptResult{Err: err}
	}
	timeout := tb.Timeout
	if timeout <= 0 {
		timeout = defaultScriptTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()

	argv := scriptArgv(path)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// 工作目录：任务书 workdir 优先，其次脚本所在目录（脚本里常有相对路径）。
	if wd := strings.TrimSpace(tb.Workdir); wd != "" {
		cmd.Dir = expandHome(wd)
	} else {
		cmd.Dir = filepath.Dir(path)
	}
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()

	res := ScriptResult{Stdout: out.String(), Stderr: errb.String()}
	if ctx.Err() == context.DeadlineExceeded {
		res.Err = fmt.Errorf("脚本超时（%d 秒）", timeout)
		return res
	}
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.Err = runErr
		}
	}
	return res
}

// scriptArgv 决定用什么解释器跑脚本（与 Hermes 同口径：不认 shebang，按后缀定）。
func scriptArgv(path string) []string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".py":
		if p := pythonBin(); p != "" {
			return []string{p, path}
		}
	case ".sh", ".bash":
		if b := bashBin(); b != "" {
			return []string{b, path}
		}
	}
	// 其它后缀 / 找不到解释器：直接执行（脚本自己带 shebang 且可执行时能跑）
	if st, err := os.Stat(path); err == nil && st.Mode()&0o111 != 0 {
		return []string{path}
	}
	if sh := bashBin(); sh != "" {
		return []string{sh, path}
	}
	return []string{path}
}

func bashBin() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return ""
}

func pythonBin() string {
	for _, c := range []string{"python3", "python"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}
