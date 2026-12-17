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
	"time"

	"mizar/internal/systask"
)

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
