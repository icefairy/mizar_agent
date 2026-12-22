# 用 Zig 扩展 Mizar：MCP server 子进程

Mizar 的插件是 TypeScript（运行在 goja 解释器里，纯 Go，无 JIT）。业务胶水放插件没问题，
但重计算（编解码/压缩/加密/图像/协议解析）在 goja 里慢 2~3 个数量级。
把重计算用 Zig 编成独立静态二进制、以 MCP server 子进程方式运行，是**在保持
CGO_ENABLED=0、纯静态单文件、跨发行版部署**前提下的正解。

| | MCP server：MCP server |
|---|---|
| 产物 | 独立静态二进制（子进程） |
| 调用方式 | 插件内 `mcp_call(server, tool, args)` |
| 隔离性 | 完全隔离进程，可用全部系统能力 |
| 性能 | 原生 |
| 热加载 | 重编译 + `/mcp reload`（杀旧子进程重连） |
| 适用 | 需要 IO/网络/多线程/大依赖 |

## MCP server：Zig → 独立 MCP server

### 1. 生成骨架

```
/zig new-mcp ./myserver
```

生成 `server.zig`：一个零依赖、按行分隔 JSON-RPC 2.0 的 MCP server，已实现
`initialize` / `tools/list` / `tools/call`，含 `echo`（回显）与 `hostname`（系统调用）两个示例工具。
你只需改 `callTool()` 与 `tools_json`。

### 2. 编译（可交叉编译）

```
zig build-exe server.zig -OReleaseFast -femit-bin=myserver
zig build-exe server.zig -OReleaseFast -target aarch64-linux -femit-bin=myserver-arm64
```

产物是**单文件静态二进制、零运行时依赖**，可直接丢到 CentOS 7（glibc 2.17）跑。

### 3. 注册进 Mizar

```
/mcp add myserver /abs/path/myserver
```

等价于在 `~/.mizar/mcp.json` 写：

```json
{"mcp_servers": [{"name": "myserver", "command": "/abs/path/myserver"}]}
```

### 4. 插件里调用

```ts
mcp_call("myserver", "echo", '{"text":"hi"}')
```

---

## 为什么MCP server 不能「像插件那样」热加载

这是本轮明确要回答的问题，分三层：

1. **插件热加载的本质是「重载解释器里的脚本」**。goja 是进程内的解释器，插件是它加载的
   JS 源码——文件一变，discard 旧 VM 上下文、重新 Compile+Run 即可，进程和二进制都没动。

2. **MCP server 是独立的 OS 进程，且已 mmap 进内存运行**。Linux 上「运行中的可执行文件被覆盖」
   不会让已在跑的进程换代码（inode 已被旧文件占住，新文件是新的 inode）。要让新代码生效，
   唯一途径是**结束旧进程、启动新进程**。所以不存在「在原进程内热替换 Zig 代码」这回事；
   Zig 是 AOT 编译语言，没有嵌入解释器。

3. **Mizar 已经把它做成了「近似热加载」**：`/mcp reload` 会关闭全部已建立的 stdio 连接
   （`StdioTransport.Close()` 关闭 stdin 并 Kill 子进程），清空 client 缓存，下次 `mcp_call`
   按新配置重新握手，拉起的是磁盘上的新二进制。也就是说：

   > 改 Zig 源码 → `zig build-exe` 覆盖同名文件 → `/mcp reload` → 立即生效，**无需重启 Mizar**。

   代价只是丢掉一次连接（毫秒级），状态（进程内变量）不保留——这与插件热加载保留宿主状态的
   行为不同，是 MCP server 子进程形态的固有限制。
