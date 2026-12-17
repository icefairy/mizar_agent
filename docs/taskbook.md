# 任务书与系统级定时任务

任务书是带 frontmatter 的 Markdown 文件，描述「什么时候跑」和「跑什么」。
mizar 本身不驻留进程：注册时把任务写入操作系统调度器
（Linux 用户 crontab / Windows 计划任务 schtasks），到点由系统拉起
`mizar -taskbook <文件>` 执行，执行过程与结果落盘后可用内置任务列表查看。

## 目录

```
~/.mizar/taskbooks/<name>.md     # 任务书（可用 -taskbook-dir 覆盖）
~/.mizar/taskruns/<name>/*.json  # 每次运行的记录（状态/耗时/输出/工具过程）
~/.mizar/taskruns/<name>/scheduler.log  # 调度器拉起进程的 stderr/stdout
```

## 任务书格式

```markdown
---
name: daily-report          # 可选，默认取文件名；只允许字母数字与 . _ -
schedule: daily 09:00       # 必填，见下方写法
workdir: ~/work/repo        # 可选，执行前切换目录
model: deepseek-flash    # 可选，覆盖默认模型
enabled: true               # 可选，false 时不参与注册
notify: oc_xxx              # 可选，跑完把结果推到这个飞书会话（见下节）
notify_config: ~/b/.mizar/gateway.json  # 可选，换另一个机器人的凭据
script: hardware_check.sh   # 可选，脚本模式（见下节）；写了就不跑 Agent
fallback_script: fb.sh      # 可选，Agent 模式失败时改跑这个脚本（不依赖 AI）
timeout: 600                # 可选，脚本超时（秒，默认 600）
---
检查昨天的 CI 结果，汇总失败用例，并把报告写到 reports/daily.md。
```

固定正文部分是交给 Agent 的完整任务内容（等同于 `-task`）。
**正文与 `script` 至少要有一个**（脚本模式不需要正文）。

## 脚本模式（`script:`，不跑 Agent）

对齐 Hermes cron 的 `no_agent`：**脚本自己决定输出**，一个 token 都不花。

```markdown
---
schedule: 0 9 * * *
script: hardware_health_fast.sh
notify: home
---
```

| 脚本结果 | 行为 |
|---|---|
| 退出码 0 + stdout 非空 | 把 stdout **原样**当消息推出去（不加任何包装） |
| 退出码 0 + stdout 为空 | **静默**（正常，不推送）——巡检/监控类靠这个语义 |
| 退出码非 0 | 推错误：`Script exited with code N` + stderr + stdout |

- `script:` 写**裸文件名**时依次找 `<配置根>/scripts/`、任务书所在目录、任务书目录下 `scripts/`；
  写绝对路径/`~/` 则按原样用。
- 解释器按后缀定（与 Hermes 同口径，不认 shebang）：`.sh`/`.bash` → bash，
  `.py` → python3，其它 → 直接执行（可执行位要在）。
- 工作目录：`workdir` 优先，否则脚本所在目录。
- 运行记录照常落盘（`taskruns/<name>/*.json`，`reply` 就是那份 stdout）。

### 三种执行方式怎么选

| 方式 | 写法 | 依赖 AI？ | 适合 |
|---|---|---|---|
| **脚本模式** | `script: xxx.sh`（不写正文） | ❌ 完全不依赖 | 巡检、备份、监控、自动提交——本来就不需要 AI |
| **Agent 模式** | 只写正文 | ✅ | 需要判断/总结/写作的活儿（如政策解读） |
| **Agent + 兜底** | 正文 + `fallback_script: fb.sh` | ✅ 主路 | AI 挂了也要有回音的任务 |

**AI 渠道出问题时**（余额/限流/端点不通/模型报错）：

- 纯 `script:` 的任务书**根本不受影响**——它不碰 LLM，照常跑照常推。
- Agent 模式会整轮失败。配了 `fallback_script:` 的话，失败后立刻改跑那个脚本，
  推送内容是「⚠️ AI 环节失败 + 原因 + 兜底脚本的 stdout」：

```markdown
---
schedule: 0 9 * * 1
notify: home
fallback_script: policy_watch_fallback.sh
---
解读本周国家政策要点。（需要 AI）
```

兜底脚本的语义与 `script:` 完全一致（stdout 非空才推；空 stdout 也会推一句
「兜底脚本静默：它认为一切正常」，因为用户需要知道这轮没走 AI）。
进程仍以退出码 1 结束，日志/调度器里能看出这轮不完整。

> 实践建议：**能用脚本模式就别用 Agent 模式**。目前 dev profile 的 10 个任务书里
> 9 个是纯脚本（硬件巡检/备份/自动提交/监控），只有 `policy-watch`（政策解读）需要 AI
> ——它就是该配 `fallback_script` 的那一类。

## 跑完推到飞书（notify）

无人值守的任务书跑完只能看 `taskruns/` 里的记录，所以支持把结果推到 IM：

```markdown
---
schedule: daily 09:00
notify: oc_231dcd30f4caad2137198aab2e46ca7c
---
汇总昨天的 CI 结果。
```

- `notify` 填**飞书 chat_id**（`oc_` 开头）。也可以写 `home` / `default`，
  表示用 `gateway.json` 的 `feishu.home_channel`。
- **不需要常驻的 `mizar -gateway` 在线**：任务书是 cron 拉起的短命进程，
  发消息只需要 `app_id/app_secret`，直接调飞书开放平台（`gateway.Sender`）。
- 推的内容：成功 = 最终回答全文（markdown 会渲染，超长自动 `(i/n)` 分块）；
  失败 = `⚠️ 任务 <name> 执行失败` + 错误信息；回答为空 = `✅ 已跑完（无输出）`。
- 推送失败只记日志，不影响任务本身（记录仍在 `~/.mizar/taskruns/`）。

### 多机器人 / 多实例怎么定位

「发给哪个机器人」和「发到哪个会话」是两件事，各由一个东西决定：

| 维度 | 由什么决定 |
|---|---|
| 哪个机器人（哪份**凭据**） | 读哪份 `gateway.json`：默认 `~/.mizar/gateway.json`，可用 `notify_config` 指到别处（如另一个 HOME 下的 `~/b/.mizar/gateway.json`） |
| 哪个会话 | `notify` 里的 `chat_id`（同一个机器人可以在很多会话里） |

多实例（每个实例一个 `HOME`）时，把任务书放进**那个 HOME** 的
`~/.mizar/taskbooks/` 即可，cron 拉起时自然读那个 HOME 的凭据；
若两个实例共用一个 HOME、只想换机器人发，就用 `notify_config`。

**怎么查 chat_id**：

```bash
mizar -gw-chats                       # 列 gateway.json 的 home_channel + 会话索引里的 chat_id
mizar -gw-send "测试" -gw-to oc_xxx   # 试发一条（-gw-to 省略=发 home_channel）
mizar -gw-send - -gw-to oc_xxx < a.md # 从 stdin 读正文
```

也可以在飞书里给机器人发 `/id`，它会回「会话 id + chat id + 你的 user id」。

### 任务中途主动发消息

任务本身想在中途就发点什么（进度、告警），用内置工具 `im_send`：

```
im_send {"text": "...", "chat_id": "oc_xxx", "config": "~/b/.mizar/gateway.json"}
```

`chat_id` 省略 → `feishu.home_channel`；`config` 省略 → `$MIZAR_GW_CONFIG`
→ `~/.mizar/gateway.json`。

## schedule 写法

| 写法 | 含义 |
|---|---|
| `every 5m` / `every 2h` | 每 5 分钟 / 每 2 小时（分钟间隔需 <60） |
| `daily 09:00` | 每天 09:00 |
| `weekly mon,wed 09:00` | 每周一、三 09:00 |
| `monthly 1 09:00` | 每月 1 日 09:00 |
| `@hourly` `@daily` `@weekly` `@monthly` | 常用简写 |
| `0 9 * * 1-5` | 标准 5 段 cron（仅 Linux 原样支持） |

Windows 计划任务无法表达任意 cron；`every/daily/weekly/monthly` 与常见 cron
（`*/N * * * *`、`M H * * *`、`M H * * D`、`M H D * *`）会自动映射，
其他表达式会在注册时报错。

## 启用 / 禁用

任务书 frontmatter 的 `enabled:` 是唯一开关（默认 `true`），**但光改文件不够**：
已经写进 crontab 的任务不会因为 md 改了 `enabled: false` 就停下。所以用专门的两个开关，
它们把「改 frontmatter + 同步系统调度器」合成一步：

```bash
mizar -taskbook-disable daily-report   # enabled: false + 从 crontab 注销
mizar -taskbook-enable  daily-report   # enabled: true  + 重新注册
```

会话内同理：`/tasks disable <名>` / `/tasks enable <名>`。

`mizar -tasks` 的每行现在显式标出启用状态与注册状态两列
（`启用/禁用` + `已注册/未注册`）——以前只写 `(disabled)`，看不出「禁用且没注册」
和「启用但没注册」的区别，而这两种要做的动作完全不同。

## 命令

```bash
mizar -tasks                          # 任务书 + 启用/注册状态 + 最近运行
mizar -taskbook-show daily-report     # 某任务的运行记录、输出与工具过程
mizar -taskbook-add daily-report      # 注册到 crontab / schtasks
mizar -taskbook-remove daily-report   # 注销（任务书文件保留）
mizar -taskbook-enable daily-report   # 启用（enabled: true + 注册）
mizar -taskbook-disable daily-report  # 禁用（enabled: false + 注销）
mizar -taskbook daily-report          # 立即执行一次（与调度器一致，会写记录）
mizar -gw-chats                       # 列已知飞书 chat_id（写 notify 用）
mizar -gw-send "正文" -gw-to oc_xxx   # 发一条飞书消息（试 notify 通不通）
```

会话内也可以：

- 斜杠命令 `/tasks` ｜ `/tasks <name>` ｜ `/tasks enable <name>` ｜ `/tasks disable <name>`
- 内置工具 `task_list`（`{"task":"daily-report"}` 查看单个任务）

## 平台行为

- **Linux**：写入当前用户 crontab，用标记块隔离，不破坏其他条目：
  ```
  # >>> mizar-task:daily-report >>>
  0 9 * * * '/path/mizar' -taskbook '/home/u/.mizar/taskbooks/daily-report.md' >> '.../scheduler.log' 2>&1
  # <<< mizar-task:daily-report <<<
  ```
- **Windows**：任务名固定为 `Mizar\<name>`，通过 `schtasks /Create ... /F` 覆盖更新。
- 注册使用当前运行中的 mizar 可执行文件绝对路径；**换了二进制位置要重新注册**。
- cron 环境变量很少，任务书里不要依赖未在 shell 里加载的环境变量；需要时在正文中写明。
