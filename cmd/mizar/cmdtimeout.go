package main

import "time"

// defaultCmdTimeout TUI 里异步执行斜杠命令（DispatchAsync）的默认超时。
//
// 为什么是 30s 而不是 5s：带网络 IO 的命令不少（/model 拉模型清单、/provider 探活、
// /skill 市场、/mcp 管理等），5s 在网关冷启动 / 跨网段 / DNS 慢时十有八九先报
// 「命令 /xxx 执行超时」，用户看到的是「失败」而不是「慢」。
// 命令自己声明的 Timeout（/mcp 的 6 分钟、/market 的 300s、/model 与 /provider 的 60s）
// 仍然优先，这里只是兜底默认值。
const defaultCmdTimeout = 30 * time.Second
