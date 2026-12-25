package main

// metricscmd.go — /metrics 斜杠命令：跨任务看行为指标。
//
// 为什么要有它（第三种 Agent 失效）：主机活着、进程没崩、日志全绿，
// 却在错误方向上空转——传统监控完全看不见。能看见的只有行为指标：
// 每任务步数分布、重试率、同动作重复率、单任务成本离群值。
// 这些数每次 Run 都写进了 ~/.mizar/logs/run-metrics.jsonl，
// 没有 /metrics 就只能靠人肉翻 log 或凭感觉。

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"mizar/internal/agent"
	"mizar/internal/config"
	"mizar/internal/metrics"
)

// runMetricsPath 行为指标文件路径（与 main.go 里挂 RunMetrics 用的一致）。
func runMetricsPath() string {
	return filepath.Join(config.ConfigDir(), "logs", "run-metrics.jsonl")
}

// newMetricsCommand 返回 /metrics 命令。
func newMetricsCommand() agent.Command {
	return agent.Command{
		Name:        "metrics",
		Description: "行为指标：/metrics [N] 看最近 N 次 Run 的步数分布/重试率/同动作重复率/成本离群（默认 200）",
		Run: func(args string) (string, error) {
			limit := 200
			if f := strings.Fields(strings.TrimSpace(args)); len(f) > 0 {
				if n, err := strconv.Atoi(f[0]); err == nil && n > 0 {
					limit = n
				}
			}
			recs, err := metrics.Read(runMetricsPath())
			if err != nil {
				return fmt.Sprintf("（读不到行为指标：%s\n  文件: %s）", err.Error(), runMetricsPath()), nil
			}
			if len(recs) > limit {
				recs = recs[len(recs)-limit:]
			}
			s := metrics.Aggregate(recs)
			return s.Text() + "\n  数据源 " + runMetricsPath(), nil
		},
	}
}
