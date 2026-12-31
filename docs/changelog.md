## [v1.0.9] — 2026-12-31 Ed25519 身份配对 · 验签降级与黑名单 · 通知频控 · 发布资产去掉 xz

### ✨ 新特性

- **a2a 身份鉴权改用 Ed25519 非对称签名 + 首次配对必须人工确认**（`internal/assets/extensions/a2a.ts` v1.7.0）：
  共享 secret 全集群一份 → 任何持它的节点都能把 `from` 伪造成别人（`auto_from` 白名单形同虚设）。
  - 每节点一对 Ed25519 密钥（`a2a.json` 的 `priv` / `pub`），**首次启动自动生成**；私钥只留本机，
    公钥随名片广播。签名 `sig = ed25519_sign(priv, 以 \x1f 连接的 t/id/from/to/body/ts/pub)`
    —— **payload 里含 pub**，换公钥必须重签。
  - 验签四态 **trusted / pending / legacy / bad**，**只有 trusted 才允许 `mode=auto` 自动投喂 AI**：
    `pending`（首次配对或公钥变更）落后待确认表并通知用户；`legacy`（对方老节点无 pub，退回共享 secret
    的 sha256 验签）；`bad`（签名无效）。非 trusted 的 `msg` 一律降级进 inbox 标 `unverified` +
    记 `trust`/`fromIP`，永不自动投喂，要 `/a2a accept` 才交给 AI。
  - **首次配对必须用户显式 `/a2a trust accept <名字|all>`** —— 公钥是随名片广播的，纯 TOFU 就是
    「先到先得」，冒名者抢先发一包就把名字占了。未确认前只进 `pending_trust` + 通知。
  - **IP/MAC 只作观察、不作硬判据**：DHCP 换 IP / 换网卡只更新记录 + 打一行日志（`伙伴 X 来源变化`），
    不撤信任；**公钥变了才重新进 pending**（`keychange=true`）。
  - 新命令：`/a2a trust`（总览：本机公钥 + 已信任 + 待确认）｜`/a2a trust accept <名字|all>`｜
    `/a2a trust remove <名字>`｜`/a2a trust show <名字>`｜`/a2a trust reset yes`。
  - 状态栏 `peer 3 msg 0 ⏳2待确认`；`/a2a peers` 每个 peer 标 `✔已信任` / `⏳待确认` /
    `⚠老节点无公钥`；`/a2a` 总览加「身份」「黑名单」行。
- **新宿主函数 `ed25519_keygen()` / `ed25519_sign(privHex,msg)` / `ed25519_verify(pubHex,msg,sigHex)`**
  （`internal/engine/stdlib.go`，纯 `crypto/ed25519` 无外部依赖；参数非法一律 `false`/空串不抛错）。
  hostdoc 三条 + `TestStdlibEd25519`；`docs/host-funcs.md` 同步。

### 🔒 安全

- **a2a 通知频控 / 表上限 / 收包限速 / 写盘合并**（v1.8.0）—— 一条 UDP 包 = 一条 IM 消息，会被用来刷屏：
  - `notifyThrottled`：同 key（from/公钥）**10 分钟 1 条**、全局 **60 秒 6 条**，超出丢弃并计数
    （`/a2a trust` 输出会报「有 N 条通知被频控节流」）；
  - `pending_trust` 上限 **30**（按 last 淘汰）、`peers` 上限 **200**（淘汰最久没见到的）；
  - 收包预算 **每秒 300 包**（超出直接丢，不让 JSON.parse/验签吃满 CPU）；
  - hello 回话限速 **10s 3 条 / 同 IP 5s 1 条**（`hello(probe)` 会触发广播 → 原本是放大攻击器）；
  - `saveStateSoon`：同秒最多 3 次立即写盘，超出合并到定时器（泛洪时「一包一次整份 a2a.json 重写」
    的 IO DoS）；用户命令仍走 `saveState()` 立即落盘。
- **同 profile 多实例（同名 + 同公钥）的包显式忽略**：一台机器上同 profile 跑 `-serve` 与 `-gateway`
  共用一份 `a2a.json` 的同一对密钥，彼此的包会被当成陌生伙伴（线上实测 `pending_trust` 里出现自己、
  count 上千 + 持续刷「首次配对待确认」通知）。现在 `onPacket` 里 `from==自己 name && pub==自己 pub`
  直接 return。

### 📄 文档 / 技能

- **`mizar-config` 技能新增 §10「A2A（局域网 P2P 伙伴通道）配置与配对」**（v1.1.0）：
  `a2a.json` 字段表、**首次配对 5 步**（discover → pending → `/a2a trust` 核对公钥 → accept →
  双向各自确认）、为什么不自动信任、常用命令、改动何时生效（a2a.json 要重启）、
  同机多 profile 两个坑（端口必须分开 / 同 profile 多进程共用 a2a.json）、安全要点。
  配置文件地图补 `a2a.json` 一行。
- **`a2a` 技能**（v1.5.0）：补安全与身份整节（Ed25519 四态表、黑名单规则、防滥用限额表，
  以及 `/a2a accept`）+ 两条踩坑；description/triggers 补 `配对/信任/trust/公钥/黑名单/待确认`，
  并入 `mizar-config` 的 description。
- **新增 `docs/zhihu-a2a.md`**（A2A 专题知乎文章，含下载 → provider → 启插件 → 扫描 → 配对 →
  一句话驱动 → 三个案例（研发/售前售后文档/医院内网）→ 坑清单）+ 封面
  `docs/zhihu-a2a-cover.png` + 生成脚本 `scripts/gen_zhihu_cover_a2a.py`。


### 2026-12-31 a2a 验签失败降级（不投 AI）· 黑名单（名字/id/ip/mac）

### 🔒 安全

- **验签失败从「整包丢弃」改为「降级」**（`internal/assets/extensions/a2a.ts` v1.6.0）：
  v1.0.8 的做法是验签不过就丢整包——结果是「联网的两台机器只要一台没配 secret 就彻底不通，
  且用户看不到对方说了什么」。现在改成降级：
  - `msg` 验签不过 → **仍进 inbox，但标 `unverified` + 记 `fromIP`**，且**永不自动投喂 AI**
    （无论 `mode=auto`、无论在 `auto_from` 白名单里）；要人 `/a2a accept <序号>` 才交给 AI。
    `/a2a inbox` 行尾显示 `[未验签]`，`/a2a read` 首部有 ⚠ 警示 + 来源 IP，notify 也明说
    「未通过验签，已降级为仅供参考」。
  - `hello`/`beat` 验签不过仍**直接丢**（不进 peer 表——否则可冒名出现在 `/a2a peers`）。
  - 未验签的包**一律不转发**（未验签内容不该由我们扩散）。
- **黑名单 `blocklist`**：`/a2a block [add|del|clear] <条目...>`（简写 `/a2a block <条目>` = add）。
  条目按形态自动分类匹配，**任一命中即整包丢弃**（连 inbox 都不进、不更新 peer 表、不转发），
  日志 `a2a: 黑名单命中「…」→ 丢弃 …`（同一进程只记前 3 条）：
  - `aa:bb:cc:dd:ee:ff` 或 `aa:bb:*` → **MAC**（查本机 ARP 表 `ip neigh show <ip>`，
    兜底 `arp -a`，结果按 ip 缓存；查不到就只剩 IP/名字能匹配）
  - `192.168.1.9` / `192.168.1.*` → **来源 IP**
  - 其它 → **名字（from）或 instance id**（任一命中即可）
  - 状态总览新增「黑名单」一行。用于挡扫段脚本 / 同事误开的节点 / 反复发垃圾的机器。

### 🧪 测试

- `internal/engine/a2a_plugin_security_test.go` 扩到 10 例：未验签 msg 降级（`unverified` 且
  不投 AI、仍可 `/a2a accept`）、未验签 hello 不进 peer 表、黑名单 by name / by ip / ip 通配 /
  by mac / mac 前缀通配 / by instance id（含「不命中照常收」的反例）、`block add|del|clear`
  落盘与状态总览。
- 技能 `internal/assets/skills/a2a/SKILL.md` v1.3.0 同步降级语义、黑名单规则，并补两条踩坑
  （升 secret 后未同步的节点会降级而不是「消失」；MAC 查的是本机 ARP 表，跨网段只会看到网关 mac）。

### 2026-12-31 发布资产不再叠加 xz（UPX 后已够小）· `/update` 双后缀兼容

### 🔧 改进

- **发布资产去掉 xz 这一层**：base 版经 UPX 压缩后只有 ~28MB，xz 再压收益有限，
  却让用户多一步解压、CI 多一轮耗时，还多几个重复占位资产。改动：
  - `Makefile`：删掉 `release-xz` / `release-xz-amd64` / `release-xz-arm64` / `release-xz-windows` 目标与相关注释
    （`make release` 仍默认 base 版 UPX，`UPX=0` 可关）。
  - `.github/workflows/release-assets.yml`：不再 xz，直接上传裸二进制
    （`mizar-linux-amd64-upx` / `-full` …）；上传后清理 release 上旧的同名 `.xz` 资产。
    移除 `keep_raw` 输入（已无压缩/未压缩之分）。
  - `tools/github_release_upload.py` / `tools/gitee_release_upload.py`：
    默认资产名去掉 `.xz`，并 `resolve_asset` 优先裸名、缺失回退 `<名>.xz`（老 dist 仍可用）。
  - `cmd/mizar/update.go`：`updateAssetName` 返回基名（无 `.xz`），新增 `pickUpdateAsset`
    先找裸名、找不到回退 `.xz`（下载后解压）→ **同时兼容新老 release**；`cmd/mizar/update_test.go`
    补 `TestPickUpdateAsset` 并更新命名用例。
- 兼容性：老版本 mizar 的 `/update` 只认 `-upx.xz` 资产，新 release 上会报「没找到资产」，
  手动下载或先升级一次即可。

## [v1.0.8] — 2026-12-31 a2a 安全加固（secret 签名 + auto 白名单）· `/a2a accept` 交给 AI 执行

### 🔒 安全

- **a2a 报文签名（`secret`）+ auto 白名单（`auto_from`）**（`internal/assets/extensions/a2a.ts` v1.5.0）：
  起因是「`mode=auto` + `permission_mode=auto` + 局域网明文 UDP 无鉴权」——任何人（`nc -u` 即可）
  往 7801 丢一个 `{"t":"msg","to":"*","body":"…"}` 就能驱动本机 Agent 执行任意命令。
  - **签名**：`a2a.json` 的 `secret` 非空时，`hello`/`beat`/`msg` 都带
    `sig = sha256(secret|t|id|from/name|to|body|ts)`；收包时验不过**整包丢弃**
    （不进 inbox、不更新 peer 表、不转发），日志 `a2a: 丢弃未通过验签的 <t> 包（from=…）`
    （同一原因只记前 3 条，避免被刷屏）。**没配 secret 的节点保持老行为**（不验签），便于平滑升级。
  - **auto 白名单**：`mode=auto` 时只有 `from` 在 `auto_from` 名单内的伙伴消息才 `ai_input`
    自动投喂；其余按 manual 待遇（只进 inbox + 提示）。`auto_from` 为空 = 不限制（只靠签名）。
  - 新命令：`/a2a secret <≥16 字符|off>`（**状态总览只显示「已设置（N 字符）」，不回显明文**）、
    `/a2a autofrom <名字...|all>`。
  - 状态总览新增「签名」「auto 白名单」两行。

### ✨ 新特性

- **`/a2a accept <序号|id>`**：把 inbox 里那条消息**直接当用户输入交给 AI 执行**（`ai_input`，
    与 `/a2a read` 之后手动复制正文再发出去等价，防空转发抄错）；投递成功并把该条标已读。
    序号口径与 `/a2a read` 共用（抽出 `resolveMsg`）。`/a2a read` 结尾提示同步改为
    「要交给 agent 执行就 `/a2a accept <序号>`」。

### 🧪 测试

- `internal/engine/a2a_plugin_security_test.go`：未签名/签错的包被丢弃（不进 inbox、不触发 `ai_input`）、
  没配 secret 保持老行为、`/a2a accept` 投 AI 并标已读（序号不存在则报错不投）、
  `auto_from` 白名单内/外分流、`/a2a secret`/`autofrom` 命令落盘且状态不回显明文。

## [v1.0.7] — 2026-12-31 内嵌 TinyCC 工具链 · 上下文窗口来源可见 · 纠正(steer)显示修复 · 网关工具调用摘要可配

### ✨ 新特性

- **上下文窗口来源可见**：`/web/api/status` 的 `context` 段新增 `window` / `window_source`；
  WebUI 状态栏「上下文: xx%」悬停显示「估算/上限（窗口 N，来源：模型专属 / 供应商覆盖 / 全局 / 默认）」。
  新增 `config.ContextWindowSource(model, providerWindow)` 共用（CLI 的 `windowSource` 委托它）。
- **窗口配置冲突告警**：`Config.ContextWindowConflictWarning(model)` —— 当前模型没有模型专属窗口、
  而 `providers[].context_window` 与全局 `context_window` 不一致时，`/web/api/settings` POST
  响应里带 `warnings`（前端 toast）。起因：全局设了 1M 却被供应商条目遗留的 128000 压住，
  11 万就触发压缩（`est=111647≈128000−16384`）。
- **网关工具调用摘要可配**（`session.tool_notice`，默认开）：每次工具调用发一行
  `🔧 工具 · 参数摘录(80字)`，失败 `✗ 工具 · 参数 → 错误摘要(60字)`；`/toolnotice on|off` 切换并写回
  `gateway.json`（`/help` 与 `docs/im-gateway.md` 同步）。

### 🐞 修复

- **WebUI 纠正（steer）后 AI 的响应不立即显示**：插话成功后 `sealLiveReply()` 封口当前回复气泡
  （清 `liveReply`/`streamBuf`/`streamStep`），之后的流式增量 `ensureReply()` 新建回复条目，
  显示在插话气泡**下一行**（此前继续塞进插话上方那条旧气泡里）。
- **网关 steer 的短文本被丢**：`turnStream.Break()` 在 `msgID==""`（未达首条阈值 24 字）时把累计文本
  直接清零 —— 典型「纠正后模型回一句『好的我改』就去调工具」这句丢失；现在 Break 时补发。
- **网关 steer 文本不落盘**：`chatSession.steer()` 现在把纠正文本 append 到会话历史（对齐 WebUI
  `handleWebSteer` 的 `appendMsg`），并用 `skipAppend` 防 `turn()` 续跑时重复 append。
- **技能按名定位支持分类目录**（`internal/builtins/skillpath.go` 的 `resolveSkillPath`）：顶层
  `<name>/SKILL.md` 优先、其次 `<category>/<name>/SKILL.md`（支持 `cat/name` 写法）；
  `skill` 工具、`skill_manage`（list 分组 / patch / edit / delete / inspect）、后台复盘跨分类读写。
  此前技能分类后一律 `not found`；`validSkillName` 允许 `<category>/<name>`，删空分类目录顺手清理。

### 📄 文档

- 新增 `docs/zhihu-repomap.md`（repo_map 专题知乎文章 + 封面 `docs/zhihu-repomap-cover.png`，
  生成脚本 `scripts/gen_zhihu_cover_repomap.py`）。

### 2026-12-30 内嵌 TinyCC 工具链：轻量版（base）也有现场编译器

### ✨ 新特性

- **内嵌 TinyCC（tcc 0.9.27）** —— 轻量版把 tcc 放在原来 full 版 Zig 的位置：
  - 新增 `internal/tccboot`（对标 `internal/zigboot`，但更简单）：`tccdist/` 下 4 个平台归档由
    `go:embed` 打进二进制，**共约 800KB**（linux-amd64 174KB / linux-arm64 178KB / linux-arm(armhf) 146KB /
    windows-amd64 308KB），归档直接入库随 git 管理（不像 zig 的 55MB 归档要单独 fetch）。
  - **零操作**：bash 工具每次执行前 `tccboot.Env()` 检查，未释放就原子解压到
    `~/.cache/mizar/tcc/<平台>/` 并前置进 PATH —— 子进程里直接 `tcc foo.c -o foo` 即可，
    不需要 `/tcc init` 之类的手动步骤（`MIZAR_TCC_CACHE` 可改缓存位置）。
  - 平台：linux-amd64 / linux-arm64 / linux-arm(armhf) / windows-amd64（Windows ARM64 官方没出 tcc，不支持）。
  - 归档来源与坑：Linux 取 Debian/Ubuntu `tcc 0.9.27+git20200814` .deb（**含 glibc `va_list` 补丁**——
    0.9.27 官方 release 源码在 glibc 下 `typedef __builtin_va_list va_list` 直接编不过 `stdarg.h`）；
    Ubuntu 版 `CONFIG_TCCDIR` 编译死 `/usr/lib/<triplet>/tcc`，所以归档里放 `bin/tcc`（sh 包装脚本
    `exec tcc.real -B../lib/tcc`）+ `bin/tcc.real`；Windows 版 `tcc.exe` 自己按 exe 目录找 include/lib，无需包装。
  - **系统提示同步**：「能力不足时」第 3 档从「用自带 Zig 工具链」改为「用自带工具链」——
    tcc（C，「tcc tool.c -o tool」）轻量版/全量版都有，Zig 仅全量版有。
  - `/zig` 状态在 Zig 未内嵌（轻量版）时补一行提示：轻量版编译器是内嵌 tcc，用法 `tcc foo.c -o foo`。
- **测试**：`internal/tccboot/tccboot_test.go` —— 真释放+真编译+真运行（校验 `tcc-ok 42` 输出）、
  `Env` 自动释放并前置 PATH、四平台归档齐全且解压后关键文件（tcc.exe / libtcc1.a / include）都在。
  arm64/armhf 归档已用 qemu-user-static + cross libc 实测「编译→链接→运行」通过。

### 2026-12-30 内部命令输出不进上下文 · 仓库地图精简（简介 + 顶层目录统计）· a2a 中转日志降噪

### 🐞 修复

- **a2a 中转（relay）日志不再刷屏**（`internal/assets/extensions/a2a.ts` v1.4.1）：
  中转开启后每个 `hello`/`beat` 转发都打一行 `a2a: 中转 beat id=... → N 个目标`，
  5 个节点 × 15s 心跳互相转发 ≈ 每分钟几十行、一天几千行，把后台日志淹了。
  现在 **`hello`/`beat` 的中转完全不打印**（只静默转发），只有 `msg` 才记日志，
  且 60s 窗口内最多一行（带窗口内条数 + 最近一条的 id/from/hops/目标数）。a2a 技能排查段同步更新。
- **内部命令的输出不再进 LLM 上下文**：
  - WebUI 走 `/web/api/chat|run` 时，斜杠命令（`/repomap`、`/help`、`/model`…）的
    命令与输出曾被存成 `user`+`assistant` **正文**，下一轮 `conversationInitial`
    原样喂给模型（白烧 token，还让模型以为「用户说过这些」）。现在改存
    `Role=system, Kind=cmd`（`Server.appendCmdTimeline`）：时间线照常展示
    （刷新/切会话可回看），`conversationInitial` 只取 `text`/`tool`，`cmd` 被跳过；
    `/compact` 与溢出裁剪回写历史时一并保留 `cmd` 行（同 `notice` 处理）。
  - **`!` 本地命令（设计变更）**：命令与输出同样**只展示、不进对话历史**——
    TUI 不再写 `agent.Initial` 与会话文件，经典 REPL 不再落盘；两处统一走
    `runLocalBash(cmd, emit)`。模型要看命令结果由它自己调 `bash` 工具。
    （TUI/经典 REPL 的斜杠命令本来就只打印不入账；IM 网关同理。）

### ✨ 新特性

- **仓库地图带「一句话简介」**（`internal/repo/repo_desc.go`）：从顶层 README 首段提取
  「这个项目是干啥的」（跳过标题/徽章/HTML/表格/代码块，优先「X 是一个……」句式，
  去 markdown 修饰并截到 100 字），`Render` / `Summary` / `RenderQuery` 三处都输出
  `简介: …` 一行；没有 README 则留空，不瞎猜。

### ♻️ 重构

- **`/repomap` 结构视图不再逐个列文件**：改为「顶层目录统计（文件数降序 + 一级子目录数，
  `./` 表示根目录直接文件）」+「重要文件（README/Makefile/go.mod 等清单 +
  `cmd/*/main.go`、`main.*`、`src/main.*` 入口）」，末尾提示用带 query 的地图看单文件/符号。
  `maxFiles` 语义随之改为「顶层目录列出上限」（`/repomap` 与 `repo_map` 默认 20）。

### 2026-12-30 repo_map 符号级地图：query 相关度 + token 预算 + 符号缓存

### ✨ 新特性

- **`repo_map` 支持 query：符号级相关度地图**（`internal/repo/rank.go`）：
  `repo_map {"query":"…","tokens":1500}` 返回「路径 + `L起-止` + 签名」，
  打分是词法 IDF（query 拆驼峰/下划线、CJK 补 2-gram），**测试文件 ×0.25 降权**，
  按 **token 预算**（不再按文件数）截断，同一文件只写一次文件头。
  不带 query 时行为不变（目录结构视图）。
- **顶层符号抽取**（`internal/repo/symbols.go`）：Go 用 stdlib `go/parser`
  （func/method/type/const/var + 行号区间 + 签名，方法名带接收者基数如 `Foo.Do`），
  TS/JS/Python 用逐行正则（只抽顶层，缩进视为嵌套）。依据 2026-11 实测：
  签名 + 行号 + 相关度排序 + token 预算这一层最划算；PPR/静态图重要度反而输给关键词。
- **符号缓存**（`internal/repo/cache.go`）：`~/.mizar/cache/repomap/<sha1(仓库路径)>.json`，
  按**文件 size+mtime** 失效，只重算改过的文件（mizar 自身 774 文件：冷启 20ms，二次 18ms 全命中）。
  坏缓存/无家目录当没有缓存，绝不报错。
- `/repomap [dir] -- <query>` 走同一套符号级地图。
- **技能随内置资产发布**：`internal/assets/skills/repo-map/SKILL.md`（v1.0.0），
  老机器启动即按版本号自动覆盖更新。

### 2026-12-30 a2a 自动中转（relay）· /repomap 与仓库地图摘要

### ✨ 新特性

- **a2a 自动中转（relay）**（`internal/assets/extensions/a2a.ts` v1.3.0）：双网卡节点
  夹在 LanA / LanB 中间时**自动当跳板**，两侧节点不必两两互配 `peers`。
  - `hello`/`beat` 原样转发 → 两侧互相看见，对端 addr 记成中转机地址（= 经由它的路由）；
  - `msg` 只要 `to` 不是精确等于自己名字（`*` / `#项目` / 别人的名字）就转发，
    `to === 自己名字` 不转发（唯一的收件人就是自己，不外泄）；
  - 防环三件套：`hops` 上限（默认 2）+ 同一 id 只转发一次 + 不回传给来包地址/`via` 里的节点；
  - 转发目标：组播 + 受限广播 + 已学到的 peer 地址（跨网段靠后者兜底）；
  - 默认开启，`/a2a relay off` 关；`/a2a relay maxhops <1~6>` 调跳数；
    工具 `a2a_relay {mode?, maxhops?}`，`/a2a` 总览与 `a2a_status` 多一行「中转」。
- **`/repomap` 斜杠命令**（`cmd/mizar/repomapcmd.go`）：`/repomap [dir] [maxFiles]`，
  与 `repo_map` 工具同源（同一个 `repo.Build`）。
- **仓库地图摘要自动注入**（`internal/agent/repo_mapprompt.go`）：启动、网关 workdir、
  `/cd` 切换后自动生成紧凑摘要（语言分布 / 顶层目录 / 清单入口，≤800 字符），写入
  `Agent.RepoMapPrompt` 并注入 **volatile 层**（不动 system 前缀）；非代码项目不注入。
  `repo.Build` 扫描时跳过隐藏目录与 `node_modules`/`vendor`/`dist`/`build`/`target` 等
  依赖产物目录（此前会把 `.git/` 里的文件全算进地图），文件数上限 20000。

### 🧪 测试

- `internal/engine/a2a_plugin_relay_test.go`：真编译 a2a.ts 跑中转——非我的 msg 被转发
  （hops=1、via=[我]、内容不变）、`relay:false` 不转发、`to === 自己名字` 不转发、
  `/a2a relay` 的状态显示与开关落盘。
- `cmd/mizar/repomapcmd_test.go`、`internal/repo/repo_map_test.go`（Summary / 跳过依赖
  目录）、`internal/agent/repo_mapprompt_test.go`（摘要生成 / 非项目不注入 / volatile 注入）。

### 2026-12-30 内置资产同步改为「只看版本号」

### 🔄 变更

- **内置资产释放判据换成版本号**（`internal/assets/assets.go`）：以前靠目录级
  `.assets-manifest.json` 记内容哈希判「用户是否改过」，一旦现场被手工拷过一次
  （哈希与清单对不上）就**永久冻结**——194 上 `a2a.ts` 卡在 v1.0.0，`/a2a mode`
  一直收不到，本机却是 v1.2.0。现在只看文件头版本号：
  - 目标不存在 → 写入；
  - 内置版本 > 现场版本 → 覆盖（覆盖前备份 `.bak`，只写一次）；
  - 其它（含现场无版本号，视为 0.0.0）→ 保留。
  - 版本号写法：TS 插件/策略 `// @version 1.2.0`；技能 SKILL.md 用 frontmatter `version: 1.0.0`。
  - **改内置资产必须升 `@version`**，不升等于没改（新增守卫测试
    `TestEmbeddedAssetsDeclareVersion` 兜住「忘了写版本号」）。
  - 旧 `.assets-manifest.json` 不再写，见到即删（不留无意义的隐藏状态）。
- **策略模板（`~/.mizar/policies`）改为只补缺**：那是用户自演化区，现场文件就是用户
  的代码，`ReleaseTree` 一律保留不动（`force=true` 才覆盖）。

### 🧪 测试

- `internal/assets/assets_test.go`：版本号解析（TS 注释 / frontmatter / 正文不算）、
  旧版被覆盖并备份、现场版本更高保留、无版本号视为 0.0.0、旧清单被清理、内置资产
  必须声明版本号。

## [v1.0.6] — 2026-12-30 WebUI 体验大修 · repo_map 符号级地图 · a2a 中转/空闲显示 · 内置资产按版本号同步

### ✨ 新特性
- **a2a 插件 `idle_show`（默认开）**：manual 模式下收到伙伴消息时，若 mizar 空闲（`is_busy()` 为假）
  就用 `ui_say` 把**消息全文**作为系统提示行直接显示在对话区（只显示、**不进模型上下文**），
  再补一条 toast 轻提示；忙时只发 toast 摘要不打扰。新命令 `/a2a idleshow on|off`。
- **新宿主函数 `is_busy()`**：当前是否有任务在跑（TUI `loading` / Server `anyRunLive` / 网关 `busyCount>0`），
  扇出注册表 `uiBusySinks`（任一接收端为真即忙；无接收端 = 空闲）。
- **新宿主函数 `ui_say(text)`**：把文本作为系统提示行直接显示给用户（与 `ai_input` 相反，**不进模型上下文**），
  扇出注册表 `uiSaySinks`：TUI 聊天区 `system` 行 / WebUI 最近会话时间线 `Kind=notice`（无会话时退化全局 toast）/
  IM 网关主渠道。
- 各接收端：`tuiModel.isBusy`（`loadingFlag` 原子镜像，任意 goroutine 可读）/ `tuiModel.sayLine`、
  `Server.IsBusy` / `Server.SayNotice`、`Gateway.IsBusy` / `Gateway.SayHome`。
- a2a 工具描述补充「伙伴 / peer」关键词（`a2a_send` 等 6 个工具 + `command_a2a` + a2a 技能 description/triggers），
  让「伙伴」「peer」「a2a」都能匹配到。

### 🧪 测试
- `internal/engine/a2a_plugin_idleshow_test.go`：真 `a2a.ts` 端到端——空闲+默认 → 调 `ui_say` 且不调 `ai_input`；
  忙 → 不调 `ui_say` 只 toast；`idle_show=false` → 不调 `ui_say`。
- `cmd/mizar/ui_busy_say_test.go`（两个扇出表）、`internal/server/ai_input_test.go`（`SayNotice`/`IsBusy`）、
  `internal/gateway/ai_input_test.go`（`IsBusy`/`SayHome`）。

### WebUI 体验大修：斜杠命令补全 · 资产面板 · 稳定性修复

### ✨ 新特性
- **WebUI 斜杠命令补全**（`internal/server/webassets.go` + 前端）：进入应用时拉一次命令清单，输入 `/` 显示候选行
  （名字 + 一句话描述，最多 8 条），Tab 补全第一个匹配，点击即填入。
- **WebUI 资产面板**（`/web/api/{skills,plugins,a2a,market}` + 侧栏「🧩 技能/插件/A2A」）：技能启停、插件启停/重载、
  A2A 名片（未读 / 模式切换 / 标已读）、技能市场搜索与安装；`Config` 新增 5 个回调，main 注入；
  `skills.Manager.AllWithDisabled()` 让管理面板能列出被禁用项。
- **`ask_user_question` 弹窗支持自由作答**：有选项的题也带「其他」输入框，选项外文本原样回传；
  弹窗回车走输入法守卫（选词回车不提交）。
- **会话重命名入口**（侧栏 ✎，PATCH `/web/api/conversation`，后端早有、此前无入口）。

### 🐞 修复
- **WebUI 斜杠命令**：`/reset` `/new` `/session` `/fork` `/export` `/handoff` `/quit` 等在 WebUI 语义错位的命令
  改为明确拒绝并指路（此前假成功）；`/stop` 按会话打到克隆实例；`/queue` 指路输入区开关；`/apikey` 拒绝明文入史。
- **斜杠命令执行后前端重拉 settings**；`quickSave` 只 POST 改动字段；`/model` `/think` `/provider` 后头部标签即时更新。
- **中文输入法选词回车不再误发送**（`isComposing` / keyCode 229）；`esc()` 补转义引号 + `safeURL` 白名单（拦 `javascript:`）。
- **WS 自死锁**：`send()` 队列满分支不再持 `sendMu` 调 `close()`；`webui.go` 统一 `settingsView()`、`applySettings` 可清空。
- **运行中会话禁止删除**（409「请先停止再删除」）；删除会话时清理事件回放缓冲（`evtLog.drop()`），内存不再只涨不落。
- **`/web/api/status` 卡死**：git status 采集加 3s 硬超时 + 3s TTL 缓存；会话 Agent 池加 LRU 上限（64，跑着的不淘汰）。
- **webstore 原子写**（tmp+fsync+rename）；解析失败存 `.corrupt` 留证；status 轮询页面隐藏时暂停。
- 移动端 ≤720px 状态栏也显示模型名；`.history-hint` 未定义 CSS 变量修正；`/help` 等命令输出保留空格排版。

### 合并期修复（timeout / mcp / session_search / compact / cmd）
- **内置工具执行上限跟随自身 `timeout` 参数**（`plugins.Tool.TimeoutFor` 钩子）：`bash` 带 `timeout:300` 不再 30s 被掐断；
  超时文案交代副作用可能已发生。
- **MCP**：stdio 服务端 JSON-RPC error（code+message）原样带出；子进程退出后等待中的调用立刻报错（附 stderr 尾部）；
  dead 连接自动摘除重建（`StdioTransport.Closed()`）。
- **session_search**：LIKE 路径转义 `%`/`_`（`ESCAPE '\'`）；摘要定位到首个命中词；按 `ts DESC, seq DESC` 排序。
- **compact**：图片附件按 1200 token/张计入估算，多模态历史不再压缩触发偏晚。
- **cmd**：TUI 命令默认超时 5s → 30s，`/model` 与 `/provider` 显式声明 60s。
- **agent**：`Clone` 补齐 `SkillRelevant`/`Policy` 等进程级字段 + 技能提示段共享 + 技能写入后自动重载。

## [v1.0.5] — 2026-12-30 自动检查更新 + /update · a2a 自动模式 · base 版默认 UPX · Gitee 制品

### ✨ 新特性
- **启动自动检查更新 + `/update` 命令**（`cmd/mizar/update.go`）：
  - 启动时异步查 GitHub Releases 与 Gitee Releases（`MIZAR_SKIP_UPDATE_CHECK=1` 可关），有新版推一条轻提示（TUI 状态栏 / WebUI notice），不阻塞启动、失败静默。
  - `/update` 下载当前平台资产并替换二进制：**优先 Gitee 直连**，失败回退 GitHub；`/update full` 取内嵌 Zig 的 full 版（默认取 base 版 `-upx`）。解压（xz）→ 跑 `<新二进制> -version` 自检 → Unix 备份 `<exe>.bak` 后原子 rename；Windows 写到 `<exe>.new` 并提示手动替换。
  - 资产名规则 `updateAssetName(goos, goarch, buildTag, full)`：`mizar-linux-amd64-upx.xz` / `-full.xz` / `mizar-windows-amd64.exe-*` / `mizar-win7.exe-*`（win7-compat 构建标识）。
  - 测试 `cmd/mizar/update_test.go`（资产命名、pickAsset、GitHub/Gitee 响应解析、xz 解压正常/坏包、自检拒绝坏二进制）。
- **Gitee 制品流程**（Gitee CI/CD 收费，改本地编译上传）：新增 `tools/gitee_release_upload.py`（`check` / `create` / `upload`，凭据 `~/.mizar/gitee-token` 或 `GITEE_TOKEN`，`Authorization: Bearer`，Gitee 建 release 必须带 `body` 字段否则 400）；`tools/github_release_upload.py` 的默认资产列表同步为 6 个（3 平台 × upx/full）；**Gitee 只传 base 版（`-upx` 3 平台）**——full 版 66~107MB 超 Gitee 附件体积限制，不传。

### 🔧 构建
- **base 版（ZIG=0）默认 UPX 压缩**：`Makefile` 新增 `UPX ?= $(if $(ZIG_ON),0,1)` 与 `upx_compress` 宏（`upx -9`，未装 upx / 压失败只告警不阻断），release / release-amd64 / release-arm64 / release-windows 各产物编完即压；`scripts/build-win7.sh` 同样在 `ZIG=0` 且 `UPX=1` 时压（已压过则跳过）。
- `.github/workflows/release-assets.yml`：装 upx；先编 full（ZIG=1）改名 `*-full`，再编 base（ZIG=0，UPX）改名 `*-upx`；压缩与清理清单同步。

### ✨ a2a 自动模式（收到伙伴消息直接进 AI 输入）
- **a2a `mode`（默认 manual，可切 auto）+ `input_mode`（默认 steer 插话，可切 queue 排队）**：
  - `manual`（默认）：保持原有安全约定——收到消息只进 inbox + 状态栏计数 + 主动提示（`notify_user`），**绝不注入模型上下文**，用户自己 `/a2a read` 决定。
  - `auto`：收到伙伴消息后直接喂进 **AI 输入**（宿主函数 `ai_input`），AI 直接响应；用于**可信环境**构建智能体集群（⚠ 等于把外部内容写进模型上下文，公网别开）。注入成功的那条消息自动标已读。
  - `input_mode`：`steer`（默认，插话）= 正在跑就 Steer 进当前循环（下一次 LLM 调用前注入）；`queue`（排队）= 本轮任务结束后再发。
  - 新命令：`/a2a mode manual|auto`、`/a2a input steer|queue`（`/a2a` 状态总览与 `/a2a help` 均显示当前值；`@complete` 带候选）。auto 模式下 prompt 里会点明用 `a2a_send` 工具回复对方。
- **新宿主函数 `ai_input(text, mode)`**：把一段外部文本当「用户输入」交给当前运行模式的 AI，返回是否有接收端接了。扇出注册表（`registerAIInput`，同 uiNotices 一套），三种运行模式各注册一个接收端：
  - **TUI**：等价用户在输入框回车（steer：运行中 `agent.Steer` + 上屏 + 记 toolLog；空闲 `startTask`；queue：入 `m.queue`）；
  - **WebUI / `-serve`**：后台在主 agent 上起一轮 Run（steer 时若 `s.agent` 正在跑则直接 Steer），本轮并回 `a.agent.Initial` 保持上下文连续，答复通过 `ui_notice` 推给前端；
  - **IM 网关（`-gateway`）**：投给唯一在跑的会话；没有就投主渠道会话（`feishu.home_channel`，没起过会话就按同 key 建一个）；steer `chatSession.steer`，否则 `submit`（自动排队）。
  - 老版本二进制没有这个宿主函数时，插件 `typeof ai_input === "function"` 守卫后回落成提示，不抛异常。

### 🧪 测试
- `internal/engine/a2a_plugin_auto_test.go`：把真 `a2a.ts` 编译进引擎跑全链路（真 UDP 回环，自建端口/假组播组）——auto+steer / auto+queue 都调 `ai_input`（prompt 含来源与正文、消息标已读），manual 不调只提示。
- `cmd/mizar/ai_input_test.go`（扇出/归一化/空文本）、`internal/gateway/ai_input_test.go`（插话/排队/主渠道/无目标）、`internal/server/ai_input_test.go`（主 agent 起一轮并回写 Initial）。

### 构建：本地默认不内嵌 Zig，GitHub Actions 出 base + full 两套

### 🔧 构建
- **`Makefile` 新增 `ZIG` 开关（默认 `0`）**：`make build` / `make release` / `release-amd64` / `release-arm64` / `release-windows` / `release-windows-win7` 默认都不再 `zigdist-select` 内嵌 Zig 归档（linux-amd64 由 126MB → 71MB，windows-amd64 168MB → 73MB）。要带 Zig 显式传 `ZIG=1`（`make release ZIG=1`），此时按平台内嵌对应归档的旧行为不变；`make build-zig` 仍可用。
- **`scripts/build-win7.sh`** 同步：默认 `zigdist-select none`，只有 `ZIG=1` 才嵌 `x86_64-windows`（`make release-windows-win7` 已把 `ZIG` 透传下去）。
- **`.github/workflows/release-assets.yml`**：每次 release 同时出 **base + full 两套资产**——base 不带 Zig（文件名无后缀，如 `mizar-linux-amd64.xz`），full 内嵌 Zig 工具链（文件名带 `-full` 后缀，如 `mizar-linux-amd64-full.xz`，目标机 `/zig init` 可离线编译）；同组目标编两遍（`ZIG=0` 一次、`ZIG=1` 一次，后一次改名覆盖）。Win7 步骤（`with_win7`）同样出 base + full 两份。原 `skip_zig` 手动开关已移除（两种都出，无需再选）。即「本地 `make release` 默认精简，GitHub 两边都给」。
- README「构建与发布」「内嵌 Zig 工具链」两节口径同步。

### 内置技能 a2a + a2a_* 工具（模型可直接收发 A2A 消息）

### ✨ 新特性
- **a2a.ts 导出 6 个工具**（`@version 1.1.0`）：`a2a_send {to,text}` / `a2a_inbox {all?}` / `a2a_read {id}` / `a2a_peers` / `a2a_discover` / `a2a_status`，与 `/a2a` 子命令共用同一份实现与状态（`~/.mizar/a2a.json`）。之前模型调不到斜杠命令，每次收发只能临时拼 UDP 包。
- **内置技能 `a2a`**（`internal/assets/skills/a2a/SKILL.md`，随 `go:embed` 释放）：何时用哪个工具、斜杠命令对照、脚本侧直接读 a2a.json 的方式、UDP 包格式（`instance` 必须随机否则被当环回包丢掉、名字用 name 不用 profile 名）、Windows 控制台 `\uXXXX` 转义、跨网段静态 peer、默认禁用等踩坑。
- 回归测试 `internal/plugins/a2a_tools_test.go`：工具导出/描述可解析/ArgsSchema（to、text）/加载后注册/`a2a_inbox` 带序号/`a2a_read` 按序号/`a2a_status`/缺参提示。

### Win7 兼容版改为按需构建（常规发版不再带）· /a2a read 支持序号

### ✨ 新特性
- **`/a2a read` 支持按序号读消息**：`/a2a inbox` 每条前加编号（`1.` `2.` …，= inbox 数组下标+1，`inbox all` 同口径），`/a2a read 2` 直接读第 2 条；仍兼容 8 位 id 前缀。收到消息的 notify 提示也改成 `→ /a2a read <序号>`（原先给的 8 位 id 要手动复制）。
  - 改动：`internal/assets/extensions/a2a.ts`（cmdInbox 编号、cmdRead 数字分支、help/提示文案、handleMsg 通知），`internal/engine/hostdoc.go` 的 notify_user 示例同步。

### 🐛 修复
- **插件命令（如 `/a2a`）的子命令不支持 Tab 补全**：`agent.Command.ArgComplete` 此前只在内置命令补全表（`cmd/mizar/cmdcomplete.go`）里挂过，插件命令的注册链路 `plugins.Command → pluginAgentCommands → agent.Command` 根本没有这个字段，按 Tab 只能回退显示命令描述。
  - `plugins.Command` 新增 `ArgComplete`，由命令注释里的 **`@complete`** 注解静态声明候选（与既有 `@timeout`/`@ack` 同一套 `parseCmdMeta` 解析）：`@complete peers discover inbox` 声明第一层候选；`@complete project: add use del` 声明「已输入 project 后」的下一层候选。可写多行累加。
  - 三个转换点（`pluginAgentCommands`、`agent.New` 内的插件命令注册、热重载）都透传 `ArgComplete`，热重载不丢候选；编译期/运行期都零 JS 调用开销。
  - `internal/assets/extensions/a2a.ts` 的 `command_a2a` 补上 `@complete` 声明（peers/discover/heartbeat/inbox/read/send/project/name/role/clear/help，project 下 add/use/del，heartbeat 下 off）。
  - 测试：`internal/plugins/cmdcomplete_test.go`（注解解析 + 内置 a2a 资产守卫）。

### 🔧 发布流程
- **常规发版不再构建 Win7 SP1 兼容版**：`mizar-win7.exe` 需要现场 `make.bash` 一遍打过 go-win7 补丁的 SDK（3~5 分钟），而绝大多数发版用不上。命令保留，只在明确要求时跑：
  - 本地：`make release-windows-win7`（或 `make release-windows-both`）；
  - GitHub Actions：`workflow_dispatch` 新增 `with_win7` 开关（默认 false），push tag 触发的自动发版不带 Win7 产物。
- `make release-xz-windows` 依赖由 `release-windows-both` 改为 `release-windows`（只压已存在的产物，不再顺手编 Win7）；`make release` / `release-xz` / README「构建与发布」口径同步。

## [v1.0.4] — 2026-12-29 Windows 原生窗口外壳（`-mode gui` 成为默认）· exe 图标

### ✨ 新特性
- **`-mode gui`（别名 `desktop` / `window` / `app`，也可写 config 的 `"run_mode": "gui"`）**：Windows 上起本地 Web UI 后不再弹系统默认浏览器，而是用一个原生窗口承载同一套页面。关闭窗口 → 优雅关闭服务并退出；控制台黑框在窗口开起来后自动隐藏（`ShowWindow(GetConsoleWindow(), SW_HIDE)`）。
  - 选型 `github.com/jchv/go-webview2`：**纯 Go、无 cgo**（`CGO_ENABLED=0` 的静态构建链与 Win7 分支构建都不受影响），`WebView2Loader.dll`（x64 ~134KB）由 `go:embed` 打进二进制；窗口 1280×860、标题「开阳 Mizar」、用户数据目录 `~/.mizar/webview2`（避免落到 Program Files 下不可写）。
  - 仍然**免登**：窗口打开的是同一个一次性 `/web/login-ticket?ticket=…` 链接；新增 `waitPortReady()` 轮询 dial 等服务真正监听（原来的固定 `sleep 400ms` 在慢机器上会让窗口抢跑、白页 + ticket 失效）。
  - **回退**：WebView2 不可用（Win7 / 精简系统未装 Runtime）或非 Windows 平台，自动退回默认浏览器打开并打印地址，不阻塞使用。
  - 改动：`cmd/mizar/runmode.go`（`normalizeRunMode` 识别 gui 及其别名）、`cmd/mizar/gui_windows.go` / `gui_other.go`（新）、`cmd/mizar/main.go`（runMode 分发 + 打开窗口分支 + `waitPortReady`）、`cmd/mizar/runmode_test.go`（gui 用例）。
- **Windows 平台默认模式改为 `gui`**（此前是 `serve`）：双击 exe 直接就是应用窗口，不再弹浏览器；`-mode serve` 仍可要回浏览器，其它平台仍默认 `interactive`。`effectiveRunMode` / `runmode_test.go` / `mizar-config` 技能同步。
- **Windows exe 图标 + 应用清单**：`docs/logo.svg`（矢量）→ `docs/logo.ico`（16/32/48/64/128/256 六尺寸，`scripts/gen_logo_ico.py`：Chrome headless 渲染 1024 透明 PNG → Pillow 打包，本机没有 rsvg/inkscape）+ `cmd/mizar/mizar.exe.manifest`（DPI 感知 PerMonitorV2、Common Controls 6、longPathAware、Win7~Win11 supportedOS）→ rsrc 编成 `cmd/mizar/rsrc_windows_amd64.syso`（产物入库，`make icon` 可重生成）。
  - 资源 ID 约定：manifest=1、图标组=2（`guiIconResID`，窗口/任务栏用；传 0 会退回 `IDI_APPLICATION` 白纸图标）。

### 🐛 修复
- **Windows TUI 用输入法在文本中间插多字词，只有第一个字落在光标处，其余字全跑到末尾**：
  根因在 Windows 专用「粘贴突发」攒批（`cmd/mizar/paste_burst.go`）。Windows 无 bracketed paste，
  输入法一次提交多个汉字时它们毫秒级连发到达，被 `pasteBurstKey` 当成粘贴攒批，而
  `flushPasteBurst` 落盘时用 `SetText(cur+text, true)` 把整段**追加到文本末尾并把光标移到末尾**——
  第一个字走正常路径原位插入，剩下的就全跑了。改为走 `inputField.PasteHandler()` 在 tview 当前
  光标处插入（与 Ctrl+V 同路径），再用新增的 `insertedTextOffset` 做前后文本 diff，把光标拨回
  刚插入文本之后（兜住 tview `findCursor` 复位到末尾的老毛病）。
  配套：`caretSnapshot` 改为记录插入的**文本**（不只单字符）；`snapshotBeforeKey` 从 InputCapture
  开头挪到最终 `return event` 前（被攒批吞掉/被消费的按键不该记快照）。
  测试：`TestPasteBurstInsertsAtCursorNotEnd`、`TestInsertedTextOffset`。

### ✨ 新特性
- **内部命令 `/cd <path>` 与自动切换工作目录技能**：新增进程级 `agent.WorkDirs()` 集中管理，切换时同步 `os.Chdir`、所有会话 Agent 的 `WorkDir`、后台复盘项目名与 TUI/WebUI 状态栏；网关把目录写回 `gateway.json`（重启保持）。新增 `always:true` 内置技能 `auto-cd`，引导模型在用户明确提到路径且任务不简单时先 `/cd` 再开工，避免相对路径/项目技能错落到启动目录（如 `project-root`）。

## [v1.0.3] — 2026-12-29 WebUI Vue 3 + Tailwind 迁移、飞书文件收发与上下文/工具输出健壮性

### ✨ 新特性

## [v1.0.3] — 2026-12-29 WebUI Vue 3 + Tailwind 迁移、飞书文件收发与上下文/工具输出健壮性

### ✨ 新特性
- **WebUI 前端改用 Vue 3 + Tailwind CSS v4**：全局构建本地 embed、无构建步骤，dev-time CLI 生成静态 CSS 入库不走 CDN；工具过程移入输入框上方常驻面板，对话流只留正式文本。
- **飞书网关文件/图片收发**：新增 `im_send_file` 工具、`/send` 命令与入站附件下载；出站改卡片承载（JSON 2.0 markdown + PATCH 原地更新），`/reply` 支持流式编辑/整段回复模式并调优流式实时性。
- **行为指标与子代理权限收窄**：新增 `run-metrics.jsonl`，`delegate_task` 支持 `allowed_tools` 逐跳收窄；`handoff` 交接文档新增「已否决的路径」段。

### 🐛 修复
- **文本类工具按魔数跳过/拒绝二进制文件**：`grep` 跳过、`read` 拒绝并指路；超大工具输出统一兜底截断+落盘（`grep` 补齐、`CallInDir` 兜底）。
- **压缩别把撑破预算的超大消息原样留在保留段**：修复 `/compact` 成功但上下文占用不降的问题。
- **WebUI 压缩提示可见性**：压缩开始/退避给出可见提示，提示改为内联系统消息落进对话流（替代易被错过的 toast），notice 事件与落盘消息共享 seq 防刷新后重复渲染。
- **TUI CPU 优化**：减少空闲与流式重绘；`bash` 拒绝 attach 自身进程的调试命令，防止 ptrace 自锁。

## [v1.0.2] — 2026-12-28 落地移除 ACP 外部 CLI 接入（v1.0.0 变更收尾）

### 🐛 修复
- **ACP 外部 CLI 的实际代码没随 v1.0.1 一起发出去**：问题——v1.0.0 的变更记录写着「移除 ACP 外部 CLI 接入」，但那次提交（`6f6ebc4`）落在另一条并行开发线上，v1.0.1 发布点（`96cd166`）并不包含它，于是用户装到的 v1.0.1 里 `acp_chat`/`acp_status`、`/acp_cli`、`delegate_task` 的 `model="acp:<cli>"` 分支其实还在。根因——两条线各自发版后再合并，文档先于代码落地。做法——合并落地这 1429 行删除：`extensions/acp_cli.ts`、`extensions/acp_watchdog(.zig)`、`internal/agent/acp_llm.go`、`internal/agent/subagent.go` 的 ACP 子代理分支，代码与 v1.0.0 文档口径对齐；对话只走 mizar 自身算力（`~/.mizar/config.json` 的 base_url/api_key）。
- **发版脚本指向已改名的 GitHub 仓库**：问题——GitHub 端仓库已从 `icefairy/mizar` 更名为 `icefairy/mizar_agent`，`tools/github_release_upload.py` 仍硬编码旧名，API 返回 301；而 `requests` 对 301 会把 POST 降级成 GET，创建 Release 会拿到 release 列表直接失败。做法——`REPO` 改为 `icefairy/mizar_agent`，与 `git remote github` 及 `index.html` 的下载链接保持一致。

## [v1.0.1] — 2026-12-24 修复 -profile 下内置插件路径隔离

### 🐛 修复
- **`-profile` 下搜索/安装技能仍落到默认 `~/.mizar/skills`**：Go 侧 `-profile` 只改了 `config.ConfigDir()`，插件宿主 `pluginEnv` 未注入 `MIZAR_PROFILE`，而内置插件自行用 `HOME + "/.mizar"` 拼路径，导致 dev 等 profile 与默认实例串目录。
  - `cmd/mizar/pluginfshost.go`：`pluginEnv("MIZAR_PROFILE")` 优先返回 `profile.Name()`（无 profile 时透传环境变量）。
  - 6 个内置插件（`skill_market` / `memory` / `memory_hmem` / `db` / `image_vision` / `time_context`）统一按 `MIZAR_PROFILE` 拼 `<profile 目录>`，与 `internal/profile.Dir()` 对齐，并对 profile 名做白名单清洗。
  - 补单测 `TestPluginEnvProfileInjection`、`TestSkillMarketInstallFollowsProfile`、`TestBundledPluginsFollowProfile`。

## [v1.0.0] — 2026-12-23 用户现场自演化（统一 hook 总线 + TS 策略层）

- **移除 ACP 外部 CLI 接入（acp_cli 插件族）**：`extensions/acp_cli.ts`（`acp_chat`/`acp_status`/`/acp_cli`）、
  `extensions/acp_watchdog(.zig)`、`internal/agent/acp_llm.go` 与 `delegate_task` 的 `model="acp:<cli>"`
  分支一并移除；对话只走 mizar 自身算力（`~/.mizar/config.json` 的 base_url/api_key）。
  副带清理 `~/.mizar/config.json` 的 `acp_default_cli` / `acp_clis` 键与 `~/.mizar/acp/` 凭据缓存。

- **`ts` 分支：用户现场自演化（统一 hook 总线 + TS 策略层）**：Go 守不变量与执行，TS 出策略与建议，不内嵌 Node、保持单二进制 `CGO_ENABLED=0`。
  - `internal/hookbus`：统一 hook 内核，学 dsh 分层——`~/.mizar/extensions/*.ts` 用 `hook_on(event, cb)` 返回受控动作 JSON，经 Go schema 校验后在 main loop 生效；白名单 `volatile.append/limit`、`tool.decision/rewrite`、`compaction.keep`、`delegation.hint/limit`、`state.set`、`metrics.query`；未知动作硬拒绝、单事件 ≤16 动作、预算类只收紧不放大且单次消费复原；`ctxJSON.metrics` 注入实时命中率与压缩失败/摘要复述指标。
  - `internal/policy` + `/policy` 命令族：4 个兼容决策点（LLMRequest / CompactionBefore / ToolCallDecision / PreDelegation）、内容 sha256 热重载与回滚、最小只读宿主子集（含 `policy_state_get/set` 持久化状态）；遥测 JSONL（`~/.mizar/logs/policy-telemetry.jsonl`）、`/policy metrics`、影子评估与 `/policy eval|promote` 门禁（命中率跌幅 ≤1%、volatile 无剧烈抖动才准生效）。
  - 修 `KeepRecentTokens` 泄漏（策略收紧改为单次压缩生效并复原）、消除 hook 双触发；详见 [docs/ts-branch-capabilities.md](ts-branch-capabilities.md) 与 [docs/adr-ts-policy-kernel.md](adr-ts-policy-kernel.md)。

- **移除 Zig→wasm 计算内核（internal/wasmkern + wazero 依赖）**：实测 `count_tokens` / `bigram`
  两种算法的纯 Go 实现在所有尺寸下都快于 wasm，宿主函数默认路径早已全部回退纯 Go，
  内核长期处于「仅 MIZAR_WASM_*=force 时用于对照」的闲置状态。移除后减少 2.6MB 二进制增量、
  一个直接依赖（`wazero`）与约 2.3k 行代码/测试；`/zig new-wasm`、`wasm_invoke*` 宿主函数、
  `extensions/wasm_demo.ts` 一并移除。内嵌 Zig 工具链（`internal/zigboot`）与 MCP server 形态保留。

## [v0.8.31] — 2026-12-21 修复 edit 工具对 Windows CRLF/BOM 文件的兼容

### 🐛 修复
- **edit 工具兼容 Windows CRLF/BOM 文件**：问题——模型从 Windows 下 `read`
  复制来的 `oldText`（LF）与 CRLF 文件匹配不上，`edit` 报 not found，直接改
  还会把 BOM/行尾弄坏。根因——读取时只剥 BOM、不统一行尾，`oldText` 按原文
  逐字节匹配。做法——读入时记录行尾/BOM 风格并统一成 LF（剥 BOM + CRLF→LF），
  `oldText`/`newText` 同样归一为 LF 对齐匹配，写回时原样还原行尾与 BOM（保真，
  不再产生 `\r\r\n`）；覆盖精确与模糊（NFKC 归一）两条匹配路径。

## [v0.8.30] — 2026-12-19 WebUI 并发/排队修复 · 子代理集体超时根治 · 会话定向通知

### 🐛 子代理（delegate_task）集体超时根治
- 并发槽与 fan-out 上限拆开：并发槽默认 4（`config.json` 的 `max_subagent_concurrent` 可配），
  fan-out 上限 32（超出排队等槽，不再因达到默认 10 被拒）。此前两者同为 10，一次派 10 个
  全打同一上游 LLM 触发限流 → 集体超时。
- 排队超时与执行超时分离：排队独立上限 120s，失败原因明确「等待并发槽超时 / 执行预算未消耗」，
  拿到槽后执行预算重新计时。此前共用 `TimeoutSecs`，排队吃掉执行预算导致任务被饿死。
- 完成通知按会话定向投递：派发时注入内部键 `_owner_conv`，`SubagentManager` 按会话分桶，
  各会话只取自己的完成通知（此前共享 Jobs Registry 导致 A 会话捞走 B 会话子代理的完成）。
  嵌套孙任务继承父会话 id，TUI/CLI 无会话 id 退回兼容路径。
- 附带修 `Cancel()` 与运行 goroutine 读 `h.Error` 的 `-race` data race。

### 🐛 WebUI 跨会话并发 / 排队消息
- 接通 `max_concurrent_runs` 配置（此前 `server.Config.MaxConcurrentRuns` 无人赋值、恒不限）。
- `chatOnce` 历史组装改用 `conversationInitial(c)` 还原工具交换成对消息，与状态栏估算、
  Agent 模式同口径；截断移到 convMessage 层，避免切断 tool_call/result 配对导致上游 400。
- 排队链路：`run_done` 先落盘再广播、409 排队回滚空 turn、排队消息 TTL 清理与超时标注、
  `hello` 带 `running_convs`、输入框 `autoGrow` 自适应高度、并发名额按会话记账（`heldRuns` 幂等）。

### 🧪 测试
- `TestQueueWaitDecoupledFromExecBudget`、`TestNotifyDrainScopedByConv`、`TestInjectOwnerConv`、
  `TestSubagent_BatchLimit`（含 `-race`）；`TestMaxConcurrentRunsFieldRoundTrip`、
  `TestChatOnceHistoryUsesConversationInitial`；WebUI 排队/并发回归 `webui_queue_test.go`。
- 验证：`go build ./...`、`go vet`、`go test`（agent/jobs/config/plugins/server）、`node --check` 全过。

## [v0.8.29] — 2026-12-18 时间感知插件（内置、默认禁用） · 工具注入 index + BM25 检索 · 运行模式 run_mode

### 🕒 时间感知内置插件 `time_context.ts`

- **做什么**：按间隔把「当前时间」注入模型上下文——`【当前时间】2026-12-18 15:04 周五（本地时区，每 60 分钟刷新）`。
  间隔默认 **60 分钟**，`/time_context <分钟>` 改，`/time_context` 看状态（上次/下次注入时间），
  也可直接改 `~/.mizar/time-context.json`（`interval_minutes` / `last_inject_unix`）。
- **默认禁用**（`/plugins enable time_context` 或 `/enable_plugin time_context.ts` 开启）。
  开启后首次立即注入一次，之后「距上次注入不足间隔就返回空串 = 本轮完全不注入」。
- **缓存纪律**：注入点只在 **volatile 层**（本轮 turn 之后的 user 消息，不进会话历史），
  间隔内返回空串使 volatile 逐字节稳定 → `system + 历史 + turn` 前缀不受影响、volatile 也连续命中；
  到期才注入一次新时间，失效的只有 volatile 这一条。**不进 system、不进 turn、不进历史**。

### 🔌 插件新导出约定 `prompt_*`：动态上下文片段

- 此前插件只能 `hook_on`（返回值仅记日志，改不了发给 LLM 的消息），没法把动态内容塞进上下文。
  新增：插件导出 `prompt_<name>()`，每轮 `Run` 构建 volatile 层时经 `Manager.PromptContext()`
  调用一次（按名排序拼接；返回 `""` = 本轮不注入；单插件报错只记日志，不影响主流程与其它插件）。
  `internal/plugins/prompt.go`（收集/卸载/访问），接线在 `internal/agent/loop.go` 的 `buildVolatileSection` 末尾。
- 热重载/禁用/删除插件时片段同步注销（与 `tool_*` / `command_*` / `rpc_*` 同一套机制）；
  只导出 `prompt_*` 的插件也算有效插件。

### 🛡 默认禁用不再只靠 `.disabled.json`

- 老用户机上的 `~/.mizar/extensions/.disabled.json` 常被改过（`/plugins enable|disable` 会落盘），
  资产同步为保护用户改动会跳过覆盖 → 光靠它兜不住「默认禁用」（新内置插件会被当成启用）。
  现在默认禁用名单在 Go 侧也记一份（`defaultDisabledPlugins`：`memory_hmem.ts`、`time_context.ts`，
  只对目录里确实存在的文件生效），优先级 `默认禁用 < .disabled.json 的 disabled < enabled`；
  用户显式 `/plugins enable` 会落进 `enabled` 列表留痕，重启后仍启用。
- 资产里的 `.disabled.json` 同步补上 `time_context.ts`（新装双保险）。

### 🧰 工具注入默认 index + `tool_search` 改 BM25 + `mizar -tool` 单工具 CLI

- 系统提示与 tools 清单默认只含核心工具，其余工具只列「名称 + 一句话描述」的索引段（静态缓存友好）；
  索引段隐藏使用次数为 0 的工具（`tool_index.go` 的 `unusedToolSet`），按需用 `tool_search` 加载，
  加载后本会话常驻，声明数组 append-only（不重排、不打断前缀缓存）。
- `tool_search` 的检索换成 BM25（`tool_bm25.go`，支持 CJK 分词）——工具成百上千时按关键词命中更准。
- 新增 `mizar -tool <名> -tool-args '...'`（`cmd/mizar/toolcmd.go`）：命令行单次调用任意内置工具，
  stdout 只有工具结果本身，可进管道；`-tool list` 列出可这样调的工具，适合批量检索/批量统计把
  N 轮模型往返折叠成一轮。
- 新增 `ArgsSchema` 宽容解析（简化写法 `{name: string}` 也能认），修掉 `tool_search` 加载工具时
  schema 退化成 `{args: string}` 壳的问题——index 模式依赖它才能把真实 schema 还给模型。

### 🧩 全局运行模式 `run_mode`（`-mode`）

- 运行模式可全局指定（TUI / DSL / WebUI / gateway 各入口统一），Windows 默认走 WebUI 一次性免登。
- 顺带修复 gateway 在家目录误沉淀 `project` 技能的问题（项目归属推断错了就不写）。

### 💬 网关 / UI 交互修复

- `!` 本地命令的大输出不再原样入账撑爆上下文：超过上限裁剪并落盘，只回摘要 + 文件路径；
  输出上限 100 行 → 50 行。
- `ask_user_question` 渲染改为【问题N】+ 选项字母 `A.` / `B.`（题号与选项号不再歧义），
  作答兼容字母与旧的数字写法。
- 运行中状态栏的轮播提示语移到行尾，不挤占正文。

### 🧪 测试

- `internal/plugins/prompt_test.go`：`prompt_*` 收集/空串不注入/禁用后注销/只导出 prompt_* 可加载；
  `time_context.ts` 真实资产跑通「首次注入 → 间隔内空串 → 拨时间到 61 分钟前再注入 → `/time_context 15` 改间隔」；
  默认禁用 + 显式启用后重启仍启用。
- `internal/agent/plugin_prompt_test.go`：动态内容落在 volatile（不是 system/turn），
  且「去掉 volatile 后两轮逐条一致」——前缀缓存不变式。
- `go build ./...`；`go test ./internal/plugins/ ./internal/assets/ ./internal/engine/ ./internal/agent/` 通过。

## [v0.8.28] — 2026-12-17 profiles 多实例、任务书全链路（脚本模式/启用禁用/兜底）、网关命令与渲染对齐 CLI

这一版把「Mizar 能不能顶替 Hermes 干活」这件事做实了：**多 profile 隔离**（一个 profile 一套
配置/技能/凭据/会话）、**任务书体系补齐**（不依赖 AI 的脚本模式 + 启用禁用开关 + AI 挂了改跑兜底脚本 +
跑完推飞书）、**网关与 CLI 的体验对齐**（斜杠命令桥接注册表、飞书 Markdown 渲染、段落级流式、正在处理表情）。

### 🆕 多 profile 多实例（对齐 Hermes profiles）

`~/.mizar/profiles/<name>/` 是**与 `~/.mizar` 同构的一整套**（config.json / gateway.json /
skills / extensions / memory / sessions / taskbooks / logs / AGENTS.md / SOUL.md），
用 `-profile <name>` 或环境变量 `MIZAR_PROFILE` 选择（名字只允许 `[A-Za-z0-9._-]`，挡住路径穿越）。
同一个二进制因此能按 profile 跑成多个互不干扰的实例（各自模型、各自飞书机器人、各自技能与记忆）。

- 新增 `internal/profile`（只依赖标准库的纯路径包，避免 config↔diag↔mcp 循环依赖）。
- 全链路跟随 profile：`config.ConfigDir`、diag 日志、MCP OAuth token、WebUI 数据与工作区、
  `gateway.Path()`、技能/插件/agents 目录、memory、AGENTS.md/SOUL.md，
  以及默认 `-sessions`（字面量 `~/.mizar/sessions` 会重定向到 profile 目录，否则多实例上下文会串）。
- 任务书注册到 crontab 时自动带上 `MIZAR_PROFILE=<name>`（否则 cron 拉起的 mizar 会用默认
  `~/.mizar` 的模型与凭据）。

### 🆕 任务书：脚本模式 / 启用禁用 / AI 兜底

任务书不再「都必须依赖 AI」——三种执行方式：

| 方式 | 写法 | 依赖 AI |
|---|---|---|
| 脚本模式 | `script: xxx.sh`（不写正文） | ❌ 完全不碰 LLM |
| Agent 模式 | 只写正文 | ✅ |
| Agent + 兜底 | 正文 + `fallback_script: fb.sh` | ✅ 主路，挂了改跑脚本 |

- **`script:` 脚本模式**（对齐 Hermes cron 的 `no_agent`）：退出码 0 + stdout 非空 → stdout 原样推送；
  空 stdout → 静默（巡检类靠这个语义）；非 0 → 推退出码 + stderr + stdout。
  解释器按后缀定（`.sh`→bash、`.py`→python3），裸文件名先找 `<配置根>/scripts/`。
- **`fallback_script:`**：Agent 环节失败（LLM 挂了/限流/余额/端点不通）时立刻改跑该脚本，
  推送「⚠️ AI 环节失败 + 原因 + 脚本 stdout」；空 stdout 也会推一句「兜底脚本静默」，
  因为用户需要知道这轮没走 AI。
- **启用/禁用开关**：`mizar -taskbook-enable/-taskbook-disable <名>`、`/tasks enable|disable <名>`。
  以前 `enabled: false` 只是「注册时的一道闸」——改了 md 已注册的 cron 照样跑；现在一步做完
  「改 frontmatter + 同步系统调度器」。`-tasks` 也改成显式两列（启用/禁用 + 已注册/未注册）。
- **跑完推飞书**：frontmatter `notify: <chat_id>`（或 `home`= `feishu.home_channel`）、
  `notify_config:` 换另一份 gateway.json（多机器人）。不依赖常驻 `-gateway` 进程
  （任务书是 cron 拉起的短命进程，直接调飞书开放平台发）。
  配套：内置工具 `im_send`（任务中途主动发）、`mizar -gw-chats`（列 chat_id）、
  `mizar -gw-send "正文" -gw-to oc_xxx`（试发）。

### 🆕 插件版本号 `@version`

插件源码前 40 行写 `// @version x.y.z`，`/plugins` 与 `/plugins info <名>` 就显示它
（没写显示 `-`，不编造）。`internal/plugins/version.go`；7 个内置插件都补了 `@version 1.0.0`。

### 🔧 网关（飞书）

- **斜杠命令与 CLI 对齐**：网关只保留 IM 专属命令（`/status` `/stop` `/new` `/id` `/help`，
  新增 `/queue` `/compact`），其余同名命令**原样转交 `template.Commands`**（与 TUI/CLI 同一个
  注册表）→ 异步执行 + Ack 提示 + 超时兜底 + 输出回发聊天。`/plan` `/grill` 这类
  「进入模式即开跑」的命令接了 `TakeKickoff`。真正拦下的只有 `/quit` `/session` `/fork`
  `/handoff` `/export` `/color` `/mouse` `/shell` `/zig`（破坏网关不变量或纯终端概念），
  回一句替代说明；未注册的 `/xxx` 仍当普通消息交给 Agent（保住 `/data/xxx 看一下` 这类输入）。
- **Markdown 渲染**：含 md 语法的消息走 `msg_type=post` + `zh_cn` 的 `md` 元素；围栏代码块
  各自成 row（否则飞书 md 渲染器吞后文）；post 被服务端拒时自动降级 text。
- **段落级流式**：LLM 增量经 `StreamTextExtractor` 剥控制 JSON 后，每 1.2s 或 400 字
  **原地编辑同一条消息**（`PUT /im/v1/messages/:id`）；首条攒够 60 字才发；中间态带 `▍` 游标、
  未闭合围栏自动补；每条消息编辑预算 8 次（飞书硬上限约 20），用尽即停刷、终稿一次补齐；
  步骤切换自动分段开新气泡。
- **「正在处理」表情**：飞书机器人没有 typing indicator，给用户那条消息挂 `Typing` 表情，
  跑完删掉、失败换 `CrossMark`（缺 `im:message.reactions` 权限时只记日志）。
- **扫码建应用两处修复**：`request_user_info` 不能传多值（飞书报 20103，只能传单个 `open_id`）；
  poll 阶段飞书业务错误也用 HTTP 400（如 `authorization_pending` 20094），原先把 400 一律
  当传输层失败 → 正常轮询被当失败。

### 🔧 LLM 流式：respond 走 tool_calls 时不流式

模型用原生 tool_calls 调 `respond` 作答时，SSE 的 `delta.content` 全程为空
（日志特征 `content=0 toolCalls=1`），正文全在 `tool_calls[].function.arguments` 里，
而 `OnLLMStream` 只转发 Content → UI/网关收不到任何增量，整段回答只能在本轮结束时一次性弹出。
新增 `internal/llm/respond_stream.go`：把 respond 的 arguments 增量重组成协议回复增量
`{"action":"reply","text":"…"}` 喂给既有 `StreamTextExtractor` 通路，
chat 与 responses 两条流式路径都接上，TUI/WebUI/Server/IM 网关消费代码零改动。

### 🔧 技能目录递归加载

`internal/skills` 从「只扫两层」改成**递归（上限 4 层）**：支持多级分类
（`mlops/cloud/modal/SKILL.md` → Category = `mlops/cloud`）；跳过 `.archive`/`.curator_backups`/
`node_modules`/`.git` 等（对齐 Hermes 的 `EXCLUDED_SKILL_DIRS`）、跳过技能包内部的
`references`/`templates`/`assets`/`scripts`、跟随指向目录的符号链接。
用 Hermes dev profile 的技能目录实测：加载 144 个技能 / 17 个分类，0 失败。

### 🐛 修复

### 🐛 修复

- **WebUI 切换会话时「消息显示错会话」**：`selectConv` 拉历史是异步的，
  `await` 回来后没有校验 `curConv` 是否还是本次点击的那个会话，于是
  「连点两个会话 / 在会话返回期间切走」会让**先发起的那批历史盖到后点的会话窗口上**
  （历史接口返回慢的那个赢），观感就是消息串到了别的会话。现在 `await` 后先比对
  `curConv !== id` 就直接丢弃这批结果（与 `loadOlderHistory` 的既有写法一致）。
- **Windows 上一个按键出现两个字符**：部分终端 / ConPTY 组合会把一次按键投递两遍
  （win32-input-mode 的重复计数、或同一按键既以 win32 序列又以普通字符到达）。
  新增 `dupKeyGuard`（`cmd/mizar/key_dedup.go`）：**3ms 内同键同字符**判为重复投递并丢弃，
  人手连按（≥50ms）不受影响；带 Ctrl/Alt/Meta 的快捷键不参与去重。
  默认只在 Windows 开启，`MIZAR_KEY_DEDUP=1/0` 可强制开关。
- **Linux TUI 用输入法在文本中间插入中文时，只有第一个字在原位、其余字跑到末尾**：
  tview 的 `TextArea.findCursor` 找不到光标位置时会走「文本末尾」分支
  （`cursor.pos = [3]int{1,0,-1}`），把光标复位成文本末尾，之后的字符自然全接在末尾。
  对策不改 tview：可打印字符入框前记下输入框文本（`caretSnapshot`），**下一次按键前**
  用前后文本 + 本次字符推算出唯一插入点，再用 `Select`（tview 的字节偏移定位）把光标
  拨回插入点之后；推算有歧义（文本里有重复字串）时放手不管，绝不猜错位置。
  输入框未绘制过（`lastWidth == 0`）时不动 `Select`，避免行缓存未就绪卡住事件循环。
- **`-serve` 启动时一律打印登录密码（全平台）**：此前只有「首次启动随机生成」那一轮
  才把密码打出来，配置里已有 `web.password` 时只提示「已配置（见 config.json）」，
  用户还得去翻文件。现在两条启动横幅（日志 + 控制台）都直接给出密码，
  并注明来源是「首次启动随机生成」还是「config.json 的 web.password」。

测试：`cmd/mizar/key_dedup_test.go`（去重窗口/修饰键放行/开关、插入点推算含歧义用例、
「tview 把光标复位到末尾」后纠偏能救回原位、正常路径纠偏为无害空操作）。

### 🧪 测试

新增：`internal/profile/profile_test.go`、`internal/systask`（script 模式输出语义、裸名解析、
cron 行带 profile、启用禁用改 frontmatter、fallback_script 解析）、
`internal/plugins/version_test.go`、`internal/gateway/commands_bridge_test.go`、
`internal/gateway/feishu_markdown_test.go`、`internal/gateway/stream_test.go`、
`internal/gateway/send_test.go`、`internal/server/webui_steps_scroll_test.go`、
`internal/llm/respond_stream_test.go`、`internal/skills`（多级分类/附属目录/排除目录/软链）。

## [v0.8.27] — 2026-12-16 IM 网关接飞书、WebUI 长会话 400 根治、摘要请求前缀对齐、内置技能 mizar-config

四块相对独立的内容：**把 Mizar 接进飞书**（IM 网关）、**WebUI 长会话「发消息没反应」的根治**、
**压缩/摘要请求的缓存命中率从 0 到 99%**、**让 agent 不看源码也能配 Mizar 自己**（内置技能 `mizar-config`）。

### IM 网关：把 Mizar 接进飞书，在聊天里驱动 Agent

新增 `internal/gateway`（+ `mizar -gateway / -gw-scan / -gw-probe`），参照 Hermes 的
messaging gateway（`gateway/platforms/*` + 会话路由）按零依赖约束精简实现。

- **飞书长连接（WSS），不用 webhook**：内网/离线单文件部署拿不到公网回调地址。
  帧协议（proto2 `pbbp2.Frame`）手写编解码（`feishu_frame.go`，不为此引入
  `google.golang.org/protobuf`），并用官方 SDK 生成的字节做黄金样本测试——字节不对
  官方服务端不认。
- **三条不 ACK 就会重复回答的硬约束**：3 秒内 ACK 且 ACK 是「入站帧原样回传 + 换 payload」；
  因此出站全部走**异步、按会话串行**的发送队列，入站链路不做阻塞 IO；
  事件按 `message_id` 做 LRU 幂等（飞书是至少一次投递，重推会让 Agent 把任务再跑一遍）。
- **会话路由**：私聊一人一条、群聊默认「群+人」各一条；一个会话一个 worker（同会话严格
  串行，不同会话并发，全局上限 `max_concurrent`）。会话历史写进与 CLI **同一套** jsonl，
  在飞书里聊的会话回服务器 `mizar -session <id>` 可原样续接（`/id` 打印 id）。
- **忙时不丢消息**：正在跑任务时发的消息先尝试 steer（实时纠正，当前这步做完即生效），
  纠正槽位被占才排队并回执。`/stop` `/new` `/status` `/id` `/help` 绕过排队守卫——
  否则任务跑着时 `/stop` 掉进队列、跑完才生效，等于没用（同 Hermes 的「两道守卫」教训）。
- **准入默认收紧**：白名单为空且未开 `allow_all` 时只回一句「未授权」（第一次才回，不刷屏）；
  群聊默认必须 @ 机器人。`allow_all` + 出厂 `permission_mode=auto` 是高危组合，启动时打印警告。
- **扫码建应用**（`-gw-scan`）：走官方 SDK 同一套设备码 HTTP 协议，终端渲染二维码，
  扫完自动把 app_id/secret 写进 `~/.mizar/gateway.json`（0600）并把自己填进白名单。
  建完直接**自检**（`Preflight`：凭据/tenant_token、机器人身份、能否申请到长连接地址），
  三项全绿就明确告诉用户「不用去开发者后台了，直接 `mizar -gateway`」——
  `archetype=PersonalAgent` 模板创建的应用，飞书后端已代配好 bot 能力、IM scope、
  事件订阅（`im.message.receive_v1`）与长连接方式，创建后即用、无需发版。
  只有凭据或长连接确实不通时（手动建的老应用才会这样）才给出对应的修复步骤 +
  一键授权链接；`WSHint` 把 514/403、连接数超限、凭据无效三类错误翻成可执行的下一步。
- **`ask_user_question` 打通到聊天**：模型提问渲染成文字选项，回序号或自由文本都行
  （answers 用 `value` 字段——权限门禁与 ask_user_question 都按 value 取值，写错会被判成没答）。

测试：`internal/gateway` 新增 40+ 用例（协议编解码黄金样本、分片重组乱序、入站解析、
路由/去重/准入/排队/并发/命令/历史落盘/提问通路），`go test -race` 通过。
文档：`docs/im-gateway.md`，README 新增 6.5 节。

### 内置技能 `mizar-config`：让 agent 不看源码也能配 Mizar 自己

问题：agent 运行时看不到源码。用户问「怎么配 mizar / 飞书网关要哪些字段 / 从别的 agent
的配置里读 app_id 怎么填」时，它只能猜字段名——而**写错的键会被 JSON 静默忽略**
（解析宽容），改完不生效还查不出原因。

做法：新增内置技能 `internal/assets/skills/mizar-config/SKILL.md`（随 `go:embed all:skills`
打进二进制、首次运行释放到 `~/.mizar/skills/`），把「配置真相」写成可照抄的手册：

- `~/.mizar/` 全部配置文件地图（config.json / gateway.json / mcp.json / AGENTS.md /
  SOUL.md / skills / extensions / prompts / taskbooks / sessions / logs / mcp_oauth …）
- `config.json` 字段表：LLM 连接（base_url/api_key/model/context_window/max_output/
  api_mode/thinking_level/thinking_style/providers）、运行行为（max_steps/retry_*/
  permission_mode/security_redact/diag_log/shell/mouse/image_read）、注入与记忆
  （skill_inject_mode/tool_inject_mode/memory_enabled/skill_evolution/skill_stats_*）、
  Web UI、hooks（pre_tool_use 的 deny/rewrite 协议）
- `gateway.json` 字段表 + `FEISHU_*` 环境变量（env > 文件），含**从 Hermes `.env`
  迁移的字段映射表**（`FEISHU_APP_ID`→`feishu.app_id` 等）与「别和别的框架共用
  同一个 app_id（飞书只把消息投给随机一个连接）」的告警
- `mcp.json` 字段表、命令行开关表、斜杠命令表、任务书格式、排障表（改了没生效的 6 种原因）
- 配方：jq 改配置、从别的 agent 迁移、改完要重启（`/config` 例外）

配套：系统提示新增 `selfConfigGuide()`（`cmd/mizar/main.go`，约 8 行）只做指路——
「配置都在 ~/.mizar/、字段名照抄别自创、字段表看技能 mizar-config」。正文按相关性注入，
不常驻上下文。

防漂移：`internal/assets/skill_config_drift_test.go` 把技能里点名的字段逐条对照
`config.Config` / `gateway.Config` / `FeishuConfig` / `AccessConfig` / `SessionConfig` /
`engine.MCPServerConf` / `WebConfig` 的 json tag；技能里的 gateway.json 示例用
`json.Decoder.DisallowUnknownFields()` 解析（写错字段名直接红）；配方里的 jq 字段名
也对照 config.Config。**项目规则：功能有较大变动必须同步更新这个技能**，
测试红了是提醒更新技能，不要改测试迁就。

### 摘要请求前缀对齐主请求（压缩从「0 命中」变 99%）

现象：`/compact` 一次 54 万 token 的摘要请求 `prompt_cache_hit_tokens=0`，单次 0.548 元，
而同会话的普通请求命中率 99%、只花 0.017 元 —— 差 32 倍。

根因：摘要请求与主请求的前缀不是同一份。实测（deepseek-flash + 璇玑，同一份 200 轮历史，
先用主请求把缓存捂热，再发不同形态的摘要请求）：

| 摘要请求形态 | 命中率 |
|---|---|
| 历史 + 指令（无 system、无 tools、无 effort） | **0%** |
| 补 system，仍缺 tools | 1% |
| 补 system + tools，仍缺 effort | 3% |
| **system + tools + effort 全对齐** | **99%** |

- **tools（主因）**：`ChatWithToolsStream` 每轮带 `ActiveTools()`，`SummarizeMessages`
  自己拼 `chatReq{Model,Messages,MaxTokens}`，`Tools` 为空。tools schema 排在 prompt
  最前面，缺它从第一字节就分叉，后面几万 token 全废。
- **system**：`CompactSegment` 的段从 `histStart=1` 起（system 之外），摘要输入里没有
  system → 同样从第 0 条分叉。
- **reasoning_effort**：请求级参数，缺它命中率掉到 3%（实测）。

修法（对齐 DS Harness `summarizeWithLlm` / `buildSummarizationInput`，它连 `tools`
和 `sessionId` 都原样带）：

- `SummarizeMessages(msgs, maxTokens, tools)` 新增 tools 参数，`cmd/mizar` 传
  `a.ActiveTools()`（与主循环同一份清单）；同时 `setThinking(&req)` 对齐思考档位。
- 压缩指令末尾加 `- Output only the summary text: do not call any tool.`
  （带了 tools 段就必须明确禁止模型真调工具，同 DSH 的 COMPACTION_INSTRUCTION）。
- `Compactor.CompactSegment` 用 `withSystemHead` 给摘要输入补会话 system 头
  （段内已有则不重复）。
- 摘要 `finish_reason=length` 现在 **fail closed**（`ErrSummaryTruncated`），
  不再把半截摘要当成功写进会话（同 DSH 的 `finishError('max-tokens')`）。

顺带：摘要输出预算 `DefaultSummaryTokens` 1500 → 8000。摘要请求现在与主请求对齐
思考档位，reasoning 与正文共用 `max_tokens` —— 实测 900 轮难例下 `mt=1500` 有 2/4 次
撞 `length`（其中一次正文 0 字符）。抬高上限不额外花钱（计费只看真实输出）。
`EffectiveSummaryTokens` 也改为不越过模型自己的 output limit。

端到端验证：本地假上游记录请求体，`mizar -task` 走 CLI 触发压缩 → 摘要请求与主请求
`tools` 完全相同（74 项）、`reasoning_effort` 同为 high、`messages[0]` 都是同一条 system，
**最长公共前缀 149 条**（主请求共 245 条，分叉点正是末尾那条压缩指令）。

### WebUI 长会话「发消息没反应」的根治（400 的两处成因）

现象：WebUI 里一个用久了的长会话，发新消息直接没响应；璇玑 `request_log` 里每发一次就多一条
400（`prompt is too long: 100001 tokens > 100000 maximum`）。

复现（WebUI 渠道 + deepseek-flash，把上游换成本地假上游按真实 token 数拒绝）：请求超限 →
Agent 自己压缩/裁剪 → 但**裁剪成果只活在本次 Run 的局部 msgs 里**，webStore 的历史一个字都
没变 → 下一条消息又按原样历史重建请求 → 再 400，怎么重发都失败。璇玑日志里同一 conv_id
连着十几条 400 就是这个形态。

两处成因与修法：

1. **裁剪不回写（主因）**：新增 `Agent.HistoryTrimmed()`，`handleWebRun` 据此把 `a.Initial`
   落回 webStore（`persistTrimmedHistory`，与 `conversationInitial` 互逆：assistant tool_call
   + user tool_result 合并回 `Kind=tool`）。overflow 分支改为**优先只裁「本轮之前的会话历史」
   并写回 Initial**（`CompactSegment` 成功 → 摘要回写；摘要自己也超限则退化为丢掉历史前半段），
   不再一上来就整段裁——整段裁会把本轮 turn 揉进摘要，Initial 就再也回写不回去。
2. **上游「模板文案假超限」被当真超限**：17 条 400 的 N 恒等于 M+1（100001/100000），是
   codebuddy 模板里的字面量——同一请求 25 秒后原样重试就 200，回来的 `prompt_tokens` 是
   259429。此前 mizar 立刻压缩（白丢上下文 + 多烧一次摘要请求），更糟的是
   `parseContextLimit` 把假的 100000 当真实上限去裁后续所有摘要输入。现在：溢出先**原样重试
   一次**（真超限只白花一次请求，假报就此恢复）；`isSpuriousOverflow` 识别 N==M+1；
   `parseContextLimit` 遇到它返回 0（不当上限用）。
   补充：这 17 条假 400 经核对**全部落在摘要请求上**（request_summary 里带 `max_tokens=1500`
   + summarizer 指令 + `messages_omitted≈3045`），所以 `isSpuriousOverflow` 只用来挡「把假上限
   当真的」，不能跳过裁剪——摘要请求自己超限后仍要走 `SummarizeSafe` 的逐级裁剪阶梯。

测试：`internal/server/webui_overflow_test.go`（WebUI 渠道复现，断言首轮自愈成功、次轮不再撞
400、存储历史确实变短）、`internal/agent/overflow_stub_test.go`（假 400 只重试不压缩；真超限
裁历史并置 `HistoryTrimmed`；N==M+1 判定）。

## [v0.8.26] — 2026-12-15 上游通信支持 OpenAI Responses API（`api_mode`）；`-serve` 首次启动打印随机登录密码

- **新增 `api_mode` 配置**（`chat`（默认，不可删）| `responses`）：三种设置方式——命令行
  `-api-mode responses`、`~/.mizar/config.json` 的 `"api_mode"` 字段、交互中
  `/config api_mode responses`。默认仍走 Chat Completions（`/chat/completions`），行为零变化。
- **`internal/llm/responses.go`**：`chatReq` ↔ Responses API 的请求/响应/SSE 事件双向转换——
  `instructions` / input items / `function_call`(`_output`) / tools 扁平声明 /
  `reasoning.effort` / usage；覆盖 `ChatWithTools`、`ChatStream` / `ChatWithToolsStream`、
  `Chat`、`AIChat`、`Summarize` **全部调用路径**（含流式）。
- **`-serve` 首次启动的随机登录密码直接打印**在启动横幅与日志（`登录密码: xxxxxxxx`），
  无需再去 `config.json` 里翻 `web.password`。
- 实测：provider `10.1.11.194`（`qwen4:35b`）以 `api_mode=responses` 全链路（工具调用 +
  流式 + 摘要）验证通过。
- 测试：`internal/llm/responses_test.go` 356 行，锁定请求映射与 SSE 事件解析。

## [v0.8.25] — 2026-12-15 缓存命中率：模式段挪出 system、工具声明 append-only、system 段准入

三处会让整条 prompt 前缀缓存作废的行为：

- **计划/拷问模式段从 system 挪到 volatile**（`loop.go`）：`/plan`、`/grill` 开关会重建
  `SystemPrompt()` → `messages[0]` 变了 → system + 全部历史 + turn 的前缀一起作废。现在模式段
  拼进 volatile（turn 之后的 user 消息），开关只改这一条；`promptModeVer` / `modeVersion()` 删除。
- **index 模式工具声明改为 append-only**（`tool_index.go`）：`ActiveTools()` 原按名字排序输出
  core+已加载工具，`tool_search` 新加载一个工具会插进数组中间 → `req.Tools` 顺序重排 →
  tools 段字节变（它在请求最前）→ 前缀缓存整段失效。现在 core 固定在前、已加载按加载顺序
  追加在尾部（`toolIndexState.order`）。
- **system 段级「准入」**（`system_admission.go`，对齐 dsh 的 system-prompt admission）：
  首次组装的 system 在会话内冻结（`messages[0]` 不再重写）；之后 `/reload` 让某段（SOUL /
  用户指令 / AGENTS.md…）变化时，只把变化的那几段作为「系统提示更新」追加到 volatile 后缀。

另外：`CacheMissDetector` 的「命中率下跌」提示现在会附上**可能原因**（上下文压缩 / 工具或技能
变更 / tool_search 加载新工具），来源于新增的 `Agent.NotePerturbation`。

测试：新增 `TestModeToggleKeepsSystemPrefix`、`TestIndexToolsAppendOnly`、
`TestSystemPromptAdmissionFrozenPrefix` 等；`TestAgentPromptContainsBothModes` 改为断言
模式段在 volatile、不在 system。

## [未发布] — 2026-12-17 后台复盘：项目技能名规范化（补 project- 前缀 / 补 frontmatter / 对话推断项目）

**问题**（网关从家目录启动时）：webui 里提示「已沉淀 技能 pinyincraft」——没有 `project-`
前缀，正文也没有 frontmatter。

- **根因**：网关从 `/root` 启动且 `gateway.json` 没配 `workdir`，`WorkDir` 就是家目录，
  `projectSkillName()` 因 `isHomeLikeDir()` 返回空串 → 复盘提示词里**没有**「本项目技能名」，
  模型自己起名 `pinyincraft`；写盘时也不校验名字、不补 frontmatter。
- **后果**：① 不是项目技能 → 不参与 `CurrentProject` 隔离，任何会话都可能被召回；
  ② 缺 frontmatter → `parseSkill` 退化用首个 `#` 标题当名字（`/skills` 里显示
  "PinyinCraft project notes"）、triggers 丢失，项目名召回失效。

**修复**（`internal/agent/background_review.go`）：

- `reviewProject()`：`WorkDir` 可用就用它；是家目录/为空时，**从本轮对话文本推断**项目——
  扫绝对路径、逐级向上找最近的「项目根」（`.git` / `go.mod` / `package.json` / `pyproject.toml` /
  `Cargo.toml` / `pom.xml`），按出现次数取最多的那个（`projectFromConversation`）。
- `normalizeSkillName()`：技能名一律 slug 化（顺带堵住 `../evil` 路径穿越）；本轮归属某项目
  且模型给的名字正是项目 slug（或以其打头，如 "PinyinCraft project notes"）→ 自动补
  `project-` 前缀。非 ASCII 名 slug 成 `unnamed` 的拒写。
- `ensureSkillFrontmatter()`：缺 frontmatter 时自动补 `name` / `description` / `triggers`；
  已有 frontmatter 但缺 `name` 时补一行，其余原样不动。
- `writeSkill()` 返回**实际落盘名**，UI 提示据此显示（不再复述模型嘴上说的名字）。
- 复盘 system prompt 补两条硬规则：项目技能名照抄（不许省前缀）、正文必须带 frontmatter。
- 触发词的父目录名加过滤：纯数字（`t.TempDir()` 的 `/001`）或短于 3 字符的不当触发词。

顺带把 dev profile 里已写歪的那条 `pinyincraft` 改名成 `project-pinyincraft` 并补上
frontmatter（`name`/`description`/`triggers: [pinyincraft, 拼音, …]`）。

测试：`internal/agent/background_review_skillname_test.go`（名字归一化、frontmatter 补齐、
路径穿越、从对话推断项目、全链路落盘名与提示一致）。

## [未发布] — 2026-12-17 网关 `/restart`：远程重启让原地更新的二进制生效（探测 supervisor/systemd/裸进程）

常驻网关换二进制后不重启还是旧代码；以前只能 SSH 上去敲 `supervisorctl`。现在 IM 里一条
`/restart` 就行。

- **不固定实现方式，第一次执行时探测**（`internal/gateway/restart.go`）：
  `SUPERVISOR_ENABLED=1` / `SUPERVISOR_PROCESS_NAME` → `supervisorctl restart <name>`；
  `INVOCATION_ID` 或 `/proc/self/cgroup` 里带 `.service` → `systemctl restart <unit>`；
  都没有（裸进程）→ `syscall.Exec` 原地换映像（磁盘上的新二进制立即生效）。
- **探测结论写成技能**：`~/.mizar/skills/gateway-restart/SKILL.md`（启动方式 + 重启命令 +
  「替换二进制必须 mv 不能 cp 覆盖」的坑），换模型/换会话都读得到，下次照做。
- **回复走同步投递**（`g.deliver` 而不是 `sendText` 的异步队列）——进程一重启，队列里没发出去的
  消息就没了；同时 `g.restartFn` 可注入（测试不真重启自己）。
- **忙时拒绝**：本会话或其它会话在跑任务时 `/restart` 只回一句提示；`/restart force` 强制。
- 测试 `internal/gateway/restart_test.go`（三种启动方式探测、cgroup unit 解析、技能正文、
  写技能+调重启、忙时拒绝、`/help` 收录）。

## [未发布] — 2026-12-17 上下文窗口按模型取值（`model_context_windows`）

全局只有一个 `context_window` 时，各模型上限差一个数量级（32K / 128K / 1M）的现实没法表达：
配小了白扔上下文，配大了（小模型场景）会持续撞 400。现在窗口可以按模型配，未设置的模型仍回退全局值。

- **配置**：`config.json` 新增 `model_context_windows: {"模型名": token}`，全局 `context_window` 保留为兜底。
  生效优先级 **模型专属 → `providers[].context_window` → 全局 `context_window` → 默认 128000**
  （`Config.EffectiveContextWindow / ContextWindowFor / ModelContextWindowOf / ActiveProviderWindow`）。
  匹配大小写不敏感；值 ≤0 视为未设置，继续回退。
- **`/config model_context_windows`**：`gpt-4o=128000,qwen3-235b-a22b=262144` 设值（格式与显示一致，
  可复制回来改）、`gpt-4o=default` 删一项、`all` 清空；非法项跳过并提示，不整条拒绝。
  `/config context_window` 现在显示「实际生效值 + 来源」（模型专属 / 供应商覆盖 / 全局 / 默认）。
- **切模型自动重算**：`/model`、`/provider use`、`/reload`、WebUI 设置与 WebUI 切 provider
  都会按新模型重算窗口并 `Compactor.TuneForWindow`（`cmd/mizar/ctxwindow.go: applyEffectiveWindow`
  收敛成一处），从 1M 的模型切到 32K 的模型不会再沿用旧窗口撞 400。
- **不再把生效窗口写回全局字段**：`/model`、`/apikey`、`/save`、provider 切换与 WebUI 保存
  原先都会 `cfg.ContextWindow = *ctxWindow`，在「按模型取值」后这等于把模型专属值悄悄变成
  全局默认值（换模型就串），这些赋值已删除。
- **向导**：`/context <数字|auto>` 除了写全局值，同时给当前模型记一条专属值。
- **测试**：`internal/config/config_test.go`（ContextWindowFor / EffectiveContextWindow / 持久化）、
  `cmd/mizar/ctxwindow_test.go`（生效窗口同步压缩器、`/config model_context_windows` 解析、来源说明）。

## [未发布] — 2026-12-14 `/queue` 排队发送：TUI 里区分「插嘴」与「等这轮跑完再说」

TUI 任务运行中发消息一直是「插嘴」——消息 steer 进当前循环，在下一次 LLM 调用前注入，
会打断正在进行的工具链。但很多时候用户只想让 agent **先把手上这轮干完**再处理新要求，
苦于没有「排队」入口。现在两条通道并存：

- **`/queue <消息>`**（TUI 就地拦截，队列是 TUI 内部状态）：
  - 任务运行中 / 取消中 → 进 `m.queue`，本轮结束后**按输入顺序（FIFO）**自动发送为新任务，
    聊天区提示「⏳ 已排队（共 N 条）」；
  - 空闲 → 直接作为新一轮任务开始（没在跑时排队没有意义）；
  - `/queue` 无参数 → 打印用法或当前队列内容（`Alt+↑` 取回最后一条，`/stop` 清空）。
- **默认行为不变**：执行中直接发消息仍是插嘴，两条通道互不覆盖。
- **入队前先解析 `@file:`/`@cmd:`/`@tool:`/路径引用**（排队消息由 `setLoadingAsync` 直接
  `startTask`，不再过 `submitInput`，原文入队会跳过解析）——抽出 `resolveAtRefs` 共用。
- **队列改 FIFO**：原 `setLoadingAsync` 从队尾取（LIFO），`/queue` 连排多条会倒序执行；
  现在队首出队（`popQueue`），`Alt+↑` 取回仍从队尾取（撤回刚输入那条），两者不冲突。
- **`/queue` 注册进命令表**（`main.go`）：`/help` 可见、Tab 补全给用法描述；经典 REPL /
  WebUI 无插嘴通道，命令执行完用 `RequestKickoff` 把消息当普通输入发出去，语义一致。
- 排队条标题改为「排队 (N条) 本轮结束后自动发送 Alt+↑ 取回」，banner 增加一行发送时机说明。

## [未发布] — 内部命令全面 Tab 补全

以前 Tab 只补命令名，参数位置（`/config cont`、`/skills disable <名>`）按 Tab 毫无反应，
设置项一多就只能靠手打或 `/config` 现查。现在把补全做成「命令自己声明候选」的通用机制：

- **`agent.Command.ArgComplete`**：命令可声明「此参数位置有哪些候选」；入口只负责
  取候选、滤前缀、补公共前缀、列候选——与文件路径补全同一套手感。
- **已覆盖**：`/config`（键名 → 枚举值/on-off/default）、`/think`、`/color`、
  `/permission`、`/mouse`、`/learn`、`/goal`、`/trust`、`/provider`、`/plugins`
  （含 `enable_plugin`/`disable_plugin` 别名）、`/skills`、`/mcp`（子命令 + server 名）、
  `/memory`（类别）、`/session`（会话 ID）、`/shell`（可用 shell）、`/template`、
  `/tasks`、`/zig`。
- **无候选也有反应**：纯自由文本命令（`/chat`、`/search`、`/handoff`…）Tab 直接显示该
  命令的用法描述，不再静默。
- **非命令输入不插手**：`/data/codes/xxx 看看` 这类路径消息（带路径分隔符）仍按普通消息
  处理，不会被当成命令补全。
- **`/model` 用缓存补全**：执行 `/model`（列表/选择器）时顺手把模型清单存进进程级缓存
  （`modelListCache`），之后的 Tab 补全都读这份缓存——不在补全时发网络请求；下次执行
  `/model` 才刷新。拉取失败/空清单不覆盖旧缓存（临时 502 不该把可用候选清空），
  未执行过 `/model` 时回退显示用法。
- TUI（`tui.go`）与经典 REPL（liner 的 `SetWordCompleter`）共用同一份补全逻辑，
  实时提示条也会随输入显示候选/用法。

## [v0.8.24] — 2026-12-11 MCP 接入从「写插件」变成「改一行配置」

此前 `~/.mizar/mcp.json` 的 HTTP server 只能写死静态 `headers`，遇到 OAuth 保护的
MCP server（如 ONES，access_token 24h 过期、无 client_credentials）就只能人工换
token 再改配置，这也是当初不得不给这类 server 单独写一个插件的原因。

- **新增 `auth: "oauth"`**：Mizar 自己走完标准流程——401 线索 → RFC 9728 资源元数据
  （**按规范有序 fallback**：先 `{origin}/.well-known/oauth-protected-resource{path}`，
  再裸路径）→ RFC 8414 授权服务器元数据 → 动态客户端注册 (DCR) → PKCE S256 授权
  → 换 token → 落盘 `~/.mizar/mcp_oauth/<server>.json`(0600)。
- **token 自动续期**：请求前距过期 60s 内主动 refresh；服务端 401 时刷新一次并重试该
  请求；刷新失败会明确提示「执行 `/mcp auth <server>`」，不再让用户对着一句
  「mcp rpc error」瞎猜。
- **新命令**：`/mcp add <name> <url> --oauth`、`/mcp auth <name>`（浏览器授权一次）、
  `/mcp unauth <name>`（清 token）；`/mcp list` 显示 OAuth 状态与剩余有效期。
- **设计取舍**：交互式授权只由 `/mcp auth` 显式触发，**不放进 `mcp_call`**——否则一次
  工具调用要挂着等用户去浏览器点几分钟。不引入第三方 OAuth 库，`go.mod` 不变。
- **手动授权兜底**：`/mcp auth <name> --manual` 只做发现 + PKCE + 落盘 pending，
  打印授权地址；`/mcp auth <name> --code '<整段回调URL或code>'` 拿它换 token。
  起因是 ONES 的授权页是纯前端 SPA（`/mcp/oauth/authorize` 只做 302 透传，真正签发
  在 `/project/api/.../mcp_authorize`），CLI 自动模式在它上面会收到
  `?error=unsupported_response_type` 这类前端错误，等回调永远等不到。
- **修 client_id 复用的坑**：DCR 出来的 client 绑死 `redirect_uri`，
  之前只比较 token_endpoint 就复用 `client_id`，端口一变（自动模式随机端口）授权
  必然失败。现在 token 文件记录 `redirect_uri`，只有一致才复用，否则重新注册。
- **非交互入口**：新增 `mizar -mcp "<args>"`（`list/add/auth/verify/unauth/remove/reload`），
  与 REPL 的 `/mcp` 共用 `runMCPCommand`，让脚本和 agent 能自己完成接入；
  授权默认走「本地回调服务」（优先 `localhost:14550`，占用则随机端口），
  收到 code 后自动换 token 并自检 `initialize + tools/list` 报工具数。
- **内置技能 `mcp-connect`**：内嵌进二进制（`internal/assets/skills/`），
  老机器更新后自动释放到 `~/.mizar/skills/`（用户改过的保留），
  换机器开箱可用。内容涵盖判型 → 写配置 → 授权 → 自检 → 三种失败的救法。
- **agent 侧原生工具**：新增内置 `mcp_call`（调用 server 上的任意工具）与
  `mcp_tools`（列出工具名+描述），`engine.MCPRegistry` 增加 `Tools()`。
  至此「接入一个 MCP server」只需改一次 `mcp.json`，不再需要 per-server 插件；
  `ones_mcp.ts` 这类纯转发的插件已停用（改名为 `.ts.disabled`）。
- **实测**：发现 → DCR → PKCE 授权地址生成全通（该服务端 401 不返回
  `resource_metadata` 且裸路径 404，靠规范的有序 fallback 兜住）。授权本身用手动模式
  完成，之后 initialize / tools/list（68 个工具）/ refresh 全部正常。

## [v0.8.23] — 2026-12-10 缓存命中三重修复（复盘时机 + 会话亲和 + 提示分层）

一条 22 万 token 的长会话，命中率在 **99% ↔ 45%** 之间来回锯齿，单次成本差 20 倍
（0.003 元 ↔ 0.064 元）。查下来是三个独立原因叠加，本版逐个修掉。

### 一、后台复盘改到「整轮结束」才判定

- **问题**：WebUI 里新一轮刚跑几步就弹「🧠 已沉淀 技能 project-xxx」，用户质问
  「之前不是约定一轮结束才整理吗」。日志印证 `[bg-review] 已沉淀` 出现在某轮第 6 个
  工具步，而那一轮还要再跑十几步。
- **根因**：判定挂在主循环的「工具步尾部」（每执行完一次工具调用就 `Advance` 一次），
  而 `Advance` 第一件事是 `turnsSinceLastReview++` —— **轮次计数器被当成步数用**。
  一次提问几十个工具步，几步就攒满阈值。
- **修复**：判定整段搬到 `Run` 的 `defer`。无论从哪条路径退出（reply / respond / 终止型
  工具），**每轮恰好判定一次**；出错/被中止的轮次不复盘。循环内只留 `OnToolIteration()`
  计数推进。顺带修通知串台：`OnReview`/`registerUINotice` 增加 `convID`，WebUI 不再用
  进程级 `RunConv()`（多会话并发时它指向最后开跑的那个会话）。

### 二、出站请求带 `x-session-id`（网关据此做账号亲和）

- **问题**：网关侧 codebuddy 十个账号按权重轮询，同一会话的连续请求落到不同账号，
  而上游 prompt 前缀缓存**按实例隔离** → 换号即全部 miss。`request_log` 实证：掉到 45%
  的那几次 `prompt_cache_hit_tokens` 恒等于 51712 / 84480 / 0（整齐的 cache block 水位），
  说明请求被打到了另一个实例。
- **网关侧的派生路径有硬伤**：拿不到客户端会话头时回退「system 内容 + 第一条 user 内容」
  派生成 UUID：① system 会随技能沉淀/插件热加载/模式开关重建 → 派生 id 漂移；
  ② WebUI 多会话共享同一份 system，首条 user 相同时会撞出同一个 id。
- **修复**：主动带本地会话 id。`internal/agent/session_ctx.go` 提供
  `WithSessionID`/`SessionIDFromContext`/`SessionIDForOutbound`（优先级
  `SessionIDFn` → `SessionUUID` → `ConvID`）；`Run` 把它挂到 `abortCtx` 上，
  `openai.go` 的 `applySessionHeader(ctx, req)` 写 `X-Session-Id`（流式与非流式两个
  agent 循环路径都接）。**用 ctx 而不是 OpenAI 结构体字段**：WebUI 多会话共享同一个
  `*llm.OpenAI` 实例，字段会被别的会话覆盖。子代理继承 `ParentSessionID`（共享前缀，
  换号同样断崖）。插件直连 / 旁路摘要不带头，行为不变。

### 三、工具/技能清单从 system 挪到 volatile 层（user 角色）

- **问题**：`SystemPrompt()` 原来是 stable + context + **volatile** 三段拼一条，
  volatile 含工具清单、工具索引、技能索引/正文、插件与宿主函数说明。这些会随
  「插件热加载、`tool_search` 加载延迟工具、技能沉淀」变化 —— 一变就把整条 system
  连同其后**全部历史**的前缀缓存一起作废。
- **修复**：新增 `Agent.VolatilePrompt()`，`SystemPrompt()` 只留 stable + context +
  回复格式段（会话内字节级稳定）；volatile 由 `Run` 作为一条 `KindVolatile` 的
  **user** 消息追加在本轮 turn 之后。
- **为什么必须是 user 而不是第二条 system**：网关为兼容「system 只能出现一次」的严格
  上游（vLLM 等）会把所有 `role=system` 合并回首位 —— 那样挪出来等于没挪。
- **为什么放 turn 之后不是之前**：放之前会挤掉 turn 在历史里的位置，下一轮前缀在
  历史末尾就断了；放之后前缀可一直覆盖到整条 turn。
- **量化**：真实二进制抓上游请求确认，system 从约 26685 字符降到 **7524**（-72%），
  且全流**恰好一条 system 在首位**；工具清单 19161 字符落在最后一条 user 里。

### 网关侧配套（璇玑）

mizar 只负责「把会话 id 送出去」，真正把同一会话钉到同一目标的是网关侧。

- `internal/proxy/session_affinity.go` 做会话→**上游**软粘性（LRU 20000 + TTL 30min）。
  `selectCandidates` 末尾原本会对「同 tier + 同有效权重 + 同折扣」的一组上游做
  随机打乱（为避免流量倾斜刻意加的），代价正是同一会话相邻两轮落到不同上游。
  现在**在随机打乱之后**把上次用过的上游提到「它所在 tier 组的组首」——
  必须先打乱后提前，提前插到打乱前会被同组打乱重新打散（实测踩过）。
  只在同 tier 组内移动，天然保留 `subscription < free < payg` 的成本护栏
  （跨 tier 提前会变成「订阅渠道恢复后仍继续按量付费」，用真钱换缓存不划算）。
  成功即绑定；可重试失败 drop；`markCooldown` 与欠费标记额外 `dropUpstream`。
  `sessionAffinityKey` 只认客户端**显式携带**的会话头（复用 `opencodeSessionHeaders`
  那套口径），不带头返回空串 = 不启用亲和，行为与升级前完全一致。
- **部署后实测**（同一条 22.8 万 token 会话）：连续 6 次命中率 99.7%~99.9%，
  单次成本 0.005 元（此前 45% / 0.06 元）。

### 测试

- 新增 `bg_review_turn_end_test.go`（5 工具步 + reply，断言复盘只发起 **1** 次而非 6 次；
  出错不触发）、`session_ctx_test.go`（优先级 / 动态取值）、
  `session_header_test.go`（流式带头 / 换会话换头 / 无 id 不带头 + 非流式）、
  `volatile_prompt_test.go`（volatile 不在 system、必须是 user 角色 + 在 turn 之后 +
  全流仅一条 system 在首位、非压缩切点、工具变化后 system 逐字节不变）。
- 网关侧 `session_affinity_test.go`（9 例）：连选 20 次粘性上游必排第一、跨 tier 不提前
  （订阅仍第一）、无会话 key 时仍随机打散、TTL / LRU / drop / dropUpstream / 空 key / 头优先级。
- 修正 5 个按旧结构断言的用例（hooks / message_time / skill_relevant / tool_index / helpers）、
  2 个按旧语义断言的 `review_signals` 用例（技能阈值实际为轮次阈值 3 倍、下限 8）。
- `go test ./...` 全绿（mizar 与璇玑两侧）；真二进制端到端验证 `-session xxx` 时网关收到
  `x-session-id="xxx"`；抓上游请求确认 system 只剩 1 条且 7524 字符。

## [未发布] — 2026-12-10 技能相关性注入：堵住无关技能霸占 top-N

上一版（v0.8.23）修的是「重载路径退回全量索引」，那只是两条渲染路径不一致。
继续对着生产技能库（33 条，其中 16 条 `project-*`）验证，发现**打分本身**还有三处
漏水——即使走的是正确的那条路径，注入列表里依然大半是无关技能。

### 一、单 token 技能名在任何任务上都白拿 +3 分

- **症状**：问「技能是否按当前项目过滤」，注入列表里是
  `Game / database / joplin / memory / ohmygame / unslop`——6 条全都跟这个任务无关，
  真正相关的被挤到「另有 24 个未列出」。用户看到的就是「怎么把不相关的技能都带上了」。
- **根因**：名字 token 重叠判定写成 `overlapCount(...) >= len(nameTokens)*2/3`。
  `len == 1` 时 Go 整数除法 `1*2/3 == 0`，条件退化成 `0 >= 0` **恒真**。
  于是所有**单词名**技能（database/game/memory/handoff/joplin/unslop…）对任何
  中文任务都自动 +3 分——正好是这项技能库里占比最大的一类。
- **修复**：阈值改乘法表达 `ov*3 >= n*2`（等价「≥2/3 命中」且不被整除截断），
  并要求 `len(nameTokens) > 1`——单 token 名字没有可比较的结构，只能整词命中。

### 二、只靠描述泛词蹭到 1 分的技能也入选

- **症状**：`joplin`、`cbh-windows-sync`、`pushplus-wechat-push` 这类完全不沾边的技能
  出现在中文任务里。
- **根因**：描述重叠分按重叠率归一化到 0~3，而「项目/需要/使用/的」这类词在任何中文
  任务里都有，任何技能都能稳定蹭到 1 分。入选门槛是 `n > 0`，1 分也进。
- **修复**：门槛提到 `strong > 0 || desc >= 2`。**例外**：`project-<当前目录>` 的那个
  技能始终保留——它就是你正在干活的这个仓库的构建/发布/约定笔记，对其中任何任务都算
  背景知识；它分数低，自然排在真正的强命中之后。

### 三、当前项目名没 slug 化，含下划线/大写的目录认不出自己

- **根因**：技能名由目录名 slug 而来（`agent.sanitizeSkillSlug`：
  `/data/codes/My_Project` → `project-my-project`），而 `CurrentProject` 是
  `filepath.Base(wd)` 原名（`My_Project`）。`EqualFold` 直接比永远不等 →
  本项目记忆被当成「别的项目」而丢掉（反向漏水）。
- **修复**：新增 `skills.slugOf`（与 `agent.sanitizeSkillSlug` 同规则）双向归一化；
  任务文本里写原始目录名（「帮我改下 My_Project」）也能召回自己的项目技能。

### 生产数据验证

| 任务（`CurrentProject=mizar`） | 修前注入 | 修后注入 |
|---|---|---|
| 「技能是否按当前项目过滤」 | 8 条：`Game database joplin memory ohmygame unslop` **+ 2 常驻** | 3 条：2 常驻 + `project-mizar` |
| 「帮我写一首关于春天的诗」 | 8 条：`Game database joplin memory ohmygame unslop` + 2 常驻 | 3 条：2 常驻 + `project-mizar` |
| 「帮我看看 hmem-go 的部署脚本」 | 8 条：`hmem-go 四条` + `Game database` + 2 常驻 | 7 条：`hmem-go 四条` + `project-mizar` + 2 常驻 |

（8 是 `MaxSkills` 默认上限——修前每个任务都被 6 条无关技能塞满，这 6 条在
三种完全不同的任务里**一模一样**，因为它们拿的是「名字 token 恒真」白送的分。）

其它 15 个项目的 `project-*` 全程一个都不出现。

### 顺带修

`~/.mizar/skills/project-mizar/SKILL.md` 的 frontmatter 缺闭合 `---`，
`LoadAll` 一直报 `unterminated frontmatter`——**本项目的主力技能其实一直没加载**。
已补齐（这也解释了为什么之前 mizar 会话里从没见过这条技能）。

新增 `internal/skills/relevance_filter_test.go` 六个用例锁定上述不变量
（单 token 不刷分 / 多 token 仍召回 / 弱信号不入选 / 当前项目技能始终在 /
下划线大写目录名命中 / slugOf 规则）。

## [v0.8.22] — 2026-12-10 后台复盘改回「整轮结束才整理」

- **问题**：WebUI 里新开一轮刚跑几步，右下角就弹「🧠 已沉淀 技能 project-xxx」，用户质问
  「之前不是约定一轮结束才整理吗」。日志印证：`[bg-review] 已沉淀 技能 project-mizar`
  出现在某轮的第 6 个工具步，而那一轮还要再跑十几步才收尾。
- **根因**：复盘判定挂在主循环内的「工具步尾部」（每执行完一次工具调用就 `Advance` 一次），
  而 `Advance` 的第一件事是 `turnsSinceLastReview++` —— **轮次计数器被当成步数用**。
  一次提问几十个工具步，几步就攒满阈值；即便阈值没到，`skillDue`（工具迭代达技能阈值）
  也在中途命中。于是「一轮结束才整理」的约定在实现上从未成立。
- **修复**：把判定整段搬到 `Run` 的 `defer`（唯一收口点）。这样无论从哪条路径退出
  （reply / respond / 终止型工具），**每轮恰好判定一次**；出错/被中止的轮次不复盘（没有可复盘的成果）。
  循环内只保留 `OnToolIteration()` 计数推进。
- **顺带修通知串台**：`OnReview` 回调增加 `convID` 参数，`registerUINotice` 改为
  `func(convID, text string)`，WebUI 侧不再用进程级 `RunConv()`（多会话并发时它会指向
  最后开跑的那个会话）——提示只落到真正触发复盘的会话里。TUI 单会话忽略 convID。
- **测试**：新增 `TestBgReviewOnlyAtTurnEnd`（5 工具步 + reply，断言复盘只发起 **1** 次而非 5 次）
  与 `TestBgReviewNotFiredOnError`；顺带修正两个锁旧语义的 `review_signals_test` 用例
  （技能阈值实际会放大到轮次阈值的 3 倍、下限 8，测试却按 1:1 断言，早已是预存失败）。
  `internal/agent` 全量测试通过。

## [v0.8.21] — 2026-12-09 自动压缩摘要请求超限自愈

- **问题**：WebUI 长会话命令行持续报 `query.compact_fail ... err= summarize: llm status 400:
  {"msg":"prompt is too long: 100001 tokens > 100000 maximum"}`。用户模型标称 deepseek-flash 1M 上下文。
- **根因（两层）**：①自动压缩路径 `CompactSegment`/`Compact` 直接 `c.Summarize` 全量发送、零截断保护
  （只有 `CompactForce` 走 `SummarizeSafe`）；②网关把 `deepseek-flash` 路由到 100k 上限的免费镜像，
  `TuneForWindow` 按本地 1M 把压缩阈值放大到 ~850k，本地以为没超、上游已爆。
- **修复**：`SummarizeSafe` 先试全量，失败时从上游 400 错误里 `parseContextLimit` 解析真实上限
  （`> N maximum` / `maximum context length is N`），命中则按 `上限×80%` 一次截断重试；解析不到才退回
  25%→10%→4% 窗口阶梯。`Compact`/`CompactSegment`/两处 `splitSpanPrefix` 四个入口全改走 `SummarizeSafe`，
  与虚高的本地 `context_window` 配置解耦。未改网关路由。
- **验证**：目标测试 3 passed；1M 本地窗口 + 100k 上游 + 真实错误体端到端压缩成功；反向验证
  （入口退回裸 `c.Summarize`）测试 RED 且错误文本与现场一字不差；全量 1354 passed / 2 个与本改动无关的预存失败。

## [v0.8.20] — 2026-12-09 WebUI 流式渲染节流（长回复 CPU 爆表修复）

- **问题**：WebUI 长回复流式输出时标签页 CPU 飙到 50%+、内存数百 MB，但网络仅几 KB/s——
  根因是本地 JS 空转，不是网络。
- **根因**：`handleStream` 的 reply 分支每个流式 token 都把**整段累积文本**重跑一遍 `md()`
  （逐行正则 + `inline()` 十余个行内正则替换），再 `innerHTML=` 重建整棵 DOM 子树，外加
  `scrollLog()` 每次读 `scrollHeight` 强制同步布局。成本随已输出长度线性增长，整轮 O(n²)。
- **修复（前端节流，零侵入）**：加 50ms 渲染节流器（`scheduleStreamRender`/`doStreamRender`/
  `cancelStreamRender`），delta 只累积 `streamBuf` + 标脏 + 单个尾沿定时器；`__raw` 仍逐 delta
  即时赋值保证复制/持久化拿最新全文；完成/中止/catch/切会话四处 `cancelStreamRender()` 取消
  挂起，由既有 `textEl.innerHTML = md(j.reply||streamBuf)` 做最终完整渲染兜底。后端/协议/数据结构零改动。
- **量化验证**：真浏览器 400-token 长流式，正文容器 innerHTML 赋值 **401 次 → 6 次（-98.5%）**；
  Node 微基准 64K 字/1500 token 的 md 解析 823ms → 92ms（-89%）。内容完整（首尾段俱在）、无残留 cursor、
  无渲染错误；`internal/server` 测试 97 项全绿。

## [v0.8.19] — 2026-12-09 修复历史 tool_call 非法 args 导致续接 400

- **问题**：某台 Linux 服务器 v0.8.16 续接会话时上游报 400
  `Assistant tool call function.arguments must be valid JSON`。回传会话分析定位到一条 bash 调用的
  `args` 末尾缺 `}`（被截断的非法 JSON），它**有配对的工具结果**因而通过配对检查，被原样透传成
  `function.arguments` → 上游严格校验拒绝。
- **修复（编码层自愈，不动磁盘会话文件）**：新增 `usableCall` 判定（工具名非空 + args 可用），
  `pairedCallIDs` 与 `encodeToolCallMsg` 两处共用——非法 args 的调用不声明为 `tool_calls`，
  其工具结果走已有的「孤儿结果降级为普通文本」逻辑，历史信息一条不丢。
- **args 判定**：仅当 args 以 `{`/`[` 开头（声称是 JSON 容器）时才要求 `json.Valid`；
  裸字符串参数（插件工具如 echo 收 `"abc"`）放行，避免误杀——一刀切 `json.Valid` 会回归
  `TestToolResultFedToLLM`。空 args（无参工具）放行。
- 三类历史 tool_call 防御（孤儿配对 / 空工具名 / 非法 args）各自独立、互不覆盖。
- **验证**：真实 402 条回传会话编码后非法 arguments 0 个；3 个新测试 + llm 包 65 测试全绿；
  反向验证（去掉 args 校验）新测试立刻变红；agent 包 369 通过、2 个预存 flaky 与本改动无关。

## [v0.8.18] — 2026-12-09 WebUI 会话历史分页懒加载（刷新只拉最近 50 条）

- **问题**：会话历史较多时（实测单会话 1304 条），刷新 WebUI 会把全部历史一次性拉回并渲染，
  首屏卡顿、加载困难。
- **后端**：`GET /web/api/conversation` 新增分页参数 `limit`（1..1000）/ `offset`（尾部偏移）/ `before`
  （绝对索引锚点）。不带 `limit` 时保持全量返回，旧前端与既有测试零改动；带 `limit` 时返回
  `{conversation, total, has_more, next_before}`。`before` 是绝对索引锚点，会话运行中新增消息不影响翻页位置。
- **前端**：`selectConv` 改为 `?limit=50` 只拉最近 50 条；滚动到顶自动加载更早批次（`loadOlderHistory`），
  顶部提供「加载更早的历史」提示条（移动端兜底可点）；加载后补偿 `scrollTop` 保持阅读位置，
  `historyState` 记录 `{before,total,hasMore,busy}` 防重入。复用既有渲染函数（`renderHost` 指向临时容器），
  不重写反向归组逻辑。
- **测试**：`TestConversationPaging` 覆盖全量/分页/翻页/before 锚点（新增消息后锚点不变）/非法参数。
- **真浏览器验证**（bsk 连真实 Chrome，1304 条会话）：首屏仅 50 条；连续 4 次上翻每次 +50 条，
  `turn` 递增、提示条状态正常、滚动位置稳定、无卡死。

## [v0.8.17] — 2026-12-09 WebUI 取消 workdir 强制隔离，文件工具放开 cwd 限制

### 🧩 补充：消除模型侧的「工作目录=边界」误解（同日）

- **问题**：代码层 `resolvePath` 已放开绝对路径，但用户在 WebUI 里仍觉得 read「读不了工作空间之外」。
  根因在提示层——system prompt 的 `## 当前工作目录` 只写了个路径，模型把它当成活动边界自我设限，
  遇到外部路径会犹豫或拒绝；工具描述也没说明绝对路径可用。
- **修复**：`internal/agent/loop.go` 的工作目录段明确标注「仅作相对路径基准与项目坐标，**不是访问边界**；
  read/write/edit/ls/grep/find 可访问磁盘上任意绝对路径」；read/write/edit/ls/grep/find/upload_file
  六个工具描述统一补上「absolute paths access ANY file on disk (no workspace boundary)」。
- **测试**：新增 `TestSystemPromptWorkDirNotBoundary` 锁定措辞，防止回退。
- **实测**：生产 WebUI（v0.8.16）里 `read("/etc/hostname")`（工作目录 `/root` 之外）成功返回内容。

### 🔧 行为调整

- **WebUI 不再把 WorkDir 强制锚到会话上传目录**：`internal/server/server.go` 的
  `agentFor` 之前每次取会话实例都把 `a.WorkDir` 改成 `<workspace_root>/<convID>`，
  等于把 Web 会话的整个工作目录锁在 `~/.mizar/workspaces/<convID>` 下，看不到项目代码。
  现在会话实例直接继承进程级工作目录（与 CLI/TUI 一致）。上传文件仍落在
  `<workspace_root>/<convID>/`，前端以绝对路径（`@file:<abs>`）引用即可访问。
- **内置文件工具不再限制在 cwd 内**：`internal/builtins/workspace.go` 的 `resolvePath`
  取消越界校验——相对路径仍按 cwd 拼接（方便模型写"当前目录"），绝对路径一律放行，
  可以读项目目录、`/tmp` 等 cwd 之外的位置。`upload_file` 描述同步改为
  "Relative paths resolve against the current workdir"。

### 🧪 测试

- `TestResolvePathBoundary` / `TestFileToolsHonorCwd` 改为断言绝对路径与 `../` 可正常解析；
  `TestUploadFileRejectsBadInput` 移除 escape 用例；新增 `TestAgentForKeepsProcessWorkDir`
  锁定 Web 会话 WorkDir 与主实例一致。

## [未发布] — 2026-12-08 前缀缓存：会话历史忠实重建（工具交换 + @引用落盘）

### ⚡ 成本/缓存优化

- **WebUI 跨轮历史回灌工具交换**：此前恢复会话只注入正文消息，工具过程只作展示用数据
  丢弃，导致跨轮请求的历史里没有工具交换——前缀缓存在「上轮工具段」处必然断裂，每轮只有
  system 能命中。现在 `conversationInitial`（`internal/server/webstore.go`）按落盘顺序
  把 `Kind=tool` 消息还原成 `assistant(tool_call)` + `user(tool_result)` 成对消息。
- **忠实重建（关键）**：`OnToolExchange` 回调新增 `callID` / `reply` 两个参数，WebUI 一并
  落盘（`convMessage.CallID` / `.Reply`，`Reply` 上限 `toolReplyLimit`=16000 字节），恢复时
  经新增的 `agent.ToolExchangeMessagesWith` 原样传回。若不保留这两项，重建出的
  `tool_calls[].id` 与 assistant content 会变，前缀仍从工具段起整段失效——只回灌工具交换
  而不做忠实重建，收益为零。
- **经典 CLI（`mizar` 交互模式）历史基准修正**：会话落盘与 `a.Initial` 此前存 `trimmed`
  原文，但实际发出的是 `resolveAtRef` 展开后的文本；凡含 `@file:`/`@dir:` 引用的那一轮，
  下一轮会以不同字节重新发出、前缀在该 turn 正文处断裂。现两处统一存展开后的 `input`。
  注：`resolveAtRef` 只是把 `@file:x` 改写成「读取文件 x」一句指令，**不读入文件内容**，
  因此该修复只涉及该 turn 的文本本身。

### 🧪 测试

- 新增 `internal/server/webstore_initial_test.go`：工具交换还原、call id 配对、错误还原、
  纯正文不受影响、落盘 callID/reply 原样复用（含"两次恢复逐字节相同"的确定性断言）、
  旧会话缺 callID 时回退生成。

## [未发布] — 2026-12-08 /config 全面表驱动：所有运行配置项可查看/修改

### ✨ 功能

- **`/config` 改为字段注册表（表驱动）**：以前只硬编码支持 `max_steps` / `context_window` /
  `user_agent` 三项，其余配置（`thinking_level`、`thinking_style`、`skill_evolution`、
  `skill_stats_*`、`skill_inject_mode`、`security_redact`、`image_read`、`tool_inject_mode`、
  `memory_enabled`、`cache_miss_notice`、`diag_log`、`permission_mode`、`user_color`/`ai_color`、
  `retry_*`、`max_output`）只能手改 config.json 再重启。现在：
  - `/config` 列出全部可配置项及当前值；
  - `/config <键>` 看单项详情（类型/可选值/当前值）；
  - `/config <键> <值>` 修改 → 改运行态（能即时生效的就即时生效）+ 持久化到 config.json。
  新增配置项只需在 `main.go` 的 `cfgFields` 注册表追加一条（`cmd/mizar/configcmd.go` 提供
  解析/渲染底座）。
- **自动进化（回顾）开关一键切换**：`/config skill_evolution on|off`（别名 `evolve` / `回顾` /
  `自学习`）即时启停后台复盘并落盘；此前只能改 config.json 重启。
- **可选布尔支持三态**：`on`/`off` 之外，`default`/`unset`/`-`/`auto` 表示清除（回到默认）。
- **provider 相关仍走专门命令**：`base_url`/`api_key`/`model`/`providers`/`active_provider`
  不在 `/config` 内（用 `/provider`、`/model`、`/apikey`），避免两处真相。
- **测试**：新增 `cmd/mizar/configcmd_test.go`（参数拆分/布尔解析/清除语义/别名查找/列表渲染）。

## [v0.8.16] — 2026-12-08 缓存命中优化：旁路请求降本 + 请求来源用量日志 + 一轮结束判定

### ⚡ 成本/缓存优化

> 现象：网关记录显示 mizar 频繁出现「输入几千 token、缓存命中率极低」的请求，按
> 「缓存命中率 + 长度」计价后单价反高于十几万 token 的大请求。根因是若干**一次性旁路
> 请求**（后台复盘、会话标题、goal judge）——它们每次内容都不同、system 与主循环不同，
> 前缀缓存必然 0 命中，量小但乘以「未命中」单价反而更贵。

- **后台复盘（BackgroundReview）降频**：轮次阈值 3→5；新增 **15 分钟最小真实时间间隔**
  （`minReviewInterval`），即使计数到期也不在 15 分钟内重复发起；技能复盘（按工具迭代
  计数）间隔放大到轮次阈值的 3 倍（下限 8）。
- **会话标题只生成一次**：`shouldAutoTitle` 改为「已生成过即不再重生成」（此前每新增 2 条
  消息就重调一次模型）；提炼素材 12 条→6 条、每条 300→200 字。
- **复盘请求降体量**：技能正文 4000→2000 字、对话上下文 5 条→3 条、每条 500→300 字、
  最近回复 2000→1200 字。
- **judge 请求降体量**：`lastResponse` 截断到 1500 字。
- **system prompt 瘦身**：插件宿主函数清单由「签名+描述」的 `HostDocBriefs`（4823 字节）
  改为纯函数名 `HostDocNameList`（1014 字节），细节改用 `doc_get(函数名)` 按需查询——
  含插件段 system 约 13623→9814 字符（≈ −1.9K token/请求，主循环与子代理所有请求均受益）。

### 🔍 可观测性

- **旁路请求日志**：`llm.OpenAI.Chat`（judge/review/标题/插件 llm_chat 走此）请求后记
  `msgs/chars/syshead/prompt/cached/out`，`syshead` 用于区分来源。
- **流结束日志补 usage**：主循环/子代理流式路径的「流结束」日志追加 `prompt/cached/out`。
- **本地拦截代理 `tools/llmproxy`**：反向代理，把 mizar 的 base_url 指向它即可记录每个请求
  的规模（消息数/字符/tools/估算 token/system 头）与响应 usage（prompt/cached/out），逐行
  JSONL，便于在真实流量下量化成本分布。
- **复盘改「一轮结束后」统一判定**：后台自学习不再在工具调用中途发起（原每 N 次工具调用
  即时 `ForceReview`），改为每轮结束时统一决定「轮次到期 或 本轮工具迭代累计达标」才发起一次，
  受 `skill_evolution` 设置与 15 分钟最小间隔约束。
- **会话标题只在 WebUI 生成且仅一次**：TUI 不生成标题（`maybeAutoTitle` 仅 WebUI 服务端调用）；
  同一会话生成过一次即不再重调模型。
- **自学习结果现在可见（B+C 方案）**：后台复盘原先只写进程日志，用户无感。现在——
  TUI 在状态栏尾部显示约 8 秒的 toast（`showNotice`，到期自动消失）；WebUI 通过新事件
  `ui_notice` 在底部浮现 toast（不打断对话、不写历史）。**仅在确有写入（技能/记忆）时才提示，
  无写入则完全静默**（`BackgroundReview` 无写入不再回调 `OnReview`）。
  由 `registerUINotice`/`emitUINotice` 统一分发给当前运行模式（TUI / WebUI）。
- **测试**：新增 `internal/server/notice_test.go`（WS 收到 `ui_notice` + text + conversation_id）。

## [v0.8.15] — 2026-12-07 MCP 授权带出地址 + open_url + 任务书定时任务 + browser_use/pc_use

> 本版汇总自 v0.8.14 以来的全部改动：MCP 授权场景带出授权地址并新增 `open_url`、
> 默认模型更名 `deepseek-flash`、任务书 + 系统级定时任务、自定义 User-Agent 全路径覆盖、
> 内置浏览器驱动 `browser_use`、Windows 桌面自动化 `pc_use`、TUI 拖选复制走 tcell 剪贴板、
> Web 静态资源 ETag、思考参数按 ThinkingStyle 分离等。

## [未发布] — 2026-12-08 缓存命中优化（二期）：移除客户端时钟 + skill/mem 移 turn 后 + 技能默认 index

### ⚡ 缓存优化

- **移除客户端时钟注入**：原先每轮在本轮 user（turn）尾部挂「当前实时时间」（精确到秒），
  但调用方持久化进历史的是**原始 input（不含时钟）**——下一轮历史里的 turn 与当初发出的
  字节不同，前缀在 turn 正文末尾即断裂，整条 turn 后续（时钟 + 工具交换 + 回复）失去复用。
  时间感知本已由上游璇玑网关 `InjectTimeLine` 注入到最后一条 user（不进历史前缀），
  客户端这条既冗余又伤缓存，直接移除（turn = 纯任务文本）。
- **skill/memory 移到 turn 之后**：`KindSkill`/`KindMemory` 原插在「历史之后、turn 之前」，
  每轮随任务/记忆变化 → 下一轮前缀在历史末尾即断，整条 turn（用户问题全文）失去复用。
  改为追加在 **turn 之后**（对齐 DS Harness「动态内容追加到 turn 之后」），
  前缀可稳定延伸到整条 turn，只有技能/记忆自己一条失效。
- **技能默认 index**：`cfgSkillMode`/启动加载在 config 读取失败时回退 full 全量正文，
  改为一律默认 index（仅显式 `full` 才全量）——避免几十个技能全量塞进 system 且随增删抖动前缀。
  （`SkillInjectIsIndex()` 本就默认 index，本次补齐失败回退分支。）
- **测试**：`message_time_test.go` 改为锁定「不再注入时钟」；`skill_relevant_test.go` /
  `memory_prompt_test.go` 改为锁定「skill/mem 在 turn 之后 + turn 之前前缀稳定」。
  `go build ./...` 通过。

## [未发布] — 2026-12-08 缓存命中优化：技能注入/压缩请求/时间提示三处前缀断崖修复

### ⚡ 缓存优化

- **背景**：211 网关报表（12-08 deepseek-flash 单模型）显示 DS Harness 98.90% vs Mizar 95.88%，
  与历史基准（99.0% vs 96.1%）一致，是结构性差距。定位到 mizar 有三处"动态内容写进前缀"
  导致 KV 缓存断崖，逐点修复对齐 DS Harness 的「变更只追加到历史尾部」纪律：
- **P0（真 bug）按任务注入的技能破坏 system 前缀**：`SkillRelevant(task)` 原先以 `RoleSystem`
  注入在历史之前，出口 `MergeSystemMessages` 把它并进第一条 system——任务文本每轮都变，
  system 整条字节级改写，其后全部历史缓存作废（代码注释声称"不破坏缓存"，实现恰好相反）。
  改为 `KindSkill` 的 user 消息追加在「历史之后、turnMsg 之前」，内容随任务变但只有它自己
  一条失效；`KindSkill` 加入非压缩切点黑名单。
- **P1 压缩请求 0 命中**：摘要请求原先是「固定短 system + 一整条序列化对话文本」，与正常
  请求的 messages 结构完全不同 → 前缀 0 命中、每次压缩全量重算。改为走与正常请求相同的
  编码路径（system 原样 + 历史原序），末尾追加一条压缩指令 user 消息携带序列化正文与
  文件追踪——system + 历史前缀逐字节复用上一轮缓存，只有末尾一条是 miss。
- **P2 移除客户端【时间提示】**：隔天回来时插入的【时间提示】内容随间隔变化，放在历史
  之前会改写其后整段前缀。上游璇玑网关自带时间感知（`InjectTimeLine` → 最后一条 user），
  客户端这条冗余且有害，直接移除（本轮实时时间 clock 仍挂 turnMsg 尾部，缓存安全）。
- **验证**：`go build ./...` + `TMPDIR=/tmp go test ./... -count=1` 全绿；新增
  `skill_relevant_test.go`（技能变化前缀稳定）、`summarize_prefix_test.go`（压缩请求前缀复用），
  两处均做反向验证（改回旧实现→测试转红）。

## [未发布] — 2026-12-07 修复：Windows 上 /market 报 `exit status 1`（插件宿主的跨平台语义）

### 🐛 修复

- **`/market <关键词>` 在 Windows 直接失败**（用户实测：`✗ call command_market: GoError: exit status 1`）。
  两个叠加根因：
  1. **家目录解析错**：`skill_market.ts` 用 `env("MIZAR_HOME") || env("HOME") || "/root"`，
     Windows 进程通常只有 `USERPROFILE`、没有 `HOME`，于是回退成字面量 `/root`，
     再被拼成 `<当前盘>:\root\.mizar\skill-market`（实测在 D: 盘下真的建出了 `D:\root`）。
  2. **插件用 POSIX shell 语法**：`mkdir -p` / `stat -c %s` / `cat` / `curl` 全部走 `shell_exec`，
     而 Windows 宿主是 PowerShell，命令必然失败且 `shell_exec` 会抛异常；`sh()` 没有 try/catch，
     异常一路冒到 `command_market` 顶层 → 整个命令失败。
- **修复方式**：
  - **宿主层（`cmd/mizar/pluginfshost.go`）**：
    - `fs_write` 自动 `MkdirAll` 父目录（插件普遍假定会建目录，此前 Windows 首装必踩）；
    - `env("HOME")` 跨平台兜底：环境变量 → `USERPROFILE` → `os.UserHomeDir()`，
      杜绝插件把家目录解析成 `/root`。
  - **插件层（`skill_market.ts`）**：彻底不再依赖系统 shell ——
    建目录交给 `fs_write`、文件大小用 `fs_read`、读缓存用 `fs_read`；
    只有二进制文件下载保留 `curl`（显式 `curl.exe` 优先、双引号参数，失败回退 `http_request`）。
    家目录改为 `MIZAR_HOME || HOME || USERPROFILE || "."`；所有 I/O 包 try/catch，
    缓存写入失败只降级提示（可用 slug 直接安装），不再让异常冒到命令顶层。
  - **同类隐患一并修**：`memory.ts` / `db.ts` / `memory_hmem.ts` / `image_vision.ts` 四处的
    `/root` 兜底全部改为 `USERPROFILE` 兜底（Windows 上 `mem_stats` 曾因目录不存在报
    `unable to open database file`）。

### 🔄 变更

- **内置资产释放改为增量同步**（`internal/assets`）：以前是「只补缺不覆盖」，
  导致**修好的内置插件永远送不到老用户机器上**（用户必须手动删 `~/.mizar/extensions/*.ts`）。
  现在按目录级的 `.assets-manifest.json` 记录上次释放的内容哈希：
  - 目标不存在 → 写入；
  - 存在且与清单一致（用户没动过）→ 覆盖为最新内置版，原文件备份 `.bak`；
  - 存在但被用户改过 → 保留不动；
  - `ReleaseWith(..., force=true)` 可强制全量覆盖（同样备份 `.bak`）。
  这样本次 Windows 修复能真正生效，又不至于抹掉用户的自定义插件。

### 🧪 测试

- `cmd/mizar/pluginfshost_test.go`：`fs_write` 建父目录、覆盖语义、`HOME` 兜底三态。
- `internal/plugins/skill_market_test.go`：新增「Windows 语义宿主」用例（无 HOME、
  `shell_exec` 一律返回 `exit status 1`）下搜索 → 编号缓存 → 安装全链路可用。
- `internal/plugins/memoryplugin_test.go`：同宿主下 `mem_write`/`mem_stats` 正常建库读写。
- `internal/assets/assets_test.go`：增量更新语义（未改动→更新并备份、改动过→保留、清单落盘）。
## [未发布] — 2026-12-07 版本号文档化 + 同步守卫测试

### ✨ 改进

- **README 顶部明确标注当前版本**：标题下加「当前版本：`v0.8.15`」一行 + Version 徽章，不用再翻 changelog 或跑 `--version` 才知道版本。
- **README 新增「版本号从哪来」章节**：说明唯一真源是 `cmd/mizar/main.go` 的 `var version`，并列表区分「自动派生」（`--version`、TUI 横幅、WebUI 三处、`Makefile` 发布包名、`/web/api/version`）与「需手改」（README 顶部两行、changelog 版本标题），附发版三步清单。
- **新增同步守卫测试** `cmd/mizar/version_doc_test.go`：
  - `TestReadmeVersionInSync` —— README 顶部的版本行与徽章必须等于 `main.go` 的 `version`；
  - `TestChangelogHasCurrentVersion` —— changelog 顶部必须有当前版本的 `## [vX.Y.Z] — 日期` 段落。
  发版漏改文档从「靠人记性」变成「`go test` 直接失败」，报错文案直接告诉你要补哪一行。

## [未发布] — 2026-12-07 WebUI：左侧栏常驻显示版本号

### ✨ 改进

- **左侧栏底部新增版本号**：此前版本号只在顶栏 `开阳 · Mizar` 后跟一段 11px 灰字，移动端还被 `display:none` 藏掉，登录后基本看不见。现在左侧栏底部（设置/退出按钮下方）常驻一行等宽小字版本号，**点击可复制**，`title` 带完整版本串；桌面与手机抽屉里都能看到。
- 版本号的落地收敛到一个 `applyVersion()`：顶栏标签、左侧栏、页面标题三处一起更新，登录后（`/web/api/me`）与启动探测（`/web/api/version`）共用同一入口，避免各处手写导致显示不一致。

## [未发布] — 2026-12-07 WebUI：工作空间占用统计与按天清理

### ✨ 新增

- **设置面板显示工作空间占用**：`GET /web/api/workspace/usage` 返回总大小 / 目录数 / 文件数 / 各会话目录明细（大小、最后活跃天数、会话是否还存在、是否运行中），设置面板「工作空间占用」一行直接展示，并标出「会话已删除」的孤儿目录数量。
- **按「最后活跃早于 N 天」清理**：`POST /web/api/workspace/cleanup {days, dry_run}`。设置面板里填天数 → 点「扫描可清理」（`dry_run=true`，只列清单和可释放空间）→ 看清清单后点「确认清理」并二次 `confirm` 弹窗才真删。会话文字历史不受影响，只删该会话工作空间里的上传文件/图片。
- **安全约束**（清理不可恢复，全部按「宁可漏清，不可误删」）：
  - 只处理工作空间根目录下的一层子目录，二次校验路径前缀，绝不删根目录本身；
  - 用 `looksLikeConvID`（`c` + 14 位时间 + 十六进制）严格识别会话目录——用户手工放在根目录里的 `photos/`、`notes/` 一定不会被当成会话目录清理（有专门测试守着这条底线）；
  - 正在运行任务的会话目录一律跳过；
  - 「最后活跃」取目录内文件 mtime 的最大值，而非目录自身 mtime（改文件不改目录 mtime）。

## [未发布] — 2026-12-07 WebUI：粘贴/拖入图片随消息一起发送

### ✨ 新增

- **WebUI 输入框支持粘贴图片**：截图或图片文件直接 `Ctrl+V`（或拖进输入区）即上传到本会话工作空间，并**挂到输入框上方的缩略图区**；继续打字后按 Enter，图片路径随这条消息一起发出，模型据此读取处理。
  - 缩略图 chip 显示文件名与大小，点 `✕` 可移除（文件仍保留在工作空间）。
  - 只有图片没有文字也能发（典型场景：贴张图直接问"这是什么"）。
  - 图文混排粘贴（从网页复制）保留文字部分，文件走附件通道。
  - `📎` 按钮与工作空间面板的拖拽行为不变（仍只是上传到工作空间）。
- **`@file:<绝对路径>` 引用展开**：发送时附件以 `@file:<abs>` 附在用户文本后，服务端转成自然语言指令再交给模型——图片转「读取图片 <path>」（引导走视觉通道或 `image_describe`），其他文件转「读取文件 <path>」。与 TUI 的 `@file:` 语义对齐。`/web/api/steer` 的打断消息同样展开。
- **上传响应加 `path` 字段**：返回文件绝对路径，供前端构造引用；同时返回 `image_vision` 状态。
- **下载接口支持 `?inline=1`**：去掉 `Content-Disposition: attachment`，让缩略图 `<img>` 能直接预览（默认仍是下载语义，工作空间面板不受影响）。
- **图片识别未开启时给出提示**：`read` 把图片当视觉附件回传需 `config.json` 里 `image_read=true`（默认关）。粘贴图片但该开关关闭时，前端会提示「图片识别未开启」，避免用户困惑于「贴了图模型却说看不懂」。

## [未发布] — 2026-12-07 TUI：↑ 历史回顾纳入斜杠命令

### ✨ 改进

- **TUI 输入历史补上斜杠命令**：此前 ↑/↓ 只回溯会话历史里的普通用户消息，`/market`、`/model`、`!ls` 这类**不写入 `agent.Initial`** 的输入敲过就没了，得重新手打。现在 TUI 维护独立的 `inputHistory`（`tuiModel.recordInput`），记录本会话**所有**提交过的原文（普通消息、`/` 斜杠命令、`!` 本地命令、排队/steer 的消息），↑ 即可调回重发。
  - 相邻重复不重复记录；上限 500 条（超限丢最旧）。
  - 启动时用会话历史里的普通用户消息预填，续接会话后旧提问依然可回溯。
  - `recentUserMessages()` 优先读 `inputHistory`，未预填时回退原 `agent.Initial` 提取逻辑（单测直接构造 `tuiModel` 的场景不受影响）。

## [未发布] — 2026-12-07 内置云技能市场插件 skill_market

### ✨ 新增

- **内置插件 `skill_market.ts`**：把 [SkillHub](https://api.skillhub.cn)（公开免鉴权的云技能市场）接进 mizar，随二进制发布（`go:embed` 自动释放到 `~/.mizar/extensions`，只补缺不覆盖）。
  - `market_skill_search {q?, category?, page?, pageSize?}` —— 关键词搜索；空 `q` 时按下载量列热门。
  - `market_skill_show {slug}` —— 版本、下载/安装量、分类、安全报告、文件清单、付费定价。
  - `market_skill_install {slug, dir?, force?}` —— 拉文件清单整包安装到 `~/.mizar/skills/<name>/`（含 `assets/`、`references/` 子目录），技能系统自动发现，装完即用。
  - 网络统一走宿主 `http_request`（Go 原生 HTTP，自动跟随 302 → COS、无 fork 开销，实测单包秒级）；仅二进制文件（png/jpg/zip/pdf…）回退 `curl` 直落盘，避免字符串通道损坏字节。
  - 家目录用 `env("MIZAR_HOME") || env("HOME")`，不硬编码 `/root`；slug 与文件路径均做 `..`/绝对路径校验。
  - 工具命名不带厂商前缀；付费技能（`channelPricing`）文件可读但仅限自用，商用需查 `securityReports` / `sourceUrl` 许可。
  - **TUI 斜杠命令 `/market`**（给人用的交互路径，不必让模型代劳）：
    `/market <关键词>` 搜到带编号的清单 → `/market install <编号>` 直接装；另有 `/market hot`（按下载量列热门）、`/market show <编号|slug>`（看详情）。编号→slug 的映射缓存在 `~/.mizar/skill-market/last-search.json`，跨命令可用。
  - **`/market install` 支持一次装多个**：`/market install 1 2 3` 或 `/market install 1,2,3`，逐个安装并汇总「成功 N 个 / 失败明细」，单个失败不影响其余。自定义目录名改用 `--dir <名>`（仅单目标；旧写法 `install 1 目录名` 仍兼容）。命令超时相应放宽到 300s。
    （TUI 现有 ↑↓ 选择器是 `/model` 专用、硬编码在 `modelPicker`，插件侧弹不出；编号方式零侵入且交互成本只多敲一个数字，后续如需要再在 TUI 侧通用化 picker。）
  - **插件命令的执行超时与即时提示可声明**：此前插件命令一律沿用 TUI 的 5s 默认超时，网络型命令（技能市场搜索实测 5.5–6s）必然被判定超时且毫无反馈。现在 `plugins.Command` 带 `Timeout`/`Ack` 字段，插件可在命令函数注释里用 `@timeout 90s`、`@ack 正在访问技能市场…` 声明；未声明时默认 **60s**（`defaultPluginCmdTimeout`），不再是 5s。三个命令注册点（启动、`/plugins` 启停、热重载）统一走 `pluginAgentCommands(pm)` 转换，不再各自手抄字段。

## [未发布] — 2026-12-04 MCP 授权场景不再乱撞：错误带出授权地址 + 新增 open_url 工具

### ✨ 新增

- **`open_url` 内置工具**：`{url, print_only?}`，用系统默认浏览器打开 URL
  （Linux `xdg-open`、macOS `open`、Windows `rundll32 url.dll,FileProtocolHandler`），
  只接受 http/https。用于把 OAuth 授权地址一步交给用户。

### 🐛 修复

- **MCP 遇到 OAuth 授权时「不聪明」**：此前 stdio server 的 stderr 被 `io.Discard` 直接丢弃，
  HTTP 401 也只回一句 `mcp http 401: ...`，模型拿不到任何授权线索，只能反复重试甚至尝试
  用浏览器自动化替用户登录。现在：
  - stdio 传输**保留 stderr 尾部**（8KB 环形缓冲，`StderrTail()`），`mcp_call` 失败/`isError`/握手
    失败时把它附在错误里——授权提示与 URL 通常就打在 stderr。
  - HTTP 401/403 返回新的 `mcp.AuthError`，带出 `WWW-Authenticate`、`Link` 头与响应体片段，
    `AuthURL()` 可解析出授权/资源元数据地址；错误文案明确写「交给用户授权，不要浏览器自动化、不要重试」。
  - stdio 子进程退出（stdout EOF）时立刻唤醒所有等待中的 RPC 调用并报「server 已退出」，
    不再让每次调用干等 30s 超时（授权失败类 server 常直接退出）。
- **系统提示补充「需要用户授权时（OAuth / 登录）」一节**：明确 401/403、`WWW-Authenticate`、
  「请访问某 URL 完成授权」出现时，正确做法是用 `open_url` 或直接打印地址交给用户本人完成授权。

## [未发布] — 2026-12-04 默认模型更名为 deepseek-flash

### 🔧 变更

- **默认模型名 `deepseek-v4-flash` → `deepseek-flash`**：`-model` 命令行默认值
  （`cmd/mizar/main.go`）、上下文窗口预置表键名（`internal/config/config.go`）、
  ACP CLI 别名表键名（`extensions/acp_cli.ts`，映射值仍为 `deepseek-v4.1-flash`）、
  Web UI 输入框占位符与 README/docs 示例文案同步更新，相关测试用例一并改名。
  旧名 `deepseek-v4-flash` 不再出现在仓库中。

## [未发布] — 2026-12-01 任务书 + 系统级定时任务（Linux cron / Windows schtasks）

### ✨ 新增

- **任务书**：`~/.mizar/taskbooks/*.md`，frontmatter 写 `name/schedule/workdir/model/enabled`，
  正文即 Agent 任务内容；支持 `every/daily/weekly/monthly/@hourly…` 与 5 段 cron。
- **系统级调度（B 方案）**：mizar 不常驻，注册时写入操作系统调度器
  （Linux 用户 crontab，标记块隔离不破坏原有条目；Windows `schtasks` 的 `Mizar\<name>` 任务），
  到点由系统拉起 `mizar -taskbook <文件>`。
- **运行记录**：每次执行写 `~/.mizar/taskruns/<任务>/<时间>.json`（状态、耗时、最终输出、
  工具调用轨迹），同时以独立会话落盘，可用 `-session` 续接或导出。
- **查看**：`mizar -tasks`、`mizar -taskbook-show <name>`、斜杠命令 `/tasks`、
  内置工具 `task_list`（沙箱内只读）。
- **管理**：`mizar -taskbook-add <name|path>` / `-taskbook-remove <name>`（注销保留任务书文件）。

## [未发布] — 2026-11-30 自定义 User-Agent 覆盖模型探测、MCP 与插件请求

### 🐛 修复

- **自定义 UA 此前只作用于 LLM 对话请求**：`/model` 拉模型清单、上下文窗口/思考模式探测、
  HTTP 类 MCP server、插件 `http_request/http_get/http_post`、`/checkupdate` 仍以
  Go 默认 UA 出站，网关侧看到的客户端标识不一致，按 UA 做识别/限流的网关会出现「对话正常、
  列模型被拒」这类割裂现象。
- 现在上述路径统一读取当前 `user_agent` 配置：`config.ListModels / ProbeContextWindow /
  ProbeThinking` 增加 UA 参数；`MCPRegistry.SetUserAgent` 与 `mcp.HTTPTransport.SetUserAgent`
  把 UA 注入 MCP 请求（显式配置的 headers 仍可覆盖）；插件 HTTP 与检查更新跟随主客户端 UA。
- `/config user_agent`、`/reload` 改动后即时同步到 MCP 注册表，无需重启。

## [未发布] — 2026-11-30 内置浏览器驱动（browser_use 插件）

### ✨ 新增

- **`internal/engine/browserbridge.go`**：零依赖的 CDP（Chrome DevTools Protocol）客户端，
  直接复用仓库已有的 `gorilla/websocket`，**不引入 chromedp/puppeteer，不下载 100MB 内核**。
  自动发现客户机已有的 Chrome / Chromium / Edge / Brave（PATH + 各平台常见安装路径），
  以 `--remote-debugging-port=0` 启动或通过 `attachPort` 附加到已运行的浏览器；
  **Firefox 明确拒绝**（其远程调试走 WebDriver BiDi，与 CDP 不兼容），不再让用户干等启动超时。
- **新宿主函数**（12 个）：`browser_open / browser_goto / browser_eval / browser_click /
  browser_type / browser_snapshot / browser_html / browser_screenshot / browser_tabs /
  browser_new_tab / browser_wait / browser_close`，已登记进 `docs/host-funcs.md` 与 `doc_get`。
- **`internal/assets/extensions/browser_use.ts` 内置插件**：单个 `browser_use` 工具，
  按 `action` 分发（open/goto/snapshot/text/click/type/eval/html/screenshot/wait/tabs/new_tab/close），
  go:embed 进二进制，**首次运行随其它内置插件自动释放到 `~/.mizar/extensions/`，解压即用**。
  会话由插件内部保存，open 一次后续动作免传 sessionId。
- **内置技能 `internal/assets/skills/browser-use/SKILL.md`**：说明何时用、推荐流程（goto→snapshot→操作→wait→验证）与踩坑点，同样随二进制释放。
- 跨平台启动参数：root 下自动加 `--no-sandbox`，Windows/macOS 走各自安装路径探测；
  临时 profile 在会话关闭时清理，`attachPort` 模式只关标签页不杀用户浏览器。

### 🧪 测试

- `internal/engine/browserbridge_test.go`：真启动本机浏览器跑 goto/eval/click（CSS + `text=` 文字匹配）/
  type/snapshot/screenshot/tabs/new_tab/wait/close 全流程（无浏览器自动跳过）。
- `internal/plugins/browser_use_plugin_test.go`：经插件层 `tool_browser_use` 走一遍动作分发。

## [未发布] — 2026-11-30 修复 TUI 复制「提示成功但系统剪贴板为空」

### 🐛 修复

- **拖选/拷贝模式复制在 SSH 下不生效**：原先 TUI 里为避免转义序列残留在屏幕上，
  完全禁用了 OSC 52；而远端没有 xclip/xsel/powershell 时外部同步全部失败。
  界面仍显示「已复制到剪贴板」，实际只有 mizar 内部缓冲有内容，
  到别的软件里粘贴自然什么都没有。
  现在 TUI 下改经 tcell 的 `Screen.SetClipboard` 发 OSC 52——走 tcell 自己的
  输出通道，不会留下残尾，SSH/终端模拟器支持时即可同步到本地剪贴板；
  外部通道确实不可用时提示改为「已复制到 mizar 内部剪贴板」，不再谎报成功。

## [未发布] — 2026-11-25 Mizar 可作为 HTTP MCP Server

### ✨ 新增

- **`POST /mcp`（MCP Streamable HTTP）**：把已注册的内置 + 插件工具暴露给
  Claude Desktop / CodeBuddy / Cursor 等 MCP 客户端，支持 `initialize`、`ping`、
  `tools/list`、`tools/call`；通知返回 202，未知方法 `-32601`。
- **强制 `--token`**：MCP 客户端没有 cookie 登录通道，token 为空时 `/mcp` 直接 403；
  工具执行目录为服务端启动工作目录（`--workdir`）。
- **`upload_file` 内置工具**：`{path, content, encoding?: text|base64}`，支持二进制
  （base64 自动忽略空白）、自动建父目录、越界拒绝；MCP 客户端用它上传文件。
- 使用说明见 `docs/mcp-server.md`；`/admin/routes` 与 OpenAPI 已登记该端点。

## [未发布] — 2026-11-25 Web UI 文件上传与 per-conv 工作空间

### ✨ 新增

- **Web UI 文件上传**：输入框 📎 / 拖拽 / 粘贴文件上传到运行 Mizar 的服务器磁盘；
  顶栏 📁 打开「本会话工作空间」面板，可列文件、下载、删除，上传带进度条。
- **按会话隔离的工作空间**：文件落在 `<root>/<convID>/`，根目录默认
  `~/.mizar/workspaces/`（开箱可用），设置面板可改成其它绝对路径；删除会话联动清理目录。
- **文件工具 per-call cwd**：`plugins.Tool` 新增可选 `RunInDir`，`Manager.CallInDir`
  把会话目录作为参数传给工具（不是全局 cwd，跨会话并发互不干扰）；
  `read`/`write`/`edit`/`ls`/`grep`/`find`/`repo_map`/`bash` 都锚到该目录，
  `../` 越界被拒。非 Web 入口 cwd 为空，行为完全不变。
- 5 个新端点：`/web/api/workspace/{root,files,upload,download,file}`（见 `docs/api.md`）。

## [v0.8.12] — 2026-11-20 MCP 配置独立成文件 + 配置写回防覆盖

### 🐛 修复

- **MCP 配置写错会连累 LLM 渠道配置**：`config.json` 里 `mcp_servers` 类型写错（写成对象、
  `timeout` 写 `"30s"` 等）会让整份配置解析失败 —— 启动时静默回退默认网关，看起来就像
  「渠道配置被破坏了」。现在：
  - 配置改为逐字段解析，坏字段只跳过并打印 `⚠ 配置字段解析失败`，其余字段照常生效
  - 整份文件解析失败时启动日志明确告警「已回退默认渠道」，不再静默
  - `MCPServerConf` 宽容解析：`timeout` 支持数字 / `"30s"` / `"2m"`，`args` 支持空格分隔字符串
- **写回配置会整份覆盖**：`/provider`、`/model`、`/save`、WebUI 供应商接口、`-serve` 首次生成
  密码等处，原先在 `Load` 失败后拿空配置继续保存，会把 providers/mcp/hooks 全抹掉。新增
  `config.LoadForWrite`：解析失败或存在坏字段时拒绝写回并说明原因。
- **nil 指针崩溃**：多处 `cfg, _ := config.Load(...)` 后直接取字段，配置损坏时 panic。

### ✨ 变更

- **MCP 配置独立为 `~/.mizar/mcp.json`**（与 `config.json` 隔离，改坏不牵连渠道配置）：
  - 接受 `[...]` / `{"mcp_servers": [...]}` / `{"mcpServers": {...}}` 三种写法
  - 兼容旧位置：`mcp.json` 不存在时回退 `config.json` 的 `mcp_servers`
  - `/mcp add|remove` 写入 `mcp.json` 后立即生效（顺带迁移并清空旧字段）

## [未发布] — 2026-11-15（夜·七）插件命令合并为 /plugins

### ♻️ 重构

- **四个分散的插件命令合并成一个 `/plugins`**（原 `/list_plugins`、`/enable_plugin`、
  `/disable_plugin`、`/reload_plugins`）——它们本来就是「同一个对象（插件）的四种动作」，
  平铺在 `/help` 里要求用户先记住动作再回忆命令名。现在统一为：
  - `/plugins` 列出（✅ 已加载 / ⛔ 已禁用 / ⚠️ 加载失败）
  - `/plugins enable <名>` 启用（取消禁用并加载）
  - `/plugins disable <名>` 禁用（卸载并持久化到 `.disabled.json`）
  - `/plugins reload` 重载全部（已禁用的保持禁用）
  - `/plugins info <名>` 查看该插件导出的工具与命令（新能力）
  - `/plugins <名>` 直接看详情（直觉行为）
- 与 `/skills`、`/permission`、`/trust`、`/memory` 已形成的「/命令 + 子命令」惯例一致。
- **旧命令名全部保留为兼容别名**（参数位置不同，别名内部补上隐含子命令：
  `/enable_plugin X` → `enable X`），老脚本、文档、技能里的写法继续有效。
- 新增 `internal/.../pluginscmd_test.go` 7 项测试（列出/启停/重载/详情/别名/裸名/缺参数）。

## [未发布] — 2026-11-15（夜·六）项目技能沉淀 + 子代理续跑 + 自学习节奏 + 插件安全面

> 来源：hermes 新版本对比里值得吸纳的设计（详见 `docs/hermes-update-2026-11-15.md`）

### ✨ 新增

- **项目技能沉淀**：和一个项目聊过之后，后台复盘把它总结成 `project-<目录名>` 技能，
  **写进全局技能库**（`~/.mizar/skills/`），下次在同项目里开工时一加载即恢复相关记忆。
  - 复盘提示词带「当前项目路径 + 本项目技能名 + 该技能现有内容」（read-before-write）
  - 已存在 → `update_skill`（增量合并，绝不丢旧内容）；不存在 → `new_skill`
  - `new_skill` 遇已存在文件直接跳过——后台复盘不会冲掉用户手写的技能
  - 写入后自动重载技能索引，**当轮即生效**
- **子代理续跑**（`delegate_task {"action":"continue","id":"sub-3","message":"..."}`）：
  给已终态的子代理追加一轮，沿用原 role/model/working_dir，带着上一轮对话历史继续
  （`Agent.OnTranscript` 留档 → `transcriptForPersist` 裁剪 → 灌进 child.Initial）
- **自学习节奏双计数器**（`ReviewSignals`）：记忆看用户轮数、技能看工具迭代数，
  不再混用一个计数器；`HookContext.ReviewSignals` 在 StepEnd 提供只读快照
- **插件安全能力面**：
  - `redact_text` / `redact_text_phone` 宿主函数（插件可脱敏工具结果）
  - 宿主函数调用预算（`hook_budget(n)` + `SetHostBudget`）：挡「一次回调调一万次」
    这类超时挡不住的数量放大，只计量有 I/O 的 11 个函数

## [未发布] — 2026-11-15（夜·五）修复审计发现的 8 个「假功能」

> 主题：**功能兑现审计与修复** —— 详见 `docs/audit-feature-gaps.md`。

### 🐛 修复（均为「文档/注释/配置声称有、实际没接线」）

- **BackgroundReview 后台自学习完全失效**：`Advance()` 依赖 `running` 标志，而 `Start()` 全仓零调用 → 该功能从未工作。改为只看配置（`Enabled()`），删掉无用的常驻 loop/Start/Stop；新增 `OnMemory` 回调写结构化 MEMORY.md（此前 `MemoryFile` 从未赋值，写记忆那半也不生效）。
- **技能禁用被错当成工具禁用**：`pm.SetDisabledTools(stats.DisabledNames())` 传的是技能名、屏蔽的却是工具注册表，且技能渲染完全不看禁用名单 → 「禁用技能」实际无效。现 `skills.Manager` 自带 disabled 过滤（`All`/`RenderIndex`/`RenderAll`），`skill` 工具也会拒读禁用技能；新增 `/skills` 命令（list/disable/enable/stats）—— 周报里写着「回复禁用 xxx」但此前没有任何解析实现。
- **子代理不压缩上下文**：头注释称「自带压缩/纠错」，实际 `Compactor`/`Tuner` 恒为 nil → 长任务子代理撞上下文上限直接失败。现注入之；`Tuner` 用新增的 `Clone()`（复制配置 + 清零计数），避免与主代理共用计数被每轮 `Reset` 干扰。
- **删会话不释放 Agent**：`agentPool.drop` 零调用 → `byConv` 只增不减（每实例持 Initial 历史）。DELETE 分支接上。
- **子代理句柄只增不减**：新增 `maxRetainedSubagents=200` + 按创建序淘汰终态句柄（运行中的一律保留）。
- **WebUI 缓存未命中提示是空操作**：`setCacheMissEnabled` 体为 `_ = v`，前端连开关都没有。现真接线 + 前端下拉 + `agent.SetCacheMissNoticeEnabled` 进程级开关。
- **Server 无优雅退出**：`Server.Shutdown` 全仓零调用、无信号处理 → Ctrl+C 直接杀进程。现注册 SIGINT/SIGTERM，5s 超时优雅关闭 + 关索引。
- **GoalGate 重试上限/失败指纹只有字段无逻辑**：新增 `RunGateFull` 维护 `Attempts`/`LastFailedFP`（工作区指纹变化则重置），耗尽后停止自动续跑并给明确提示，不再让模型空转。

### 🧹 清理

- 删除死代码：`evtLog.nextSeq`、`Agent.toolManager`、`builtins.EnsureSessionsDir`。
- 保留但已在注释里说明：`AllHookSpecs`/`extractAssistantText`（被测试/文档引用）、技能统计混记工具调用（有参考价值）。

## [未发布] — 2026-11-15（夜·四）

> 主题：**学习闭环三件套** —— 技能图谱+反思（H-7）、会话全文搜索（H-1）、待办压缩后重注入（H-2），均对齐 Hermes Agent。

### ✨ 新增

- **会话全文搜索（H-1，`internal/sessionsearch` + `session_search` 工具 + `/search`）**
  - SQLite FTS5 增量索引（`~/.mizar/sessions/search.db`），`tokenize=trigram` 中文/英文子串均可命中；按文件字节偏移只索引新增行，删除的会话自动清索引。
  - 只索引可读内容（user/assistant/摘要/工具调用参数），工具长输出与压缩/fork/subagent 元数据行跳过；短词（<3 字符）自动退化 LIKE。
  - 四模式合一工具：`{query}` 搜索 / `{session_id,seq}` 上下文窗口 / `{session_id}` 整段 / `{}` 列表。
  - 实测：105 会话 / 7575 条消息入库，`hermes`/`压缩`/`todo` 等中英文查询均正常。
- **待办压缩后重注入（H-2）**
  - `builtins.RenderForInjection`：只渲染 pending 待办（完成项不注，防模型重做已完成的工作）。
  - `Agent.TodoInject` 回调，Compactor 真正压缩成功后立刻把待办注入消息流（普通 user 消息，不参与 todo 回放）。
  - 修真实缺陷：此前压缩摘要吃掉 todo 结果后，模型会「忘记」还有多少事没做完。
- **技能图谱 + 反思（H-7，`internal/learninggraph` + `internal/reflect` + `/learn`）**
  - 图谱：技能为节点（使用次数/分类/创建者）、`related_skills` frontmatter 为显式边、结构化记忆为记忆节点，记忆↔技能用中英混合 2-gram 词法重叠连边（阈值 ≥2 分，滤掉单字偶然重叠）；输出密度统计（孤立节点占比/分类分布/agent 创建数）。
  - 反思（纯启发式，不依赖 LLM）：孤岛技能、高频工具模式、记忆与技能脱节、大量技能从未使用 四类可执行洞察；另含 `DistillPrompt` 供有辅助模型时进一步蒸馏。
  - 命令：`/learn graph`（文本树）/ `/learn reflect` / `/learn json`。
  - 技能加载器新增 frontmatter 字段：`related_skills`、`created_by`。

## [未发布] — 2026-11-15（夜·三）

> 主题：**项目信任（P-5）+ HTML 导出（P-6）+ 图片读取（P-7）**。

### ✨ 新增

- **项目信任 Project Trust（P-5 简化版，`internal/trust`）**
  - `~/.mizar/project_trust.json` 记录 path → trusted/denied；`ProjectResources` 发现工作目录（向上查找）的 AGENTS.md/.cursorrules/USER.md 与 .mizar/prompts。
  - 首次进入含项目级资源的目录询问一次（交互环境 y/N；非交互 headless 按拒绝处理，不阻塞启动）。
  - 未信任：跳过项目级 AGENTS.md 注入（`context.LoadContextFilesAllowing` + `Agent.ContextAllow`）与项目级 `.mizar/prompts` 加载（防克隆仓库注入斜杠命令）。
  - `/trust` 命令：查看记录 / `reset` 重问。
- **会话导出 HTML（P-6，`internal/exporter`）**
  - 单文件自包含（内联 CSS、无外部 JS/CDN，内网离线可用）；用户/助手/工具/摘要分区渲染；工具调用与结果折叠为 `<details>`；``` 代码块极简关键字高亮；全部文本 HTML 转义（防 XSS）。
  - `mizar -export -session <id>` / `-export -c`（跨作用域短 ID 匹配）+ `-export-out`；`/export [路径]` 命令导出当前会话。
- **图片读取（P-7，opt-in `config image_read=true`）**
  - read 工具遇图片文件（png/jpg/jpeg/gif/webp/bmp，≤8MB）不再走文本，而是把图片入队（`agent.PushPendingImage`）；Agent 每轮 LLM 请求前把队列挂到最后一条 user 消息（`attachPendingImages`），LLM 层编码为 OpenAI 多模态 content 数组（`data:` URI）。
  - 需多模态网关；默认关闭，避免向非多模态端点发送 content 数组。单轮上限 8 张。

## [未发布] — 2026-11-15（夜·续）

> 主题：**worktree 隔离（C-8）+ 延迟工具加载（C-9）**。

### ✨ 新增

- **git worktree 隔离（C-8，`internal/worktree` + 工具）**
  - `worktree_create` / `worktree_leave` / `worktree_list`：全走 git 官方命令（`add -b` / `remove [--force]` / `list --porcelain`），不删分支、不 merge；默认路径 `<repo>.worktrees/<branch>`。
  - **working_dir 真正生效**（配套修复）：`delegate_task.working_dir` 此前只写子 Agent 的提示锚点，bash/read/write/grep/find/ls 仍按进程 cwd 解析 → 隔离形同虚设。新增 `internal/agent/workdir_wrap.go`：子代理工具按工作目录包一层（bash 前置 `cd "<dir>" && `，路径类参数锚定相对路径），仅作用于子代理，不影响主代理与并发会话。
- **延迟工具加载（C-9，`internal/agent/tool_index.go`）**
  - `config.json tool_inject_mode=index` 时，系统提示与 tools 清单只含核心工具，其余工具只列索引（名称+一句话描述，静态缓存友好）。
  - `tool_search` 工具：按 names/query 加载被推迟的工具，会话内保持可用；`ActiveTools()` 只发核心 + 已加载。
  - 会话级已加载集合随 Agent 实例隔离（Clone 继承模式不继承集合）。

## [未发布] — 2026-11-15（夜）

> 主题：**结构化长期记忆** —— 四分类 MEMORY.md 每会话自动注入（C-7，对齐 CodeBuddy）。

### ✨ 新增

- **结构化记忆包 `internal/memory`**（新增）
  - `~/.mizar/memory/MEMORY.md` 单文件，固定四分类 `## user / ## feedback / ## project / ## reference`，一行一事实；未知分类归 reference、章节外散条目忽略、换行折叠为单行（保持文件结构不被破坏）。
  - `Store`：`Add/Remove/Clear/List/Count/Render`，原子写（临时文件 + rename），并发加锁（Web 多会话安全），同分类重复条目幂等。
  - `Render()` 生成注入段：上限 200 条 / 8000 字节，超限截断并提示完整见 MEMORY.md。
- **自动注入**（`internal/agent/loop.go`）
  - `Agent.MemoryPrompt`（volatile 层，与技能索引同级）参与系统提示构建；`SetMemoryPrompt` 写入后失效缓存，新事实当轮即可见；`Clone` 复制该字段。
- **memory 工具 + `/memory` 命令**（`internal/builtins/memory_tool.go`、`cmd/mizar/main.go`）
  - 工具 `memory`：action `add/list/remove/count`，写后回调刷新注入段。
  - 命令 `/memory`：查看 / `add <类别> <内容>` / `rm <类别> <序号>` / `clear [类别]`。
- **配置**：`config.json memory_enabled`（nil=默认开启）可关闭自动注入（工具仍可用）。

### 📝 说明

- 与 memory 插件（HMEM 语义检索）分工互补：插件面向海量记忆按需检索，本包面向小而精、每会话必见的固定分类事实。

## [未发布] — 2026-11-14

> 主题：**子代理权限门禁** —— PermissionMode 四模式 + 逐工具分级审批，主/子代理一条链路全覆盖（GAP-S2/C-5，对齐 Claude Code PermissionMode）。

### ✨ 新增

- **权限门禁 PermissionGate**（`internal/agent/permission.go`，新增）
  - 四模式：`auto`（出厂默认 = 现行为零破坏）/ `default`（只读放行，写类 + bash 危险命令需确认）/ `acceptEdits`（写类放行，bash 危险命令需确认）/ `plan`（只读放行，写类直接拒绝不询问）。
  - 风险分级：write/edit/skill_manage/win32 操作类 = 写类；bash 走**命令级**危险匹配（rm -rf、mkfs、dd of=/dev/、git push --force、curl|sh 等 12 条正则，宁可漏报不误报）；其余工具一律放行（含插件/MCP/delegate_task——委派不落盘，风险由子代理内逐工具把关）。
  - 确认复用 `ask_user_question` 同一弹窗通路（TUI/interactive/Server 零改动）；gate 内串行化审批（TUI askPending 单槽不覆盖）；「本会话允许」缓存键序无关、容量 100 FIFO、不持久化（避免「昨天批准的 rm -rf 今天静默通过」）。
  - headless 无交互环境：需确认操作一律拒绝（fail-safe），拒绝文案给模型三条出路。
- **runOneToolCall 执行前审批**（`internal/agent/loop.go`）
  - `Plugins.Call` 之前 Authorize；拒绝按 guard 终止分支形状回填成对 tool call/result 消息（无孤儿 tool_calls 触发上游 400），`controlNextStep` 跳过本批剩余调用；被拒调用落会话历史（OnToolExchange）。
- **子代理继承 + 全量接线**（`internal/agent/subagent.go`、`clone.go`、`cmd/mizar/`）
  - 子代理与主代理共用同一 gate 实例：`/permission` 切换对所有会话/子代理即时生效；子代理里的确认与主代理共用串行化审批，TUI 单槽弹窗不互相覆盖。
  - `config.json` 新增 `permission_mode` 字段（空=auto）；`/permission` 命令：查看 / 切换（内存即时生效 + 持久化）/ `reset` 清审批缓存。
- **/subagents 内部命令**：查看子任务列表与状态（批次/模型/步数/结果摘要，运行中含最近一步进度）。
- **todo 依赖**：`blocked_by` 前置依赖，完成前置自动解锁后继、跳序完成提醒、re-open 自动恢复等待；随会话回放持久化。
- **子任务进度上报**：`OnStep` 实例级回调 → 句柄 `progress` 缓冲（最近 20 条）→ `get_subagent.progress` / `/subagents` 进度行；`OnProgress` 推送（TUI 状态栏 + WebUI `/ws` `subagent_progress` 事件）。
- **委派工具参数宽容剥壳**：模型把参数包一层 `{"args":...}` 时自动剥壳（并发实测回归：曾致 `get_subagent: id required` 死循环）。

### 🐛 修复

- **`sleep(ms)` 宿主函数从未注册**（`cmd/mizar/main.go`）：`host.Sleep` 一直未赋值，插件只能拿 powershell.exe 模拟休眠，Linux 上必然 exit 127（win32api 插件实测报 GoError: exit status 127）。现原生 time.Sleep（上限 60s）。

## [v0.8.6] — 2026-11-14

> 主题：**工具调用历史落盘** —— 刷新 Web 界面后不再只剩一问一答。

### 🐛 修复

- **Agent 模式下打断被误报成「排队」**（`internal/server/server.go`）
  - 根因：`runLiveFor(conv)` 只查 `agent.Running()`，漏了 `busyRun` 那个窗口。
    `acquireRunFor` 成功到 `agent.Run()` 真正置 `runActive` 之间有一段空档
    （首个 LLM 请求还没返回时最典型），这段里 `Running()` 仍是 false，
    但这一轮早已开始、steer 完全能生效 → `/web/api/steer` 返回
    `running:false`，前端据此显示「排队」。
  - v0.8.2 修过全局 `runLive()` 的这个坑，**按会话判断的 `runLiveFor` 当时漏了**。
  - 修法：新增按会话的 `busyConvs` 集合（`busyRun` 是全局布尔，多会话并发下
    会让「A 刚起步、B 空闲」被误判成 B 也在跑），`runLiveFor` 优先查它。
- **普通对话模式的提示不诚实**（`webui/app.js`）
  - chat 模式是一次 `AIChatStream` 调用，没有 Agent 循环去 `drainSteer()`，
    steer 存进去没人消费，所以该模式**确实只能排队**。
  - 但原来只提示「已排队，本轮结束后自动发送」，用户明明选了「打断」看到这句
    会以为功能坏了。改为「普通对话无法中途注入，已排队…（切到 Agent 模式可打断）」。
- **`/web/api/chat` 未占会话锁**（`webui.go`）
  - 普通对话只 `markRunning`，不 `acquireRunFor`，导致 `busyRun` 不置位、
    steer 判定失败，且同一会话并发两次 chat 会把历史写乱。补上锁与 409。

### ✨ 新增

- **工具调用过程落盘**（`internal/server/webstore.go`、`webui.go`）
  - 此前 Agent 模式只落盘 `user` 提问和最终 `reply`，中间所有工具调用/输出
    只存在于内存与 WS 事件流里，**页面一刷新全丢**。
  - `convMessage` 新增 `Kind` / `Tool` / `Args` / `Reason` / `Result` / `Err` 字段。
  - **不引入 `role: "tool"`**：OpenAI 协议要求 tool 消息必须紧跟带 `tool_calls`
    的 assistant 消息，裸存进上下文会被上游 400。改用 `kind: "tool"` 标记为
    纯展示消息，注入 LLM 时按 `isText()` 过滤掉。
  - `Kind` 为空视为 `text`，旧数据零迁移兼容。
- **模型说明文字（reason）单独存字段**
  - 模型调用工具前那句「我先看一下这个文件」是意图陈述，与工具真实输出语义不同，
    分字段保存、分区域显示（reason 一行 + 🔧 参数 + ↳ 结果）。
- **Agent 模式挂 `OnToolExchange`**：每次工具交换按执行顺序落盘。
- **落盘截断**：`args`/`result` 上限 4000 字节、`reason` 上限 2000，
  超长标注「已截断，原长 N 字节」，防止读大文件/长命令输出把 `webui.json` 撑爆。
- **前端历史回放**（`webui/app.js`）：新增 `appendToolStep`，与实时
  `onToolCall`/`onToolResult` 视觉一致；工具执行失败整行染红（`.pstep-err`）。

### 🧪 测试

- `runlive_for_test.go` 新增 3 项：窗口期 `runLiveFor` 为 true、按会话隔离
  （A 忙不能污染 B）、空 convID 走全局。**反向验证过**：去掉 `isBusyConv`
  后前两项当场变红，恢复后转绿。
- `toolhistory_test.go` 新增 6 项：落盘持久化、失败记 `err`、超长截断、
  **工具消息不进 LLM 上下文**、`/web/api/conversation` 完整返回、旧数据兼容。
- 真实上游端到端验证（隔离实例 + 璇玑网关，非 mock）：
  - 工具调用：跑「用 bash 执行 echo HELLO_TOOLTEST」→ `webui.json` 落 3 条
    （user / assistant+kind=tool 含 reason/args/result / assistant text）。
  - 打断：发起三步任务后 1.2s 连发 3 次 steer → **全部 `running:true`**
    （修复前窗口期会返回 false），日志见 `query.steer ... content=补充说明3`，
    三条均落盘且被模型消费。
- 全仓回归 **958 passed**（`context` 包 2 项为环境相关的既有失败）。

---

## [v0.8.5] — 2026-11-14

> 主题：**技能文件夹分类** —— 技能多到几十个时不再挤成一坨，按领域分组。

### ✨ 新增

- **技能分类目录**（`internal/skills/skills.go`）—— 对齐 Hermes 的
  `skills/<category>/<name>/SKILL.md` 布局：
  - `Skill` 结构新增 `Category` 字段，从相对路径推导（`devops/x/SKILL.md` → `devops`）。
  - `LoadAll` 支持三种布局混用：顶层 `<name>.md`、`<name>/SKILL.md`（未分类）、
    `<category>/<name>/SKILL.md`（分类）。
  - **分类即目录，不写进 frontmatter** —— 单一事实源，避免两处不一致。
  - 分类目录自身不含 `SKILL.md`，不会被误当成技能（只扫一层子目录）。
  - 新增 `Manager.Categories()`（去重排序的分类清单）、`Manager.AllByCategory(cat)`。
  - `RenderIndex` 注入时带 `[devops]` 前缀，模型可按领域筛选后再 `read`。

- **`skill_manager` 工具支持分类**（`internal/builtins/skill_manager_tool.go`）：
  - `create` 新增 `category` 参数，落到 `<baseDir>/<category>/<name>/SKILL.md`；
    不传时行为与旧版完全一致。
  - `locate()` 统一解析技能路径：`edit`/`patch`/`delete` 传裸名会自动在分类目录里找，
    也支持 `devops/docker-ops` 或 `devops:docker-ops` 显式指定。
  - `list` 按分类分组显示（`[devops]` / `[未分类]`），`list {"category":"devops"}`
    只看某一类。
  - `delete` 删技能目录后若分类目录空了会自动清理，不留空壳。
  - **防目录穿越**：`name`/`category` 含路径分隔符或为 `.`/`..` 直接拒绝。

### 🧪 测试

- `internal/skills/category_test.go` 新增 5 项：分类加载、分类目录不被误判为技能、
  索引带分类、`Categories()` 去重排序、`AllByCategory` 过滤。
- `internal/builtins/skill_manager_category_test.go` 新增 4 项：带分类创建落盘、
  list 分组与过滤、分类技能的 edit/patch/delete、目录穿越拒绝。
- 全仓回归 **949 passed**（`context` 包 2 项为环境相关的既有失败）。

### 📄 文档

- `README.md` 技能系统章节补充分类目录布局、创建/读取用法与兼容说明。

---

## [v0.8.4] — 2026-11-14

> 主题：**自定义前端 + 路由注册表** —— 改前端不用重编译；端点清单有了单一事实源。

### ✨ 新增

- **Web UI 前端外部化**（`internal/server/webui.go`、`internal/config/config.go`）
  - 前端来源按优先级解析：`config.json` 的 `web.frontend_dir` > `~/.mizar/webui/` >
    内嵌 embed（fallback）。外部目录**必须存在且含 `index.html`** 才采纳，否则自动回退
    embed，行为与旧版完全一致。
  - 外部目录用 `os.DirFS` 每次请求现读——**改 HTML/JS/CSS 即时生效，不必重启服务、
    不必重编译二进制**。
  - 新增 `mizar -webui-out [dir]`：把内嵌前端释放到外部目录（`-` = `~/.mizar/webui/`），
    用户拿到文件即可改。
  - 新增 `GET /web/api/frontend`：返回当前前端来源 `{"source":"dir|embed","dir":"...","version":"..."}`。
  - 启动日志标明来源：`webui: 使用外部前端目录 /path（改动文件即时生效，无需重编译）`。

- **路由注册表**（`internal/server/routemeta.go`）
  - 全部静态端点收进一张 `routeTable`（分组/方法/路径/鉴权/开关/说明），
    `mux.HandleFunc` 与之一一对应；新增端点必须同步登记。
  - 新增 `GET /admin/routes`（Bearer）：机器可读全量清单，**含插件 `rpc_*` 动态端点**
    （每个方法出 `/rpc (method=rpc_x)` + `/ext/x` 两条）。
  - 新增 `mizar -gen-openapi [-gen-openapi-out path]`：从注册表生成 `docs/openapi.json`
    （OpenAPI 3.0.3），与 `docs/api.md`、`/admin/routes` 同源，不再手写漂移。
  - 生成物只含静态端点；插件动态端点随运行环境变化，走 `/admin/routes` 取。

- **插件 REST 直达 `/ext/<name>`**（`internal/server/rpc.go`）
  - `GET /ext/` 列方法；`GET /ext/<name>` 无参调用；`POST /ext/<name>` body 原样作 params。
  - 复用 `plugins.CallRPC` 的超时与 panic 兜底（与 `/rpc` 同一执行通道）。
  - 输出是合法 JSON 则原样透传，否则包 `{"result": "..."}`。
  - **安全边界**：只暴露插件已导出的 `rpc_*`，绝不接受运行时注册任意 Go handler
    （RCE 红线）。

### 🧪 测试

- `internal/server/routemeta_ext_test.go` 新增 3 项：
  - `TestRoutesAdmin`：路由表覆盖全静态端点 + 插件动态条目数正确（4 条：2 方法 × 2 形态）
    + 无 token 401。
  - `TestExtRPCRoot`：`/ext/` 列出可用方法。
  - `TestExtRPCCall`：POST 带参 / GET 无参 / 未知方法 404。
- `go test ./internal/server/ ./internal/config/` → **65 passed**。
- 端到端实测（隔离 HOME 起的临时实例）：
  - `-webui-out` 释放 3 文件，`index.html` 与 embed 源 `cmp` 一致。
  - 配置 `web.frontend_dir` 后 `/web/api/frontend` 返回 `source=dir`，
    页面含外部目录标记；**改文件不重启**两次改动立刻反映到 `/web/`。
  - `/admin/routes` 带 token 返回 29 路由、无 token 401；`/ext/` 同样 401 边界正确。
  - `-gen-openapi` 生成 29 条 path。

### 📄 文档

- `docs/api.md`：新增 `/admin/routes`、`-gen-openapi`（6.0）、`/ext/` REST 直达（6.2）、
  前端外部化（6.4）；端点总表补全并标注 v0.8.4+。
- `docs/openapi.json`：新增生成物（29 paths）。

---

## [v0.8.3] — 2026-11-13

> 主题：**多会话真并发** —— B 会话不再等 A 跑完。参照 Hermes gateway 的
> `max_concurrent_sessions` + 每会话独立 Agent 实例模型。

### ✨ 新增

- **每个会话一个独立 Agent 实例**（`internal/agent/clone.go`、`internal/server/agentpool.go`）
  - `Agent.Clone()`：共享进程级服务（LLM、插件/工具注册表、Jobs、GoalService、
    Tuner、Guard、Compactor、Hooks…），隔离运行态（`Initial`、`OnLLMStream`/
    `OnToolExchange`/`OnCompact` 回调、`StatsData`、steer 槽位、aborted、
    runActive/runCancel、currentTask）。
  - `agentPool` 按 `conversation_id` 缓存实例，首次使用自动克隆；共享的原因
    是复制会让两边的注册表/计数器不一致，隔离的原因是这些字段被两个循环
    同时写就会串台。
- **锁按会话拆分**：`acquireRunFor(convID)` 用 `map[string]*sync.Mutex`，
  同一会话仍串行（一个会话里同时跑两个循环必然互相覆盖上下文），
  不同会话互不阻塞。
- **全局并发上限** `Config.MaxConcurrentRuns`（0/负数 = 不限，默认不限）：
  对齐 Hermes 的 `max_concurrent_sessions: null`。想限制上游压力时设 2~4，
  超出者返回 409 由前端转排队。
- **`/web/api/status` 新增 `running_convs` 数组**：单值 `running_conv`
  在多会话并发下只够表达一个；保留旧字段兼容。

### 🔧 改动

- `handleWebRun` / `handleWebSteer` / `handleWebAbort` 全部按会话路由到
  对应 Agent 实例 —— steer 只注入该会话、abort 只停该会话的循环。
- 前端 `runningConvs` 集合取代单值判断；`finish()` 只清自己那条，
  不再无脑 `busyConv = null` 把别的会话状态一起抹掉。
- `drainPending` 只看**本会话**是否在跑：别的会话并发运行不再挡住补发。
- 队列条文案：不再说「等待其它会话结束」（并发后此情况不存在），改为「等待发送」。

### 🧪 验证

- **真实服务 + 假 SSE 上游实测并发**（`/web/api/run` 同时打两个会话）：
  - 改造前（全局单锁）：A=**409** 提示排队、B=200，上游只收到 **1** 次调用
  - 改造后（每会话实例）：A=200、B=200，总耗时 **2269ms**（= 单请求 2s，
    非串行 4s），上游两次调用相差 **0.7 毫秒**同时到达
- 回归 11 项：`concurrency_test.go`(7) + `clone_test.go`(4)
  - 反向验证过：把 `acquireRunFor` 改回全局锁 → `TestDifferentConvsRunConcurrently`
    当场变红（报「B 会话必须能同时开始」）
- `go build ./...` 通过；server/agent/cmd 三包 **465 项全过**
- 已知无关失败：`internal/context` 的 `TestFindUpwards`/`TestLoadNone`
  读宿主全局 `~/.hermes/profiles/dev/AGENTS.md`，stash 掉本次改动同样失败

## [v0.8.2] — 2026-11-13

> 主题：**「明明发出去了，却显示在排队」**——打断模式下的状态误报。

### 🐛 修复

- **打断模式纠正被误报成「已排队，本轮结束后自动发送」**（`internal/server/server.go`、`webui/app.js`）
  - 根因：`runMu`（`acquireRun`）管整轮 HTTP 请求，`agent.Running()` 读的 `runActive`
    只在 `agent.Run()` 体内置 true。两者之间的窗口里消息已受理、归属已记录，但
    `Running()` 仍返回 false → steer 按「没有活跃循环」处理 → 前端把已生效的纠正当排队。
  - 修法：买锁即置 `busyRun`；`runLive() = Running() || busyRun`，7 处判断统一改用它。
  - 单实例语义与「忙时 409 立即拒绝」行为不变。
- **前端三处不实提示**
  - 注入成功 → 「已注入当前任务，模型下一步即生效」
  - 确认没在跑 → 「本轮已结束，改为排队，稍后自动发送」
  - 跨会话 → 「「会话标题」正在运行，本消息已排队，那轮结束自动发送」
- **新增 `steer-pending` 中间态**：注入请求未回话时不再当 queue 处理，
  `finish`/`drainPending`/`saveQueue` 一律按「未确认就补发」走——宁可重发一次
  也不丢用户消息（已确认 `steer` 的才剔除，避免重复）。

### 🧪 验证

- 真实服务 + 真实浏览器 + 真跑 LLM：
  - 修复前：打断模式发第二条 → 「已排队，本轮结束后自动发送」
  - 修复后：→ 「已注入当前任务，模型下一步即生效」，steer 返回 `{"ok":true,"running":true}`
  - 模型回复确认两条消息按顺序都被处理
- `runlive_test.go` 3 项回归，反向验证过（`runLive` 退回旧逻辑 → 2 项变红）
- `go build ./...` 通过；`go test ./internal/server/ ./cmd/mizar/` 242 项全过

## [v0.8.1] — 2026-11-13

> 主题：**WebUI 后台能力强化**——长任务期间切到别的 App（尤其是 Android 浏览器把
> 页面冻结/回收）再回来，不再丢消息、不再假死。
> 三个真实病灶，逐个修：
> ① 慢客户端阻塞广播：旧实现持 hub 锁逐条 WriteJSON，一台手机切后台就能让所有
>    客户端的事件流一起停摆；
> ② 断线期间的流式事件被直接丢弃（浏览器被冻结时收不到 close，也没人缓冲）；
> ③ 页面整个被系统杀掉后，已生成的内容只存在于内存里。

### 🐛 修复

- **广播不再被单个慢客户端拖死**（`internal/server/ws.go`）
  - 每个连接独立发送队列（512）+ 独立写泵（单 goroutine，顺序发送）
  - 广播方只做**非阻塞入队**，永不直接写 socket；队列满即判定死连接清理
  - 单条消息写超时 `wsWriteTimeout = 5s`（`SetWriteDeadline`）
  - 修复前：`broadcast` 持锁逐条写 → 一个冻结的手机 = 全家停摆
  - 回归测试：`TestHubBroadcastDoesNotBlockOnStuckClient`
- **事件回放日志**（新增 `internal/server/evtlog.go`）
  - 每个会话维护有界环形缓冲（4000 条）+ 单调递增 `seq`
  - 所有会话事件统一走 `Server.emit()`（替代 `hub.broadcast`）落 seq 再广播
  - 新端点 `GET /web/api/events?conversation_id=&after=<seq>` 按游标返回增量
  - 返回 `truncated` 标记，超长任务被挤出缓冲时前端会明确提示而不是假装完整
  - 测试：`TestEvtLogSeqMonotonic` / `TestEvtLogResetKeepsSeqMonotonic` /
    `TestEvtLogCap` / `TestWebEventsEndpoint`
- **运行中草稿落盘**（新增 `internal/server/drafts.go`）
  - 正文增量同时写入 `~/.mizar/drafts/<conv>.txt`（1.5s 节流，避免每 token 写盘）
  - 页面被系统杀掉/刷新后，`GET /web/api/draft` 取回已生成进度先渲染
  - 本轮结束（正式答复落盘历史）时删除临时文件
  - 测试：`TestDraftStoreWriteRead` / `TestDraftStoreFlushToDisk`
- **`run_done` 事件**：本轮结束广播给所有客户端。页面在后台被回收时收不到 HTTP
  响应，只能靠这条事件知道「跑完了，该刷新历史了」。
- **`/ws` 不再插入非 JSON-RPC 帧**：`hello` 问候帧只在 `/web/ws` 上发，
  避免打扰第三方 JSON-RPC 客户端（`/ws` 是对外开放协议）。

### ✨ WebUI（`internal/server/webui/app.js`）

- **断线自愈**：指数退避重连（500ms → 15s，带抖动）+ 应用层心跳（25s ping，
  55s 无 pong 判定假活主动重连）+ `hello` 帧对齐运行归属。
- **按 seq 补齐**：本地事件缓存改为「按 seq 有序插入去重」，重连/回前台时带
  `after=cursor` 拉取缺失部分；缺口检测（`seq > prev+1`）触发补偿。
- **回到前台即恢复**：`visibilitychange` / `pageshow`（bfcache）/ `online` /
  `focus` 四个入口统一走 `resumeFromBackground()`。
- **假忙碌自愈**：`reconcileBusy()` 以服务端 `running` 为准校正 `busyConv`，
  修「页面被系统杀掉后按钮一直转、排队消息永不发出」。
- **历史对账**：`syncCurrentConv()` 比对消息条数，后台期间跑完的直接重载历史。
- **草稿兜底**：`restoreDraft()` 在事件缓冲无法覆盖时补出已生成正文。
- **持久化**：未发送的输入框内容（按会话）、未发出的排队消息、最后打开的会话
  都存 `localStorage`，重开后恢复。

## [v0.8.0] — 2026-11-13

> 主题：**Windows 拆成两份产物**（Win7 兼容版 / Win10+ 原生版），产物自报家门。
> 背景：v0.7.9 起 Windows 统一用打了 go-win7 补丁的 SDK 编译，一份 exe 通吃
> Win7~11。代价是 Win10+ 上长路径语义从「系统原生处理」退回「手动加 `\\?\` 前缀」
> （`\\?\` 前缀会绕过 Win32 路径规范化）。为了不给 Win10 用户留这点边缘差异，
> 改为 **两份产物**，各用各的编译器。

### ✨ 新增

- **`make release-windows-both`**：一次产出两份 Windows exe
  - `dist/mizar-windows-amd64.exe` —— 官方 Go SDK 编译，目标 Win8.1/10/11，
    长路径走系统原生处理（与 v0.7.7 及之前完全一致）
  - `dist/mizar-win7.exe` —— go-win7 补丁 SDK 编译，目标 Win7 SP1 / 2008 R2
- **产物构建标识 `buildTag`**（`cmd/mizar/main.go`）：通过
  `-ldflags "-X main.buildTag=win10-native|win7-compat"` 注入，在
  - `mizar -version` → `mizar v0.8.0 (win7-compat)`
  - 启动诊断日志首行
  - Web UI 状态栏版本号

  三处显示。现场装错包一眼可见，省掉「你装的是哪份」的往返。
- `make release-xz-windows` 现在同时压缩两份产物。

- **WebUI 移动端可用性改造**（手机/平板上打开网页界面不再难用）：
  - 侧栏改为**覆盖式抽屉 + 半透明遮罩**（`84vw` 宽、点遮罩关闭），
    不再挤占对话区；`pin`（常驻锁定）在手机端隐藏 —— 抽屉本来就会挡住内容，
    常驻锁定对窄屏没有意义。
  - 视口改用 `100dvh`，避开手机浏览器地址栏/工具栏高度抖动导致的布局跳动。
  - 顶栏改两行布局（菜单/标题/操作 + 模式切换占满宽），窄屏不再挤成一团。
  - 触控热区加大（会话项 10px 内边距、发送按钮 40px 高）；
    `@media (hover:none)` 下复制按钮常显，避免「点不出来」。
  - iOS 聚焦放大问题：窄屏下 `input/textarea/select` 字号统一提到 16px。
  - 适配安全区（`env(safe-area-inset-*)`，刘海屏/手势条不遮挡）；
    弹窗在窄屏改为全宽铺满；超窄屏（≤380px）再收一档。
  - 宽屏 ↔ 窄屏切换时抽屉状态自动复位（避免 PC 上看不到侧栏）。

### 🔧 变更

- `scripts/build-win7.sh` 产物路径由 `dist/mizar-windows-amd64.exe` 改为
  `dist/mizar-win7.exe`（避免和官方产物互相覆盖，这是本次拆分的核心）。
- `Makefile` 的 `release-windows` 显式带 `CGO_ENABLED=0 GOAMD64=v1`
  （原来漏了 `$(GOENV)`，会跟随宿主环境变量，不够确定）。
- `scripts/pe-check-win7.py` 文档里的示例路径同步更新。

### 🧪 验证

- Wine 8.0 实跑两份产物：
  - `mizar-win7.exe -version` → `mizar v0.8.0 (win7-compat)` ✅
  - `mizar-windows-amd64.exe -version` → **崩在 `runtime.osinit` /
    `os_windows.go:267`**（即 ProcessPrng），证明「官方版确实不能上 Win7，
    Win7 必须用 win7-compat 那份」——两份产物不是冗余，是刚需。
- `pe-check-win7.py`：`mizar-win7.exe` 通过（OS 版本 6.1、静态导入仅
  kernel32.dll、无 ProcessPrng）；官方产物按预期报 `ProcessPrng` 失败退出 1。
- `go vet`（linux + windows 双目标）、`go test ./cmd/mizar/`、`gofmt -l` 全绿。

### 📦 分发口径

| 目标系统 | 用哪个包 | `-version` 应显示 |
|---|---|---|
| Windows 7 SP1 / Server 2008 R2 | `mizar-win7.exe` | `(win7-compat)` |
| Windows 8.1 / 10 / 11 | `mizar-windows-amd64.exe` | `(win10-native)` |
| Linux x86-64 | `mizar-linux-amd64` | 无括号 |
| Linux arm64（含内网 armv8） | `mizar-linux-arm64` | 无括号 |

## [v0.7.9] — 2026-11-13

> 主题：**修「Windows 7 上启动即闪退」**。
> 根因不在 mizar 代码里，而在 Go 运行时：**Go 1.21 起官方最低要求 Windows 10 /
> Server 2016**，官方 SDK 编出的 exe 在 Win7 上会在 runtime 初始化阶段直接崩，栈顶就是
> `internal/runtime/syscall/windows/asm_windows_amd64.s:NN`（stdcall 到空指针）。
> 具体两处：① runtime 用 `ProcessPrng`（bcryptprimitives.dll，Win8+）取随机数，
> Win7 上 GetProcAddress 返回 0；② 长路径支持依赖 Win10 15063+ 的 PEB 位域。
> 二者都在 `main` 之前跑，业务代码无法规避 —— 只能换编译器。

### 🐛 修复

- **Windows 7 / Server 2008 R2 启动闪退**：新增独立的 Win7 构建链
  `scripts/build-win7.sh` —— 用 [XTLS/go-win7](https://github.com/XTLS/go-win7)
  的补丁（`BCryptGenRandom` 替换 `ProcessPrng`、去掉 PEB 长路径劫持、
  旧控制台句柄回退、`LoadLibraryA` 回退）重新编译 Go SDK，再用该 SDK 编译
  mizar。**mizar 业务代码零改动**，补丁已 vendor 到 `third_party/go-win7/`。
- **Win7/8 上 TUI 必然失败却表现为「闪退」**：tcell 在 Windows 只有 VT 序列
  一条实现路径，Win7/8 的 conhost 不支持，`NewScreen` 报
  `VT output not supported?`，随后掉进经典模式 —— 观感就像启动闪退。
  现在启动时先探一次 VT 能力（`cmd/mizar/vtcheck_windows.go`），
  不支持就**明确打印原因 + 三种可选方案**并自动降级经典模式，不再闪。
- **Windows 控制台中文乱码**：启动时把控制台代码页切到 UTF-8（65001）。

### ✨ 新增

- `scripts/pe-check-win7.py`：发布前静态自检 PE —— 校验
  `MajorOperatingSystemVersion/SubsystemVersion <= 6`（Win7 = NT 6.1）、
  导入表里无 Win8+ API、二进制里无 `ProcessPrng` 引用。发现问题直接返回非 0。
- `scripts/build-win7.sh --rebuild-sdk`：一条命令重建 Win7 兼容 Go SDK 并出包。
- `third_party/go-win7/`：vendor 的 GPL-3.0 补丁 + 许可证（仅构建期使用，
  不影响 mizar 自身分发许可证）。

### 🧪 验证

- Wine 8.0（其 `GetConsoleMode` 不支持 VT 位，行为接近 Win7）实跑
  `mizar -version` → `mizar v0.7.8`；`-plugin-doc` / 插件加载 / 经典交互全通。
- `pe-check-win7.py` 对旧官方 SDK 产物报错、对新产物通过（回归有据）。
- `go test ./cmd/mizar/` 全绿；`go vet`（linux + windows）无输出。

> ⚠ 使用前提：Win7 需 **SP1 + KB4474419**（SHA-2 代码签名支持）以及
> 2016-04 之前的便利汇总更新（或 KB3020369 + KB3125574 + KB4490628）。
> 通俗判据：**能正常跑 Chrome 109 的机器就够**。

## [v0.7.8] — 2026-11-13

> 主题：**修「TUI 卡住、键盘全哑，但 WebUI 正常」**。
> 根因是任务结束时的状态栏项目信息采集（git）同步跑在 tcell 事件循环线程上，
> 内网/网络盘/超大仓库下 `git status` 可以卡几十秒乃至永久挂住；
> 事件循环一停，所有按键就再也没人处理。顺带补了一个事件循环卡顿看门狗，
> 以后再出这类问题能自动把 goroutine 栈落到诊断日志里。

### 🐛 修复

- **TUI 卡死（事件循环被 git 阻塞）**：
  - `runGit` 改为 `exec.CommandContext` + **2s 超时**，并显式 `Stdin=nil`，
    追加 `GIT_TERMINAL_PROMPT=0 / GIT_ASKPASS= / GIT_PAGER=cat / GIT_OPTIONAL_LOCKS=0`，
    彻底避免「等凭据 / 等分页器 / 等文件锁」造成的无限阻塞；失败一律降级为空字段。
  - 新增 `refreshProjectInfoAsync()`：任务结束后的项目信息采集改为后台 goroutine，
    采完经 `QueueUpdateDraw` 回填并只重绘项目行；`projRefreshPending` 合并重复请求。
    **事件循环里不再跑任何外部命令。**
  - 采集耗时 >500ms 时写一条 diag 日志，便于事后判断是不是 git 拖慢的。

### ✨ 新增

- **事件循环卡顿看门狗**（`startLoopLagWatchdog`）：每 3s 往事件循环投一个空更新测延迟，
  超过 6s 未响应即 dump 全部 goroutine 栈到 `~/.mizar/logs/`（`tui` 标签），
  用于定位「TUI 假死、进程还活着」这类只在特定环境复现的问题。

### 🧪 测试

- `projinfo_nonblock_test.go`：异步采集必须立即返回且能合并重复请求；`runGit` 必须在超时内失败；
  `collectProjectInfo` 在 git 不可用时降级为空字段。

## [v0.7.7] — 2026-11-11

> 主题：**跨平台环境自适应 + 任务可控可感知（停止/排队/提问）**。
> 一方面不再假设「有 bash、有 coreutils」（Android/Termux/root、精简容器、
> PATH 被重置的 su 环境）；另一方面补齐 WebUI 的交互闭环——等待期间发的消息看得见、
> `/stop` 一键停止任务（TUI + WebUI）、`ask_user_question` 弹窗选择（无超时）。
> 另修复 WebUI Markdown 内容区横向滚动条（改为只纵向滚动、超宽折行）。

### ✨ 新增

- **`internal/caps` 能力探测包**：进程内只探测一次，输出只读快照 `caps.Env`——
  - `Android` / `Termux` / `Root` 身份识别（`$PREFIX` 含 com.termux、`$ANDROID_ROOT`、`/system/bin/sh` 存在）；
  - 常用用户态工具探测（awk/sed/grep/find/xargs/tar/curl/wget/git/python3/node…）；
  - **真实可写的临时目录**（`$TMPDIR` → `os.TempDir()` → `~/.cache/mizar/tmp` → `/data/local/tmp`，
    每级做一次写入自检——Android 上 `/tmp` 常常"存在但只读"，只看存在性会误判）；
  - `ExtraBins`：存在但可能不在 PATH 的 bin 目录（`/system/bin`、`/system/xbin`、`/vendor/bin`、
    Magisk `/data/adb/magisk`、KernelSU `/data/adb/ksu/bin`、APatch、Termux `$PREFIX/bin`、`/data/local/tmp`）；
  - `Notes()`：给模型看的环境限制（Android=mksh+toybox、缺 awk、无 /tmp…）。
- **shell 候选补 PATH 外兜底（修 Android/su 场景「命令全挂」）**：此前 `candidates()` 只做
  `exec.LookPath("bash"/"sh")`，而 `su -c`、Magisk、受限容器常把 PATH 重置成极简集甚至空——
  `/system/bin/sh` 明明存在却探测不到，`bash` 工具直接 `executable file not found`。
  现在按其 `caps.ExtraBins` 追加绝对路径候选（含 `ash`/`mksh`/`bash`/`busybox`）；
  `fallback()` 也优先返回 `/system/bin/sh`。`/shell mksh` 这类短名在 PATH 外同样能找到。
- **`busybox` 作为 shell 的特殊参数形态**：多合一二进制必须 `busybox sh -c '<cmd>'`，
  直接 `busybox -c` 会报 applet 不存在（`withArgs`/`String()` 同步支持）。
- **Hint 动态注入环境限制**：`Shell.Hint()` 除「当前 shell 的语法」外，追加
  - 非 bash 的 POSIX shell（sh/ash/mksh/dash/busybox）明确警告「不要用 `[[ ]]`、数组、`<<<`、`set -o pipefail`」；
  - `caps.Notes()` 的实测结论（缺 awk、无临时目录、Android 非 Termux 的私有目录限制、root 提醒）。
- **`/shell` 展示能力矩阵**：环境身份（Android/Termux/root）、可用/缺失工具、临时目录，
  一眼看出「模型为什么在这台机器上跑不动某种命令」。
- **临时文件落盘兜底**：`dumpToTemp` 改用 `caps.TempDir`（真实可写），
  Android/Termux 上大输出截断不再因为 `/tmp` 不存在而落盘失败。
- **`bash` 工具描述明确「优先内置工具」**：read/write/edit/grep/find/ls 是跨平台原生实现，
  在 Windows/Linux/Android 行为一致、不依赖本机用户态；shell 只用于必须跑外部程序的场合。
  系统提示「命令行环境」一节同步加入这一引导。

### 🧪 测试

- `internal/caps`：快照基线、缺 awk 的告警、Android 的 mksh/toybox 告警、临时目录可写性与
  TMPDIR 无效时的兜底。
- `internal/shell`：busybox 参数形态、非 bash shell 的 bashism 警告、`/system/bin/sh` 必须
  出现在候选（Android 环境下）、`fallback()` 完整性。

### 🐛 修复

- **WebUI：等待期间发送的消息完全不可见**：后台其实能收到能处理（steer 注入 / 排队补发），
  但界面上看不出任何痕迹，用户以为消息丢了。现在：
  - 新增**待处理消息条**（`.queue-bar`，位于对话区与输入框之间），实时列出本会话的
    待处理消息，并标注状态徽标——「已注入」= 已作为纠正注入当前循环，「排队」= 本轮结束后发送；
  - 每条可点 ✕ 单独取消；切换会话/新建会话时按会话过滤显示；
  - 本轮结束时区分处理：`steer` 项已被循环消费（且已落盘），不再补发（避免重复）；
    仅 `queue` 项补发为新任务——修复「停止后不该重发的又发了」「已注入的又发一遍」。
- **WebUI：steer 消息不落盘**：`/web/api/steer` 注入成功后同步写入会话历史，
  刷新页面后纠正消息不再消失。
- **WebUI：停止显示为报错**：`/web/api/run` 遇到 `ErrAborted` 现在返回
  `200 {aborted:true}`，前端保留已流式输出的内容并在末尾追加「⏹ 任务已停止」，
  不再显示刺眼的红色错误。

### ✨ 新增（`/stop` 命令：立即停止当前任务）

- **`/stop`（别名 `/abort`、`/停止`、`/取消`）**，TUI 与 WebUI 均支持：
  - TUI：在事件循环内直接走 `stopCurrentTask()`（与 ESC 同路径，但**无需两段式确认**），
    同时清空待注入的 steer 与排队消息——用户要求停止后，这些消息不应在本轮结束后
    又被自动补发（否则「停止」之后任务自己又跑起来）；
  - WebUI：输入框输入 `/stop` 即调 `/web/api/abort`，并清空本会话排队项；
  - 无任务运行时给出「当前没有正在运行的任务」明确提示，而非静默。
- **`Agent.ClearSteer()`**：丢弃未消费的纠正消息。`/web/api/abort`、`agent.abort` RPC
  同步调用它——修复「停止后残留纠正被下一次 Run 消费，新任务偷偷换了方向」。
- **WebUI Agent 模式消息落盘顺序修正**：用户消息在 `Run` 之前落盘（原先是运行结束后
  一起写 user+assistant），使本轮期间追加的 steer/排队消息顺序正确，不再排到原始提问之前。
- **`/stop` 按钮与命令统一**：WebUI「中止」按钮改用 `requestStop()`（同时清队列 + 提示）。

### 🧪 测试

- `TestClearSteer`（agent）：清空后 `PendingSteer` 为 false，且之后仍能再次注入。
- `TestWebAbortClearsPendingSteer`（server）：活跃运行中先 steer 再 abort，
  `PendingSteer` 必须为 false。
- `TestStopDropsQueue` / `TestStopClearsSteerAndQueue`（TUI）：无任务时不清队列只提示；
  运行中清 steer + 清 queue + 置 canceling。

### ✨ 新增（WebUI 支持 ask_user_question 弹窗选择）

此前 Server/WebUI 模式下 `builtins.SetAskUser` 为 nil，`ask_user_question` 只能降级成
「无交互界面，请自行决策」，WebUI 用户完全无法表达选择。现在补齐整条通道：

- **服务端 `internal/server/ask.go`**：`Server.AskUser(questionsJSON)` 创建 pending
  （id + 缓冲 channel），通过 WS 广播 `ask_user` 事件（带 `id` / `questions` / `conversation_id`），
  然后**阻塞等待**；作答后广播 `ask_close` 关闭弹窗。
  - **不设超时**：用户可能几分钟/几小时后才回来选，题目过期比多等更糟。唯一退出路径是
    「用户作答」与「任务被 /stop 或中止」——后者返回 `"[]"`（用户未作答，模型据此自行决策）。
  - `GET /web/api/ask` 返回未答问题（**刷新页面/断线重连后弹窗自动恢复**）。
  - `POST /web/api/answer {id, answers}` 回填答案；重复提交返回 `already_answered` 而非报错。
- **前端**：新增问答弹窗（`#askModal`）——单选 radio / 多选 checkbox / 无选项时自由输入，
  题号与选项描述完整渲染；Enter 提交；未选必填项时提示而**不提交**（不会静默卡住）。
- **接入**：`cmd/mizar/main.go` 的 Server 模式启动时把
  `builtins.SetAskUser(srv.AskUser)` 与 `agent.SetPlanAskUser(srv.AskUser)` 接上，
  `exit_plan_mode` 的计划审批也一并走 WebUI 弹窗。
- **修复 `agent.plan.go` 的 `jsonUnmarshal` 占位实现**：此前它永远返回错误，
  导致「用户批准计划后仍报『解析审批答案失败』」；现在委托 `encoding/json`。

### 🧪 测试（Web 问答通道）

- `TestAskUserRoundTrip`：AskUser 广播 → HTTP 作答 → 返回 answers JSON。
- `TestAskPendingEndpoint`：`/web/api/ask` 列出未答问题。
- `TestAskUserAbortReturnsEmpty`：任务取消时 AskUser 返回 `"[]"`，不阻塞。
- `TestAskPlanReviewWithCallback`（agent）：批准/继续规划两种答案都能正确解析。

### 备注

- 二进制体积增量 ≈ 0（纯探测与提示，无新增依赖）；`CGO_ENABLED=0` 纯静态单文件模型不变。
- 未内嵌 busybox/gobusybox：Android 侧 `/system/bin/sh` 恒存在，真正缺口是「找不到」而非「没有」；
  如需兜底 distroless，建议照 `internal/zigboot` 的范式做 **可选** 内嵌（toybox/0BSD 优先）。

---

## [v0.7.6] — 2026-11-11

> 主题：**多供应商收藏夹 + WebUI 对齐 TUI（版本号/状态栏/发送开关）+ 多会话串台修复**。
> 家里直连、外面走隧道代理、其它上游渠道都能记住随时切换，两端共用一份配置。

### ✨ 新增

- **多供应商收藏夹（TUI + WebUI 通用）**：以前只能配一个 provider，家里直连和外面走隧道代理
  只能反复粘贴 URL/Key。现在可以记住多个供应商随时切换：
  `providers: [{name, base_url, api_key, model, context_window}]` + `active_provider`。
  - TUI：`/provider list` / `add <名> <url> [key] [model]` / `use <名>` / `del <名>`；
    旧用法 `/provider <url> [key]` 保留（切换同时自动收藏）。
  - WebUI：设置面板新增「供应商」下拉（切换/删除）+ 新增表单（收藏），与 TUI 共用同一份配置。
  - 运行时切换走 `llm.OpenAI.SetEndpoint`（baseURL + apiKey 一起换），`/model` 会把模型名
    同步进当前收藏项，切换回来时自动恢复。
- **配置文件自动升级（向后兼容）**：新版首次读取旧配置（只有单 `base_url`）时，自动把当前
  供应商登记为一条 provider 并设为 active，原地写回；写回前备份为 `config.json.bak`
  （仅当备份不存在），旧版仍可回退使用。新版读旧文件、旧版读新文件都能正常工作。
- **WebUI 显示版本号**：标题栏 brand 旁与登录页副标题都显示 `vX.Y.Z`，`document.title`
  同步；服务端新增 `GET /web/api/version`（无需鉴权，登录页即可取）。
- **WebUI 状态栏（对齐 TUI）**：输入框上方新增一行状态栏，显示
  `tokens(in/out) | 上下文% | 缓存命中% | tok/s | 模型 | 思考等级`，
  数据来自新增的 `GET /web/api/status`（运行中 0.7s、空闲 1.5s 轮询）。
  上下文百分比按「当前会话消息估算 / (窗口-预留)」计算并三色着色。
- **WebUI 发送开关（打断 / 排队）**：发送按钮上方新增开关，默认「打断」——
  等待期间发送的消息注入当前循环做实时纠偏（steer）；取消选择变为「排队」，
  消息排队到本轮结束后自动发送。状态持久化在 localStorage。

### 🐛 修复

- **WebUI 多会话串台**：原来 WS 事件（stream / tool_call / tool_result）不带会话归属，
  切到新会话后旧运行的流式内容会画到当前窗口里。现在服务端记录了运行归属的会话 id
  （`Server.runConv`），所有事件带 `conversation_id`，前端只渲染与当前打开的会话匹配的事件；
  同时：
  - `busy` 由全局布尔改为「正在跑的会话 id」，切到别的会话不再假忙碌；
  - 排队队列按会话 id 归属，只在本会话轮次结束时补发；
  - 服务端 `/web/api/steer` 校验归属，跨会话的纠正不会注入别人的循环（返回 `running:false`，
    前端改作新任务补发），避免 A 会话的纠正串进 B 会话。

### 🔧 其他

- **WebUI 会话列表显示最后活动时间并按时间倒序**：左侧会话项改为两行（标题 + 元信息），
  元信息行含最后活动时间与模式标签；时间按「今天 HH:MM / 昨天 HH:MM / 今年 M月D日 /
  更早 YYYY-MM-DD」智能格式化，列表在前端再按 `updated_at` 倒序兜底。
- **WebUI 状态栏补齐项目行（对齐 TUI）**：新增工作目录、git 分支（含 `✱改动数`）、
  MCP 状态（「已连/配置」）；`GET /web/api/status` 新增 `project` 字段，
  非 git 仓库时只显示目录与 MCP，MCP 未配置显示 `MCP -`。
- **`version` 提升到 v0.7.6**（`cmd/mizar/main.go`），Web UI 通过 `/web/api/version`
  与 `/web/api/me` 展示同一版本号。
- 新增单测：`internal/config/provider_test.go`（旧配置自动升级 / 收藏夹 CRUD / 名字推导）、
  `internal/server/webproviders_test.go`（version/providers/status 接口）、
  `internal/server/ws_conv_test.go`（跨会话 steer 归属校验）。
- 修复 `TestReleaseWithoutEmbedded` 在本机已释放 Zig 缓存时被幂等短路误判（测试内隔离 `MIZAR_ZIG_CACHE`）。

## [v0.7.5] — 2026-11-11

> 主题：**动手前先问清楚（`/grill`）+ 鼠标拖选即复制 + 状态栏跟着终端宽度走**。
> 三件事分别对应「怎么想」「怎么用」「怎么看」：拷问模式把需求问到没有歧义再动手，
> 拖选让复制不再依赖 Shift 或终端原生选择，状态栏按宽度自动折行、
> 并常驻显示当前处在哪个模式（以及 MCP 连接数）。

### ✨ 新增

- **`/grill` 拷问模式（默认提示词内置）**：动手前先把需求问到没有歧义，与 `/plan`（解决「怎么做」）
  互补、可叠加。预设提示词要点：先复述理解再提问；每轮最多 3 问且每题给 2~4 个编号选项
  （走 `ask_user_question`，用户点编号即答）；只问能改变结论的问题（目标/验收 > 非目标 > 约束 >
  失败回滚 > 权限），措辞命名类禁止问；每轮只挖一层；用户说「你决定」时给推荐+理由+影响面；
  **拷问期间禁止改代码**（只允许只读探查）；收敛条件为「能写出可验证的完成定义 / 用户说够了 /
  3 轮关键提问」，收敛后输出「确认清单 + 风险与默认假设 + 下一步建议」并停下等指令。
  `/grill status` 查看、`/grill off`（或 exit/退出/关闭）退出，`/grill <指令>` 自定义拷问重点。
- **`/plan` 明确了退出指令**：此前提示只说「调用 exit_plan_mode」，用户不清楚要不要自己敲工具名。
  现在 `Enter` 后的输出直接给出两条退出路径（审批时选 Approve 自动退出 / 随时 `/plan off`），
  计划模式的系统提示里也写明 `/plan off`、`/plan exit` 可直接退出；新增 `/plan status` 查看状态。
- **退出参数统一收口** `agent.IsModeExitArg`：`exit / off / stop / quit / end / close / 退出 / 关闭 /
  结束 / 取消` 全部识别为退出，避免用户按直觉打字却「又进入了一次」。
- **状态栏第一行常驻模式指示（三态 + 配色）**：
  `… │ 正常编码模式 │ …`（green）/ `计划模式（/plan off 退出）`（aqua）/
  `拷问模式（/grill off 退出）`（yellow）/ `拷问+计划模式（…退出）`（fuchsia）。
  默认的「正常编码模式」也显示——模式会让模型行为整体改变，没有常驻指示时
  用户只能从模型话术猜自己是不是还卡在某个模式里；配色让三种状态一眼可辨。
- **鼠标直接拖选即复制（不再需要 Shift+拖拽）**：左键拖动选择 → 松开自动复制到剪贴板，
  双击选整行、Esc 取消选区、拖到聊天区边界外自动滚动。实现要点：
  选区按**屏幕坐标**记录并按屏幕单元格取字（tview 的 uniseg 折行 + CJK 双宽自己再算
  必然对不上，差一列就少选一个字），高亮用 `AfterDrawFunc` 反色叠加（流式输出每 60ms
  全量重绘，塞进文本会被冲掉），内容滚动时按 `GetScrollOffset` 差值补偿选区。
  **`Shift+拖拽` 一律放行**给终端原生选择（鼠标上报模式下这是唯一的逃生通道），
  所以「要终端原生选择」的老习惯仍然可用。Windows 仍默认不开鼠标上报
  （ConPTY 会把鼠标事件误编码成字符），需 `MIZAR_MOUSE=1` 才启用拖选。
- **状态栏不再写死两行，按终端宽度自动折行**：新增 `measureRows`（借 tview 自己的
  排版结果量行数，避免自己实现 CJK 双宽/单词边界折行对不上）、`syncBarHeight`
  （行数变化才 `ResizeItem`，不触发整屏重排）。项目行与状态栏各自独立适配，
  宽度变化（终端缩放）由 `SetBeforeDrawFunc` 检测后重算；单条最多 3 行，
  且不超过终端高度的 1/6，防止极窄窗口把聊天区挤没。
- **`/mcp list` 快捷命令**（别名 `/mcp ls`、`/mcp status`）：列出所有已配置的 MCP server，
  含传输方式（http/stdio）、地址/命令、args、timeout 与**当前连接状态**（已连接/未连接）。
  连接是惰性建立的，因此明确提示「未连接 ≠ 不可用」；无配置时直接给出添加方式。
- **状态栏第一行显示 MCP 统计**：`📁 项目 ⎇ 分支 │ MCP 2/3 │ 会话 xxx │ 已运行 12m`，
  格式为「已连/配置」，实时读取运行时注册表，首次 `mcp_call` 握手后即更新。
- **`/templates` 输出补充具体可用占位符**：每个模板除名字与描述外，新增
  `参数:`（frontmatter 的 argument-hint）与 `占位:`（从正文提取的实际占位符，如
  `$1 ${2:-默认} ${@}`）两行；末尾给出占位符语法表、frontmatter 写法与模板目录。
  无模板时同样说明语法与放置目录。

### 🐛 修复

- **外部剪贴板工具可能挂住事件循环**：`xsel`/`xclip`/`powershell.exe` 在无显示服务
  （SSH、headless、WSL 未配 X 转发）时可能既不报错也不返回，而复制是同步调用 →
  界面冻死。现所有调用都带 2s 超时 + `cmd.WaitDelay`（后者是关键：工具 fork 出的
  子进程持有 stdin 管道时，光 kill 主进程 `Wait` 仍会挂住）。超时后只是这次不写
  系统剪贴板，内部缓冲与 OSC52 通路照旧可用。
- **拖选在抬起鼠标时死锁**：`MouseCapture` 本身运行在 tview 事件循环内，
  早期实现用 `QueueUpdateDraw` 请求重画会「自己等自己」。现返回 consumed=true
  交给 tview 自行重画（`AfterDrawFunc` 叠加反色），整条路径 0 阻塞
  （回归测试 `TestMouseDragEndToEndNotBlocking`）。

### 🔧 改进

- **模式开关现在会让 system prompt 缓存失效**：`PlanMode`/`GrillMode` 增加版本号，
  `Agent.SystemPrompt()` 按版本命中缓存。此前 Enter/Exit 不清缓存，退出模式后模型可能仍按
  「先出方案」的老提示运行（除非恰好触发了 `ReloadTools`）。
- 计划/拷问模式提示注入顺序固定为「拷问 → 计划」，需求没问清就不先出方案。
- 轮播提示语更新为「计划模式 · /plan … /plan off 随时退出」并新增拷问模式一条。
- `buildContextSection` 对 nil 模式控制器做保护（测试/嵌入场景可只开其中一个）。
- `prompts.Registry.List()` 改为按名字排序，`/templates` 多次输出稳定；
  新增 `Registry.Dirs()` 与 `Template.Placeholders()`。
- `engine.MCPRegistry` 新增 `Stats()` / `Connected()`（并发安全，供状态栏与 `/mcp list` 查询）。
- `clipboard` 新增 `peek()`（只读内部缓冲）——测试断言「刚复制的内容」不能被系统剪贴板干扰。

### 🧪 测试

- `internal/agent/grill_test.go`：拷问模式进出、`IsModeExitArg` 的十种退出写法、
  提示词与计划模式的注入顺序与缓存版本。
- `cmd/mizar/selection_test.go`（342 行）：屏幕坐标选区、CJK 双宽取字、双击整行、
  滚动补偿，以及 `TestMouseDragEndToEndNotBlocking`（SimulationScreen 端到端，
  断言抬起鼠标不阻塞事件循环）。
- `cmd/mizar/statusbar_wrap_test.go` / `statusbar_screen_test.go`：`measureRows`
  与 tview 实际排版一致、行数变化才重排、极窄窗口不挤掉聊天区。
- `cmd/mizar/mcp_list_test.go`：`/mcp list` 无配置 / 有配置 / 未连接三种输出。
- **`version` 提升到 v0.7.5**（`cmd/mizar/main.go`），`index.html` 版本徽章同步。

## [v0.7.4] — 2026-11-10

> 主题：**单个工具失败不再拖垮整个进程 + 读不了的东西自己造工具**。
> 起因是一份 WPS 导出的中文简历 PDF 读不出来 —— 排查发现 `read` 直接让 mizar
> 进程退出（Go 里 goroutine panic / 栈溢出是 fatal error，`recover()` 救不了）。
> 这一版把**所有**可能被不可信输入触发的崩溃面逐条堵上，重写了 PDF 解析，
> 并让 Agent 在「现有工具做不到」时有明确的降级阶梯（换语言 → 造工具 → 沉淀技能）。

### 💥 破坏性变更

- **`rsc.io/pdf` 依赖移除**，改为仓库内 `internal/pdftext`（BSD-3，内联上游 v0.1.1 源码并修复）。
  对外 API（`utils.ExtractPDF`）不变，签名与返回语义保持兼容。

### ✨ 新增

- **`tools/pdftext-zig`：纯 Zig 单文件 PDF 文本提取器**（2100 行，零依赖，约 256KB 静态二进制）。
  从零实现词法/语法分析、传统 xref 表与 xref 流（含 `/Prev` 链、`/XRefStm`）、
  ObjStm 压缩对象、页面树、`/Contents` 流数组、FlateDecode + PNG/TIFF predictor、
  Form XObject 递归、Type0/CID + Identity-H + ToUnicode CMap、CID 字宽 `/W`/`/DW`、
  水印 OCG 过滤。`zig build-exe pdftext.zig -OReleaseSmall` 一行构建，
  可交叉编译到 `aarch64-linux` / `x86_64-windows`。
- **`read` 的 PDF 解析采用双引擎**：优先外部 Zig 二进制（`MIZAR_PDF_ZIG` 或可执行文件
  同目录 / 源码树 `tools/pdftext-zig/pdftext` 自动探测），失败则回退内置 Go 解析器。
  实测单份 4 页简历 Zig 版 0.04s、Go 版 1.27s，输出内容一致。
- **系统提示词新增「能力不足时：换语言 / 造工具」降级阶梯**（`internal/agent/loop.go`）。
  明确规定：① 先看错误本身修参数；② 换系统里已有的 python3 / node / awk / jq / pdftotext；
  ③ 用内置 Zig 工具链自己造工具；④ 用 `skill_manage` 沉淀成技能。
  并加硬性要求：**禁止因为某个工具报错就宣称「做不到」**，至少试过 ②③ 再说；
  若仍失败须说明「试了什么、卡在哪、还差什么」。
- **两个随附技能**：`pdf-text-extract`（PDF 四级降级方案 + 常见坑对照表）、
  `build-tool-with-zig`（Zig 造工具流程 + 0.15+ API 陷阱表 + 防崩溃写法）。
- **回归测试矩阵**（7 个新测试文件）：
  `internal/utils/pdf_robust_test.go`（10 类畸形 PDF + 200 份随机变异样本，断言
  「要么返回文本、要么返回 error，30s 内必须返回」）、`internal/pdftext/robust_test.go`、
  `internal/utils/doc_robust_test.go`、`internal/builtins/robust_tools_test.go`、
  `internal/plugins/loader_robust_test.go`、`internal/jobs/jobs_robust_test.go`、
  `internal/agent/run_recover_test.go`。

- **`mizar -c` 续接最后一次退出的会话**（`cmd/mizar/main.go` + `internal/session/last.go`）。
  退出时（TUI / 经典模式 / `-task` 单次执行）把当前会话 ID + 所在作用域写进
  **会话根目录的唯一状态文件** `~/.mizar/sessions/last-session.json`（`{id, scope}`，
  原子写）；下次启动用 `-c`（或 `-continue`）即可续接该会话，无需记 UUID。
  **`-c` 续接的是「全局最后一次退出的会话」**——一份全局状态直接给出结果，与当前
  工作路径无关，并自动切换到该会话所在作用域。无记录时回退为新建会话；仅记录已落盘
  （有消息）的会话。旧版散落在 `<scope>/last-session` 的纯文本记录会被兼容读取。

### 🐛 修复

- **读畸形 PDF 导致 mizar 进程直接退出**。根因有两层：
  （1）`internal/pdftext` 里 `readArray` 把 `io.EOF` 当成普通元素反复 `append`
  → **死循环 + 内存无限增长**（未闭合数组 `[1 2 3` 即可触发，实测卡死 8s 以上）；
  （2）对象递归无深度限制，深层嵌套 → 栈溢出，这是 **fatal error，`recover()` 无效**。
  现已显式处理 EOF、加 `maxObjectDepth=64`、数组 100 万 / 字典 6.5 万 / 单 token 8MB 上限。
- **PNG/TIFF predictor 用 goroutine + `io.Pipe` 实现**：生产者端的 panic 无法被调用方
  `recover()` 捕获，畸形数据直接杀进程。改为同步实现，并加行宽 64KB / 累计 64MB 上限。
- **`Value.Reader()` 遇未知滤镜直接 `panic`**：一条坏流能让整份文档失败。改为返回错误
  reader，仅该流失败。Flate 解码失败也给出独立错误信息（不再与「不支持的滤镜」混淆）。
- **页面树 `/Kids` 自引用导致无限递归**：加深度 64 / 节点 20 万 / 单节点 1 万子项上限。
- **xref 字段可伪造**：`/W` 宽度校验 0~8、`/Size` 加 800 万条上限、`/Length` 单流 32MB、
  ToUnicode CMap 4MB 上限 —— 避免伪造字段触发巨量内存分配。
- **`plugins.Manager.CallCommand` / RPC 调用 / `jobs.Registry.Start` 后台任务 /
  `mcp.StdioTransport.readLoop` / `agent.Hooks.fire` / `agent.Agent.Run` 六处
  goroutine 内 panic 无兜底**，任一触发即整个进程退出。全部补上 `recover`：
  工具/命令/hook 转成 `error` 返回并继续，后台任务置 `errored` 状态，
  `Agent.Run` 作为唯一收口点额外落盘完整堆栈。
- **`utils.ExtractDOCX / ExtractXLSX / DescribeImage` 无 panic 兜底**：补 `recover`，
  并加 zip 单条目 64MB 上限（防 zip 炸弹）、XLSX 输出 5000 行 / 2MB 截断。
- **PDF 中文字体解出乱码**（WPS / iText 导出的简历普遍）：
  `ToUnicode` 在 PDF 里是 **Stream** 而原实现只认 `Dict`；`Identity-H` 没有解码器；
  CMap 只解析 `bfrange` 不解析 `bfchar`；`/Contents` 为流数组时按单流读报
  `stream not present`；Form XObject 内的文字完全不解析。逐条修复后
  4 份中文简历全部正常输出（此前要么报错、要么满屏水印串）。
- **康熙部首未归一**：部分 PDF 的 CMap 把常用汉字映射到 `U+2F00..U+2FD5`
  （如「大」→ `U+2F24`），显示异常且检索失效。`internal/pdftext` 与 Zig 版都加了
  214 个部首 + 全角数字字母的 NFKC 归一。

- **提问工具不再受 30s 工具超时限制，用户不回答就一直等**（`internal/plugins/loader.go` +
  `internal/builtins/ask.go` + `internal/builtins/plan_tool.go`）。此前插件管理器 `Call`
  对所有工具统一套 `maxExec`（30s），`ask_user_question` / `exit_plan_mode` 这类阻塞等待
  人类作答的工具会被直接判"tool execution timeout"——用户离开几分钟回来，题目早已过期、
  整轮失败。新增 `Tool.NoTimeout` 声明：声明该字段的工具执行不设上限，一直等到 `Run` 返回
  （退出路径仍由 TUI 的 ESC 取消任务负责）。`ask_user_question` 与 `exit_plan_mode` 已置位。
  新增 `TestNoTimeoutTool` 覆盖。
- **TUI 内容区鼠标滚轮失效**（`cmd/mizar/tui.go`）。滚轮事件原先交给
  `TextView.MouseHandler` 处理，它只改自己的 `lineOffset`，外部状态
  `userScrolledUp` 保持 `false`；而流式回复（60ms）、bash 实时输出（80ms）、
  屏幕看门狗每次 `renderAllDirect` 都会「不在底部就 `ScrollToEnd`」，把刚滚上去的
  视图立刻拽回底部 —— 观感就是「内容区滚轮完全没用」。现在 `MouseCapture` 自己
  接管滚轮（指针在聊天区内时），统一走 `scrollChat`：一格 3 行、维护
  `userScrolledUp`、到底自动恢复跟随。
  顺带修掉 `scrollChat` 的「到底」判据错误：原先拿 `row+delta >= 总行数` 比较，
  而 `row` 最大只能到 `总行数-视口高度`，条件永远不成立 → 下滚到底也不恢复自动
  跟随。改为与 `maxScrollRow()`（总行数 − 视口高度）比较。新增 `wheel_test.go`
  以 SimulationScreen 端到端覆盖：滚轮上滚、滚后重绘不被拽回、下滚到底复位跟随、
  指针在聊天区外不劫持。

### 🔧 变更

- **`docs/todo.md`** 补齐「健壮性加固」小节，按「位置 / 风险 / 处理 / 测试」四列
  列出全部加固点，便于后续审计。
- **等待态轮播提示语补充近期新功能**（`cmd/mizar/stream.go`）。等待模型响应时状态栏 /
  经典模式会每 4 秒轮换一条提示语，此前只讲长期特性（自举、插件热重载、会话压缩等），
  近期上线的能力一条没露。现在分成「长期特性」与「近期新增（v0.7.x）」两段，
  新增：`mizar -c` 续接全局最后退出的会话、交互提问、计划模式 `/plan`、会话目标 `/goal`、
  定时提醒、子代理委派 `delegate_task`、长期记忆、知识库 `kb_*`、状态栏项目行、
  鼠标滚轮平滑滚动 / Ctrl+L 清屏残留、Web UI + Server 多端接入、内嵌 Zig 工具链。
  新增 `stream_test.go`：断言提示语单行非空不重复，且覆盖这些近期功能关键词
  （新功能上线时同步更新该表，避免提示语长期停留在老特性上）。

## [v0.7.3] — 2026-11-09

> 主题：**让 ask 端到端可用 + 状态栏两行化**。此前的 ask_user_question 连续踩了三坑：
> 参数形状不符就整轮失败、题目与选项压根没画出来、回完编号按回车又**彻底卡死**
> （键盘全哑）。这一版把三处一并修掉，并给状态栏加了一行项目信息
> （路径 / 分支 / 改动 / 会话 / 运行时长）。

### 修复

- **回答 ask_user_question 后 TUI 卡死**（`cmd/mizar/tui.go`）。`submitInput` 整体运行在
  tcell 事件循环线程（InputCapture → Enter → submitInput），而回答分支用了
  `m.app.QueueUpdateDraw(...)`。tview 的 `QueueUpdate` 语义是「投递后**阻塞等待**回调在
  事件循环里执行完」，事件循环线程正在这里等自己 → 自死锁，表现就是「输入 1 回车后
  啥操作也不能做」。改为事件循环内直接 `addChatLine` / `renderAllDirect`。
  与 v0.7.2 的 Ctrl+L 自锁是同一个模式。
- **ask_user_question 此前两处「看不见 / 答不了」的修复也一并进入本版**（均在本版
  之前的开发提交里完成，二进制与 v0.7.3 同源）：
  1. **提问必失败：参数形状不匹配**（`internal/builtins/ask.go`）。工具 Description 里
     没写 `Args` 段，`ArgsSchema()` 兜底成 `{args: string}`，模型只能猜参数形状，一次
     不符就整轮失败。现在补全 Description 的 Args 说明，并新增 `parseQuestions` 宽容
     归一化（裸数组 / `{questions:…}` / `{args:…}` / 字符串化 JSON / 双层包装都能吃下），
     缺 `id` 自动补序号、`title`/`text` 兼容为 `question`；报错文案改为给出正确调用示例，
     不再只说「不合法」让模型原样重试。
  2. **题目与选项不显示 + 5 分钟固定超时**（`cmd/mizar/tui.go`）。提问块被拼在
     `m.textView.SetText()` **之后**，追加的内容永远不会被绘制，用户看不到题目自然
     无法作答 —— 移到 `SetText` 之前并抽成 `renderAskPrompt` 纯函数便于单测；同时去掉
     `askViaChat` 的 5 分钟 deadline（超时会静默返回空答案让模型自行决策，人在忙时几分钟
     才回来看一眼，题目刚被看到就已过期）。退出路径只剩「作答」与「ESC 取消任务」。

### 新增

- **状态栏第一行：项目信息**。显示 `📁 codes/mizar  ⎇ main ✱3  │ 会话 a1b2c3d4  │ 已运行 12m`：
  - 路径只取末两级，家目录前缀折叠为 `~`；
  - git 分支（detached 显示短 SHA）+ 未提交改动条数（干净时不显示）；
  - 会话短号、进程运行时长；
  - 路径放不下时**只对目录段做横向滞动**，分支/会话/时长固定不动；窗口末端对齐路径末尾
    并停留，保证**项目名（末端）始终能被完整看清**；
  - git 命令只在启动与任务结束时各跑一次，渲染只读缓存（状态栏高频重绘不能跑命令）。
- `cmd/mizar/applyAnswer` 抽成纯函数承载「推进答案 / 生成 payload」，便于单测覆盖多问题逐问推进。

### 测试

- `ask_deadlock_test.go`：AST 扫描断言 `submitInput` **同步路径**不得出现
  `QueueUpdate`/`QueueUpdateDraw`（`go func` 内允许），把这次事故的不变式锁进 CI；
  另覆盖单问/多问/重复作答的答案推进。
- `project_info_test.go`：项目行渲染、`shortDir` 末两级、时长格式、真实 git 仓库采集，
  以及 `windowPath` 的「每帧不超宽 + 末端一定完整可见 + 滚动时带 … 前缀」。
- `internal/builtins/ask_test.go`：`parseQuestions` 的各种宽容形状（裸数组 / 包装 /
  字符串化 JSON / 缺 id 补序号）。
- `cmd/mizar/ask_render_test.go`：`renderAskPrompt` 渲染出编号选项、`questions` 原始
  JSON 为空时回退用已解析的 `qs` 渲染（避免单问题场景渲染成空白）。
- `version` 提升到 **v0.7.3**（`cmd/mizar/main.go`）。

## [v0.7.2] — 2026-11-06

> 主题：**Windows 交互四连修**。v0.7.1 的两处修复在 Windows 实机上仍能复现，
> 这一版把根因补全：滚轮仍然会误取消（泄漏序列被 ConPTY 拆批到达，90ms 窗口等不到）、
> 粘贴多行文本时输入框「一个字一个字地蹦」（每个字符都触发一次全文扫描 + 全屏重绘），
> 以及**方向键变成 `[D` / `[A`**（终端把原始 VT 序列逐字符送上来，tview 只认 Key）、
> **聊天区残留文字擦不掉**（绕过 tcell 的直写 + CellBuffer 宽度落后）。

### 修复

- **Windows 滚轮仍会误取消任务（v0.7.1 遗留）**。v0.7.1 用「Esc 挂起 90ms，等紧跟的
  坐标序列」来识别泄漏，但 ConPTY 把一次滚轮的泄漏序列拆成多条 win32 输入记录分批
  flush，批次间隔可达几十到几百毫秒，90ms 内等不到 `[` 就当成「用户真按了 Esc」→
  照样取消任务。现在三层兜底（`cmd/mizar/esc_guard.go`）：
  1. Windows 常规确认窗口 90ms → **300ms**；
  2. 只要最近 3 秒内见过泄漏序列（`escLastJunkAt`），确认窗口自动放宽到 **1.2s**，
     且到点时若仍在泄漏就直接放弃取消——宁可让用户再按一次，也不误杀正在跑的任务；
  3. Windows 上 Esc 取消改为**两段式**：第一次 Esc 只提示「再按一次 Esc 取消任务」，
     2.5 秒内再按一次才真正取消。滚轮即使漏判成 Esc，最多出现一行提示，绝不停任务。
     可用 `MIZAR_ESC_CONFIRM=0` 关掉（退回单键取消）。
- **粘贴多行文本「一个字一个字地蹦」**。Windows 的 tcell `EnablePaste` 是空实现
  （没有 bracketed paste），粘贴的每个字符都是独立 `KeyRune`；tview 对每个字符都要
  `TextArea.replace()` → 触发 `changedFunc`（本程序里是 `GetText()` 全文 + `Fields`）
  → 事件循环再 `draw()` 一次全屏（逐行 `WriteConsole`）。几百字就是几百次全文扫描
  加全屏重画，长文本要等很久。现在新增 `cmd/mizar/paste_burst.go`：
  - 与上一按键间隔 < 8ms 判定为粘贴，开始**攒批**；攒批中 < 40ms 的后续字符
    （含粘贴来的换行）继续并入，用户手打（≥30ms）不会误并；
  - 空闲 30ms 后把整段**一次性** `SetText`——`changedFunc` 只跑一次；
  - 攒批期间用 `pasteSkipScreen`（包一层 tcell.Screen）吞掉 `Show()`，并用
    `SetBeforeDrawFunc` 跳过 `root.Draw()`，每键只剩一次内存层 `Clear`；
  - 落盘后用 `QueueUpdateDraw` 重画一次；单次攒批上限 1MB / 2s 兜底防冻结；
  - 快捷键（Alt+K/J、Ctrl+U/D 等）到达时先落盘再立即生效，不会被并入缓冲。
  Unix 有 bracketed paste（一次 `EventPaste` 整段送），默认不启用攒批；
  `MIZAR_PASTE_BURST=1/0` 可强制开关。

- **输入框里方向键变成 `[D` / `[A`（Windows）**。部分 Windows 终端/ConPTY 组合
  不会把方向键翻译成 tcell 的专用 Key，而是把原始 VT 序列逐字符送上来：
  左箭头 = `ESC [ D`。tcell 拆成三个事件（KeyEsc、`'['`、`'D'`），tview 只认 Key，
  于是 `[D` 被当成普通文本塞进输入框；Home/End/Delete/F 键、Ctrl+方向键、
  Alt+字母也一并失效。现在新增 `cmd/mizar/esc_seq.go`：在 InputCapture 最前面
  把 ESC 开头的字符按 ≤120ms 的间隔拼回序列，命中已知编码就合成真正的按键
  （`ESC[A/B/C/D`、`ESC[H/F`、`ESC[1~`…`ESC[24~`、`ESC[1;5C` 带修饰键、
  `ESC O A`…、小键盘 `ESC O q`→`1`、`ESC` + 单字符 → Alt+字符）；
  命中 ConPTY 泄漏的鼠标序列（`ESC[<…M`、`ESC[M…`、`ESC[…M`）则整段吞掉并记录
  「最近在泄漏」；**认不出或半截超时的序列一律按原文补回输入框，绝不吞用户输入**。
  单击 Esc 行为不变（任务运行中仍走两段式确认；未运行时窗口到期后照常交给 tview
  收提示条，代价是 ~130ms 延迟）。Windows 默认开启，`MIZAR_ESC_SEQ=0` 可关闭。

- **聊天区出现「擦不掉的残留文字」**（Windows 尤其明显，屏幕右半边/上半区多出
  几行旧文字）。两类成因都是「有东西绕过 tcell 写终端」，tcell 认为那些格子还是
  自己画的，增量重绘永远不去覆盖：
  1. **绕过 tcell 的直写**：标准库 `log`（插件 hook 报错、供应商持久化失败、
     定时提醒……）写 stderr；`fmt.Printf`（定时提醒横幅）写 stdout；以及 OSC 52
     剪贴板序列 `\x1b]52;c;…` 直写 stderr。现在进入 TUI 后（`cmd/mizar/tui_output.go`）：
     标准 `log` 全部改道诊断日志（不丢信息、不上屏）；定时提醒改走聊天区；
     OSC 52 在 TUI 下不再写（由内部缓冲 + 系统剪贴板承担）。
  2. **CellBuffer 宽度落后于终端实际宽度**（窗口调整后 ConPTY 没送 resize 记录、
     tview 未重排）：此后每次 draw 只覆盖左侧，右侧永远保留上一次更宽窗口的内容。
     新增屏幕看门狗（`cmd/mizar/screen_watchdog.go`）：每 2s 比对 `screen.Size()`，
     变化即整屏强制重画；另在「空闲 ≥5s 且距上次重画 ≥10s」时也重画一次兜底
     （任务运行中/流式输出/拷贝模式一律不打扰）。
  3. **手动兜底**：`Ctrl+L` 或 `/redraw` 随时强制整屏重画（`resyncScreen` =
     重建内容 + `ForceDraw` + `Screen.Sync()`）。任务结束时也会自动 Sync 一次。
- **Ctrl+L / `/redraw` 触发整屏重绘时自锁，TUI 彻底无响应**（`cmd/mizar/tui.go`，
  与 v0.7.3 那次 ask 自死锁同一模式，此处是它第一次出现）。tview 的
  `Application.QueueUpdate` 语义是「投递后**阻塞等待**回调执行完」（`updates <- …` 后
  `<-ch`）。Ctrl+L 的 InputCapture 与 `/redraw` 的 `submitInput` 本身就跑在事件循环
  线程里，它们经 `tuiRequestResync` 再调 `QueueUpdate` —— 事件循环正卡在该回调内，
  永远回不到 `select` 消费队列，双方互等即成死锁：键盘全哑，只能杀进程。
  修复：按调用来源拆成两个入口，语义显式化 —— `resyncRequest()`（事件循环线程内同步
  重绘，tview 允许在直接事件处理与 queued update 中调用 `ForceDraw`）与
  `requestResyncFromGoroutine()`（非事件循环线程，如看门狗，才投递更新队列），
  重绘/排队入口做成可替换字段（`resyncScreenFn` / `queueUpdateFn`）便于测试注入。

### 测试

- `TestSizeChanged` / `TestResyncScreenRebuildsContent` / `TestResyncScreenNilSafe` /
  `TestPasteSkipScreenSyncPasses` / `TestTUIOutputDisciplineRedirectsLog` /
  `TestResyncScreenWatchdogStops`
- `resync_deadlock_test.go`：证明事件循环内请求重绘立即返回、goroutine 路径仍投递队列
  （锁住「Ctrl+L 自锁」这条不变式）。
- `TestEscSeqArrowLeft`（复现 `[D` 问题）、`TestEscSeqAllArrowsAndNav`（16 种编码）、
  `TestEscSeqCtrlArrowModifiers`、`TestEscSeqAltLetter`、`TestEscSeqLeakSwallowed`、
  `TestEscSeqUnknownKeepsInput`、`TestEscSeqArrowWhileIdle`、
  `TestEscSeqTruncatedFlush`、`TestEscSeqDecodeEnabledFor`
- `TestPasteBurstMergesIntoOneWrite` / `TestPasteBurstNewlinesKept` /
  `TestPasteBurstHotkeyNotSwallowed` / `TestPasteSkipScreenSuppressesShow` /
  `TestPasteBurstEnabledFor` / `TestPasteBurstGapWindows`
- `TestEscLeakBroadensWindowOrSuppresses` / `TestEscConfirmTwoStageWindows` /
  `TestEscConfirmExpires` / `TestEscConfirmEnabledFor`；
  原 `TestEscJunkWindowConstant` 改为按平台断言（Windows 窗口必须宽于 Unix）。

## [v0.7.1] — 2026-11-06

> 主题：**手感修复**。不改功能，只让两个天天会碰到的交互不再烦人：
> Windows 滚轮不再误取消任务，长任务跑着的时候输入框不再发涩。

### 版本

- `version` 提升到 **v0.7.1**（`cmd/mizar/main.go`），主页 `index.html` 版本徽章与
  最新动态同步（`/checkupdate` 读的就是这两处）。

### 变更

- **发布资产一律 xz 压缩**：内嵌 Zig 工具链后未压缩产物 126/119/168 MB，
  上传到 GitHub 时经常被 RST 或触发「60 秒无数据」超时。现在 `make release-xz`
  构建后自动 `xz -T0 -6`（→ 74/68/110 MB），CI workflow 也只上传 `.xz` 并清理
  release 上同名的裸二进制。下载后 `xz -d` 即可。

### 修复

- **Windows 滚轮不再误取消任务**：ConPTY 会把泄漏的鼠标事件还原成字符流
  （`ESC[<35;66;61M`），tcell 把它开头的 `ESC` 当成真正的 Esc —— 于是在聊天区滚
  一下滚轮就显示「任务已取消（当前步骤结束后停止）」，观感像按了 Esc 暂停。
  现在 Esc 先挂起 90ms 确认：紧跟坐标序列（含 tcell 合成的 `Alt+[`）则整段吞掉、
  任务继续跑；确认没有序列才真正取消（`cmd/mizar/esc_guard.go`）。
- **长任务运行时输入框卡顿**：密集的后台输出会让聊天区每 60~100ms 全量重绘一次。
  现在 ① 最近 30 条消息的 Markdown 渲染结果按内容缓存，不再每次重跑 glamour；
  ② 状态栏「上下文占用」按消息条数缓存，不再每次遍历全部消息重算 token；
  ③ bash 实时输出重绘合并，队列里最多一次待处理刷新。
- 模型选择器 `j`/`k` 移动方向与注释/测试不一致（j 向下、k 向上）。

### 性能（长任务运行时输入框不再发涩）

- **Markdown 渲染结果按内容缓存**：任务运行中聊天区每 60~100ms 全量重绘，
  此前每次都重跑 glamour。基准实测 30 条 2KB 消息 **52.7ms/次 → 1.28ms/次**，
  稳态（缓存命中）整体 `renderAllDirect` **0.49ms**。
- **状态栏「上下文占用」按消息条数缓存**：500 条消息下 **4.82ms → 1.4µs**（3455x）。
- **全量重绘请求合并**（`renderPending` 原子标记）：钩子/流式/bash 三路来源不再各自
  排队，事件循环里最多一个待处理重绘；spinner 也不再与重绘争队列。
- **性能回归测试**：`TestRenderPerfBudget`（稳态 <10ms 硬门槛）、
  `TestStatusBarCacheEffect`（断言缓存生效并打印倍数）、
  `TestRenderRequestCoalescing`，以及 `BenchmarkRenderAllDirectCold/Cached`。

## [v0.7.0] — 2026-11-05

> 主题：**把「计算」和「编译」都装进一个文件**。两条新路径（Zig→wasm 计算内核、
> 内嵌 Zig 工具链）指向同一目标——内网离线机器上，除了拷一个二进制，什么都别装。
> 全程保持 `CGO_ENABLED=0`、纯静态单文件、跨发行版（CentOS 7 / glibc 2.17）部署。

### 版本

- `version` 提升到 **v0.7.0**（`cmd/mizar/main.go`）。主页 `index.html` 的版本徽章同步
  （`/checkupdate` 读的就是这个 badge）。

### 发版矩阵（每个二进制只带自己那份归档）

| 产物 | 大小 | 内嵌 Zig 归档 |
|---|---|---|
| `mizar-linux-amd64` | 126 MB | `zig-x86_64-linux-0.17.1.tar.xz`（55 MB） |
| `mizar-linux-arm64` | 119 MB | `zig-aarch64-linux-0.17.1.tar.xz`（51 MB） |
| `mizar-windows-amd64.exe` | 168 MB | `zig-x86_64-windows-0.17.1.zip`（96 MB） |

不内嵌 Zig 的裸二进制为 **74 MB**（tar.gz 23 MB）。

### 升级提示

- Zig 归档属构建产物，`internal/zigboot/zigdist/` 已被 `.gitignore` 忽略；
  **未内嵌时二进制照常构建**，只是 `/zig` 会提示未内嵌。
- 发版请用 `make release`（自动按平台重排 `zigdist/`），不要手工往目录里塞三个包——
  否则任何架构的二进制都会多背 100 MB。
- 运行时只释放到 `~/.cache/mizar/zig/<平台>/`，**不写 `/usr/local/bin`、不建系统软链接**；
  需要 PATH 里敲 `zig` 自行 `export PATH=...`。

### 详细变更

### ✨ 新增（形态 A 补齐 + 形态 B 脚手架）

- **形态 A 补齐**：插件现在可以通过宿主函数 `wasm_invoke` / `wasm_invoke_b64` /
  `wasm_kernels` 调用任意符合「通用 ABI」的 Zig wasm 内核（`internal/engine/wasmhost.go`），
  不再局限于内置的 `count_tokens`/`bigram`。搭配 `extensions/wasm_demo.ts` 示例插件与
  `internal/plugins/wasm_demo_test.go` 端到端测试（含旧版宿主缺失时的降级验证）。
- **形态 B 脚手架**：`/zig new-mcp <dir>` 生成零依赖 Zig MCP server 骨架
  （按行 JSON-RPC 2.0，已实现 `initialize`/`tools/list`/`tools/call`，含 `echo` 与
  `hostname` 示例工具）；`/zig new-wasm <dir>` 生成 wasm 内核骨架。两者内嵌在
  `internal/zigboot/templates/`，离线可用。
- **文档**：`docs/zig-plugin-forms.md` 对比两种形态，并逐层解释「Zig 二进制为什么不能
  像 .ts 插件那样热加载」以及 `/mcp reload` 为何是「重编译 + reload」级别的近似热加载。

### ✨ 新增（内嵌 Zig 工具链 + `/zig` 命令：内网现场编译）

- **`internal/zigboot`**：把官方 Zig 归档用 `go:embed` 内嵌进二进制，运行时按需释放到 `~/.cache/mizar/zig/<平台>/`。目标机拷一个二进制即可**现场编译 C/Zig**（`zig cc` 也是 C 编译器），产物是独立可执行文件，再由 `bash` 工具以 `exec` 调用——**不涉及 cgo，`CGO_ENABLED=0` 与纯静态单文件部署模型不变**。
- **原子解压**：先解到 `<目标>.tmp`，校验 `zig` 可执行文件存在且置可执行位后再 `rename` 覆盖。避免中途失败留下半个 zig 被幂等短路误判为「已就绪」（实测踩过：EOF 中断后残留残次文件）。
- **`/zig` 命令**：`/zig` 看状态（版本/是否内嵌/是否已释放/缓存路径）、`/zig init` 释放（幂等，`-f` 强制重放）、`/zig path` 打印路径、`/zig clean` 清运行时缓存。
- **`scripts/fetch-zig.sh`**：按架构下载官方归档，**缓存优先**（`~/.cache/zig`，命中且 shasum 校验通过则不联网，内网友好）。支持 `--embed`（复制进仓库供内嵌）、`--arch`、`--version`、`--offline-check`、`--clean`。
- **`make zig-fetch / zig-embed / zig-clean`**：构建期辅助目标。归档目录 `internal/zigboot/zigdist/` 被 `.gitignore` 忽略（构建产物，约 55~60 MB）；**未内嵌时二进制照常构建**，只是 `/zig` 提示未内嵌。
- **一包一架构：每个二进制只嵌自己那份 Zig**。`go:embed all:zigdist` 是目录级的，无法按 `GOARCH` 条件排除，两个归档同时存在会让任何架构的二进制都多背 50 MB。新增 **`scripts/zigdist-select.sh`**（`make zig-select PLAT=...`）在每次构建前重排 `zigdist/`；`make release` 自动串好：linux/amd64 只嵌 `x86_64-linux`、linux/arm64 只嵌 `aarch64-linux`、windows/amd64 只嵌 `x86_64-windows`。另加 `make release-amd64 / release-arm64 / release-windows` 单平台目标。
- **Windows 也支持**：`.zip` 归档走 `archive/zip` 解压（与 `.tar.xz` 同一套剥顶层目录逻辑，`zig.exe` 落在解压根）。顺手修掉 `zip.NewReader(strings.NewReader(string(data)))` 白拷一份 95 MB string 的浪费，改用 `bytes.NewReader`。
- **不污染系统 PATH**：只释放到 `~/.cache/mizar/zig/<平台>/`，**绝不写 `/usr/local/bin`、不建系统级软链接**（内网常多用户/无 sudo/受限容器，且可能并存多个 Mizar 版本）。需要直接敲 `zig` 时自己 `export PATH=...` 即可。释放目录可用 `MIZAR_ZIG_CACHE` 整体改址（也用于测试隔离——早前 `go test` 并行跑不同包时，`Clean` 会撞上正在解压的 `.tmp` 报 `directory not empty`）。
- **为什么不是随包带 gcc**：内网机器自带 gcc 常很老（CentOS 7 为 4.8.5），且交叉编译产物会绑定编译机 glibc 版本；「产物为独立进程、exec 调用」让 **glibc 天然一致**（现场编现场跑）。Zig 单包自带 C 编译器与各版本 glibc stub，一个包覆盖全平台交叉（`zig cc -target x86_64-linux-gnu.2.17`）。

### ✨ 新增（Zig→wasm 计算内核基础设施）

- **`internal/wasmkern`**：在进程内运行 Zig 编译的 WebAssembly 计算内核。运行时用 wazero（**纯 Go，无 cgo**），因此 `CGO_ENABLED=0`、纯静态单文件、跨发行版部署、Windows 交叉编译等前提**全部不变**。实测二进制增量 +2684 KB（67.85 → 70.47 MB，+3.86%），Windows/arm64 交叉编译均正常。
- **内嵌 + 惰性编译 + 实例池**：`.wasm` 用 `go:embed` 随二进制发布，运行时无需外部文件；编译结果进 `CompilationCache` 多实例共享；模块实例放 `sync.Pool`（wazero 实例非并发安全）。冷启动实测 2–4ms，单次调用固定开销约 3µs。
- **两段式调用 API**：`Load(data)` 一次写入线性内存 + `CallLoaded(fn, ptr, len)` 反复计算，避免大输入重复拷贝。线性内存按 64KiB 页自动扩容，已测 4MB 级输入。
- **`kernels/count_tokens.zig`**：与 Go 参考实现逐字节同口径的 token 估算内核（CJK 按字符、其余 4 字符/token），含 UTF-8 解码与边界码点处理，产物 6.3 KB。
- **宿主函数接入**：`count_tokens` 现在优先尝试 wasm 内核，失败自动回退纯 Go，功能零风险。
- **`make zig-kernels`**：重编内核的辅助目标。产物已提交，**正常构建/发布不依赖 zig**。
- **开关**：`MIZAR_WASM_KERNEL=force` 强制走 wasm、`=0` 全部禁用。

### ✨ 新增（`bigram` 分词内核 + 记忆检索批量打分）

- **`internal/wasmkern/bigram.zig`**：零分配 bigram/整词分词内核（11.9 KB）。token 以 `(offset,len)` u32 对输出，指回线性内存里的输入缓冲区，不复制内容；去重 + 停用词过滤在内核内的「代际戳」哈希表完成（每次调用只 `cur_gen++`，不清表），语义与 `memory.ts` 的 `tokenize()` 逐 token 一致。
- **修复内核静态数据边界 bug**：`kernel_data_end()` 原先只覆盖两张哈希表，漏算了排在后面的 `cur_gen` / `inited`，导致 Go 侧写输入时把它们踩掉——表现为**第一次调用正常、之后每次返回 0**（并发场景全失败）。现改为对所有全局变量取最大值，并加了回归测试。
- **`internal/engine/memscore.go`**：新增两个纯函数宿主函数
  - `mem_tokenize(text)`：按 memory 插件规则分词并用空格拼接（CJK unigram+bigram、ASCII 整词、停用词过滤、去重）
  - `mem_score(query, docs)`：对一批记忆的 tokens 列**批量**打分，一次跨边界返回分数数组
- **`memory.ts` 改造**：`mem_write` 的 tokens 生成走 `mem_tokenize`，`mem_search` 的打分循环走 `mem_score`；宿主函数缺失时自动降级回本地 `tokenize()`/`similarity()`，老宿主上行为不变。
- **开关统一**：`MIZAR_WASM_BIGRAM` 的判定收敛到 `wasmkern.BigramAvailable()`，宿主与上层只有一个真相来源。新增 `MIZAR_WASM_VERIFY=1` 做内核/Go 交叉校验。

### 📊 实测结论（记忆检索打分）

2000 条真实记忆（每条 tokens 约 120 字符），查询「中文分词记忆检索的性能测试」（i7-10700）：

| 路径 | 耗时 | 分配 |
|---|---|---|
| goja 里逐条 `similarity()`（改造前） | **102 ms** | 372k allocs |
| 宿主函数 `mem_score` 批量打分（改造后） | **10.8 ms** | 4.2k allocs |

**9.4×，且收益来自「把循环搬出 goja」而不是 wasm。**

分词两条路径对比（同一算法，纯 Go vs wasm 内核）：

| 输入规模 | 纯 Go | wasm 内核 |
|---|---|---|
| 1 段（约 120 字） | 9.5 µs | 37.6 µs |
| 3 段 | 28 µs | 69 µs |
| 10 段 | 79 µs | 127 µs |

**任何尺寸下内核都更慢**——要把整段输入写进线性内存再读回 span，两次拷贝的开销超过 Go `for range string` 的切分。因此 `memTokenize` 默认走纯 Go，内核仅在 `MIZAR_WASM_BIGRAM=force` 时启用（用于对照与压测）。

### 📊 实测结论（避免误判，记录在此）

「把纯计算下沉到 wasm 一定更快」是错觉。同一算法三方对比（i7-10700）：

| 实现 | 100KB 混合文本 | 说明 |
|---|---|---|
| goja 里 JS 循环（插件现状） | **95.4 ms** | 831556 allocs，真痛点 |
| wasm 内核 | **368 µs** | 比 goja 快 **259×** |
| 纯 Go 原生 | **137 µs** | 比 wasm 还快 2.7× |

- 跨边界调用 + 线性内存拷贝的固定成本（约 5µs/次）在小输入上完全吃掉语言差距：9 字节输入纯 Go 13.8ns vs wasm 5.2µs（差 370×）。
- 因此 `count_tokens` **默认走纯 Go**（`wantKernel()` 默认 false），wasm 通路仅在 `force` 模式下用于验证与压测。
- 真正的收益场景是「goja 里的重计算」——那是 **259×** 的差距。后续候选内核（`seg_cut` 大词典分词、严格 JSON 校验）须先用 `bench_test.go` 量化 Go 侧确实慢再下沉。

### 🧪 补充实测（wasm 除启动外的影响面，详见 [docs/zig-wasm-eval.md](zig-wasm-eval.md)）

回答「独立 wasm 是不是只慢在启动」这个问题——**不是**。逐项实测：

| 影响面 | 实测 | 严重度 |
|---|---|---|
| 单次调用 | 纯 Zig 原生 1.42 µs / 纯 Go 7.70 µs / **wasm 16.5 µs** | 🔴 慢 2–5× |
| 边界成本占比 | 空调用 132 ns + `mem.Write` 30B 9 ns，只占 16.5 µs 的 **0.8%** | — |
| 批量 2000 条 | wasm 96.6 ms vs Go 56.1 ms（**1.72× 慢**），但分配 18.3k vs 338k（**少 18×**） | 🔴/取tradeoff |
| 内存 | 单实例线性内存 **1152 KB**；64 并发池化峰值 ≈ 70 MB | 🟡 |
| 延迟稳定性 | 稳态 23 µs → `runtime.GC()` ×2 → **首次 2.06 ms** → 回 15 µs | 🟡 |
| 实例化 | 全新 runtime+实例化 **2.45 ms/次**（`CompilationCache` 省编译但省不了实例化） | 🟡 |
| 可调试性 | 无 Go 栈、pprof 全归 `wasmcall`、dlv 不能单步、改逻辑须重编 | 🔴 |
| 能力边界 | `wasm32-freestanding` 无 IO/无线程/栈受限/无 SIMD | 🟡 |
| 安全 | 越界写触发 trap（不再静默踩内存） | ✅ 唯一硬收益 |

**关键结论：16.5 µs 里只有 0.14 µs 是跨边界，剩下全是 Go 侧封装搬运成本**——
为安全封装付的胶水钱比 wasm 调用本身贵 100×。所以换内核写法救不了，
要么接受、要么别在这条热路径上用。

因此 `bigram` / `count_tokens` 内核**默认走纯 Go** 的决策经得起数据检验：
wasm 该用在「不可信计算 + 低频 + 单次 >10ms」的窄交集里（如用户上传的
沙箱计算逻辑、大词典分词），而不是每次记忆检索都跑的热路径。

### 📝 备注

- `cmd/mizar` 的 `TestModelPickerMoveKeysHandled` 在改动前后**均失败**（`k 后选中 = "m3", want m1`），与本变更无关，属既有问题。

---

## [v0.5.9]

### ✨ 新增（`!` 本地 bash 直执行）

- **输入框以 `!` 开头即本地 bash 直执行**：命令不经模型、不触发工具调用，`bash -c` 运行（30 秒超时，stderr 合并到 stdout），结果与错误都展示出来。
- **命令与输出纳入对话历史**：写入 `agent.Initial` 与会话文件（user=`!cmd`、assistant=`$ cmd\n<输出>`），下一轮模型能看到这次操作，可以基于结果继续推理。CLI / TUI 两条路径都覆盖。
- **TUI 异步渲染**：命令立即以 user 角色显示，输出以 `cmd` 角色异步追加（`cmd` 角色保留原始换行，不按 markdown 重排）。
- **空命令保护**：单独输入 `!`（或 `!   `）提示用法，不执行任何东西。
- **典型用途**：`!ls -la`、`!git status`、`!cat config.json | head -20`、`!df -h` 等快速查环境的命令；需要模型基于输出推理时直接在下一条消息里发任务即可。
- **banner 提示同步**：TUI 启动提示新增「本地 bash：!开头直接执行」一行。
- **实现**：`cmd/mizar/helpers.go` 新增 `runUserBash`（`bash -c` + 30s 超时 + env 继承）与 `buildBashEchoContent`（命令回显统一格式）；`cmd/mizar/interactive.go` 经典 readline 分支 + `cmd/mizar/tui.go::submitInput` 顶部拦截（在 `!` 判断里 `return`，避免被后续路径当成任务或 steer 注入）。

---

## [v0.5.8]

### ✨ 改进（Alt+C 拷贝模式重做）

- **支持跳行选不连续行**：`↑/↓` 移光标 → `v/空格` 标记/取消当前行（`✓` 显示）→ 跳到另一行再 `v` 累加，`y` 复制所有标记行。之前必须连续区间。
- **范围选区显式激活**：`r` 进入范围模式（锚点=当前行），`↑/↓` 扩展连续选区，`y` 复制。`y` 不再误触发范围复制——必须显式按 `r`，避免一按就把整屏复制走。
- **状态栏立即刷新**：复制成功后前后各调一次 `statusBarDirect()`，不再等下一帧。
- **↑↓ 不再误改输入框**：拷贝模式下 ↑/↓ 交给 `copyMove`，不触发历史浏览。
- **Ctrl+Q 统一复制**：输入框有选区时复制选区，无选区时复制最近一条 AI 回复（与 Alt+L 同路径）。
- **banner 提示更新**：复制粘贴行改为「Alt+C 拷贝模式 / Alt+L 复制最近回复 / 输入框 Ctrl+Q 复制 Ctrl+V 粘贴」。

---

## [v0.5.7]

### 🐞 修复（空工具名导致上游 11133）

- **根因**：模型丢失 `tool` 字段且 args 里无法猜出工具时，旧实现仍继续执行并把 `ToolCallRef{ID, Name:"", Args}` 写进历史；编码层原样发出 `tool_calls[].function.name == ""`，上游一律拒绝——workbuddy 回通用 `11133`（根因被网关吞掉）、stepfun/agnes 回 `tool_calls.function.name is required`。
- **源头拦截**（`agent/loop.go runOneToolCall`）：空工具名且猜不出时不再往下走，直接注入「第 i/n 个工具调用缺少工具名」纠正提示让模型重发。与既有空参数兜底同形态（普通 assistant 文本 + user 纠正，不标 `KindToolCall`，避免触发另一类 `tool calls and tool results do not match` 400）。
- **编码层兜底**（`llm/openai.go`）：`encodeToolCallMsg` 过滤空名调用（无法表达则不声明）；`pairedCallIDs` 同步排除空名调用，否则其结果会以孤立 `role:"tool"` 发出。
- **信息不丢**：空名调用对应的工具结果降级为普通 user 文本，历史仍可读。
- **测试**：`internal/llm/empty_toolname_test.go`（空名不发 / 混合场景只保留合法调用 / 结果降级不丢失）、`internal/agent/empty_toolname_test.go`（循环内不写空名 `ToolCallRef` 且注入纠正提示）。

### ✨ 新增（自定义 User-Agent）

- **`/config user_agent <字符串>`**：设置自定义 User-Agent，立即生效并持久化到 `~/.mizar/config.json` 的 `user_agent` 字段（支持含空格，如 `/config user_agent MyApp/1.0 (contact: me@example.com)`）。
- **清除**：`/config user_agent -`（或 `reset`/`default`）恢复 Go 默认 UA，并同步落盘。
- **全路径覆盖**：`internal/llm` 的 6 处出站请求统一经 `applyUA` 注入（ChatWithTools 非流式/流式、AIChat、AIChatStream、Chat、SummarizeMessages），未设置时不覆盖 Go 默认。
- **加载/同步**：启动时从配置注入；`/reload` 重新应用；`/save`、`/provider`、`/model`、`/apikey` 的持久化段同步 `user_agent`，不会因改其它项而丢失。

### 🐞 修复（压缩阈值）

- **`/config context_window` 改小窗口后压缩阈值不同步**：补齐与启动一致的 `KeepRecentTokens` 下限兜底（≥500），避免 keepRecent 过小导致压缩后仍超阈值、反复触发。

---

## [v0.5.6]

### ✨ 新增（`/checkupdate` 版本检查）

- **`/checkupdate`**：从项目主页 `https://icefairy.github.io/mizar/` 抓取最新版本号与更新内容，与当前版本比对后给出结论。
- **只提醒不自动更新**：明确告知用户需自行替换二进制，命令本身不下载、不修改任何文件。
- **三种结论都有明确输出**：发现新版（含标题 + 正文摘要 + 下载地址）、已是最新、本地版本更新（开发版）。
- **降级安全**：网络不可达、HTTP 非 200、站点结构变更导致解析不出——一律返回友好提示并附站点地址，绝不静默也不影响其他功能。
- 实现零新依赖：仅用 `regexp` 解析站点固定的两个位置（`class="badge"` 徽章、最新动态首条 `<h3>`+`<p>`），20 秒超时保护。

---

## [v0.5.5]

### ✨ 新增（`/chat` 直连对话）

- **`/chat <内容>`**：不注入系统提示词、工具定义、技能索引、会话历史，只把这句话直接发给当前模型，沿用当前 **模型 + 思考等级**。适合临时问答、模型自检、对照「无提示词」下的原始回答。
- **不污染会话**：不走 `Agent.Run()`、不读也不写 `a.Initial`、不落盘。纯旁路，聊完即忘。
- 实测对照：`/chat 你知道自己是什么系统吗？` → 模型回答自身原生身份（混元 / 腾讯），而非 Mizar，确认提示词注入为零。

---

## [v0.5.4]

### ✨ 新增（上下文自愈）

- **上下文溢出自动自愈**：当 `context_window` 配置得比模型真实上限大时，任何消息都会持续撞 400（最大上下文超限），此前只能手工删会话。现在检测到溢出后按 **10% → 20% → 40% → 60%** 递进裁剪并自动重试，最多四档；裁剪顺序为「超大工具结果（>4000 token，置占位保留调用配对）→ 最老的消息」，`system` 与最新消息永远保留。
- **自愈结果落盘**：裁剪后写入一条 `{"type":"compaction","emergency":true,...}` 记录，下次 `Load` 直接从保留起点重建上下文——用户退出再进来不会重新撞一次 400。原始消息一行不删，导出/查看仍是完整历史。
- **界面明确提示**：裁剪时输出「⚠ 上下文超限：已临时裁剪 N% 历史消息（保留 M 条）」，不静默降级。

### ✨ 新增（压缩持久化）

- **压缩记录落盘（对齐 pi 的 CompactionEntry）**：此前压缩摘要只存在于进程内存，会话文件仍是全量历史，导致**每次续接都重新压缩一遍**、压缩成果跨进程归零。现在压缩发生时追加一条 `{"type":"compaction","summary":...,"first_kept_index":N,"tokens_before":M}` 记录，加载时重建为「摘要 + 保留范围 + 压缩后新增消息」。
- **原始对话不丢**：压缩是**追加记录**而非改写历史，JSONL 中每一行原始消息都保留；新增 `Store.LoadRaw()` 供导出/诊断读取完整历史。
- **旧会话向后兼容**：无 `type` 字段的行仍按普通消息解析，存量会话无需迁移。

### 🔧 工具链

- **`--no-mcp`**：跳过 MCP registry 初始化，`mcp_call` 不可用（对齐 pi 的 `--no-mcp`）。
- **工具禁用支持 glob**：`SetDisabledTools` 接受 `mcp__redis__*`、`*` 等通配符，一次关掉某个 MCP server 的全部工具。
- **摘要输出预算跟随模型上限**：`EffectiveSummaryTokens` 取代硬编码 1500（默认 1500、封顶 8000、取模型 output limit 一半），修掉推理型模型把预算耗在 reasoning 上导致 `generation hit the token cap` 的问题；新增 `config.max_output`。

---

## [v0.5.3]

### ✨ 新增（时间感知）

- **会话消息带时间戳**：`~/.mizar/sessions/**/*.jsonl` 每条消息新增 `timestamp`（RFC3339 毫秒，本地时区），在 `Store.Append` 单点自动补写，所有调用方（TUI / interactive / `-task`）零改动；已设置则不覆盖。Web UI 会话（`~/.mizar/webui.json`）同步增加 `ts`，旧数据加载时继承会话创建时间兑底，消息气泡展示时间（当天只显时分，跨天带日期）。
- **模型能感知时间间隔**：长会话常常隔一天才回来继续，此前模型看不到任何时间信息，容易把隔天续接当成刚才的连续对话。现在 `Agent.Run` 每轮注入一条 system「当前实时时间」作为准确基准；历史最后一条消息距现在超过 **1 小时**时额外插入【时间提示】，显式说明已过去多久（如「3 天 2 小时」）并提示不要假定上下文连贯、涉及时效/文件状态/服务状态先重新核实。

### 🔧 设计取舍

- 当前时间**不进** `SystemPrompt()`：那里有系统提示词缓存且属于 prefix cache 区，逐轮变动会打穿缓存。改为作为增量追加在 system 之后。
- 注入只作用于本次请求的 msgs 副本，**不写回** `a.Initial`，避免时间提示逐轮累积。
- 短间隔（< 1h）静默：一问一答是常态，逐条提醒只是噪声。
- 无时间戳的旧会话不编造提示，行为与之前完全一致（存量会话无需迁移即可续接）。

---

## [v0.5.2]

### 🐛 修复（工具调用配对断裂 → 上游 400）

- **长会话中途 400「tool calls and tool results do not match」**：部分上游（实测 codebuddy，错误码 11148）严格要求每个 `tool_calls` 都有 `role:"tool"` 回应。触发路径是两条**纠正提示**分支——工具参数为空（`args` 为 `""`/`{}`）、`respond` 缺 `text`——它们注入的 assistant 消息被误标为 `tool_call` 却**没有调用记录、也没有工具结果**，编码层又从内容里还原出一个调用，于是发出「有调用无结果」的非法序列。
- **根因修复**：这两处纠正提示不再标记为工具调用（它们是提示，不是调用）。
- **编码层兜底不变式**：新增配对预扫描，**只有确实会收到结果的调用才写入 `tool_calls`**；反向孤儿调用降级为纯文本，绝不发出孤儿调用。旧会话（工具结果缺 `tool_call_id`）按出现顺序回退配对，不再整段降级丢上下文。
- **兼容存量会话**：26 个历史会话文件存在同类残留，修复后无需手工清理即可正常续接（57 个会话全部校验通过）。

### 🐛 修复（/model 选择器按键）

- **按 Enter 无反应、清单不消失**：选择器按键判断排在「Enter 发送」之后，而选择器打开时输入框已被清空 → 发送空消息被直接忽略，既不确认也不关闭。现已前置到所有 Enter/↑↓ 处理之前（含粘贴换行防护与历史浏览），`↑↓` 不会再被历史浏览吃掉，`Esc`/`q` 也能正常关闭。
- 选择器确认时命令注册表不可用不再 panic，改为明确报错。

---

## [v0.5.1]

### ✨ 新增（/model 上下键选择器）

- **TUI 下 /model 直接弹清单**：旧版只打印清单、还要手打一遍模型全名（长名字错一个字符就是 404）。现在输入 /model 后台拉取清单并弹出选择器，**↑/↓ 或 j/k 移动、Enter 确认、Esc/q 取消**；当前模型标 `*`，光标初始就落在当前模型上，超长清单有滚动提示。
- **唯一前缀匹配**：/model <名称> 支持少打几个字符的模糊匹配；歧义时宁可不切。
- 经典 readline / Web UI / `-task` 模式行为不变（无参仍打印清单）。

### 🐛 修复（TUI 渲染）

- **/help 换行丢失**：命令输出是纯文本清单却被塞进 markdown 渲染（glamour），被按段落重排合并换行、把 `<name>` 当 HTML 标签吞掉。命令输出改用独立 `cmd` 角色渲染（不走 glamour）。
- **末尾几行丢色**：正文里的 `[...]`（如描述里的 `[args]`）被 tview 当颜色标签解析，重置颜色状态后后续行全部变默认色（清单是随机序，所以丢色范围不固定）。user/bot/cmd/err/tool 正文统一 `tview.Escape` 后再上色。
- **两个非法 tview 色名**：`cyan`/`magenta` 不是合法色名，工具行/状态栏分隔符/等待进度一直渲染为默认色，已改为等价的 `teal`/`fuchsia`。

### 🔧 改进

- **token 估算非 CJK 从 4 字符/token 收敛到 3.5**（对齐 pi）：4 会低估 ASCII 密集内容（日志/JSON/源码）的 token，导致压缩触发偏晚、请求撞上下文上限。
- **/model 配置写入失败不再静默**：原来只 log 仍返回成功（切换成功但没落盘，重启静默回退），现在返回错误。

---

## [v0.5.0]

### ✨ 新增（插件启用/禁用/重载）

- **插件级启用/禁用**：新增 `/list_plugins`（列出插件及状态：✅ 已加载 / ⛔ 已禁用 / ⚠️ 加载失败）、`/disable_plugin <名>`（立即卸载并持久化到 `~/.mizar/extensions/.disabled.json`）、`/enable_plugin <名>`（取消禁用并加载）、`/reload_plugins`（重载全部，已禁用的保持禁用）。
- **持久化禁用清单**：禁用状态写入插件目录下的 `.disabled.json`，重启后依然生效；`/list_plugins` 支持省略扩展名（`memory` → `memory.ts`）。
- **用途**：一个二进制可同时满足多种记忆后端——内置本地 SQLite 版开箱即用，需要与其它 agent 共用记忆时，`/disable_plugin memory.ts` 换成自己的（如 HMEM 版）即可。

### ✨ 改进（记忆插件自托管化 + HMEM 版内置）

- **`memory.ts` 改为自托管 SQLite**：数据存在本地单文件 `~/.mizar/memory/mem.db`，**零外部服务、零依赖**，随二进制发布即用。此前是 HMEM C/S 版，离不开独立部署的 HMEM Server，不适合随包发布。
- **内置 HMEM 服务端版 `memory_hmem.ts`**：连接 [HMEM Server](https://github.com/icefairy/hmem_hermes_agent)（向量+关键词混合检索、反思引擎、知识图谱），实现**多 agent 共用一套记忆**。默认**禁用**（需自建服务），用 `/disable_plugin memory.ts` + `/enable_plugin memory_hmem.ts` 切换。两个插件导出同名 `mem_*` 工具，同时启用会冲突——加载器会打印冲突警告。
- **中文分词检索**（SQLite 版）：中文按**二元组（bigram）**切分 + 单字，英文/数字按整词，过滤停用词；用「覆盖率 75% + 精确度 25%」加权打分（按 token 长度加权），返回相似度最高的若干条（**默认 3 条**）。工具：`mem_write`/`mem_search`/`mem_list`/`mem_get`/`mem_delete`/`mem_stats`/`mem_clear`。
- **新增宿主函数 `env(name)`**：插件可读环境变量定位 `HOME`，不再硬编码 `/root`（`db.ts`、`image_vision.ts`、`memory_hmem.ts` 均用）。

---

## [v0.4.9]

### ✨ 新增（Markdown 渲染补全）

- **表格**：支持 GFM 表格（`| a | b |` + 分隔行），含左/中/右对齐（`:---`/`:--:`/`---:`）、表头样式、斑马纹、横向滚动。
- **删除线** `~~x~~`、**高亮** `==x==`、**图片** `![alt](url)`。
- **任务列表** `- [ ]` / `- [x]`（渲染为勾选框）。
- **嵌套列表**：无序/有序列表支持缩进嵌套（含混合嵌套）。

### ✨ 新增（内置插件与技能随二进制发布）

- **内置资产自动释放**：`assets/` 下的默认插件与技能用 `go:embed` 内嵌进二进制，**首次运行时自动释放**到 `~/.mizar/extensions` 与 `~/.mizar/skills`。**只补缺、不覆盖**（已存在的文件一律跳过，保护用户修改）；`--no-assets` 可关闭。
- **内置数据库插件 `db.ts`**：PostgreSQL / MySQL / SQLite 常用增删改查——`db_conn`（连接配置管理）/`db_tables`/`db_schema`/`db_query`/`db_exec`/`db_insert`/`db_update`/`db_delete`/`db_count`/`db_close`。连接信息由用户或其他技能提供（`~/.mizar/db_connections.json` 或内联 dsn）。`db_update`/`db_delete` 强制 `where`（防全表误操作）。
- **内置图片识别插件 `image_vision.ts`**：多模态模型识别图片（通用版，从 `~/.mizar/config.json` 读配置）。
- **内置技能**：`handoff`（交接）、`memory`（全局记忆）、`database`（数据库操作）。

### ✨ 改进（技能支持子目录）

- **技能加载支持子目录布局** `<name>/SKILL.md`（可携带 `references/` 等附属文件），与顶层单文件 `<name>.md` 兼容；同名时子目录优先。此前 `skill_manager` 工具按子目录写入，加载器却只认顶层文件——现在两者一致。

---

## [v0.4.8]

### ✨ 改进（Agent 模式过程展示）

- **工具调用分组折叠**：Agent 模式一轮对话现在组织为「用户提问 → 工作过程（默认折叠）→ 最终答复」三部分。思考、工具调用、工具结果全部收进「工作过程」分组，摘要栏显示步数（如「工作过程 · 7 步」），点击展开查看。最终答复独立成气泡，便于快速定位。
- **紧凑单行展示**：工作过程内每条工具调用压缩为单行（工具名 + 参数预览，超长省略），结果也只显示单行预览，不再产生大片空白。
- **去除空气泡**：工具返回空白内容时不再渲染空的「工具」「结果」气泡。

### 🐛 修复

- **多行内容挤成一行**：用户发送的带换行消息在气泡内被折叠为空格挤在一起；现用户消息气泡 `white-space: pre-wrap`，换行正常保留。

---

## [v0.4.7]

### ✨ 新增（Web UI 体验增强）

- **侧栏锁定常驻**：侧栏新增 📌 按钮，锁定后 PC 端侧栏常驻不被自动收起（状态存 localStorage）。
- **暗黑 / 明亮主题切换**：顶栏 🌙/☀️ 按钮一键切换，CSS 变量实现；首次访问跟随系统偏好，选择持久化。
- **快捷参数行**：输入框上方新增「模型 + 思考等级」快捷行，改完即时保存生效，无需进设置面板。
- **最大历史条数设置**：新增 `max_history`（默认 50），限制**普通对话模式**最多发送的历史消息条数，避免长会话无限追加导致出错；**Agent 模式不受此限制**（走完整工具循环）。
- **Markdown 渲染**：对话条目支持各级标题（h1-h6）、代码块（带语言标签 + 独立复制按钮）、行内代码、粗体/斜体、列表、引用、链接、分隔线。
- **逐条复制**：每条消息（用户与 AI）均有「复制」按钮；代码块另有独立复制按钮。

### 🎨 改进

- **消息左右对齐**：代表用户的「我」靠右，代表 AI 的「开阳」靠左。
- **输入框 5 行高度**：输入框默认 5 行，超出纵向滚动；全站滚动条美化（细圆角、主题配色）。

### 🐛 修复

- **思考框光标一直闪烁**：有思考的模型输出时，思考块的光标在正文开始后仍持续闪烁，且发新对话也不消失。现在正文开始即停止思考块光标，本轮结束清除全部光标状态。

---

## [Unreleased]

### 💥 破坏性变更

- **移除 `todo_write`，保留 pi 式 `todo`**：两者此前**同时注册**（`todo, todo_write`），语义不同（整表替换 vs 动作式 API）、状态各自独立、`/todos` 只读后者——模型随机选一个，造成待办状态与实际展示不一致。现只保留 `todo`（list/add/toggle/clear，状态随会话持久化并回放重建）。依赖 `todo_write` 整表替换语义的场景请改用逐项 `add`/`toggle`。

### ✨ 新增

- **Windows 恢复鼠标支持（滚轮滚动 / 拖选复制 / 右键粘贴）**：此前 Windows 默认关闭鼠标上报
  ——tcell v2.8.x 在 ConPTY 下会把鼠标事件双重编码成字符泄漏进输入框（`[<35;66;61M…`），
  且序列以 ESC 开头会被误判成「取消任务」（见 `platform_input.go` 注释）。
  - **根因已消除**：升级 `tcell v2.8.1 → v2.13.10`。新版在 Windows 上改用 terminfo 屏 +
    win32-input-mode，输入走 VT 字节流解析，X10/SGR 鼠标序列由 `inputProcessor` 正确还原为
    `EventMouse`；Windows Terminal 也把鼠标作为标准 VT 序列回传。故**各平台默认开启鼠标**，
    体验与 pi 等 agent 一致。
  - **保留全部兜底**：万一碰到仍会泄漏字符的老终端，`esc_guard.go` 吞掉泄漏序列（滚轮不误杀）、
    `esc_seq.go` 整段吞掉、Windows 的 Esc 取消默认两段式确认。
  - **新增 `/mouse` 命令**（`cmd/mizar/mousecmd.go`）：`/mouse` 查看状态、`/mouse on|off|toggle`
    立即切换并持久化到 `config.json` 的 `mouse` 字段；启动时恢复。仍支持 `MIZAR_MOUSE=0/1`。
  - 关闭鼠标后自动提示改用终端原生拖选 + `Ctrl+Shift+C/V`，键盘 `Alt+C` 拷贝模式与 `PgUp/PgDn` 不受影响。
  - 顺带修：`registerTUISetMouse` 在屏幕未装配（单测/Run 之前）时不碰 Application，
    避免 tview `QueueUpdate` 在事件循环未启动时永久阻塞（曾导致 `/mouse` 测试挂死）。

- **跨平台 shell 适配（Windows 命令行兼容性）**：此前 `bash` 工具、目标门禁（QualityGate）、
  TUI 的 `!` 前缀命令都硬编码 `bash -c` / `sh -c`，在 Windows（以 PowerShell 启动、未装
  WSL/Git-Bash 的机器）上直接 `exec: "bash": executable file not found`，AI 侧表现为「命令全挂」。
  现新增 `internal/shell` 包统一选择执行器：
  - **Unix**：`bash` → `sh`
  - **Windows**：`pwsh.exe`（PowerShell 7）→ `powershell.exe`（系统自带 5.1）→ `cmd.exe`
  - 可用环境变量 `MIZAR_SHELL` 覆盖（如 `MIZAR_SHELL=C:\Program Files\Git\bin\bash.exe` 走 Git-Bash）
  - **为什么优先 PowerShell 而非 cmd**：cmd 只有极简批处理语法（无变量表达式/无对象管道/错误处理弱），
    模型输出的稍复杂命令几乎必然失败；PowerShell 语义完整、Win10+ 系统自带，模型先验知识也更充分。
    cmd 仅作最后兜底。
  - **PowerShell 用 `-EncodedCommand`（base64/UTF-16LE）**：绕开 Windows 命令行参数二次转义，
    命令中含双引号、换行、中文、`&` 时不再被拆坏。
  - **输出编码统一 UTF-8**：PowerShell 前导 `[Console]::OutputEncoding=UTF8`、cmd 前导 `chcp 65001`，
    减少中文输出乱码。
  - **CLIXML 噪声清理**：`powershell.exe` 的错误流被重定向到管道时会序列化成
    `#< CLIXML … <S S="Error">…</S>`（难读且耗 token）。`shell.CleanOutput` 把其中的错误文本
    抽出、反转义成普通 `ERROR: …` 行，bash 工具与 `!` 命令的输出都经过它。
  - **退出码透传**：PowerShell 不把原生程序（git/go/npm）的退出码当作自身退出码，命令失败也返回 0。
    追加后置语句 `if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }` 修正，AI 不再误判成功。
  - **插件 `shell_exec` 同样走平台 shell**：`HostFuncs.ShellExec` 在 `main.go` 里接线为
    `shell.Command`，插件在 Windows 上不必再依赖 bash。
  - **Windows 门禁超时整树终止**：`configureGateCmd`（windows）改用 `taskkill /T /F`，避免 PowerShell/cmd
    派生的子进程拖住输出管道导致超时失效。
  - **系统提示与工具描述随平台自适应**：稳定层新增「命令行环境」一节，`bash` 工具 Description 指向它，
    提示模型按当前执行器（PowerShell / cmd / POSIX）写命令，Windows 上不要写 bash 专有语法。
  - **`/shell` 命令（手动切换执行器）**：平台自动顺序不总合适（老脚本只认 cmd、装了 Git-Bash 想走
    POSIX、公司策略删了 PowerShell…），此前只能设环境变量 `MIZAR_SHELL`。现在：
    - `/shell` 查看当前执行器（含来源：自动探测 / `MIZAR_SHELL` / `/shell` 手动）与本机可用清单
    - `/shell <名字|路径>` 切换，如 `/shell cmd`、`/shell pwsh`、`/shell C:\Program Files\Git\bin\bash.exe`
    - `/shell auto` 恢复平台自动探测
    - 切换后**立即用探针命令验证**（`echo mizar-shell-ok` / `Write-Output mizar-shell-ok`），
      shell 起不来回显 ⚠ 而不是让 AI 后面才发现命令全挂；切换成功持久化到 `config.json` 的
      `shell` 字段（重启后仍生效），并刷新系统提示让模型改用对应语法。
    - 选择优先级：`/shell` 手动 > `MIZAR_SHELL` 环境变量 > 平台自动探测。

- **诊断日志（排查「任务莫名中止/卡死/退出」）**：新增 `internal/diag` 包，把关键事件落盘到 `~/.mizar/logs/mizar-YYYYMMDD.log`（单文件超 8MB 自动停写）。默认开启（TUI 下 stderr 就是终端，诊断信息不能写那儿）；`MIZAR_DIAG=0` 或 `config.json` 的 `"diag_log": false` 可关闭。日志标签与埋点：
  - `[tui ]` 启动参数/日志路径、TUI 进入与退出（含 `app.Run()` 的 error）、**ESC 取消的按键到达**
  - `[agent]` 每次 `Run` 的开始与结束（ok / aborted / err）、循环内两处 abort 检查点命中
  - `[llm ]` 请求失败（含 `aborted=` 标志）、流结束状态（`chunks` / `finish_reason` / content 长度）
  - `[panic]` agent 任务 goroutine 的 panic 全栈（此前 TUI 下 panic 会被 tview 恢复屏幕后重新抛出，终端上完全看不出发生了什么）
  排查「任务突然停住」的三步：看 RUN 开始后有无 `run end`（无则进程/gstack 卡住或崩溃）；看 `[tui ] ESC 收到`（用户/终端误发取消）；看 `[llm ] 流结束` 的 `finish_reason`（提前断开=上游/网络问题）。

- **非 `stop` 结束的 LLM 回复不再让循环空转**：`finish_reason` 为 `length`/`content_filter`/缺失时，不再直接返回裸文本，而是与正常路径一样包装为控制协议 JSON（或原样透传已提取的工具调用）。此前这种回复会被 agent 循环的 `parseCallJSON` 判为「无法识别的控制指令」→ 注入纠正提示、白耗一轮（弱模型/输出被截断时常见，表现为任务莫名停顿）。这条不变式（`wrapReply=true` 且内容非空 → 输出必须可被 `parseCallJSON` 消化）现收敛到单一共享函数 `wrapReplyJSON`，四条路径（流式 / `ChatWithToolsCtx` / `ChatWithTools` / `ChatStream`）共用，避免再次漂移；`finish_reason` 退化为纯诊断信息写入 `[llm ]` 日志。`wrapReply=false`（插件直连 `AIChat`/`AIChatStream`）与裸 `Chat`（AuxLLM 的 GoalLoop judge / BackgroundReview 需直接 `json.Unmarshal`，插件 `llm_chat`）一律不包装，保持原样返回。另补上两个漏写 `finish_reason` 的流式测试夹具字段（真实 SSE 必带，此前它们实际跑在「无 finish_reason」的异常分支上）。

### 🐛 修复

- **`/handoff` 交接文档信息太少（连当前任务都没写）**：`writeHandoff` 原先只写 git 分支/状态/提交记录 + 用户备注，**完全不包含会话内容**——新会话读完只知道「代码处于什么状态」，不知道「刚才在干什么、试过什么、下一步做什么」——而这恰恰是交接文档的核心。现新增会话上下文层（放在文档最前）：
  - **当前任务**（用户反馈缺失的那项）：`Agent` 新增 `currentTask` + `SetCurrentTask`/`CurrentTask`，`Run` 开始时记录——此前 `a.Initial` 只在 Run **结束后**才追加，运行中执行 `/handoff` 无从得知当前在做什么
  - **最近对话与工具轨迹**：最近 40 条消息，含工具调用（`🔧 工具 \`参数\``）与结果（`↳ 摘要`），新会话能看到「试过什么、结果如何」
  - **待办清单**（pi 式 todo）与**会话目标**（存在时）
  - 长工具输出折叠为单行并按 600 字符截断，避免单条消息撑爆文档

- **模型在长会话后退化为纯文本（发「继续」一条就结束）**：这是根因最深的一处。mizar 把工具交换历史一律压成 **普通文本** 发给 LLM：
  ```text
  assistant content={"action":"tool",...}     ← 文本，不是原生 tool_calls
  user      content=工具结果: {...}              ← 文本，不是 role:"tool"
  ```
  模型看到的历史是「有人一直在念 JSON」，它会**模仿这种模式**——用文字描述而不真的发 tool_call（实测：长会话后 `finish="stop"`、`toolCalls=0`、内容里写 `<tool name=...>` 或「我用 bash 直接写入」）。
  现对齐 pi agent（其 `convertToLlm` 原样透传 `toolResult`，provider 层再转成 `role:"tool"` + `tool_call_id`）：新增 `llm.encodeMessages`，**全程用 OpenAI 原生字段**：
  - assistant + `KindToolCall` → `content`(仅前导说明文字) + `tool_calls[]`(id/type/function)
  - `KindToolResult` → `role:"tool"` + `tool_call_id` + 结果正文（剥掉 `工具结果: {...}` 包装）
  - **孤儿结果保护**：历史被 `-history N` 截断时开头可能落在一条工具结果上，而 OpenAI 严格要求 `role:"tool"` 必须回应前面的 `tool_calls`（否则 400）。这类孤儿（含旧会话缺 `ToolCallID` 的）**降级为普通 user 文本**——保留信息又不违反协议。实测截断后的真实会话，修复前会发出 11 条 `role=tool`（全部孤儿，必然 400），修复后为 0。
  - 旧会话兼容：缺 `ToolCalls` 字段时从 `ToolName`/`ToolArgs` 或 `Content` 里的 JSON 回退，并分配稳定的合成 ID。

- **`-session` 恢复会话时历史不显示（要发一条消息才出现）**：`newTuiModel` 已把 `a.Initial` 的历史填进 `m.lines`（恢复逻辑本身正确），但 `Run()` 的初始渲染只 `SetText(banner())`，把 `m.lines` 抹掉了。于是用户必须发一条消息、触发 `renderAllDirect` 后才看到历史。现 `Run()` 改为调用 `renderAllDirect()`（它不访问 `m.app`，在事件循环启动前调用是安全的）。

- **模型输出「未闭合 XML 工具调用」时任务提前结束**（实测于 Windows 会话 idx134/136）：模型的真实输出是 `<tool name="bash">{"command":"…"}` —— **只写开标签、没有 `</tool>`**，JSON 参数本身完整，尾部甚至串出 `</system>`。旧模式1 正则 `<tool\s+name="([^"]+)">([^<]+)</tool>` 有两个硬条件不满足：① 必须出现 `</tool>`；② args 内**不能含 `<`**（`[^<]+`）。而真实 args 是 bash 命令，必含 `<<'EOF'` / `<#` 等。结果解析 0 个 → XML 被当纯文本 → 循环视为「任务完成」→ 一条回复就结束。
  现改为**逐候选提取 + JSON 完备性校验**：从头找 `<tool name="x">`，用 `json.Decoder` 吃下第一个完整 JSON 对象（`InputOffset` 即边界），成功即成调用——无需 `</tool>`，也不受 args 内 `<` 影响。同时保留 arg_key/arg_value 与 reply 分支。

- **模型输出 XML 工具调用时任务提前结束（一条回复就停）**：`IsToolCallText` / `ExtractActionJSON` 只认 JSON，完全不知道 XML 的存在，于是 LLM 层的 `wrapReplyJSON` 把 `<tool name="read">…</tool>` **包成了 `reply`** → 循环当成「任务完成」→ 立即返回，用户看到 XML 标签原文、工具根本没执行。实测于 Windows 会话（模型原生 tool_calls 与 XML 文本协议混用时会触发）。
  - `IsToolCallText` 增加 XML 形态识别，**复用 `extractActionXML` 而非另写正则**（两套判定必然漂移，正是本 bug 的根因）
  - `ExtractActionJSON` 增加 XML 分支，把 `<tool>` / `<reply>` **归一化为等价协议 JSON**，使 `wrapReplyJSON` 与循环共用同一套解析
  - 顺带修：`<reply>答案</reply>` 此前会被包成 `{text:"<reply>答案</reply>"}`，标签原样显示给用户

- **模型一轮发的多个工具调用被静默丢弃**：`toolCallsToText` 只取 `tcs[0]`（`callRequest` 是单数结构），其余工具调用直接丢弃且无任何痕迹——**模型的写操作会凭空消失**。OpenAI 原生 `tool_calls` 本就是数组，模型一轮并行发多个调用是合法行为。现已端到端支持按出现顺序依次执行：
  - **解析层**：新增 `ExtractAllActionJSON`（提取文本里全部控制 JSON，保序）与 `parseCallJSONs`（批量解析）；`ExtractActionJSON`/`parseCallJSON` 保留为「取首个」的兼容入口。
  - **LLM 层**：`toolCallsToText` 输出 `calls` 数组携带全部调用（按顺序），并**冗余保留** `tool`/`args` 单数字段携带首个——只认旧字段的读取方（如 subagent）不受影响。
  - **循环层**：`Run` 把工具执行段抽为 `runOneToolCall`，按序执行 `calls`；`respond` 与终止型工具出现时立即收尾并**跳过后继调用**，参数校验失败/guard 提醒则中断本批进入下一轮。单数字段（旧协议 / XML / bare）仍走兼容路径。

- **`ChatWithToolsCtx` 漏用 `wrapReplyJSON`**：上一轮收敛时漏了这一处，它仍手写包装（且注释引用已改名的 `parseCallJSON`）。现统一走 `wrapReplyJSON`。

- **模型“只宣布不执行”导致任务停滞**：实测连续三轮（会话记录 idx 116/118/122）模型只输出“我重写为纯注册表清理方式”这类预告就结束本轮——`action=reply` 在循环里就是“任务完成”，于是用户只能反复发“继续”，长任务实际停滞。根因是系统提示把“汇报进展”和“宣布任务完成”归到了同一个 `respond` 出口。现提示词明确区分：① 要动手就先把工具调用发出去；② `respond` 只用于回答提问或真正完成时交付；③ 明确反例。

- **`reason`（边做边说）从未被提示词告知**：mizar 的协议其实早就支持“文本 + 工具调用同一轮”——`toolCallsToText` 把模型同一轮的 `content` 写入协议 JSON 的 `reason` 字段，TUI 也会展示（`ToolIntro()` / `ctx.Reason`），但系统提示从未提及，模型无从知晓。现补上说明，并明确“只有说明文字、没有工具调用的那一轮会被当成任务结束”。

- **`reason` 无长度上限**：`reason` 接收模型整轮文本且不限长，既浪费 token，又让弱模型更容易在这个转义字符串里写畸形 JSON。现按 rune 截断到 500 字符（不切汉字）。

- **Windows 上「没按键却突然任务已取消」+ 输入框乱码**：根因是 `EnableMouse(true)` 在 Windows 上要求 conhost 向宿主终端请求鼠标上报，而 ConPTY 的 win32-input-mode 存在双重编码缺陷（microsoft/terminal#15083、#16343），鼠标移动/滚轮被还原成字符流灌进控制台输入缓冲；tcell 的 ConsoleScreen（`ReadConsoleInputW`，无 VT 序列解析）把它们当普通按键交给 tview → 输入框出现 `[<35;66;61M...` 乱码，且序列以 ESC 开头，被误判为用户按下 ESC → 无辜触发「任务已取消（当前步骤结束后停止）」。现 Windows 下默认不启用鼠标上报，整条链路断开；复制粘贴改用终端原生能力（拖选 + `Ctrl+Shift+C/V`、右键菜单），键盘侧 `Alt+L` / `Alt+C` 拷贝模式不受影响，聊天区滚动仍可用 `PgUp`/`PgDn`。需要鼠标的用户可设 `MIZAR_MOUSE=1` 强制开启。
- **Windows 粘贴多行文本被逐行提交**：tcell 在 Windows 上 `EnablePaste` 是空实现（无 bracketed paste），粘贴多行时换行符变成裸 Enter，导致半截内容被发送。现增加粘贴换行防护：毫秒级连发的 Enter 判定为粘贴换行（插入换行而非提交），人手打字间隔（≥8ms）仍正常提交；`MIZAR_PASTE_GUARD=0` 可关闭。
- **粘贴带 `@` 的文本被误解析成文件引用**：`resolveAtRef` 原先取行内最后一个 `@` 并把其后整段文字当路径，粘贴密码（`p@ssw0rd`）、邮箱（`user@example.com`）会被改写成「读取文件 xxx」。现对齐 pi 的边界规则：① `@` 必须处于 token 边界（行首或前一字符是空白/标点），词内 `@` 一律不解析；② 裸路径需真实存在或带路径形态（含 `/`、`./` `../` `~/` 开头）才解析；③ 显式前缀 `@cmd:` `@tool:` `@file:` `@read:` `@dir:` 表达明确意图，照旧解析；④ 带空格路径用 `@"my file.txt"` 引号形式；⑤ 引用后的自然语言不再被吞掉。补全侧同步只在边界处触发，粘贴密码不再弹候选。

---

## [v0.4.1] — 2026-09-04

### ✨ 新增

- **TUI 拷贝模式（任意区域复制）**：`Alt+C` 进入/退出，↑↓/PgUp/PgDn 移动光标，`v`/空格 标记选区起点，`y` 复制到剪贴板（内部缓冲 + OSC52 + xsel/xclip），`q`/Esc 退出。进入后暂停流式重绘避免闪烁。
- **一键复制最近一条 AI 回复**：`Alt+L`。
- **剪贴板输入框桥接**：`Ctrl-Q` 复制 / `Ctrl-V` 粘贴 / `Shift+Insert` 粘贴，右键输入框＝粘贴（跨 SSH 终端，对齐 pi）。
- **弱模型畸形工具调用重建**：识别“只剩 bash 参数对象 `{"command":...}`”的裸调用（无 action/tool/args 包裹）并重建为 `{"action":"tool","tool":"bash","args":"{...}"}` 真正执行，容忍 command 内字面换行，timeout 解析为 int。

### 🐛 修复

- 移除了聊天区边框竖线（`SetBorder(false)`），多行复制不再被竖线污染，风格对齐 pi。
- **TUI 排队消息无法快速介入**：任务运行中输入的消息立即 `Steer()` 进当前循环（下一次 LLM 调用前注入为 user 纠正，打断工具链），而非等整串工具调用跑完才发送；新增 `PendingSteer()` 兜底避免收尾瞬间的纠正消息丢失。
- **`tool "" not found`**：标准形态缺 tool 字段但 args 含 command 时齐底推断为 bash 执行。

---

## [v0.4.0] — 2026-08-28

### ✨ 新增

- **计划模式（Plan Mode）**：`/plan` 进入规划模式，模型先探索设计方案并通过 `exit_plan_mode` 工具提交计划，TUI 模式下弹出用户审批界面；`/plan off` 退出。系统提示词中注入规划引导语（可自定义）。
- **会话目标（Goal）**：`get_goal` / `create_goal` / `update_goal` 三个工具，支持生命周期 `pending → in_progress → completed/blocked/paused`；create/edit/pause/resume 需人类直接消息权限；complete/blocked 可由模型自动报告（blocked 需满足连续 3 轮阈值）。
- **定时提醒（Schedule）**：`schedule_create` / `schedule_list` / `schedule_delete` 工具，支持三种模式：`after <n>秒`（延迟）、`at <RFC3339>`（绝对时间）、`every <n>秒`（固定间隔，最小 5 分钟）。后台 ticker 每 10 秒检查到期项，到期后终端输出 + 日志通知。
- **会话标题（Session Titles）**：会话列表 `/sessions` 展示自动推导标题（首条用户消息截断 60 字符），持久化到 `~/.mizar/sessions/<scope>/titles.json`，支持用户重命名钉住。
- **循环卫生守卫（Loop Guard）**：复刻 deepseek-harness 的 repeat-tool-reminder，JSON deep key-sort 参数规范化后比较，同一工具+参数连续重复时在阈值 [3, 5, 8] 处渐进注入提醒（gentle → detailed，含工具名/次数/参数预览），超 8 次终止任务。比原 WeakModelTuner 直接 kill 更宽容。
- **todo_write 工具**：结构化任务清单，支持 `pending/in_progress/completed` 状态，whole-list replacement 语义，单次调用替换整个列表。
- **后台任务（Jobs）**：`job_start` / `job_list` / `job_output` / `job_kill` 工具 + `bash run_in_background`，进程退出后自动注入完成通知到对话上下文。
- **ask_user_question 工具（文本编号选项）**：问题渲染为带编号的文本选项（`1) xxx`），用户直接回复编号即完成选择。TUI、经典 readline、`-task` 单次任务三种模式均可用（多选 `1,3`；直接回车 = 第 1 项）；无交互界面（Server/管道）时降级为「把选项写进正文，用户下一条消息回编号」，而非只说“请自行决策”。同时修复 `SetAskUser` / `SetPlanAskUser` 零调用导致 TUI 提问也走降级、`exit_plan_mode` 静默 approve 的问题。
- **借鉴 pi agent v1.1.0（5 项）**：
  - **压缩摘要保真**：工具调用序列化为单行（`edit(path="/x", edits=[2 item(s)])`）、工具结果截断、累计 `<read-files>`/`<modified-files>` 清单；`SummaryPrompt` 补 `## Constraints & Preferences` 节。入口统一为 `agent.BuildSummaryInput`。
  - **压缩切点修复**：去掉压缩后插入的空 `system` 占位（白占 prompt 且干扰缓存前缀）；切点落在单个 user span 内部时额外生成「span 前缀摘要」与历史摘要合并（对齐 pi split user-message span）。
  - **显著 cache miss 提示**：命中率从高位下跌 ≥30 个百分点且落到 50% 以下时在聊天区提示一行，说明「上下文前缀已失效，本轮更慢更贵」；prompt < 5000 tokens 不判定（噪音），恢复后可再次提示。
  - **bash 增量输出流式**：命令运行中在聊天区尾部实时显示最近 12 行（80ms 节流，缓冲上限 64KB）；超时/结束时 Flush 保证尾部输出不丢；无回调（Server/CI）时退化为原行为。
  - **通用工具 terminate**：`plugins.Tool.Terminate` 声明终止语义，执行成功后以返回值收尾、省一次 follow-up LLM 调用；失败时忽略声明让模型纠正。
- **skill 按需加载工具**：通过 `skill <name>` 一次性返回 SKILL.md 全文，替代原有的索引注入 + read 文件方式。
- **插件直连 LLM**：`ai_chat` / `ai_chat_stream` 宿主函数，插件可直接调用 LLM 而无需经过 Agent 循环（v0.3.0 引入）。
- **流式输出**：LLM SSE → agent 流式回调 → TUI/Server 增量渲染，支持实时打字机效果。
- **100 场景验证框架**：开发 70 场景 + 运维 30 场景，支持 task / interactive / rpc 三种模式，全量日志 + Pi 对比测试。
- **Path-Scoped 会话记忆**：按工作目录自动恢复/创建会话（类似 Pi 的 workspace-scoped memory）。
- **中文分词宿主函数**：`seg_cut` / `seg_pos`（结巴分词 Go 移植）。
- **文件模糊搜索**：`files_fuzzy` 宿主函数，基于路径子串匹配。
- **弱模型宽容调优**：死循环检测 + 解析失败降级 + LLM 故障重试三合一策略。

### 🐛 修复

- TUI 小键盘数字键映射错误（多个提交修复，含 `numpad` 专用处理）。
- TUI 输入框高度异常（bracketed paste 支持后修复）。
- /help 输出颜色统一为绿色。
- bash 异步命令完成后结果未正确合并（修复合并逻辑）。
- edit 工具多编辑偏移错配（倒序应用 edits）。
- bash 进程树击杀平台兼容（unix Setpgid / windows taskkill /T）。

### 📝 文档

- `docs/architecture.md` 补充深度复刻对比章节（Section 15，含 dsh vs mizar vs Pi 对比表）。
- README.md 同步更新新增功能描述及 Pi 对比表。
- 添加项目介绍语音版（`docs/mizar-intro.ogg`，TTS 合成）。
- README 双语化（英文简介适配 GitHub 开源展示）。
- 添加 Apache License 2.0。

### 🔧 重构

- 插件架构：JS 插件注册 Provider 接口，支持 LSP/Diagnostic/Completion 扩展。
- `/sessions` 命令支持 UUID 会话 ID 和标题展示。
- `build.sh` → `Makefile`（支持 `make build` / `make release` / `make upx`）。

---

## [v0.3.0] — 2026-08-12

### ✨ 新增

- 插件直连 LLM：`ai_chat` / `ai_chat_stream` 宿主函数，插件可绕过 Agent 循环直接调用 LLM。
- 网络层：TCP server/client、FTP client、WebSocket client。
- Panic 隔离 + 执行超时（提升稳定性）。

### 🐛 修复

- 插件工具可用性全链路修复。
- bash 异步命令结果合并。

---

## [v0.2.x] — 2026-08-12 ~ 08-13

### ✨ 新增

- 初始化向导 + 斜杠命令注册表 + 配置持久化。
- 技能使用统计 + 周报 + 禁用（不破坏 System prompt 缓存）。
- 技能索引注入（缓存友好，对齐 Pi pi-cache-guardian）。
- WebSocket 事件能力（rpc_* + ws_emit）。
- .js 插件免编译直跑 goja + readline 交互升级（Tab 补全/退格/历史）。
- @ 路径自动补全。
- Sequential / CircularBuffer / StableJSON / RaceAbort 工具库。

### 🐛 修复

- P0: edit 多编辑倒序应用（防 offset 错配）+ bash 进程树击杀（Setpgid 防孤儿化）。
- P1: read 双限截断（2000 行/50KB/续读提示/10MB 预检防 OOM）+ bash 输出截断（50KB 落盘 temp）。
- 全代码内存风险扫描（FSRead 宿主函数 10MB 预检 + HTTP 响应体 LimitReader + toolRead 10MB 预检）。
- fs_read_range 宿主函数（插件大文件有界 seek 读，单次 4MB，循环分片）。
- bash 进程树击杀平台抽象（exec_unix / exec_windows）。
- TTS 语音改为中文 voice（zh-CN-XiaoxiaoNeural）。
- TUI 小键盘数字键支持。
- /help 输出颜色统一。
- 输入框高度修复。
- bracketed paste 支持多行粘贴。

---

## [v0.1.x] — 2026-08-12

自举闭环骨架：goja 引擎 + esbuild 编译 + 插件加载器 + Agent 循环（文本 JSON 工具调用协议），全部测试通过 + 真实 LLM 端到端验证（17×23=391 场景）。

---

*注：版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。*
