package main

// 脚本模式任务书的执行入口（frontmatter 有 script: 字段时走这里）。
//
// 语义对齐 Hermes cron 的 no_agent：不跑 Agent、不花 token，脚本自己决定输出：
//   - 退出码 0 且 stdout 非空 → 把 stdout 推出去（并落运行记录）
//   - 退出码 0 且 stdout 为空 → 静默（正常，不推送，只记运行记录）
//   - 退出码非 0 → 推送错误（退出码 + stderr/stdout）

import (
	"fmt"
	"os"
	"strings"
	"time"

	"mizar/internal/systask"
)

// runFallbackScript 跑任务书的 fallback_script（AI 模式失败时的兜底）。
//
// 返回要推送的文本（可能为空=静默）。它把「AI 挂了」这件事一并写进消息里——
// 用户看到的不该只是一段脚本输出，还得知道「这轮 AI 没跑成，这是兜底脚本的结果」。
func runFallbackScript(tb *systask.TaskBook, aiErr error) (string, bool) {
	fb := &systask.TaskBook{
		Name:    tb.Name,
		Script:  tb.FallbackScript,
		Path:    tb.Path,
		Workdir: tb.Workdir,
		Timeout: tb.Timeout,
	}
	res := systask.RunScript(fb)
	out := strings.TrimSpace(res.Output())
	head := "⚠️ 任务 **" + tb.Name + "** 的 AI 环节失败，已改跑兜底脚本"
	if aiErr != nil {
		head += "\n\n原因: " + aiErr.Error()
	}
	if out == "" {
		// 兜底脚本也说「一切正常」（空 stdout）→ 只推一句「AI 挂了，脚本说没事」，
		// 不能静默：用户需要知道这轮没走 AI。
		return head + "\n\n（兜底脚本静默：它认为一切正常）", !res.OK()
	}
	return head + "\n\n" + out, !res.OK()
}

// runScriptTaskbook 执行脚本模式任务书，返回进程退出码。
func runScriptTaskbook(tb *systask.TaskBook, gwCfgFlag string) int {
	var rec *systask.Run
	if r, err := systask.BeginRun(tb.Name, ""); err == nil {
		rec = r
	}
	start := time.Now()
	res := systask.RunScript(tb)
	output := res.Output()
	fmt.Print(output)
	if output != "" {
		fmt.Println()
	}
	if rec != nil {
		var runErr error
		if !res.OK() {
			runErr = fmt.Errorf("脚本失败（exit %d）", res.ExitCode)
			if res.Err != nil {
				runErr = res.Err
			}
		}
		if err := systask.FinishRun(rec, output, nil, runErr); err != nil {
			fmt.Fprintf(os.Stderr, "任务记录落盘失败: %v\n", err)
		}
	}
	// 空输出=静默：脚本说过「一切正常，别烦我」（硬件巡检/监控类都靠这个语义）。
	// 但失败一定会推：退出码非 0 时 res.Output() 必然非空。
	notifyTaskbookRaw(tb, output, !res.OK(), gwCfgFlag)
	fmt.Fprintf(os.Stderr, "[script-taskbook] %s 耗时 %s\n", tb.Name, time.Since(start).Round(time.Millisecond))
	if !res.OK() {
		return 1
	}
	return 0
}
