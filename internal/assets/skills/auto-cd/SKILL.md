---
version: 1.0.0
name: auto-cd
description: 自动切换工作目录：当用户明确提到某个项目路径、且任务不简单时，先用内部命令 /cd <路径> 切过去再开工，让相对路径、bash、技能与项目记忆对齐真实项目。
always: true
triggers: [工作目录, 切换目录, cd, 项目路径, /data/codes]
---

# 自动切换工作目录（/cd）

Mizar 的当前工作目录决定：相对路径基准、bash 的 cwd、AGENTS.md 查找、项目技能（`project-<目录名>`）注入与后台复盘沉淀、TUI/WebUI 状态栏的项目行。网关常从家目录启动，不切目录就会在 `/root` 下干活，并把技能错沉淀成 `project-root`。

## 何时主动执行 /cd

在**网关（飞书等 IM）或任何会话**里，用户明确给出某个目录路径，且要做的工作不简单（涉及读/改代码、跑命令、多步排查、发版、建项目等），**第一步就发内部命令 `/cd <path>` 切过去**，再开始干活。

判断要点：
- 路径必须是用户明确提到的、真实存在的目录（如 `/data/codes/mizar`、`~/myproj`）；只是顺带提到一个文件名、或问「/etc/hosts 是什么」这种单步查询，不必切。
- `/cd` 是内部命令，不是 shell 命令：直接作为用户输入发送（如 `/cd /data/codes/mizar`），**不要**用 `bash` 工具去跑 `cd`。
- 切换范围：同步进程 cwd、所有会话的 WorkDir、后台复盘项目名，以及 TUI/WebUI 状态栏；网关还会把目录写回 `gateway.json` 以便重启保持。
- 目录含空格时先确认 shell/命令行的引号处理；`/cd` 无参数可查看当前目录。

## 为什么这么做

1. 相对路径（`read internal/foo.go`、`grep ... path: "."`）落在目标项目，而不是启动目录。
2. 项目级 AGENTS.md、项目技能与结构化记忆（`sessions/<路径key>/MEMORY.md`）自动对齐。
3. 自动沉淀的技能叫 `project-<项目名>`，而不是 `project-root` / `project-tmp`。
4. 状态栏显示真实项目，用户一眼能核对当前在哪个目录干活。
