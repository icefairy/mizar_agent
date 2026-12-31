// Mizar (开阳) —— 极简自举 Agent CLI。
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	ctxpkg "context"
	"github.com/google/uuid"

	"mizar/internal/agent"
	"mizar/internal/assets"
	"mizar/internal/builtins"
	"mizar/internal/config"
	"mizar/internal/context"
	"mizar/internal/diag"
	"mizar/internal/engine"
	"mizar/internal/exporter"
	"mizar/internal/gateway"
	"mizar/internal/hookbus"
	"mizar/internal/hookchains"
	"mizar/internal/jobs"
	"mizar/internal/learninggraph"
	"mizar/internal/llm"
	"mizar/internal/lsp"
	"mizar/internal/mcp"
	"mizar/internal/memory"
	"mizar/internal/metrics"
	"mizar/internal/plugins"
	"mizar/internal/policy"
	"mizar/internal/profile"
	"mizar/internal/prompts"
	"mizar/internal/redact"
	"mizar/internal/reflect"
	"mizar/internal/schedule"
	"mizar/internal/server"
	"mizar/internal/session"
	"mizar/internal/sessionsearch"
	"mizar/internal/shell"
	"mizar/internal/skills"
	"mizar/internal/systask"
	"mizar/internal/trust"
	"mizar/internal/uistatus"
	"mizar/internal/userhooks"
	"mizar/internal/win32"
)

var version = "v1.0.9"

// ---------------------------------------------------------------------------
// UI 轻提示（后台自学习等「非当前轮」异步结果的一处统一出口）
//
// 后台复盘跑完可能是数秒~数分钟后的事，结果不该只沉进日志。这里维护一组
// 接收者（TUI 状态栏 toast / WebUI 通知），由运行模式在启动时各自注册；
// 只有「确有写入」时（见 BackgroundReview：无写入不回调）才会推送。
// ---------------------------------------------------------------------------
var uiNotices struct {
	mu  sync.Mutex
	fns []func(convID, text string)
}

// registerUINotice 注册一个 UI 轻提示接收者（TUI / WebUI 启动时各注册一个）。
// convID 是该提示所属会话（可能为空 = 不分会话）；TUI 只有单会话，忽略即可，
// WebUI 用它投递到对应会话的 toast，避免多会话并发时「A 的沉淀提示弹到 B」。
func registerUINotice(fn func(convID, text string)) {
	if fn == nil {
		return
	}
	uiNotices.mu.Lock()
	uiNotices.fns = append(uiNotices.fns, fn)
	uiNotices.mu.Unlock()
}

// emitUINotice 把一条轻提示推给所有已注册的 UI（无接收者则丢弃）。
func emitUINotice(text string) {
	emitUINoticeFor("", text)
}

// emitUINoticeFor 把一条轻提示推给指定会话的 UI（convID 为空 = 广播）。
func emitUINoticeFor(convID, text string) {
	if text == "" {
		return
	}
	uiNotices.mu.Lock()
	fns := append([]func(string, string){}, uiNotices.fns...)
	uiNotices.mu.Unlock()
	for _, fn := range fns {
		fn(convID, text)
	}
}

// ---------------------------------------------------------------------------
// AI 输入投递（插件宿主函数 ai_input(text, mode) 的落点）
//
// 与 uiNotices 同一套扇出：各运行模式（TUI / WebUI / IM 网关）启动时各自注册一个
// 接收端，插件（如 a2a 自动模式）把外部文本投进来，效果 = 用户自己把这句话打进
// 输入框并回车（TUI 里就是 submitInput 那套语义：在跑就 Steer，空闲就起新任务）。
//
// 为什么要扇出而不是直接改某个全局：mizar 有 TUI / -serve(WebUI) / IM 网关三种
// 运行模式，同一份插件在三者里都会跑，但「输入」落在哪、怎么投只有各模式自己知道。
// ---------------------------------------------------------------------------
var aiInputSinks struct {
	mu  sync.Mutex
	fns []func(text, mode string) bool
}

// registerAIInput 注册一个 AI 输入接收端（各运行模式启动时调用）。
func registerAIInput(fn func(text, mode string) bool) {
	if fn == nil {
		return
	}
	aiInputSinks.mu.Lock()
	aiInputSinks.fns = append(aiInputSinks.fns, fn)
	aiInputSinks.mu.Unlock()
}

// normalizeInputMode 归一化输入模式：只认 steer / queue，其它一律回落默认 steer（插话）。
func normalizeInputMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "queue") {
		return "queue"
	}
	return "steer"
}

// emitAIInput 把一条外部文本投给已注册的 AI 输入接收端；返回是否有接收端接了。
// 空文本直接丢弃（投了也只是白白起一轮空跑）。
func emitAIInput(text, mode string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	mode = normalizeInputMode(mode)
	aiInputSinks.mu.Lock()
	fns := append([]func(string, string) bool{}, aiInputSinks.fns...)
	aiInputSinks.mu.Unlock()
	handled := false
	for _, fn := range fns {
		if fn(text, mode) {
			handled = true
		}
	}
	return handled
}

// ---------------------------------------------------------------------------
// 忙闲探测（宿主函数 is_busy()）与「直接显示给用户」（宿主函数 ui_say(text)）
//
// 与 aiInputSinks 同一套扇出：各运行模式启动时注册自己的探测/显示端。
//   - is_busy：任一接收端说忙即忙（TUI loading / Server 有会话在跑 / 网关有会话忙）。
//   - ui_say：把文本作为系统提示行直接显示给用户，**不进模型上下文**（与 ai_input
//     相反）；返回是否有接收端显示了。
// ---------------------------------------------------------------------------
var uiBusySinks struct {
	mu  sync.Mutex
	fns []func() bool
}

// registerUIBusy 注册一个忙闲探测端（各运行模式启动时调用）。
func registerUIBusy(fn func() bool) {
	if fn == nil {
		return
	}
	uiBusySinks.mu.Lock()
	uiBusySinks.fns = append(uiBusySinks.fns, fn)
	uiBusySinks.mu.Unlock()
}

// emitUIBusy 当前是否有任务在跑（无接收端 = 当作空闲）。
func emitUIBusy() bool {
	uiBusySinks.mu.Lock()
	fns := append([]func() bool{}, uiBusySinks.fns...)
	uiBusySinks.mu.Unlock()
	for _, fn := range fns {
		if fn() {
			return true
		}
	}
	return false
}

var uiSaySinks struct {
	mu  sync.Mutex
	fns []func(text string) bool
}

// registerUISay 注册一个「直接显示给用户」的接收端（各运行模式启动时调用）。
func registerUISay(fn func(text string) bool) {
	if fn == nil {
		return
	}
	uiSaySinks.mu.Lock()
	uiSaySinks.fns = append(uiSaySinks.fns, fn)
	uiSaySinks.mu.Unlock()
}

// emitUISay 把一段文本作为系统提示行显示给用户；返回是否有接收端显示了。
// 空文本直接丢弃。
func emitUISay(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	uiSaySinks.mu.Lock()
	fns := append([]func(string) bool{}, uiSaySinks.fns...)
	uiSaySinks.mu.Unlock()
	shown := false
	for _, fn := range fns {
		if fn(text) {
			shown = true
		}
	}
	return shown
}

// 进程内工具调用计数（供 /learn reflect 的「高频工具」洞察；不持久化）。
var (
	toolUsageMu sync.Mutex
	toolUsage   = map[string]int{}
)

// buildTag 标识 Windows 产物用的是哪条构建链，由 -ldflags -X main.buildTag=... 注入。
//
//	win10-native —— 官方 Go SDK 编出，Win8.1/10/11 用（长路径走系统原生处理）
//	win7-compat  —— 打过 go-win7 补丁的 SDK 编出，Win7 SP1/2008 R2 用
//
// 非 Windows 产物留空（Linux 侧两条链编出的东西完全一致，无需区分）。
// 现场排查时 -version 第一行就能看出装的是哪个包，省掉「你装的是哪份」的往返。
var buildTag = ""

// versionString 返回带构建标识的版本串，如 "v0.7.9 (win7-compat)"。
func versionString() string {
	if buildTag == "" {
		return version
	}
	return version + " (" + buildTag + ")"
}

// hostPort 把 ":3003" 转成 "127.0.0.1:3003" 便于浏览器访问（空 host 用本机）。
func hostPort(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}

// waitPortReady 等本地服务真的监听上再开窗口/浏览器。
// 之前统一 sleep 400ms 是赌运气：机器慢或端口探测失败时窗口会抢跑，
// 白页 + ticket 一次性失效（用户只能重开）。改为轮询 dial，超时就当失败返回。
func waitPortReady(addr string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(120 * time.Millisecond)
	}
}

// randPassword 生成 n 位随机密码（Web UI 首次启动用）。
func randPassword(n int) string {
	const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "mizar-web-admin"
	}
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

// startupHint 首次运行未配置供应商时，banner 末尾追加的引导提示。
var startupHint string

// runMCPCommand 执行 `/mcp <args>`；斜杠命令与 `-mcp "<args>"` CLI 入口共用同一份实现。
func runMCPCommand(args string) (string, error) {
	// MCP 配置独立在 ~/.mizar/mcp.json（旧版回退 config.json 的 mcp_servers）。
	servers, src, err := config.LoadMCPServers()
	if err != nil {
		return "", fmt.Errorf("读取 MCP 配置失败: %v", err)
	}
	args = strings.TrimSpace(args)
	if args == "" {
		return mcpListText(servers, src), nil
	}
	fields := strings.Fields(args)
	cmd := fields[0]
	switch cmd {
	case "list", "ls", "status":
		return mcpListText(servers, src), nil
	case "add":
		if len(fields) < 3 {
			return "", fmt.Errorf("用法: /mcp add <name> <url|command> [args...]\n示例:\n  /mcp add myserver http://127.0.0.1:3001/mcp\n  /mcp add sqlite npx -y @modelcontextprotocol/server-sqlite")
		}
		name := fields[1]
		addr := fields[2]
		rest := fields[3:]
		// --oauth：HTTP server 走 OAuth（自动发现 + PKCE 授权 + token 续期）。
		// 非 HTTP 传输不支持（stdio server 在本地自己完成鉴权）。
		wantOAuth := false
		kept := make([]string, 0, len(rest))
		for _, a := range rest {
			if a == "--oauth" || a == "-oauth" {
				wantOAuth = true
				continue
			}
			kept = append(kept, a)
		}
		rest = kept
		// 判断是 URL 还是 command
		var serverConf engine.MCPServerConf
		serverConf.Name = name
		if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
			serverConf.URL = addr
			if wantOAuth {
				serverConf.Auth = "oauth"
			}
		} else {
			if wantOAuth {
				return "", fmt.Errorf("--oauth 仅适用于 HTTP server；%q 看起来是 stdio（command）配置", addr)
			}
			serverConf.Command = addr
			serverConf.Args = rest
		}
		// 检查是否已存在
		found := false
		for i := range servers {
			if servers[i].Name == name {
				servers[i] = serverConf
				found = true
				break
			}
		}
		if !found {
			servers = append(servers, serverConf)
		}
		path, err := persistMCPServers(servers)
		if err != nil {
			return "", err
		}
		if serverConf.UseOAuth() {
			return fmt.Sprintf("✓ MCP server %q 已添加/更新（%s，auth=oauth）\n"+
				"  下一步：执行 /mcp auth %s 完成授权（只需一次，之后 token 到期自动续期）", name, path, name), nil
		}
		return fmt.Sprintf("✓ MCP server %q 已添加/更新（%s，已生效）", name, path), nil

	case "auth":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /mcp auth <name> [--manual] [--code <code|回调URL>] [--redirect <uri>] [--scope \"s1 s2\"]\n" +
				"  省略 <name> 时用最近一次待完成的授权：/mcp auth --code '<回调URL>'")
		}
		name := fields[1]
		rest := fields[2:]
		if strings.HasPrefix(name, "-") {
			// 允许省略 server 名（用最近一次 pending 授权）
			rest = fields[1:]
			name = ""
		}
		var (
			manual   bool
			codeVal  string
			redirect string
			scopeArg string
		)
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--manual", "-manual", "manual":
				manual = true
			case "--code", "-code":
				if i+1 < len(rest) {
					codeVal = rest[i+1]
					i++
				}
			case "--redirect", "-redirect":
				if i+1 < len(rest) {
					redirect = rest[i+1]
					i++
				}
			case "--scope", "-scope":
				if i+1 < len(rest) {
					scopeArg = rest[i+1]
					i++
				}
			default:
				// 宽松兜底：直接把回调 URL / code=xxx 粘在命令后面也能用
				if codeVal == "" && (strings.Contains(rest[i], "://") || strings.Contains(rest[i], "code=")) {
					codeVal = rest[i]
				}
			}
		}

		// 模式 B：--code 用上一轮留下的 PKCE verifier 换 token。
		if codeVal != "" {
			var prep *mcp.AuthPrep
			var err error
			if name == "" {
				prep, err = mcp.LatestPendingAuth()
			} else {
				prep, err = mcp.LoadPendingAuth(name)
			}
			if err != nil {
				return "", err
			}
			name = prep.Server
			if redirect != "" {
				prep.RedirectURI = redirect
			}
			if st := mcp.ExtractAuthState(codeVal); st != "" && prep.State != "" && st != prep.State {
				return "", fmt.Errorf("粘贴内容里的 state 与本机记录不一致（多半来自另一轮授权）；"+
					"请重新执行 /mcp auth %s --manual 再走一遍", name)
			}
			res, err := mcp.CompleteAuthorization(ctxpkg.Background(), prep, codeVal)
			if err != nil {
				return "", err
			}
			if runtimeMCPRegistry != nil {
				runtimeMCPRegistry.Reload(servers)
			}
			return mcpAuthSuccessText(res), nil
		}
		if name == "" {
			return "", fmt.Errorf("用法: /mcp auth <name> [--manual] [--code <code|回调URL>]")
		}

		var found *engine.MCPServerConf
		for i := range servers {
			if servers[i].Name == name {
				found = &servers[i]
				break
			}
		}
		if found == nil {
			return "", fmt.Errorf("未找到 server %q（可用: %s）", name, mcpNames(servers))
		}
		if found.URL == "" {
			return "", fmt.Errorf("server %q 是 stdio 传输，不支持 OAuth 授权（stdio server 自己在本地完成鉴权）", name)
		}
		flow := mcp.AuthFlow{
			Server:      found.Name,
			ResourceURL: found.URL,
			RedirectURI: redirect,
		}
		if found.OAuth != nil {
			flow.ClientID = found.OAuth.ClientID
			flow.ClientSecret = found.OAuth.ClientSecret
			flow.Scopes = found.OAuth.Scopes
		}
		if scopeArg != "" {
			flow.Scopes = strings.Fields(scopeArg)
		}

		// 模式 A2：--manual 只做到「给出授权地址 + 落盘 PKCE」，不启动本地回调。
		// 适用于服务端授权页在 CLI 场景下点不动、或回调端口不可达的情况。
		if manual {
			prep, err := mcp.PrepareAuthorization(ctxpkg.Background(), flow)
			if err != nil {
				return "", fmt.Errorf("授权准备失败: %w", err)
			}
			pendingPath, err := prep.Save()
			if err != nil {
				return "", fmt.Errorf("保存待完成授权状态失败: %w", err)
			}
			if err := builtins.OpenInBrowser(prep.AuthURL); err != nil {
				// 打不开浏览器不是错误，地址已经打印在结果里
				_ = err
			}
			return fmt.Sprintf("手动授权模式（不会等回调）\n\n"+
				"  1) 在浏览器打开授权地址（已尝试自动打开）：\n     %s\n\n"+
				"     client_id: %s\n     redirect_uri: %s\n     待完成状态: %s\n\n"+
				"  2) 完成授权后，浏览器会跳转到 redirect_uri（本地没有服务，页面打不开是正常的），\n"+
				"     把**地址栏里那整段 URL** 复制回来执行：\n"+
				"     /mcp auth %s --code '<粘贴整段URL或code>'\n\n"+
				"  提示：若服务端授权页点不动，可在页面控制台直接调它的授权接口拿 code（见文档）。\n"+
				"  资源元数据: %s\n  授权服务器: %s",
				prep.AuthURL, prep.ClientID, prep.RedirectURI, pendingPath, prep.Server, prep.ResourceMeta, prep.Issuer), nil
		}

		// 模式 A（默认）：起本地回调服务、打开浏览器、等回调、换 token、自检。
		var authURL string
		flow.OnAuthURL = func(u string) {
			authURL = u
			fmt.Fprintf(os.Stderr, "\n请在浏览器中完成授权（若没自动弹出，请手动打开）：\n%s\n", u)
			if err := builtins.OpenInBrowser(u); err != nil {
				fmt.Fprintf(os.Stderr, "（无法自动打开浏览器：%v）\n", err)
			}
			fmt.Fprintln(os.Stderr, "等待授权回调中…（最长 5 分钟，Ctrl-C 可取消）")
		}
		res, err := mcp.Authorize(ctxpkg.Background(), flow)
		if err != nil {
			msg := fmt.Sprintf("✗ OAuth 授权失败: %v", err)
			if authURL != "" {
				msg += "\n  本次授权地址: " + authURL
			}
			return "", errors.New(msg)
		}
		// 授权后旧连接没有 token，重建一次让新的 transport 生效。
		if runtimeMCPRegistry != nil {
			runtimeMCPRegistry.Reload(servers)
		}
		return mcpAuthSuccessText(res), nil

	case "unauth":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /mcp unauth <name>")
		}
		name := fields[1]
		if err := mcp.DeleteOAuthTokens(name); err != nil {
			return "", fmt.Errorf("清除 OAuth token 失败: %w", err)
		}
		if runtimeMCPRegistry != nil {
			runtimeMCPRegistry.Reload(servers)
		}
		return fmt.Sprintf("✓ 已清除 server %q 的本地 OAuth token（%s）\n  如需再次使用请执行 /mcp auth %s", name, mcp.OAuthTokenPath(name), name), nil

	case "remove":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /mcp remove <name>")
		}
		name := fields[1]
		var remain []engine.MCPServerConf
		removed := false
		for _, s := range servers {
			if s.Name == name {
				removed = true
			} else {
				remain = append(remain, s)
			}
		}
		if !removed {
			return "", fmt.Errorf("未找到 server %q（可用: %s）", name, mcpNames(servers))
		}
		path, err := persistMCPServers(remain)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("✓ 已移除 MCP server %q（%s，已生效）", name, path), nil

	case "test":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /mcp test <name>")
		}
		name := fields[1]
		var found *engine.MCPServerConf
		for i := range servers {
			if servers[i].Name == name {
				found = &servers[i]
				break
			}
		}
		if found == nil {
			return "", fmt.Errorf("未找到 server %q（可用: %s）", name, mcpNames(servers))
		}
		timeout := 30 * time.Second
		if found.Timeout > 0 {
			timeout = time.Duration(found.Timeout) * time.Second
		}
		_, cancel := ctxpkg.WithTimeout(ctxpkg.Background(), timeout)
		defer cancel()
		reg := engine.NewMCPRegistry([]engine.MCPServerConf{*found})
		reg.SetUserAgent(mcpCLIUserAgent())
		defer reg.Close()
		fn := reg.CallFn()
		// 尝试列出工具（通过调用一个特殊工具名触发）
		// mcp_call 本身不暴露 list，我们直接用 registry 测试初始化
		result, err := fn(name, "__ping__", "{}")
		if err != nil {
			// __ping__ 不存在是正常的，只要连接成功（握手成功）就算通过。
			msg := strings.ToLower(err.Error())
			if strings.Contains(msg, "unknown tool") || strings.Contains(msg, "tool not found") || strings.Contains(msg, "not found") {
				return fmt.Sprintf("✓ MCP server %q 连接正常（工具列表需通过 mcp_call 调用）", name), nil
			}
			return fmt.Sprintf("✗ MCP server %q 连接失败: %v", name, err), nil
		}
		return fmt.Sprintf("✓ MCP server %q 连接正常，响应: %s", name, result), nil

	case "verify", "check":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /mcp verify <name>（用落盘 token 真连一次，报可用工具数）")
		}
		name := fields[1]
		var found *engine.MCPServerConf
		for i := range servers {
			if servers[i].Name == name {
				found = &servers[i]
				break
			}
		}
		if found == nil {
			return "", fmt.Errorf("未找到 server %q（可用: %s）", name, mcpNames(servers))
		}
		if found.URL == "" {
			return "", fmt.Errorf("server %q 是 stdio 传输，自检请用 /mcp test %s", name, name)
		}
		n, err := mcpVerifyServer(name, found.URL, found.Headers)
		if err != nil {
			return "", fmt.Errorf("✗ server %q 自检失败: %v", name, err)
		}
		return fmt.Sprintf("✓ server %q 连通，%d 个工具可用", name, n), nil

	case "scan":
		return mcpScanText(scanMCPCandidates()), nil
	case "import":
		overwrite, sel := parseMCPImportArgs(fields[1:])
		cands := scanMCPCandidates()
		if len(sel) == 0 {
			// 无参数：列出候选并给用法（TUI 下的多选由 tui.go 拦截 /mcp import 完成）
			return mcpScanText(cands), nil
		}
		picks, err := resolveMCPImportPicks(cands, sel)
		if err != nil {
			return "", err
		}
		merged, imported, skipped := mcpImportPlan(servers, cands, picks, overwrite)
		if len(imported) == 0 {
			return fmt.Sprintf("未导入任何 server（跳过同名: %s；加 --overwrite 覆盖）", strings.Join(skipped, ", ")), nil
		}
		path, err := persistMCPServers(merged)
		if err != nil {
			return "", err
		}
		return mcpImportResultText(imported, skipped, path), nil
	case "reload":
		// 重新从配置文件加载，并真正重建运行时连接：
		// 关闭旧的 stdio 子进程，下次 mcp_call 按新配置重新握手。
		// 这是 Zig 二进制「热更新」的落地方式：覆盖可执行文件后执行本命令即可。
		newServers, newSrc, err := config.LoadMCPServers()
		if err != nil {
			return "", fmt.Errorf("读取 MCP 配置失败（%s）: %v", newSrc, err)
		}
		if runtimeMCPRegistry != nil {
			runtimeMCPRegistry.Reload(newServers)
		}
		return fmt.Sprintf("✓ MCP 配置已重新加载并重建连接（%s，%d 个 server: %s）", newSrc, len(newServers), mcpNames(newServers)), nil

	default:
		return "", fmt.Errorf("未知子命令 %q，支持: list/add/scan/import/auth/unauth/remove/test/verify/reload（输入 /mcp 查看帮助）", cmd)
	}
}

// unwrapMCPArgs 宽容剥掉模型多包的一层 {"args": ...} 壳。
//
// 为什么需要：mcp_call 的 schema 里有个**真正叫 args** 的字段（转发给远端工具的
// 参数），模型容易把整份参数当成「args」再包一层，于是顶层没有 server/tool，
// 直接报「需要 server 与 tool」。这里在顶层缺 server 时才剥壳（正常调用不误伤）。
func unwrapMCPArgs(raw string) string {
	var p struct {
		Server string          `json:"server"`
		Tool   string          `json:"tool"`
		Args   json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return raw
	}
	if p.Server != "" && p.Tool != "" {
		return raw
	}
	inner := strings.TrimSpace(string(p.Args))
	if inner == "" || inner == "null" {
		return raw
	}
	// args 可能是 JSON 字符串（"{\"server\":...}"），先去掉引号与转义。
	if strings.HasPrefix(inner, `"`) {
		var s string
		if err := json.Unmarshal([]byte(inner), &s); err == nil {
			inner = strings.TrimSpace(s)
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(inner), &m); err != nil {
		return raw
	}
	if _, ok := m["server"]; ok {
		return inner
	}
	if _, ok := m["tool"]; ok {
		return inner
	}
	return raw
}

// mcpArgsToString 把 mcp_call 的 args 字段规整成「对象 JSON 字符串」。
//
// 为什么需要：模型常把 args 传成 JSON 字符串（"{\"query\":\"x\"}"）而非对象，
// 直接透传给 engine 会在 json.Unmarshal 到 map[string]any 时报
// "cannot unmarshal string into Go value of type map[string]interface {}"。
// 这里先解一层引号再交给下游；本来就是对象/数组/空的原样返回。
func mcpArgsToString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "{}"
	}
	if strings.HasPrefix(s, `"`) {
		var inner string
		if err := json.Unmarshal([]byte(s), &inner); err == nil {
			return strings.TrimSpace(inner)
		}
	}
	return s
}

// mcpListText 生成「/mcp list」输出：已配置的 server 清单 + 各 server 当前是否已连接。
// 连接是惰性的（首次 mcp_call 才握手），故同时展示「配置」与「已连」两项状态。
func mcpListText(servers []engine.MCPServerConf, source string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("MCP servers：配置 %d 个（来源 %s）\n", len(servers), source))
	if len(servers) == 0 {
		sb.WriteString(fmt.Sprintf("  （未配置，使用 /mcp add <name> <url|command> 添加，或直接编辑 %s）\n", config.MCPPath()))
		sb.WriteString(mcpUsageText())
		return sb.String()
	}
	for _, s := range servers {
		transport := "stdio"
		addr := s.Command
		if s.URL != "" {
			transport = "http"
			addr = s.URL
		}
		state := "未连接"
		if runtimeMCPConnected(s.Name) {
			state = "已连接"
		}
		auth := ""
		if s.UseOAuth() {
			auth = "\n    auth: " + mcpOAuthState(s.Name)
		}
		if s.Timeout > 0 {
			sb.WriteString(fmt.Sprintf("  %-15s [%s] %s  timeout=%ds  状态: %s%s\n", s.Name, transport, addr, s.Timeout, state, auth))
		} else {
			sb.WriteString(fmt.Sprintf("  %-15s [%s] %s  状态: %s%s\n", s.Name, transport, addr, state, auth))
		}
		if len(s.Args) > 0 {
			sb.WriteString(fmt.Sprintf("    args: %s\n", strings.Join(s.Args, " ")))
		}
	}
	sb.WriteString("\n提示：连接为惰性建立（首次 mcp_call 时握手），未连接 ≠ 不可用。\n")
	sb.WriteString(mcpUsageText())
	return sb.String()
}

// mcpUsageText /mcp 的用法说明（list/add/auth/unauth/remove/test/reload）。
func mcpUsageText() string {
	var sb strings.Builder
	sb.WriteString("\n用法:\n")
	sb.WriteString("  /mcp list                         列出已配置的 server\n")
	sb.WriteString("  /mcp add <name> <url> [--oauth]   添加 HTTP server（--oauth 表示自动走 OAuth 授权）\n")
	sb.WriteString("  /mcp add <name> <command> [args]  添加 stdio server\n")
	sb.WriteString("  /mcp scan                         扫描其它客户端（Claude Code/Cursor/Codex 等）的 MCP 配置\n")
	sb.WriteString("  /mcp import [序号...|all] [--overwrite]  导入扫描到的 server（TUI 下不带参数弹多选）\n")
	sb.WriteString("  /mcp auth <name>                  跑一次 OAuth 授权（起本地回调服务，浏览器点一下即完成）\n")
	sb.WriteString("  /mcp auth <name> --manual         只给授权地址、不启回调（授权页点不动时用）\n")
	sb.WriteString("  /mcp auth [<name>] --code '<x>'   用回调URL/授权码完成授权（省略 name 用最近一次）\n")
	sb.WriteString("  /mcp verify <name>                自检：真连一次并列出可用工具数\n")
	sb.WriteString("  /mcp unauth <name>                清除本地 OAuth token（需要重新授权时用）\n")
	sb.WriteString("  /mcp remove <name>                删除 server\n")
	sb.WriteString("  /mcp test <name>                  测试连接并列出工具\n")
	sb.WriteString("  /mcp reload                       重新加载配置\n")
	return sb.String()
}

// mcpAuthSuccessText 授权成功后的统一输出（顺手真连一次做自检，报可用工具数）。
func mcpAuthSuccessText(res *mcp.AuthResult) string {
	if res == nil || res.Tokens == nil {
		return "✓ OAuth 授权成功"
	}
	name := res.Tokens.Server
	left := "无过期时间"
	if !res.Tokens.ExpiresAt.IsZero() {
		left = time.Until(res.Tokens.ExpiresAt).Round(time.Minute).String()
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "✓ server %q 授权成功\n", name)
	fmt.Fprintf(&sb, "  token 文件: %s\n", res.TokenFilePath)
	fmt.Fprintf(&sb, "  access_token 剩余: %s（到期自动用 refresh_token 续期）\n", left)
	if n, verr := mcpVerifyServer(name, res.Tokens.Resource, nil); verr != nil {
		fmt.Fprintf(&sb, "  自检: ✗ %v\n", verr)
	} else {
		fmt.Fprintf(&sb, "  自检: ✓ 已连通，%d 个工具可用\n", n)
	}
	fmt.Fprintf(&sb, "  授权服务器: %s\n", res.Issuer)
	fmt.Fprintf(&sb, "  资源元数据: %s\n", res.ResourceMeta)
	sb.WriteString("\n现在 mcp_call 会自动带 Bearer token；之前失败过的调用再试一次即可。")
	return sb.String()
}

// mcpVerifyServer 用落盘的 token 真连一次（initialize + tools/list），返回可用工具数。
// headers 为配置里的静态请求头（Authorization 等），此前漏传导致带 Bearer 的
// server 自检永远 401。
func mcpVerifyServer(name, resourceURL string, headers map[string]string) (int, error) {
	if resourceURL == "" {
		return 0, fmt.Errorf("没有资源地址，跳过自检")
	}
	ctx, cancel := ctxpkg.WithTimeout(ctxpkg.Background(), 20*time.Second)
	defer cancel()
	tr := mcp.NewHTTPTransportWithHeaders(resourceURL, 15*time.Second, headers)
	if ts, err := mcp.NewOAuthTokenSource(name); err == nil {
		tr.SetTokenSource(ts)
	}
	c := mcp.NewClient(name, "mizar", versionString())
	if err := c.Initialize(ctx, tr); err != nil {
		return 0, err
	}
	tools, err := c.ListTools(ctx, tr)
	if err != nil {
		return 0, err
	}
	return len(tools), nil
}

// mcpOAuthState 返回某 server 的 OAuth 状态摘要（剩余有效期 / 未授权）。
func mcpOAuthState(name string) string {
	t, err := mcp.LoadOAuthTokens(name)
	if err != nil {
		return "OAuth 未授权（执行 /mcp auth " + name + " 完成授权）"
	}
	if t.ExpiresAt.IsZero() {
		return "OAuth 已授权（无过期时间）"
	}
	left := time.Until(t.ExpiresAt)
	if left <= 0 {
		return "OAuth access_token 已过期（下次调用自动刷新）"
	}
	return "OAuth 已授权（剩余 " + left.Round(time.Minute).String() + "，到期自动刷新）"
}

// runtimeMCPRegistry 当前进程生效的 MCP 注册表（供 /mcp 命令与状态栏查询连接状态）。
var runtimeMCPRegistry *engine.MCPRegistry

// mcpUserAgent 由 main() 注入当前 LLM 客户端的 User-Agent（非交互 CLI 入口下可能为空）。
var mcpUserAgent string

// mcpCLIUserAgent 返回连 MCP server 时用的 User-Agent。
func mcpCLIUserAgent() string {
	if mcpUserAgent != "" {
		return mcpUserAgent
	}
	return "mizar/" + versionString()
}

// runtimeMCPConnected 判断某 server 是否已建立连接。
func runtimeMCPConnected(name string) bool {
	return runtimeMCPRegistry != nil && runtimeMCPRegistry.Connected(name)
}

// runtimeMCPStats 返回（配置数, 已连接数），供状态栏第一行展示。
func runtimeMCPStats() (int, int) {
	return runtimeMCPRegistry.Stats()
}

func main() {
	var (
		baseURL    = flag.String("base-url", "http://127.0.0.1:3002/v1", "OpenAI 兼容端点 (默认指向璇玑网关)")
		apiKey     = flag.String("api-key", "", "API Key (可选)")
		model      = flag.String("model", "deepseek-flash", "模型名")
		apiMode    = flag.String("api-mode", "", "LLM 接口协议: chat(默认，Chat Completions) | responses(OpenAI Responses API)")
		extDir     = flag.String("ext", "", "插件目录 (默认 ~/.mizar/extensions)")
		skillDir   = flag.String("skills", "skills", "技能目录")
		workDir    = flag.String("workdir", "", "工作目录 (AGENTS.md 查找起点, 默认当前目录)")
		sessDir    = flag.String("sessions", "~/.mizar/sessions", "会话目录 (默认 ~/.mizar/sessions，按工作路径自动分目录)")
		sessionID  = flag.String("session", "", "会话 ID (续接对话)")
		contLast   = flag.Bool("c", false, "续接最后一次退出的会话（等同 -continue）")
		contLast2  = flag.Bool("continue", false, "续接最后一次退出的会话（-c 的长写法）")
		history    = flag.Int("history", 50, "会话恢复的最大历史消息数")
		ctxWindow  = flag.Int("ctx-window", 128000, "模型上下文窗口 (token，压缩触发线)")
		noCompact  = flag.Bool("no-compact", false, "禁用会话压缩")
		noMCP      = flag.Bool("no-mcp", false, "禁用 MCP（不初始化 mcp_call 宿主函数）")
		task       = flag.String("task", "", "任务内容 (非空则单次执行)")
		showVer    = flag.Bool("version", false, "显示版本")
		mcpCmd     = flag.String("mcp", "", "非交互执行 /mcp 子命令并退出（如 -mcp \"list\"、-mcp \"auth ones\"）")
		toolName   = flag.String("tool", "", "非交互执行单个内置工具后退出（如 -tool grep -tool-args '{...}'；-tool list 列可用工具）")
		toolArgs   = flag.String("tool-args", "", "配合 -tool 的工具参数（JSON；- 表示从 stdin 读）")
		toolCwd    = flag.String("tool-cwd", "", "配合 -tool 的工作目录（相对路径解析基准，默认进程 cwd）")
		exportHTML = flag.Bool("export", false, "把会话导出为自包含 HTML（配合 -session <id> 或 -c；输出到 -export-out）")
		exportOut  = flag.String("export-out", "", "HTML 导出路径（空=stdout）")
		lspBinary  = flag.String("lsp", "", "LSP 语言服务器路径 (如 gopls/tsserver，空=禁用 LSP)")
		lspServer  = flag.Bool("lsp-server", false, "以 LSP server 模式运行 (stdio)")
		tui        = flag.Bool("tui", true, "使用 Bubble Tea TUI 界面（默认开启，--no-tui 用经典 readline）")

		// Server 模式（持久运行 daemon）
		serve  = flag.Bool("serve", false, "启动 Server 模式（Web UI，持久运行）")
		mode   = flag.String("mode", "", "运行模式: gui(Windows 原生窗口外壳，推荐) | serve(webui，用浏览器打开) | gateway(IM 网关) | cli(终端交互)；未设置时读 config.run_mode，仍空则 Windows 默认 gui")
		addr   = flag.String("addr", ":3003", "Server 监听地址")
		token  = flag.String("token", "", "Server Bearer token (空=不认证)")
		httpOn = flag.Bool("http", true, "Server: 启用 OpenAI 兼容 HTTP")
		rpcOn  = flag.Bool("rpc", true, "Server: 启用 JSON-RPC")
		wsOn   = flag.Bool("ws", true, "Server: 启用 WebSocket")
		// 宿主函数文档生成
		genDoc    = flag.Bool("plugin-doc", false, "生成宿主函数文档（精简清单 + doc_get 指引）")
		genDocOut = flag.String("plugin-doc-out", "docs/host-funcs.md", "文档输出路径")
		// OpenAPI 生成（路由注册表 → docs/openapi.json + 路由 markdown 表）
		genOpenAPI = flag.Bool("gen-openapi", false, "从路由注册表生成 OpenAPI JSON（docs/openapi.json）")
		genOpenOut = flag.String("gen-openapi-out", "docs/openapi.json", "OpenAPI 输出路径")
		// 前端外部化助手：把内嵌前端释放到目录，改完 -serve 时外部目录生效
		webuiOut = flag.String("webui-out", "", "把内嵌 Web UI 前端释放到该目录（默认 ~/.mizar/webui/，改完无需重编译）")
		noAssets = flag.Bool("no-assets", false, "不释放内置插件/技能（默认首次运行自动释放到 ~/.mizar）")
		// 任务书 + 系统级定时任务（Linux crontab / Windows schtasks）
		taskbook     = flag.String("taskbook", "", "执行任务书（名称或 .md 路径）")
		taskbookAdd  = flag.String("taskbook-add", "", "把任务书注册为系统定时任务")
		taskbookDel  = flag.String("taskbook-remove", "", "注销系统定时任务")
		tbEnable     = flag.String("taskbook-enable", "", "启用任务书（改 enabled: true 并注册到系统调度器）")
		tbDisable    = flag.String("taskbook-disable", "", "禁用任务书（改 enabled: false 并注销系统调度器）")
		taskbookDir  = flag.String("taskbook-dir", "", "任务书目录（默认 ~/.mizar/taskbooks）")
		listTasks    = flag.Bool("tasks", false, "列出任务书、注册状态与最近运行后退出")
		taskbookShow = flag.String("taskbook-show", "", "查看指定任务的运行记录后退出")

		// IM 网关（把飞书之类第三方 IM 接进来，在聊天里驱动 Agent）
		gwOn       = flag.Bool("gateway", false, "启动 IM 网关（飞书长连接），配置见 ~/.mizar/gateway.json")
		gwConfig   = flag.String("gw-config", "", "网关配置文件（默认 ~/.mizar/gateway.json）")
		gwScan     = flag.Bool("gw-scan", false, "扫码创建飞书自建应用并把凭据写进网关配置，然后退出")
		gwScanName = flag.String("gw-scan-name", "Mizar", "扫码建应用时预填的应用名")
		gwProbe    = flag.Bool("gw-probe", false, "只做一次凭据/连通性自检后退出（配合 -gateway 排障）")
		gwSend     = flag.String("gw-send", "", "发一条消息到 IM 后退出（文本或 -；配合 -gw-to 指定会话）")
		gwTo       = flag.String("gw-to", "", "投递目标 chat_id（-gw-send 用；空=gateway.json 的 feishu.home_channel）")
		gwChats    = flag.Bool("gw-chats", false, "列出已知的飞书 chat_id（写任务书 notify 时用）后退出")

		// profile（对齐 Hermes 的 profiles）：一个 profile 就是 ~/.mizar/profiles/<name>/
		// 下一套同构的配置/技能/插件/会话/网关凭据，多实例互不干扰。
		profileName = flag.String("profile", "", "profile 名（默认空=用 ~/.mizar；指定后用 ~/.mizar/profiles/<name>/）。也可用环境变量 MIZAR_PROFILE")
	)
	// 兼容别名：-server → -serve（Go flag 无别名机制，解析前替换）
	// 避免用户拼写 -server 时直接 flag 报错
	for i, a := range os.Args[1:] {
		if a == "-server" || a == "--server" {
			os.Args[i+1] = "-serve"
		}
	}
	flag.Parse()

	// profile 必须在任何配置/路径解析之前定下来：ConfigDir()、gateway.Path()、
	// skills/extensions/memory/sessions 全都跟着它走。
	if *profileName != "" {
		profile.SetName(*profileName)
	}

	if *showVer {
		fmt.Println("mizar", versionString())
		return
	}

	// —— 非交互 MCP 管理入口：供脚本 / agent 调用，执行完即退出 ——
	if *mcpCmd != "" {
		out, err := runMCPCommand(*mcpCmd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %v\n", err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}

	// —— 非交互单工具执行：让 bash 管道能调内置工具（Programmatic Tool Calling 的轻量形态）——
	// 模型可以用一条 bash 循环跑几十次工具，把 N 轮工具往返折叠成一轮。
	if *toolName != "" {
		runToolCLI(toolCLIFlagsFrom(*toolName, *toolArgs, *toolCwd, *toolName == "list"))
		return
	}

	if *gwSend != "" || *gwChats {
		gwcPath := *gwConfig
		if gwcPath == "" {
			gwcPath = gateway.Path()
		}
		if *gwChats {
			home, chats, err := gateway.KnownChats(gwcPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "\n❌ 读取网关配置失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("配置: %s\n", gwcPath)
			if home != "" {
				fmt.Printf("  默认投递（feishu.home_channel）: %s\n", home)
			} else {
				fmt.Println("  （未配置 feishu.home_channel）")
			}
			if len(chats) == 0 {
				fmt.Println("  （还没有会话记录：在飞书里给机器人发一句话、或发 /id 就能拿到 chat_id）")
			}
			for _, c := range chats {
				fmt.Printf("  %-50s %s\n", c.ChatID, c.ChatType)
			}
			return
		}
		text := *gwSend
		if text == "-" {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				fmt.Fprintf(os.Stderr, "\n❌ 读 stdin 失败: %v\n", err)
				os.Exit(1)
			}
			text = string(b)
		}
		s, err := gateway.NewSender(gwcPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "\n❌ %v\n", err)
			os.Exit(1)
		}
		chat := *gwTo
		if chat == "" {
			chat = s.HomeChannel()
		}
		if err := s.Send(chat, text); err != nil {
			fmt.Fprintf(os.Stderr, "\n❌ 发送失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✓ 已发送（%d 字）\n", len([]rune(text)))
		return
	}

	// —— 任务书：系统级定时任务管理（纯文件 + 操作系统调度器，不需要 LLM）——
	if *taskbookDir == "" {
		*taskbookDir = systask.TaskbooksDir()
	}
	if *listTasks {
		fmt.Print(systask.OverviewText(*taskbookDir))
		return
	}
	if *taskbookShow != "" {
		fmt.Print(systask.LogsText(*taskbookShow, 20))
		return
	}
	if *tbEnable != "" || *tbDisable != "" {
		name, want := *tbEnable, true
		if *tbDisable != "" {
			name, want = *tbDisable, false
		}
		tb, err := systask.Resolve(*taskbookDir, name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取任务书失败: %v\n", err)
			os.Exit(1)
		}
		if err := systask.SetEnabled(tb, want, ""); err != nil {
			fmt.Fprintf(os.Stderr, "切换启用状态失败: %v\n", err)
			os.Exit(1)
		}
		if want {
			fmt.Printf("✓ 已启用 %s（enabled: true 且已注册到 %s）\n", tb.Name, systask.NewBackend().Name())
		} else {
			fmt.Printf("✓ 已禁用 %s（enabled: false 且已从 %s 注销）\n", tb.Name, systask.NewBackend().Name())
		}
		return
	}
	if *taskbookAdd != "" || *taskbookDel != "" {
		if *taskbookDel != "" {
			if err := systask.UnregisterTask(*taskbookDel); err != nil {
				fmt.Fprintf(os.Stderr, "注销失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("✓ 已从 %s 注销任务 %s（任务书文件保留）\n", systask.NewBackend().Name(), *taskbookDel)
		}
		if *taskbookAdd != "" {
			tb, err := systask.Resolve(*taskbookDir, *taskbookAdd)
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取任务书失败: %v\n", err)
				os.Exit(1)
			}
			exe, err := systask.ExecutablePath()
			if err != nil {
				fmt.Fprintf(os.Stderr, "定位 mizar 可执行文件失败: %v\n", err)
				os.Exit(1)
			}
			if err := systask.RegisterTask(tb, exe); err != nil {
				fmt.Fprintf(os.Stderr, "注册失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("✓ 已注册到 %s: %s（%s）\n", systask.NewBackend().Name(), tb.Name, tb.Spec.String())
			fmt.Printf("  命令: %s\n", systask.CommandPreview(tb, exe))
		}
		return
	}

	// -taskbook：把任务书正文变成一次性任务，供系统调度器触发。
	var taskBook *systask.TaskBook
	if *taskbook != "" {
		tb, err := systask.Resolve(*taskbookDir, *taskbook)
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取任务书失败: %v\n", err)
			os.Exit(1)
		}
		taskBook = tb
		*task = tb.Prompt
		if tb.Workdir != "" {
			*workDir = tb.Workdir
			if err := os.Chdir(tb.Workdir); err != nil {
				fmt.Fprintf(os.Stderr, "进入任务书工作目录失败: %v\n", err)
				os.Exit(1)
			}
		}
		modelSet := false
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "model" {
				modelSet = true
			}
		})
		if tb.Model != "" && !modelSet {
			*model = tb.Model
		}
		if *sessionID == "" {
			*sessionID = fmt.Sprintf("task-%s-%s", tb.Name, time.Now().Format("20060102-150405"))
		}
		// 脚本模式（对齐 Hermes cron 的 no_agent）：不跑 Agent，直接执行脚本，
		// stdout 非空才推送（空=静默=正常），失败推错误。见 internal/systask/script.go。
		if strings.TrimSpace(tb.Script) != "" {
			os.Exit(runScriptTaskbook(tb, *gwConfig))
		}
	}

	// -export：把指定会话导出为自包含 HTML（P-6），不启动交互循环。
	if *exportHTML {
		os.Exit(runExport(*sessionID, *contLast || *contLast2, *sessDir, *workDir, *exportOut, *model))
	}

	// 诊断日志：落盘到 ~/.mizar/logs/，用于排查「任务莫名中止/卡死」类问题。
	// 默认开启（TUI 下 stderr 即终端，诊断信息不能写那儿）；MIZAR_DIAG=0 或
	// config.json 的 diag_log=false 可关闭。
	diagOn := os.Getenv("MIZAR_DIAG") != "0"
	if cfg, err := config.Load(config.DefaultPath()); err == nil && cfg.DiagLog != nil {
		diagOn = *cfg.DiagLog
	}
	diag.Init(diagOn)
	defer diag.Close()
	diag.Logf("tui", "mizar %s 启动: args=%v", versionString(), os.Args[1:])

	// Windows：控制台代码页切 UTF-8（中文乱码），并预检 VT 能力。
	// tcell 在 Windows 只有 VT 一条实现路径，Win7/8 的 conhost 不支持，
	// 结果是 NewScreen 失败后「一闪而退」掉进经典模式 —— 需要提前讲明白。
	ensureConsoleUTF8()
	if *tui && !consoleVTEnabled() {
		fmt.Fprintln(os.Stderr, windowsVersionHint())
		fmt.Fprintln(os.Stderr, "\n已自动切换到经典交互模式。")
		diag.Logf("tui", "console VT unsupported → 降级经典模式")
		*tui = false
	}

	// LSP server 模式：通过 stdio 提供 LSP 能力
	if *lspServer {
		log.Print("LSP server 模式启动")
		ctx := ctxpkg.Background()
		if err := lsp.ServeStdio(ctx, lsp.ProviderConfig{}); err != nil {
			log.Fatalf("LSP server 退出: %v", err)
		}
		return
	}

	// 生成宿主函数文档（渐进式披露：精简清单 + 完整文档 md）
	if *genDoc {
		briefs := engine.HostDocBriefs()
		md := "# 开阳宿主函数参考\n\n写插件时的精简清单（~560 tokens）：\n\n" + briefs +
			"\n完整文档用宿主函数 doc_get(name) 按需查询。\n"
		out := *genDocOut
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			log.Fatalf("plugin-doc: %v", err)
		}
		if err := os.WriteFile(out, []byte(md), 0o644); err != nil {
			log.Fatalf("plugin-doc: %v", err)
		}
		fmt.Printf("宿主函数文档已生成: %s（%d 函数, %d 字符）\n", out, len(engine.HostDocList()), len(md))
		return
	}

	// 从路由注册表生成 OpenAPI JSON（-gen-openapi）。
	if *genOpenAPI {
		out := *genOpenOut
		jsonStr, err := server.OpenAPIFromTable(versionString())
		if err != nil {
			log.Fatalf("gen-openapi: %v", err)
		}
		if dir := filepath.Dir(out); dir != "." {
			_ = os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(out, []byte(jsonStr+"\n"), 0o644); err != nil {
			log.Fatalf("gen-openapi: %v", err)
		}
		fmt.Printf("OpenAPI 已生成: %s（路由数 %d）\n", out, len(server.PublicRoutes()))
		return
	}

	// 释放内嵌前端到外部目录（-webui-out <dir>），改完 -serve 即生效无需重编译。
	// 传 "-" 等价于默认目录 ~/.mizar/webui/。
	if *webuiOut != "" {
		dir := *webuiOut
		if dir == "-" {
			dir = filepath.Join(config.ConfigDir(), "webui")
		}
		n, err := server.ReleaseFrontend(dir)
		if err != nil {
			log.Fatalf("webui-out: %v", err)
		}
		fmt.Printf("前端已释放到 %s（%d 文件）。-serve 时若该目录含 index.html 即优先服务它。\n", dir, n)
		return
	}

	// 自动加载 ~/.mizar/config.json（显式 flag 优先）
	cfg, cfgErr := config.Load(config.DefaultPath())
	if cfgErr != nil {
		// 整份文件解析失败：渠道配置读不出来，必须显式告警；
		// 否则会静默退回默认网关，看起来就像「渠道配置被破坏了」。
		log.Printf("⚠ 配置解析失败，已回退默认渠道（请修好 %s）: %v", config.DefaultPath(), cfgErr)
	} else {
		for _, w := range cfg.Warnings {
			log.Printf("⚠ 配置字段解析失败，已跳过该字段（其余配置仍生效）: %s", w)
		}
	}
	if cfgErr == nil && cfg.BaseURL != "" {
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["base-url"] {
			*baseURL = cfg.BaseURL
		}
		if !explicit["api-key"] {
			*apiKey = cfg.APIKey
		}
		if !explicit["model"] {
			*model = cfg.Model
		}
		if !explicit["ctx-window"] {
			// 循环依赖：*model 必须先定下来（上面刚赋过），窗口才能按模型取。
			// 优先级：model_context_windows（模型专属）→ provider 覆盖 → 全局 → 默认。
			*ctxWindow = cfg.EffectiveContextWindow(*model, cfg.ActiveProviderWindow())
		}
		loadedMode := cfg.APIMode
		if strings.TrimSpace(*apiMode) != "" {
			loadedMode = *apiMode
		}
		if strings.TrimSpace(loadedMode) == "" {
			loadedMode = "chat"
		}
		log.Printf("已加载配置 %s: model=%s thinking=%s window=%d api_mode=%s", config.DefaultPath(), *model, cfg.ThinkingStr(), *ctxWindow, loadedMode)
	}

	// —— 运行模式分发：显式 -serve/-gateway > -mode > config.run_mode > 平台默认 ——
	// Windows 未配置时默认 gui（双击 exe 直接开原生窗口，降低门槛；窗口不可用才回退浏览器），
	// 其它平台默认 interactive（保留终端调试习惯）。一次性命令（版本/MCP/工具/任务书等）都在上文已 return，不受影响。
	cfgRunMode := ""
	if cfgErr == nil && cfg != nil {
		cfgRunMode = cfg.RunMode
	}
	runMode := effectiveRunMode(*mode, cfgRunMode, runtime.GOOS, *serve, *gwOn)
	// gui 模式 = serve 模式 + 用原生窗口（而非浏览器）打开 Web UI。
	guiMode := runMode == "gui" && !*gwScan && !*gwProbe
	// gw-scan/gw-probe 是网关专属的一次性排障命令，沿用原流程，不被默认 serve 干扰。
	if !*gwScan && !*gwProbe {
		switch runMode {
		case "serve", "gui":
			*serve = true
			*gwOn = false // 显式 -serve 与 -gateway 冲突时，serve 优先
		case "gateway":
			*gwOn = true // -mode gateway / config.run_mode=gateway 进入网关分支
		}
	}
	log.Printf("运行模式: %s（flag=%q config=%q platform=%s）", runMode, *mode, cfgRunMode, runtime.GOOS)

	// 命令执行器（bash 工具 / ! 命令 / 插件 shell_exec 用哪个 shell）：
	// 优先恢复 /shell 持久化到 config 的选择，否则按平台自动探测
	// （Windows: pwsh → powershell → cmd；Unix: bash → sh）。
	if scfg, err := config.Load(config.DefaultPath()); err == nil {
		if scfg.Shell != "" {
			shell.Init(scfg.Shell)
			log.Printf("命令执行器已恢复: %s（%s）", shell.Current().String(), shell.Current().Path)
		}
		// 鼠标上报开关（/mouse 写入）：nil 时用平台默认（现各平台默认开启）。
		SetMouseFromConfig(scfg.Mouse)
	}

	// onSkillDirWrite 由下方技能库（skm）就绪后填充：往技能目录里写文件后重载技能库
	// 并重建技能提示段。插件 fs_write（/market install）、skill_manage / skill_manager、
	// write/edit 三条写入路径都经由它，否则新技能要重启才进索引（2026-12-30 审计）。
	var onSkillDirWrite func(path string) string
	// 宿主函数集
	host := &engine.HostFuncs{
		// Sleep：插件 sleep(ms) 原生休眠（time.Sleep，不开进程）。此前从未赋值，
		// sleep 宿主函数一直没注册，插件只能拿 powershell.exe 模拟——Linux 上
		// 必然 exit 127。上限 60s 防止插件写错单位把会话挂死。
		Sleep: func(ms int) {
			if ms < 0 {
				ms = 0
			}
			if ms > 60000 {
				ms = 60000
			}
			time.Sleep(time.Duration(ms) * time.Millisecond)
		},
		FSRead: func(p string) (string, error) {
			fi, err := os.Stat(p)
			if err != nil {
				return "", err
			}
			if fi.Size() > 10*1024*1024 {
				return "", fmt.Errorf("FSRead: %s is %.1fMB (limit 10MB); use fs_read_range for seek reads", p, float64(fi.Size())/1024/1024)
			}
			b, err := os.ReadFile(p)
			return string(b), err
		},
		// FSReadRange：有界 seek 读取。返回 [content, totalSize, error]。
		// 单次最多 4MB，大文件插件用循环分片读。
		FSReadRange: engine.FSReadRangeFn,
		// FSWrite：自动创建父目录（pluginFSWrite，见 pluginfshost.go）。
		// 写入技能目录（~/.mizar/skills）后顺带重载技能库 —— /market install 走的就是
		// 这条路（插件用 fs_write 落盘 SKILL.md），不重载的话「装完即用」是假的。
		FSWrite: func(p, c string) error {
			err := pluginFSWrite(p, c)
			if err == nil && onSkillDirWrite != nil {
				onSkillDirWrite(p)
			}
			return err
		},
		FSList: func(dir string) ([]string, error) {
			es, e := os.ReadDir(dir)
			if e != nil {
				return nil, e
			}
			out := make([]string, 0, len(es))
			for _, x := range es {
				out = append(out, x.Name())
			}
			return out, nil
		},
		// ShellExec：插件 shell_exec(cmd) —— 交给平台默认 shell（Unix=bash/sh，
		// Windows=PowerShell/cmd），保证插件在 Windows 上也能执行命令。
		ShellExec: func(cmd string) (string, error) {
			out, err := shell.Command(cmd).CombinedOutput()
			return shell.CleanOutput(string(out)), err
		},
		Log: func(msg string) { log.Print(msg) },
		// Env：插件读环境变量（HOME 做跨平台兜底，见 pluginEnv）。
		Env: pluginEnv,
		// UISetStatus：插件写状态栏命名段（status_bar(key, text)）。
		// TUI 第一行与 WebUI 状态栏共用 internal/uistatus 注册表。
		UISetStatus: uistatus.Set,
		// UINotify：插件主动给用户推一条提示（notify_user(text)）。
		// 走既有 uiNotices 扇出：TUI 状态栏 toast / WebUI notice / IM 网关主渠道。
		// 接收者在各运行模式启动时才注册，所以这里是函数值（运行期解析），
		// 不是启动时的快照。
		UINotify: emitUINotice,
		// UIBusy / UISay：插件 is_busy() / ui_say(text) 的宿主实现（扇出注册表）。
		// 接收端同样由各运行模式启动时才注册。
		UIBusy: emitUIBusy,
		UISay:  emitUISay,
		// AIInput：插件 ai_input(text, mode) → 喂进当前模式的 AI 输入（见 registerAIInput）。
		// 与 UINotify 同理，接收端由各运行模式启动时才注册，这里只放函数值。
		AIInput: emitAIInput,
		// DBQuery：内置数据库查询（sqlite3/mysql/postgres），插件 db_query() 直达
		DBQuery: engine.DBQueryFn,
		// DBExecBatch：事务批量执行，插件 db_exec_batch() 直达（连接池复用）
		DBExecBatch: engine.DBExecBatchFn,
		// DBClose：关闭连接丢弃会话残留，插件 db_close() 直达
		DBClose: engine.DBCloseFn,
	}
	// 启动 db 连接池空闲回收（文件库 5min 未用自动 Close，:memory: 永久保留）
	engine.StartDBReaper()
	// MCPCall：外部 MCP server 长尾能力（Redis/Kafka/MongoDB 等），插件 mcp_call() 直达
	mcpReg := engine.NewMCPRegistry(nil)
	// mcpConfs 供系统提示注入「有哪些 MCP 能力、怎么调」（见 mcpPromptGuide）。
	var mcpConfs []engine.MCPServerConf
	if *noMCP {
		log.Printf("已禁用 MCP（--no-mcp）: mcp_call 不可用")
	} else if servers, src, err := config.LoadMCPServers(); err != nil {
		// MCP 独立配置文件坏了只影响 MCP，不再牵连 LLM 渠道配置。
		log.Printf("MCP 配置读取失败（%s，mcp_call 不可用）: %v", src, err)
	} else if len(servers) > 0 {
		mcpReg = engine.NewMCPRegistry(servers)
		mcpConfs = servers
		log.Printf("MCP server 配置 %d 个（来源 %s）: %s", len(servers), src, mcpNames(servers))
	} else {
		log.Printf("未配置 MCP server（mcp_call 不可用；%s 或 /mcp add 启用）", config.MCPPath())
	}
	defer mcpReg.Close()
	host.MCPCall = mcpReg.CallFn()
	runtimeMCPRegistry = mcpReg
	// NetBridge：插件 TCP 网络能力（listen/dial/send/recv/close/stop），实现分布式通信/自定义协议
	host.NetBridge = engine.NewNetBridge()
	// UDPBridge：插件 UDP 能力（udp_listen/udp_send/udp_close）——局域网自发现用（广播/组播）
	host.UDPBridge = engine.NewUDPBridge()
	// LanScan：网段存活探测（lan_scan）——UDP 组播被网络设备拦掉时的发现兜底
	host.LanScan = engine.LanScan
	// FTPBridge：插件 FTP 客户端（connect/list/upload/download/mkdir/rmdir/delete/rename/close）
	host.FTPBridge = engine.NewFTPBridge()
	// WSClient：插件 WS 客户端（连外部长连接服务，如飞书），ws_connect/send/onmessage/close
	host.WSClient = engine.NewWSClientBridge()
	// BrowserBridge：插件真实浏览器驱动（CDP 直连客户机已有的 Chrome/Chromium/Edge/Brave/Firefox），
	// browser_open/goto/eval/click/type/snapshot/html/screenshot/tabs/new_tab/wait/close
	host.BrowserBridge = engine.NewBrowserBridge()
	// 插件 HTTP 能力：统一 http_request(method,url,body,headers) + 薄封装 http_get/http_post
	// llmUA 在 client 创建后绑定，插件出站请求默认带同一个自定义 UA（显式 headers 可覆盖）。
	llmUA := func() string { return "" }
	httpDo := func(method, url, body, headersJSON string) (string, error) {
		req, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		if ua := llmUA(); ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		if headersJSON != "" {
			var hdr map[string]string
			if err := json.Unmarshal([]byte(headersJSON), &hdr); err != nil {
				return "", fmt.Errorf("http headers: %w", err)
			}
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
		}
		hc := &http.Client{Timeout: 30 * time.Second}
		resp, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		if err != nil {
			return "", err
		}
		if resp.StatusCode >= 400 {
			return string(b), fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		return string(b), nil
	}
	host.HTTPRequest = httpDo
	host.HTTPGet = func(url string) (string, error) { return httpDo("GET", url, "", "") }
	host.HTTPPost = func(url, body string) (string, error) { return httpDo("POST", url, body, "") }
	// 把版本号注入 LLM 客户端，出站 AI 请求 UA 末尾附带它供服务端分辨版本。
	llm.SetVersion(version)
	// 提供真实 LLM 给插件 llm_chat
	client := llm.NewOpenAI(*baseURL, *apiKey, *model)
	// API 协议模式：-api-mode 显式参数优先，否则读 config.json 的 api_mode（默认 chat）。
	if m := strings.TrimSpace(*apiMode); m != "" {
		client.SetAPIMode(m)
	}
	if cfg, err := config.Load(config.DefaultPath()); err == nil {
		client.SetThinkingLevel(cfg.ThinkingStr())
		client.SetThinkingStyle(cfg.ThinkingStyle)
		client.SetUserAgent(cfg.UserAgent)
		if strings.TrimSpace(*apiMode) == "" {
			client.SetAPIMode(cfg.APIMode)
		}
		mcpReg.SetUserAgent(cfg.UserAgent)
		mcpUserAgent = cfg.UserAgent
	}
	// 每次调用时读取当前客户端 UA：/config、/provider 等切换后无需重新绑定。
	llmUA = func() string { return client.UserAgent() }
	host.LLMChat = func(messagesJSON string) (string, error) {
		var msgs []agent.Message
		if err := json.Unmarshal([]byte(messagesJSON), &msgs); err != nil {
			return "", err
		}
		return client.Chat(msgs)
	}
	// ai_chat / ai_chat_stream：插件直连 LLM（复用主程序 LLM 通道）
	host.AIChat = func(reqJSON string) (string, error) {
		var req llm.AIChatRequest
		if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
			return "", fmt.Errorf("ai_chat: %w", err)
		}
		return client.AIChat(req)
	}
	host.AIChatStream = func(reqJSON string, onDelta func(deltaJSON string)) (string, error) {
		var req llm.AIChatRequest
		if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
			return "", fmt.Errorf("ai_chat_stream: %w", err)
		}
		return client.AIChatStream(req, func(d agent.StreamDelta) {
			b, _ := json.Marshal(llm.AIChatStreamDelta{Thinking: d.Thinking, Content: d.Content})
			onDelta(string(b))
		})
	}

	// ---- PC-use：Windows 桌面自动化宿主函数（窗口/控件/输入/截图/OCR）----
	host.PcListWindows = win32.ListWindows
	host.PcListControls = win32.ListControls
	host.PcGetWindowInfo = win32.GetWindowInfo
	host.PcActivateWindow = win32.ActivateWindow
	host.PcClick = win32.Click
	host.PcSendKey = win32.SendKey
	host.PcTypeText = win32.TypeText
	host.PcScreenshot = win32.Screenshot
	ocrBackend := func(argsJSON string) string {
		var a struct {
			Backend string `json:"backend"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &a)
		b := strings.ToLower(strings.TrimSpace(a.Backend))
		if b == "" {
			b = strings.ToLower(strings.TrimSpace(os.Getenv("MIZAR_PC_OCR_BACKEND")))
		}
		if b == "" {
			b = "auto"
		}
		return b
	}
	// pcOcrVLM：复用主程序 LLM 通道做视觉识别；坐标从图片像素换算回屏幕坐标。
	pcOcrVLM := func(argsJSON string) (string, error) {
		var a win32.OcrArgs
		if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
			return "", err
		}
		path := a.Path
		tmp := false
		if path == "" {
			path = filepath.Join(os.TempDir(), fmt.Sprintf("mizar-vlm-%d.png", time.Now().UnixNano()))
			tmp = true
			shotJSON, _ := json.Marshal(win32.ScreenshotArgs{Path: path, X: a.X, Y: a.Y, W: a.W, H: a.H})
			if _, err := win32.Screenshot(string(shotJSON)); err != nil {
				return "", err
			}
		}
		if tmp {
			defer os.Remove(path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		mime := "image/png"
		switch strings.ToLower(filepath.Ext(path)) {
		case ".jpg", ".jpeg":
			mime = "image/jpeg"
		case ".gif":
			mime = "image/gif"
		case ".webp":
			mime = "image/webp"
		}
		zero := 0.0
		req := llm.AIChatRequest{
			System: "你是 OCR 引擎。只输出 JSON，不要解释，不要 Markdown 代码块。",
			Messages: []llm.AIChatMsg{{Role: "user", Content: `识别图片中的全部可见文字。
只输出如下 JSON（x/y/w/h 为图片像素坐标，左上角为原点）：
{"text":"按阅读顺序拼接的全部文字","words":[{"text":"词","x":0,"y":0,"w":0,"h":0}]}`}},
			Images:      []llm.AIChatImage{{Base64: base64.StdEncoding.EncodeToString(b), MIME: mime}},
			Temperature: &zero,
		}
		out, err := client.AIChat(req)
		if err != nil {
			return "", fmt.Errorf("VLM OCR 失败: %w", err)
		}
		text := strings.TrimSpace(out)
		if strings.HasPrefix(text, "```") {
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				text = strings.TrimSuffix(text[i+1:], "```")
				text = strings.TrimSpace(text)
			}
		}
		var res win32.OcrResult
		if err := json.Unmarshal([]byte(text), &res); err != nil {
			return "", fmt.Errorf("VLM OCR 返回不是 JSON: %w: %s", err, out)
		}
		res.Backend = "vlm"
		if res.Language == "" {
			res.Language = "auto"
		}
		if res.Words == nil {
			res.Words = []win32.OcrWord{}
		}
		for i := range res.Words {
			res.Words[i].X += a.X
			res.Words[i].Y += a.Y
		}
		outBytes, err := json.Marshal(res)
		if err != nil {
			return "", err
		}
		return string(outBytes), nil
	}
	host.PcOcrVLM = pcOcrVLM
	host.PcOcr = func(argsJSON string) (string, error) {
		switch ocrBackend(argsJSON) {
		case "vlm":
			return pcOcrVLM(argsJSON)
		case "windows":
			return win32.Ocr(argsJSON)
		default: // auto：Windows 内置 OCR 优先，失败或空结果切 VLM
			res, err := win32.Ocr(argsJSON)
			if err == nil {
				var r win32.OcrResult
				if json.Unmarshal([]byte(res), &r) == nil && strings.TrimSpace(r.Text) != "" {
					return res, nil
				}
				err = fmt.Errorf("windows OCR 结果为空")
			}
			vlm, vlmErr := pcOcrVLM(argsJSON)
			if vlmErr == nil {
				return vlm, nil
			}
			return "", fmt.Errorf("OCR 失败（windows: %v；vlm: %v）", err, vlmErr)
		}
	}
	host.PcFindText = func(argsJSON string) (string, error) {
		var a win32.FindTextArgs
		if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
			return "", err
		}
		if a.Text == "" {
			return "", fmt.Errorf("pc_find_text: 需要 text")
		}
		ocrJSON, err := host.PcOcr(argsJSON)
		if err != nil {
			return "", err
		}
		return win32.FindTextInOcr(a.Text, ocrJSON)
	}
	// LSP 插件桥接：JS 插件用 lsp_register_diagnostic(name, fn) 注册诊断提供者。
	// fn(uri string) => jsonString（诊断数组 [{startLine,startChar,endLine,endChar,severity,message,source}]）
	host.LSPRegisterDiagnostic = func(name string, fn func(uri string) string) error {
		return lsp.RegisterDiagnosticProvider(lsp.NewJSDiagnosticProvider(name, fn))
	}
	host.LSPRegisterCompletion = func(name string, fn func(uri string, line, col int) string) error {
		return lsp.RegisterCompletionProvider(lsp.NewJSCompletionProvider(name, fn))
	}
	host.LSPUnregisterDiagnostic = lsp.UnregisterDiagnosticProvider
	host.LSPUnregisterCompletion = lsp.UnregisterCompletionProvider

	// host_listen：由插件 Manager 接管（internal/plugins/loader.go 中实现）

	extAbs, err := filepath.Abs(*extDir)
	if err != nil {
		log.Fatal(err)
	}
	// 插件目录默认 ~/.mizar/extensions（全局，跨项目共享）
	if *extDir == "" {
		extAbs = filepath.Join(config.ConfigDir(), "extensions")
	}
	if _, err := os.Stat(extAbs); os.IsNotExist(err) {
		if err := os.MkdirAll(extAbs, 0o755); err != nil {
			log.Fatal(err)
		}
	}

	skAbs, _ := filepath.Abs(*skillDir)
	// 技能目录默认 ~/.mizar/skills（与全局 AGENTS.md/config.json 同根，避免相对路径漂移）
	if *skillDir == "skills" {
		skAbs = filepath.Join(config.ConfigDir(), "skills")
	}
	if _, err := os.Stat(skAbs); os.IsNotExist(err) {
		if err := os.MkdirAll(skAbs, 0o755); err != nil {
			log.Fatal(err)
		}
	}

	// 释放内置插件/技能（随二进制发布）。--no-assets 可关闭。
	// 按版本号同步：缺失→写入；内置版本（文件头 @version）比现场新→覆盖（原文件备份 .bak）；
	// 其它保留不动。判据写在文件里，人眼可见——旧的内容哈希清单机制会因一次手拷就永久冻结。
	if !*noAssets {
		r := assets.Release(extAbs, skAbs)
		if len(r.Written) > 0 {
			log.Printf("已释放内置插件/技能 %d 个: %v", len(r.Written), r.Written)
		}
		if len(r.Updated) > 0 {
			log.Printf("已更新内置插件/技能 %d 个（原文件备份为 .bak）: %v", len(r.Updated), r.Updated)
		}
		// 内置策略模板释放到 ~/.mizar/policies/（用户改动过的模板保留不动，
		// 用户在同名文件里自由演化策略；默认模板返回空决策 = 零行为变化）。
		polAbs := filepath.Join(config.ConfigDir(), "policies")
		_ = os.MkdirAll(polAbs, 0o755)
		pr := assets.ReleaseTree("policies", polAbs, false)
		if len(pr.Written) > 0 {
			log.Printf("已释放内置策略模板 %d 个: %v", len(pr.Written), pr.Written)
		}
	}

	// 技能使用统计（默认开启，全局配置 skill_stats_enabled=false 关闭）
	stats := skills.LoadStats(filepath.Join(config.ConfigDir(), "skill_stats.json"))

	pm := plugins.NewManager(extAbs, host)
	// 读入插件禁用清单（.disabled.json）——被禁用的插件不加载
	pm.LoadDisabledPlugins()
	// 注意（2026-11-15 审计修复）：此处**不能**把技能禁用名单传给 SetDisabledTools
	// ——那个函数屏蔽的是「工具注册表」（按工具名），而 stats 里存的是技能名。
	// 曾经的接线导致「禁用技能」实际屏蔽了同名工具、且技能照旧注入。
	// 正确的禁用点在下方的 skm.SetDisabledFromList（技能加载后、渲染前）。
	// agent 实例先声明后赋值（builtins.All 的插件热重载回调需要引用它）
	a := agent.New(client, pm)
	// 技能/记忆提示段在母体与克隆之间共享（WebUI/网关每会话一个克隆）：
	// 否则 /skills disable|enable、后台复盘、记忆写入之后，已存在的会话克隆
	// 仍持旧串 —— 「禁用了技能老会话里还在」「新记的事实老会话看不到」。
	a.EnableSharedPrompts()
	// 出站会话头（x-session-id）：网关（璇玑）据此做账号亲和，同一会话的连续
	// 请求才会打到同一上游实例——否则 codebuddy 十账号轮转下，前缀缓存按实例
	// 隔离，命中率会在 99% ↔ 45% 之间锯齿，单次成本差 20 倍。
	// 用函数而非静态字段：TUI 里 /session 切换、/fork 分叉会改 *sessionID。
	a.SessionIDFn = func() string {
		if sessionID == nil {
			return ""
		}
		return *sessionID
	}
	// 权限门禁（GAP-S2）：默认 auto（现行为零破坏），config.json permission_mode
	// opt-in。主代理与子代理共用同一实例（进程级策略，/permission 运行时可切）。
	permGate := agent.NewPermissionGate(agent.PermAuto)
	if cfgPerm, err := config.Load(config.DefaultPath()); err == nil && cfgPerm.PermissionMode != "" {
		if m, ok := agent.ParsePermissionMode(cfgPerm.PermissionMode); ok {
			permGate.SetMode(m)
			log.Printf("权限门禁已启用: %s（config.json permission_mode）", m)
		}
	}
	a.Permission = permGate
	// 插件自动热重载：write/edit 写入插件目录内的 .ts/.js 文件后触发。
	// 解决“模型自己写插件 → 未重载就调用 → tool not found 错误循环”的自举断裂问题。
	onPluginChanged := onPluginFileWritten(extAbs, pm, a)
	// 技能目录同理：write/edit 改了 SKILL.md 后重载技能库（onSkillDirWrite 在下方技能库
	// 就绪后赋值；此刻是 nil，首次调用时才有值——闭包捕获变量，不是快照）。
	onFileChanged := func(path string) string {
		if out := onPluginChanged(path); out != "" {
			return out
		}
		if onSkillDirWrite != nil {
			return onSkillDirWrite(path)
		}
		return ""
	}
	// 注册 pi 式内置工具（bash/grep/find/read/write/edit/ls/skill_manage + dsh 复刻）
	for _, t := range builtins.All(skAbs, onFileChanged) {
		pm.RegisterBuiltin(t)
	}
	for _, t := range lsp.All() {
		pm.RegisterBuiltin(t)
	}
	// 显式 reload 工具（自举兜底：模型用 bash 等方式改动插件文件后可主动调用 reload_plugins）
	pm.RegisterBuiltin(plugins.Tool{
		Name:        "reload_plugins",
		Description: "Reload all plugin files from the plugin directory (hot reload). Call this after creating/modifying a plugin (.ts/.js) file via bash or other means so its tool_*/command_* functions take effect. Returns loaded/failed list with compile errors. Args: {}.",
		Run: func(args string) (string, error) {
			return reloadPlugins(pm, a), nil
		},
	})
	lsp.Init(*lspBinary)
	loaded, failed := pm.LoadAll()
	// 同步插件导出的斜杠命令到注册表（NewAgent 时插件尚未加载，
	// 与 helpers.go reloadPlugins 的 SyncFromPlugins 同一套路径）
	a.Commands.SyncFromPlugins(pluginAgentCommands(pm))
	for _, f := range loaded {
		log.Printf("插件加载: %s", f)
	}
	for f, e := range failed {
		log.Printf("插件失败: %s: %v", f, e)
	}
	tools := pm.Tools()
	log.Printf("工具 %d | 命令 %d", len(tools), len(pm.Commands()))
	var names []string
	for _, t := range tools {
		names = append(names, t.Name)
	}
	log.Printf("  工具: %s", strings.Join(names, ", "))

	// 技能使用统计回调（每次工具调用 +1；周报每周提示，距上次 ≥7 天触发）
	if cfg, err := config.Load(config.DefaultPath()); err == nil && cfg.SkillStatsOn() {
		pm.SetOnToolCall(func(name string) {
			stats.Incr(name)
			toolUsageMu.Lock()
			toolUsage[name]++
			toolUsageMu.Unlock()
		})
		// 每周提示使用情况（距上次 ≥7 天触发）
		if stats.DueReport(time.Now()) {
			fmt.Printf("\n%s\n", stats.Report(cfg.SkillStatsTop()))
			stats.MarkReported(time.Now())
		}
	} else if err != nil {
		log.Printf("统计配置读取失败（默认开启）: %v", err)
	}

	// 技能加载（全量渲染，System prompt 字节稳定——禁用只影响工具注册表）
	skm := skills.NewManager(skAbs)
	skLoaded, skFailed := skm.LoadAll()
	// 应用技能禁用名单（来自周报「禁用 xxx」，2026-11-15 审计修复）。
	// 必须在 RenderIndex/RenderAll 之前——禁用后不进系统提示、不出现在 /skills 列表。
	if disabledSkills := stats.DisabledNames(); len(disabledSkills) > 0 {
		skm.SetDisabledFromList(disabledSkills)
		builtins.SetDisabledSkills(disabledSkills) // 工具层复核（skill 工具拒读）
		log.Printf("已禁用 %d 个技能（skill_stats）：%s", len(disabledSkills), strings.Join(disabledSkills, ", "))
	}
	// 技能注册进统计（0 次使用也计入周报最低活跃）
	for _, s := range skm.All() {
		stats.Ensure(s.Name)
	}
	// 逐条「技能加载: xxx」不再刷屏（列表可用 /skills 查）；失败仍要报。
	for f, e := range skFailed {
		log.Printf("技能失败: %s: %v", f, e)
	}
	// AGENTS.md 自动读取（全局 ~/.mizar/AGENTS.md + 局部向上查找，相加注入）
	wd := *workDir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	// 技能注入：默认索引模式（缓存友好，正文 read 按需加载）；配置 full = 全量正文。
	// CurrentProject：项目技能（project-<目录名>）只对当前项目注入，防止把
	// 其它项目的项目技能带进新会话（模型读到会误认工作目录）。
	// config 读取失败也回退 index（不再回退 full，避免几十个技能全量塞进 system）。
	skOpt := skills.RelevanceOptions{CurrentProject: filepath.Base(wd)}
	skMode := "index"
	skPrompt := ""
	if cfg, err := config.Load(config.DefaultPath()); err != nil || cfg.SkillInjectIsIndex() {
		// 系统提示只放「常驻技能（always:true）+ 当前项目技能」——刻意不放全部：
		// 技能会随项目数量增长，全量注入会把上下文吃光；开局也没有任务文本，
		// 按名字序猜前 N 条只会引入无关条目。
		// 与本次任务相关的那些在 Run 里按任务文本补一段（Agent.SkillRelevant）。
		skPrompt = skm.RenderRelevant("", skOpt)
	} else {
		skMode = "full"
		skPrompt = skm.RenderAll()
	}
	if skPrompt != "" {
		log.Printf("技能注入 %d 个 (%s)", len(skLoaded), skMode)
	}
	a.SetSkillsPrompt(skPrompt)
	// 技能目录写入后重载技能库（/market install 的 fs_write、skill_manage / skill_manager、
	// write/edit 直接改 SKILL.md 三条写入路径都覆盖）——否则「装完即用」是假的：
	// skm 只在启动/后台复盘//skills enable/learn 时才 LoadAll，新技能要重启才进索引。
	reloadSkills := func() {
		skm.LoadAll()
		if disabled := stats.DisabledNames(); len(disabled) > 0 {
			skm.SetDisabledFromList(disabled)
		}
		a.SetSkillsPrompt(renderSkillsPrompt(skm, cfgSkillMode(), skOpt))
		a.ReloadTools()
	}
	onSkillDirWrite = func(path string) string {
		if path == "" || skAbs == "" {
			return ""
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		rel, rerr := filepath.Rel(skAbs, abs)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			return "" // 不在技能目录内，不管
		}
		reloadSkills()
		return "\n[技能库已重载] 检测到技能目录变更，已重新扫描并刷新技能索引"
	}
	builtins.SetSkillChangedHook(func(p string) { onSkillDirWrite(p) })
	// 按本次任务再补一段相关技能（不破坏 system 前缀缓存：它作为消息插入）。
	a.SkillRelevant = func(task string) string {
		if cfg, err := config.Load(config.DefaultPath()); err == nil && !cfg.SkillInjectIsIndex() {
			return "" // full 模式已经全量注入，不重复
		}
		return skm.RenderRelevant(task, skOpt)
	}
	// 工具使用次数快照：index 模式的索引段据此隐藏 0 次使用的长尾工具
	// （实测 51/86 个延迟工具常年 0 使用，占索引段 73% 的字节）。
	// 传函数而不是快照 map：进程长期运行时（gateway/serve）统计会变，
	// 每次取最新值；agent 侧在会话内首次渲染时冻结，不逐轮抖动。
	a.ToolUses = stats.UsesSnapshot
	// 项目信任（P-5 简化版）：工作目录里的 AGENTS.md/.cursorrules/USER.md 与
	// .mizar/prompts/*.md 属「项目级资源」，克隆来的仓库可借此注入指令。
	// 首次进入需确认一次（交互环境询问；非交互按拒绝跳过项目资源，不阻塞）。
	trustStore := trust.NewStore(config.ConfigDir())
	projectTrusted, hadProjectRes := trust.Ensure(trustStore, wd, func(res []string) bool {
		return askProjectTrust(res)
	})
	if hadProjectRes {
		if projectTrusted {
			log.Printf("项目信任: 已信任（%s），注入项目级资源", wd)
		} else {
			log.Printf("项目信任: 未信任（%s），跳过项目级 AGENTS.md/.cursorrules/USER.md/.mizar/prompts（/trust 管理）", wd)
		}
	}
	if hadProjectRes && !projectTrusted {
		// 只放行全局 ~/.mizar 下的文件；项目文件跳过
		globalDir := config.ConfigDir()
		a.ContextAllow = func(path string) bool {
			abs, err := filepath.Abs(path)
			if err != nil {
				return false
			}
			return strings.HasPrefix(abs, globalDir+string(filepath.Separator))
		}
	}
	contextPrompt := context.LoadContextFilesAllowing(wd, a.ContextAllow)
	if contextPrompt != "" {
		log.Printf("上下文文件注入: %s", strings.Join(context.ContextFiles(wd), ", "))
	}
	// SOUL.md 身份声明（跨会话稳定，注入 stable+context 层）
	a.Soul = context.LoadSoul()
	if a.Soul != "" {
		log.Printf("SOUL.md 注入: %s", context.SoulPath())
	}

	// 敏感信息脱敏（2026-11-15，默认开启）：会话落盘/导出/诊断日志里的
	// API key、token、私钥等会被掩码。config.json security_redact=false 可关闭。
	if cfgSec, err := config.Load(config.DefaultPath()); err == nil {
		redact.SetEnabled(cfgSec.SecurityRedactOn())
		if !cfgSec.SecurityRedactOn() {
			log.Printf("⚠ 敏感信息脱敏已关闭（config.json security_redact=false）")
		}
	}

	// 图片读取（P-7，opt-in）：config image_read=true 时 read 工具把图片作为
	// 视觉附件回传（需多模态网关）。默认关闭，避免向非多模态端点发 content 数组。
	if cfgImg, err := config.Load(config.DefaultPath()); err == nil && cfgImg.ImageReadOn() {
		agent.SetImageVisionEnabled(true)
		log.Printf("图片读取已启用（read 工具对图片文件回传视觉附件）")
	}

	// 会话存储（模仿 pi Agent：按工作路径自动分目录，路径记忆）
	sessAbs := *sessDir
	// 默认值（字面量 "~/.mizar/sessions"）要跟着 profile 走，否则 -profile 下会话
	// 还是写进默认 ~/.mizar —— 多实例的上下文就串了。显式传 -sessions 时按用户给的走。
	if sessAbs == "~/.mizar/sessions" {
		sessAbs = filepath.Join(profile.Dir(), "sessions")
	}
	if strings.HasPrefix(sessAbs, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			sessAbs = filepath.Join(home, strings.TrimPrefix(sessAbs, "~/"))
		}
	}
	st := session.New(sessAbs)

	// 结构化长期记忆（C-7，对齐 CodeBuddy 四分类）：全局部分在
	// ~/.mizar/memory/MEMORY.md（user/feedback/reference）；project 分类按
	// 工作路径分文件，落在 ~/.mizar/sessions/<路径key>/MEMORY.md——与该项目
	// 的会话同目录（仿 sessions 结构）。跨项目注入 project 条目会让模型误认
	// 当前项目（2026-11-16 实测），故分文件注入。
	memStore := memory.NewStore(filepath.Join(config.ConfigDir(), "memory"))
	// 写入时 80% 预警：推送到对话/日志，避免 MEMORY.md 静默截断。
	memStore.OnBudgetWarning = func(st memory.BudgetStatus) {
		log.Printf("⚠ %s", st.Warning)
		if a.VerboseLog != nil {
			a.VerboseLog("⚠ " + st.Warning)
		}
	}
	memInject := true
	if cfgMem, err := config.Load(config.DefaultPath()); err == nil {
		memInject = cfgMem.MemoryOn()
	}
	// 项目记忆存储（pathKey 为空=拿不到工作目录，退回全局文件，保持旧行为）
	pathKey := session.EncodePathKey(wd)
	var projMem *memory.Store
	if pathKey != "" {
		projMem = memory.NewStorePath(filepath.Join(sessAbs, pathKey, "MEMORY.md"), true)
		if err := projMem.Load(); err != nil {
			log.Printf("项目记忆加载失败（忽略）: %v", err)
		}
	}
	refreshMemPrompt := func() {
		if !memInject {
			return
		}
		prompt := memStore.Render()
		if projMem != nil {
			prompt += projMem.Render()
		}
		a.SetMemoryPrompt(prompt)
	}
	if err := memStore.Load(); err != nil {
		log.Printf("结构化记忆加载失败（忽略）: %v", err)
	}
	if cnt, _ := memStore.Count(); cnt > 0 {
		if memInject {
			log.Printf("结构化记忆注入: %d 条（%s）", cnt, memStore.Path())
		} else {
			log.Printf("结构化记忆已加载 %d 条，但自动注入被关闭（config.json memory_enabled=false）", cnt)
		}
	}
	if projMem != nil {
		if cnt, _ := projMem.Count(); cnt > 0 && memInject {
			log.Printf("项目记忆注入: %d 条（%s）", cnt, projMem.Path())
		}
	}
	if memInject {
		prompt := memStore.Render()
		if projMem != nil {
			prompt += projMem.Render()
		}
		a.SetMemoryPrompt(prompt)
	}

	// 会话全文搜索（H-1）：SQLite FTS5 增量索引，放在会话根目录（跨作用域共享）。
	// 打不开（磁盘只读/FTS5 不可用）时降级为 nil——session_search 工具不注册，
	// 其余功能完全不受影响。
	ssIdx, ssErr := sessionsearch.Open(filepath.Join(sessAbs, "search.db"))
	if ssErr != nil {
		log.Printf("会话搜索索引不可用（忽略）: %v", ssErr)
		ssIdx = nil
	}
	if ssIdx != nil {
		defer ssIdx.Close()
	}
	if pathKey != "" {
		st = st.Scoped(pathKey)
		log.Printf("路径记忆: 会话目录 %s/%s", sessAbs, pathKey)
	}
	// -c / -continue：续接「全局最后一次退出的会话」。
	// 状态记录在会话根目录（~/.mizar/sessions/last-session.json）这一唯一文件中，
	// 与当前工作路径无关（用户要求：全局最后一个，而不是某个路径下的最后一个）。
	// 未指定 -session 时生效。
	if (*contLast || *contLast2) && *sessionID == "" {
		if id, scope := st.Last(); id != "" {
			// 该会话可能位于其它路径作用域（或平铺存储），切换到对应作用域以便加载
			st = session.New(sessAbs)
			if scope != "" {
				st = st.Scoped(scope)
			}
			pathKey = scope
			if st.Exists(id) {
				*sessionID = id
				log.Printf("-c: 续接全局最后退出的会话 %s（作用域 %q）", id, scope)
			}
		}
		if *sessionID == "" {
			log.Printf("-c: 未找到上次退出的会话，改为新建会话")
		}
	}
	// 路径记忆：未指定 -session 时，自动创建新 UUID 会话（不再自动恢复 latest）
	// 用户需显式用 -session <id> 续接历史会话
	// （task 单次执行不自动创建，保持显式 -session 才落盘的原行为）
	if *sessionID == "" && pathKey != "" && *task == "" && !*serve && !*gwOn && !*gwScan && !*gwProbe {
		*sessionID = uuid.New().String()
		log.Printf("路径记忆: 新会话 %s（当前路径）", *sessionID)
	}

	a.PluginDir = extAbs
	a.WorkDir = wd
	// 仓库地图摘要：进入代码项目就自动给模型一份「这是什么样的仓库」的坐标系，
	// 不必等它先 grep 撞一圈（见 internal/agent/repo_mapprompt.go）。
	a.RepoMapPrompt = agent.RepoMapSummary(wd)
	agent.WorkDirs().Init(wd)
	agent.WorkDirs().RegisterAgent(a)
	// 默认启用弱模型宽容策略：死循环检测 + 解析失败降级 + LLM 故障重试
	a.Tuner = agent.DefaultTuner()
	// 完成度自检：模型在待办清单还有未完成项时就说「完成了」结束本轮，
	// 这里拦一下并注入提醒继续跑（修「没做完就停，必须手打继续」）。
	// Pending 注入而非在 agent 包里直接读 builtins，避免双向依赖。
	// 压缩后重注入待办（H-2，对齐 hermes format_for_injection）：压缩摘要会
	// 吃掉 todo 结果，模型随即遗忘未完成项。注入 pending 列表让主循环继续。
	a.TodoInject = builtins.RenderForInjection
	a.Completeness = agent.NewCompletenessGate(func() []string {
		var pending []string
		for _, t := range builtins.PiTodoList() {
			if !t.Done {
				// 带上 id：提醒里直接给出可执行的 toggle 目标，弱模型不必再查 list
				pending = append(pending, fmt.Sprintf("#%d %s", t.ID, t.Text))
			}
		}
		return pending
	})
	// 从配置读取重试参数（0 = 保持默认）
	if cfg, err := config.Load(config.DefaultPath()); err == nil {
		a.Tuner.WithRetryConfig(cfg.RetryMaxRetries, cfg.RetryBaseDelayMs)
	}
	// 后台任务注册表（bash run_in_background + job_* 工具共用）
	a.Jobs = jobs.NewRegistry()
	// 会话目标服务
	goalSvc := agent.NewGoalService()
	a.GoalService = goalSvc
	// GoalLoop：每轮后自动 judge，续跑直到目标完成（复刻 hermes Ralph loop）
	a.GoalLoop = agent.NewGoalLoop(goalSvc, agent.DefaultGoalLoopConfig())
	a.GoalLoop.SetCwd(wd)
	// 辅助 judge 函数：用主 LLM
	auxLLM := a.LLM
	a.AuxLLM = auxLLM
	goalSvc.SetJudgeFn(agent.BuildDefaultJudgeFn(auxLLM))
	// Subagent 管理器：共享 LLM + 插件注册表，结果通过 Jobs 完成通知回灌主循环。
	// 用 a.LLM（LLM 接口，Run 内部按能力选 tools/ctx），不再只取 ToolCallLLM——
	// 后者会把子 agent 困在「无工具、不可取消」的纯聊天壳里。
	a.SubAgents = agent.NewSubagentManager(agent.SubagentConfig{
		ParentLLM:  a.LLM,
		ParentSys:  a.System,
		Plugins:    pm,
		Permission: permGate,
		// 上下文压缩 + 弱模型宽容（2026-11-15 审计修复）：此前子代理这两项恒 nil，
		// 长任务会撞上下文上限直接失败。注意 Compactor 是共享实例：它只读取
		// ContextWindow/Reserve/Keep 策略，统计状态在每次 Compact 调用内局部计算。
		Compactor: a.Compactor,
		Tuner:     a.Tuner,
		// 子代理的出站请求沿用主会话 id（x-session-id）：网关按会话做账号亲和，
		// 子代理与主代理共享前缀，换号同样命中率断崖。
		ParentSessionID: func() string { return a.SessionIDForOutbound() },
		// 行为指标：子代理也上报（source=subagent）。用闭包而非直接传
		// a.RunMetrics——后者在这段代码之后才赋值（见下方 stats 区）。
		RunMetrics: func(r metrics.RunRecord) {
			if a.RunMetrics != nil {
				a.RunMetrics(r)
			}
		},
		// 并发槽数：config.json max_subagent_concurrent（0=默认 4），
		// 配合 MaxConcurrentRuns 一起控制对上游 LLM 的冲击。
		MaxConcurrent: func() int {
			if cfg, err := config.Load(config.DefaultPath()); err == nil {
				return cfg.MaxSubagentConcurrent
			}
			return 0
		}(),
		// 兼容兜底：无会话 id 的场景（TUI/CLI 单次任务未指定 -session）
		// OwnerConv 为空，完成通知无会话可定向，仍走老的共享 Jobs 通道。
		// Web 多会话场景 OwnerConv 非空，notify 走定向队列、不会用这个兜底。
		JobNotify: func(note string) {
			a.Jobs.Start("subagent", note, func() (string, error) { return note, nil })
		},
	})
	// 子任务句柄终态落盘（GAP-S4）：快照以 <!--subagent-state:--> 标记消息随会话
	// JSONL 持久化，恢复会话时回放重建（RestoreFromMessages），get_subagent /
	// list_subagents / /subagents 跨进程重启仍可查历史子任务与结论。
	a.SubAgents.SetPersister(func(snap agent.SubagentHandle) {
		if *sessionID == "" {
			return
		}
		_ = st.Append(*sessionID, agent.SubagentStateMessage(snap))
	})
	// BackgroundReview：后台自学习（每 3 轮起一个一次性 goroutine 复盘，写入技能/记忆）。
	//
	// 2026-11-15 审计修复：此前只 New 不 Start，而 Advance() 依赖 running 标志 →
	// 该功能实际从未工作。现在改成「只看配置」，无需常驻循环；
	// 记忆写入走 OnMemory 回调写进结构化 MEMORY.md（避免裸 append 破坏四分类格式）。
	skillsDir := filepath.Join(config.ConfigDir(), "skills")
	bgReviewEnabled := true
	if cfgBg, err := config.Load(config.DefaultPath()); err == nil {
		bgReviewEnabled = cfgBg.SkillEvolutionEnabled()
	}
	a.BgReview = agent.NewBackgroundReview(agent.BackgroundReviewConfig{
		Enabled:                &bgReviewEnabled,
		MinTurnsBetweenReviews: 5,
		AuxLLM:                 auxLLM,
		SkillsDir:              skillsDir,
		// 项目技能沉淀：把当前工作目录带进去，review 会产出/续写
		// `project-<目录名>` 技能（落在全局技能库，不写进项目目录）。
		// 下次在同项目里开工，这条技能一加载即恢复该项目的相关记忆。
		WorkDir: wd,
		OnMemory: func(entry string) error {
			if !memInject {
				return nil // 记忆自动注入被关闭时不写，避免用户看不到却占存储
			}
			// 复盘产出的都是项目事实 → 只写项目记忆文件，不碰全局 MEMORY.md
			var err error
			if projMem != nil {
				err = projMem.Add(memory.CategoryProject, entry)
			} else {
				err = memStore.Add(memory.CategoryProject, entry)
			}
			if err != nil {
				return err
			}
			refreshMemPrompt() // 写入即生效
			return nil
		},
		OnReview: func(convID, summary string) {
			log.Printf("[bg-review] %s", summary)
			// 技能可能刚被写入/更新：内存里的 skm 不会自动重扫，必须重载，
			// 否则新沉淀的项目技能要等下次启动才进系统提示（本该「下次聊到就恢复」
			// 的语义就断了）。重载后重建技能提示段并失效提示缓存。
			skm.LoadAll()
			a.SetSkillsPrompt(renderSkillsPrompt(skm, cfgSkillMode(), skOpt))
			a.ReloadTools()
			// 推 UI 轻提示（TUI 状态栏 toast / WebUI 通知）；仅在有写入时才走到这里。
			// 带 convID：多会话并发时提示只落到触发复盘的那个会话。
			emitUINoticeFor(convID, "🧠 "+summary)
		},
	})
	if bgReviewEnabled {
		log.Printf("后台自学习已启用：每轮结束判定（轮次≥5 且间隔≥15 分钟；技能按工具迭代累计），技能写入 %s，记忆写入 MEMORY.md(project)", skillsDir)
	} else {
		log.Printf("后台自学习已关闭（config.json skill_evolution=false）")
	}
	// 用户自定义子代理类型（GAP-S1 第二层）：~/.mizar/agents/*.md，
	// frontmatter(name/description/tools/model) + 正文 = system 附加层。
	// 加载须在 delegate_task 注册（下方 DelegateTool）之前——类型清单要写进工具描述。
	agentTypesDir := filepath.Join(config.ConfigDir(), "agents")
	if agentTypes, errs := agent.LoadAgentTypeFiles(agentTypesDir); len(agentTypes) > 0 {
		a.SubAgents.SetAgentTypes(agentTypes)
		log.Printf("已加载 %d 个自定义子代理类型（%s/*.md）", len(agentTypes), agentTypesDir)
	} else if len(errs) > 0 {
		for _, e := range errs {
			log.Printf("%v", e)
		}
	}
	// StatsData
	a.StatsData = &agent.StatsDataRef{}
	// 行为指标（run-metrics.jsonl）：每次 Run 一条，供 /metrics 跨任务看
	// 步数分布 / 重试率 / 同动作重复率 / 成本离群——这是唯一能发现
	// 「进程活着、日志全绿、但一直在错误方向上空转」的信号。
	runMetrics := metrics.NewLog(filepath.Join(config.ConfigDir(), "logs", "run-metrics.jsonl"))
	if runMetrics != nil {
		a.RunMetrics = runMetrics.Append
		a.MetricsSource = "cli"
	}
	// 注册后台任务工具（与 a.Jobs 同一 registry 实例，保证跨工具一致性）
	for _, t := range builtins.JobTools(a.Jobs) {
		pm.RegisterBuiltin(t)
	}
	// 技能检索工具（2026-11-15）：技能很多时系统提示只列最相关的几条，
	// 其余用 skill_search 按关键词找回（按需加载，不占常驻上下文）。
	pm.RegisterBuiltin(builtins.SkillSearchTool(skm))

	// 结构化长期记忆工具（C-7）：写入后刷新注入段，使新事实当轮即可见。
	// project 分类路由到项目记忆文件；全局写入谨慎（见工具描述）。
	pm.RegisterBuiltin(builtins.MemoryTool(memStore, projMem, refreshMemPrompt))
	// 会话全文搜索工具（H-1）：跨会话按内容检索历史。
	if ssIdx != nil {
		pm.RegisterBuiltin(builtins.SessionSearchTool(ssIdx, sessAbs))
	}

	// worktree 隔离工具（C-8）：worktree_create/leave/list，为实验性改动提供
	// 独立 git worktree（配 delegate_task 的 working_dir 使用）。以当前工作目录
	// 作为仓库锚点；非 git 仓库时工具会在调用时返回明确错误（不影响启动）。
	for _, t := range builtins.WorktreeTools(wd) {
		pm.RegisterBuiltin(t)
	}
	// 延迟工具加载（C-9）：默认 index（只列核心工具 + 其余索引，模型用 tool_search
	// 按需加载）；显式 config.json tool_inject_mode="full" 才全量注入。
	// 与技能注入同口径：config 读取失败也回退 index（不再回退 full，避免几十个
	// 工具 schema 每轮全量塞进请求）。
	// tool_search 自身永远注册（index 模式下它被核心集保留）。
	pm.RegisterBuiltin(agent.ToolSearchTool(a))
	if cfgTI, err := config.Load(config.DefaultPath()); err != nil || cfgTI.ToolInjectIsIndex() {
		a.SetToolInjectMode(agent.ToolInjectIndex)
		log.Printf("工具注入: index（按需加载，其余走 tool_search）")
	} else {
		log.Printf("工具注入: full（全量 schema，tool_inject_mode=full）")
	}

	// ask_user_question：TUI 模式下由 tui.go 设置回调；非 TUI 保持 nil（降级提示）
	// 全局可访问的计划模式实例（供 builtins 工具引用）
	agent.CurrentPlanMode = a.PlanMode
	// 定时提醒注册表（投递回调：到期时打印到终端）
	schedReg := schedule.NewRegistry(func(id, prompt string) {
		log.Printf("[schedule] 提醒到期: %s — %s", id, prompt)
		// TUI 模式下不能直接 Printf 到终端：那会盖在 tcell 画出的界面上，
		// 留下永远擦不掉的残留文字（见 tui_output.go）。改走聊天区。
		if tuiDeliverReminder != nil && tuiOutputActive() {
			tuiDeliverReminder(prompt)
			return
		}
		fmt.Printf("\n⏰ 【定时提醒】%s\n（已写入会话历史，下一条消息模型可见）\n", prompt)
		// 非 TUI（readline/一次性任务）：readline 阻塞在 Prompt 上无法被
		// 打断，无法像 TUI 那样直接唤醒。退而求其次：把提醒写进 Initial
		// 历史，模型下一轮对话能「看见」这条到期提醒，自主循环仍成立。
		a.Initial = append(a.Initial, agent.Message{Role: agent.RoleUser,
			Content: "⏰ 【定时提醒】" + prompt})
	})
	// 注册 goal + schedule 工具
	for _, t := range builtins.GoalTools(goalSvc) {
		pm.RegisterBuiltin(t)
	}
	// 新增 goal 工具：add_gate / add_subgoal / clear_subgoals
	for _, t := range builtins.GoalExtendedTools(goalSvc) {
		pm.RegisterBuiltin(t)
	}
	// 子代理委派工具（支持 tasks[] 并行 fan-out）
	pm.RegisterBuiltin(agent.DelegateTool(a.SubAgents))
	pm.RegisterBuiltin(agent.GetSubagentTool(a.SubAgents))
	pm.RegisterBuiltin(agent.ListSubagentsTool(a.SubAgents))
	pm.RegisterBuiltin(agent.CancelSubagentTool(a.SubAgents))
	pm.RegisterBuiltin(agent.SteerSubagentTool(a.SubAgents))
	pm.RegisterBuiltin(agent.AwaitSubagentsTool(a.SubAgents))
	pm.RegisterBuiltin(agent.DiagnoseSubagentTool(a.SubAgents))
	// P2 自动分解：把委派策略注入主 system prompt（何时该拆/怎么拆/何时别拆）。
	// 拼在用户自定义指令之后，不覆盖 a.System 本身。
	if g := agent.DelegationGuide(); g != "" {
		a.System = a.System + "\n" + g
	}
	// 用户级 hooks（C-6）：config.json hooks 段配 shell 命令响应工具事件，
	// pre_tool_use 可 deny/rewrite（exit 2 或 stdout JSON），post_tool_use 只观察。
	// a.Hooks 需在此确保非空（Run 内才惰性创建，注册挂载点必须先有实例）。
	if a.Hooks == nil {
		a.Hooks = agent.NewHooks()
	}
	if cfgH, err := config.Load(config.DefaultPath()); err == nil && !cfgH.Hooks.Empty() {
		hookLogf := func(format string, args ...any) { diag.Logf("userhooks", format, args...) }
		if fn := cfgH.Hooks.PreToolDecision(hookLogf); fn != nil {
			a.Hooks.OnToolCallDecision(func(ctx *agent.HookContext) (agent.Decision, string) {
				r := fn(ctx.Tool, ctx.Args, ctx.SessionID)
				switch r.Decision {
				case userhooks.DecisionDeny:
					return agent.DecisionDeny, r.Reason
				case userhooks.DecisionRewrite:
					if strings.TrimSpace(r.NewTool) != "" {
						ctx.Tool = r.NewTool
					}
					if r.NewArgs != "" {
						ctx.Args = r.NewArgs
					}
					return agent.DecisionRewrite, r.Reason
				}
				return agent.DecisionAllow, ""
			})
		}
		if fn := cfgH.Hooks.PostToolObserve(hookLogf); fn != nil {
			a.Hooks.OnToolResult(func(ctx *agent.HookContext) error {
				fn(ctx.Tool, ctx.Args, ctx.Result, ctx.Err, ctx.SessionID)
				return nil
			})
		}
		log.Printf("用户级 hooks 已接线: pre_tool_use=%d post_tool_use=%d",
			len(cfgH.Hooks.PreToolUse), len(cfgH.Hooks.PostToolUse))
	}
	// Skill Manager 工具（agent 可自创 skill）
	pm.RegisterBuiltin(builtins.SkillManagerTool(skillsDir))
	// —— 原生 MCP 工具：把 mcp.json 里配置的 server 工具直接交给 agent ——
	// 有了它，接入一个 MCP server 就只需一条配置，不必再为每个 server 写一份插件。
	pm.RegisterBuiltin(plugins.Tool{
		Name: "mcp_call",
		Description: "调用已配置的 MCP server 上的工具（原生 MCP 通路，优先于任何 per-server 插件）。" +
			"何时用：需要访问通过 MCP 接入的外部系统（如 ONES、hmem 记忆库）时。" +
			`参数: {server: string, tool: string, args?: object}；不确定工具名先调 mcp_tools。` +
			`示例: {"server":"ones","tool":"ones_whoami","args":{}}`,
		Run: func(args string) (string, error) {
			var p struct {
				Server string          `json:"server"`
				Tool   string          `json:"tool"`
				Args   json.RawMessage `json:"args"`
			}
			args = unwrapMCPArgs(args)
			if err := json.Unmarshal([]byte(args), &p); err != nil {
				return "", fmt.Errorf(`mcp_call 参数非法: %v（需要 {"server":"...","tool":"...","args":{}}）`, err)
			}
			if p.Server == "" || p.Tool == "" {
				return "", fmt.Errorf(`mcp_call 需要 server 与 tool，如 {"server":"ones","tool":"ones_whoami","args":{}}`)
			}
			if mcpReg == nil {
				return "", fmt.Errorf("mcp_call: 本进程未初始化 MCP 注册表")
			}
			callArgs := mcpArgsToString(p.Args)
			return mcpReg.CallFn()(p.Server, p.Tool, callArgs)
		},
	})
	pm.RegisterBuiltin(plugins.Tool{
		Name: "mcp_tools",
		Description: "列出 MCP server 可用的工具（名称 + 描述）。何时用：调用 mcp_call 前不确定工具名时；" +
			"参数: {server?: string}，省略 server 则列出全部已配置 server 的工具。",
		Run: func(args string) (string, error) {
			var p struct {
				Server string `json:"server"`
			}
			_ = json.Unmarshal([]byte(args), &p)
			if mcpReg == nil {
				return "", fmt.Errorf("mcp_tools: 本进程未初始化 MCP 注册表")
			}
			ctx, cancel := ctxpkg.WithTimeout(ctxpkg.Background(), 40*time.Second)
			defer cancel()
			conf := mcpReg.Conf()
			if len(conf) == 0 {
				return "", fmt.Errorf("mcp_tools: 未配置任何 MCP server（~/.mizar/mcp.json）")
			}
			var sb strings.Builder
			for _, c := range conf {
				if p.Server != "" && c.Name != p.Server {
					continue
				}
				tools, err := mcpReg.Tools(ctx, c.Name)
				if err != nil {
					fmt.Fprintf(&sb, "[%s] ✗ %v\n", c.Name, err)
					continue
				}
				fmt.Fprintf(&sb, "[%s] %d 个工具:\n", c.Name, len(tools))
				for _, t := range tools {
					d := strings.TrimSpace(t.Description)
					if i := strings.IndexByte(d, '\n'); i > 0 {
						d = d[:i]
					}
					if len(d) > 120 {
						d = d[:120] + "…"
					}
					fmt.Fprintf(&sb, "  %-40s %s\n", t.Name, d)
				}
			}
			if p.Server != "" && sb.Len() == 0 {
				return "", fmt.Errorf("未找到 server %q", p.Server)
			}
			return sb.String(), nil
		},
	})

	// Session Insights 工具
	pm.RegisterBuiltin(builtins.InsightsTool(a.StatsData.ToInsightsData()))
	for _, t := range builtins.ScheduleTools(schedReg) {
		pm.RegisterBuiltin(t)
	}
	// 任务书工具：查看任务书、系统注册状态与运行记录
	for _, t := range builtins.TaskbookTools(*taskbookDir) {
		pm.RegisterBuiltin(t)
	}
	// IM 主动发送：用 gateway.json 的飞书凭据直接发消息（不依赖常驻网关进程）
	pm.RegisterBuiltin(builtins.IMSendTool(""))
	pm.RegisterBuiltin(builtins.IMSendFileTool(""))
	// 会话标题缓存
	// 必须传展开后的 sessAbs：*sessDir 的 flag 默认值是字面量 "~/.mizar/sessions"，
	// 直接用会把它当相对路径，titles.json 被写进 <工作目录>/~/.mizar/sessions/。
	titleCache, _ := session.NewTitleCache(sessAbs)
	// 从配置读取最大步数（0=默认 60）
	if cfg, err := config.Load(config.DefaultPath()); err == nil && cfg.MaxSteps != 0 {
		a.MaxSteps = cfg.MaxSteps
	}
	a.System = `你是开阳(Mizar) Agent，一个极简自举的智能体。你可以调用工具完成任务，工具出错时尝试修复或换一种方式。请用简洁的中文回答。

## 任务聚焦（重要）
- 工具拿来即用：可用工具列表中的工具（如 mem_write/bash/read/write 等）描述已说明用途与参数，直接调用即可，不要为了确认功能而先读取插件源码或二进制。插件源码只在「开发新工具」时读。
- 工具出错先看错误信息：根据错误修正调用参数重试，而不是一开始就修改工具本身的实现（插件改动写入插件目录会自动重载生效；用 bash 改动插件后需调用 reload_plugins 工具；日常任务不要中途改已加载的插件）。
- 写代码/插件时：按系统提示末尾「插件」段给出的宿主函数清单与最小示例直接创建文件，不要在源码或二进制里搜索 API 定义。
- 避免空转：同一方向最多探索 2 次；连续 2 次工具调用未获得新信息立即换更直接的方案。strings/find/grep 换花样搜同一目标属于空转。
- 分步交付：任务无法在几步内完成时，先完成核心部分并及时给出阶段性回复。

## 需要用户授权时（OAuth / 登录）
看到 MCP server 返回 401/403、错误里带 WWW-Authenticate / 授权地址、或命令行输出里出现
「请访问某 URL 完成授权」时，**正确做法只有一步**：把 URL 交给用户（用 open_url 工具在默认
浏览器打开，或直接把地址打印出来），由用户本人完成授权。**不要**用浏览器自动化去替用户登录，
不要反复重试或换工具乱试——那既浪费时间也可能泄露凭据。`
	// MCP 能力段：把「有哪些 MCP server、必须经 mcp_call 转发、记忆后端优先级」
	// 显式写进系统提示。没有 MCP server 时该函数返回空串。
	if g := mcpPromptGuide(mcpConfs); g != "" {
		a.System += g
	}
	// 自身配置指路段：agent 看不见源码时，也要知道「自己的配置在哪、字段表在哪」。
	// 内容本体在内置技能 mizar-config（按相关性注入，省 token），这里只负责指路。
	a.System += selfConfigGuide()
	a.VerboseLog = func(msg string) { log.Print(msg) }
	// Prompt Templates：~/.mizar/prompts/*.md + 项目 .mizar/prompts/*.md
	promptReg := prompts.NewRegistry()
	promptReg.AddDir(filepath.Join(config.ConfigDir(), "prompts"))
	// 项目级 prompts 只在项目被信任时加载（P-5：防克隆仓库注入斜杠命令）
	if projDir := findMizarDir(wd); projDir != "" && projectTrusted {
		promptReg.AddDir(filepath.Join(projDir, ".mizar", "prompts"))
	}
	promptReg.Reload()
	log.Printf("Prompt 模板加载 %d 个", len(promptReg.List()))
	// 注入 /handoff 命令：快速生成交接文档（固化进程序，非插件）。
	// 传入 a 以纳入会话上下文（当前任务/历史/工具轨迹/todo/目标）——
	// 仅 git 信息无法回答「刚才在干什么、下一步做什么」。
	a.Commands.Register(agent.Command{
		Name:        "handoff",
		Description: "生成交接文档 handoff.md（含当前任务、最近对话与工具轨迹；/handoff [备注/下一步]）",
		Ack:         "收到交接指令，正在生成 handoff.md…",
		Run: func(args string) (string, error) {
			return writeHandoff(wd, args, a), nil
		},
	})
	// 注入 /tasks 命令：任务书 + 系统定时注册状态 + 最近运行
	a.Commands.Register(agent.Command{
		Name: "tasks",
		Description: "查看/管理任务书（/tasks 列出 ｜ /tasks <名> 看运行记录 ｜ " +
			"/tasks enable <名> 启用并注册 ｜ /tasks disable <名> 禁用并注销）",
		Run: func(args string) (string, error) {
			fields := strings.Fields(strings.TrimSpace(args))
			if len(fields) >= 2 {
				switch strings.ToLower(fields[0]) {
				case "enable", "on", "启用":
					tb, err := systask.Resolve(*taskbookDir, fields[1])
					if err != nil {
						return "", err
					}
					if err := systask.SetEnabled(tb, true, ""); err != nil {
						return "", err
					}
					return fmt.Sprintf("✓ 已启用 %s（enabled: true，已注册到 %s）", tb.Name, systask.NewBackend().Name()), nil
				case "disable", "off", "禁用":
					tb, err := systask.Resolve(*taskbookDir, fields[1])
					if err != nil {
						return "", err
					}
					if err := systask.SetEnabled(tb, false, ""); err != nil {
						return "", err
					}
					return fmt.Sprintf("✓ 已禁用 %s（enabled: false，已从 %s 注销）", tb.Name, systask.NewBackend().Name()), nil
				}
			}
			if name := strings.TrimSpace(args); name != "" {
				return systask.LogsText(name, 20), nil
			}
			return systask.OverviewText(*taskbookDir), nil
		},
	})
	// 注入 /templates 命令
	a.Commands.Register(agent.Command{
		Name:        "templates",
		Description: "列出可用 prompt 模板（/name [args] 展开）",
		Run: func(args string) (string, error) {
			return promptReg.Help(), nil
		},
	})
	// 注入 /template 命令（别名 /prompt）
	a.Commands.Register(agent.Command{
		Name:        "template",
		Description: "展开 prompt 模板（/template <name> [args]）",
		Run: func(args string) (string, error) {
			fields := strings.Fields(strings.TrimSpace(args))
			if len(fields) == 0 {
				return promptReg.Help(), nil
			}
			name := fields[0]
			rest := ""
			if len(fields) > 1 {
				rest = strings.Join(fields[1:], " ")
			}
			out, err := promptReg.Expand(name, rest)
			if err != nil {
				return "", err
			}
			return out, nil
		},
	})

	// 桥接 Agent Hooks → 插件 hook_on 回调：所有挂载点转发给插件
	a.Hooks = agent.NewHooks()

	// TS 策略层（用户现场自演化，ADR: docs/adr-ts-policy-kernel.md）：
	// 从 ~/.mizar/policies/*.ts 加载决策脚本，只暴露最小宿主子集；
	// 无策略目录时零行为变化，编译失败保留上一版。
	policyMgr := policy.New("")
	policyTel := policy.NewTelemetry("")
	a.PolicyTelemetry = func(ev agent.TelemetryEvent) {
		policyTel.Emit(policy.TelemetryEvent{
			Step: ev.Step, Event: ev.Event,
			PromptTokens: ev.PromptTokens, CachedTokens: ev.CachedTokens,
			HitRate: ev.HitRate, CompactFail: ev.CompactFail,
			SummaryEchoRatio: ev.SummaryEchoRatio, KeepRecentTokens: ev.KeepRecentTokens,
			VolatileExtraLen: ev.VolatileExtraLen,
		})
	}
	a.PolicyMetrics = func() (float64, int, int) {
		evs, err := policyTel.Recent(200)
		if err != nil {
			return 0, 0, 0
		}
		s := policy.ComputeSummary(evs)
		return s.AvgHitRate * float64(s.Samples), s.Samples, s.CompactFails
	}
	// 统一 hook 内核（学 dsh：Go 提供受控原语，TS 用 hook_on 自由组合策略）。
	// 旧 policy 决策点继续兼容；新能力优先写 ~/.mizar/extensions/*.ts 的 hook_on。
	hookState := policy.NewPolicyState("")
	hookBus := hookbus.New(hookbus.Shield{
		StateSet: func(key, value string) { hookState.Set(key, value) },
		MetricsQuery: func(limit int) map[string]any {
			evs, err := policyTel.Recent(limit)
			if err != nil {
				return map[string]any{"samples": 0}
			}
			s := policy.ComputeSummary(evs)
			return map[string]any{
				"samples": s.Samples, "avg_hit_rate": s.AvgHitRate,
				"min_hit_rate": s.MinHitRate, "compact_fails": s.CompactFails,
				"avg_echo_ratio": s.AvgEchoRatio,
			}
		},
	})
	a.Commands.Register(newPolicyCommand(policyMgr, policyTel))
	a.Commands.Register(newMetricsCommand())
	if loaded, errs := policyMgr.Reload(); len(loaded) > 0 || len(errs) > 0 {
		a.Policy = policyMgr
		log.Printf("策略层已加载 %d 个脚本（%s）", len(loaded), policyMgr.Names())
		for name, err := range errs {
			log.Printf("策略 %s 加载失败（保留上一版/忽略）: %v", name, err)
		}
	}
	pm.SetHookBus(hookBus)
	// 受控动作经 Hooks.HookActionSink 接入主循环决策点（见 internal/agent/hook_actions.go）。
	a.Hooks.HookActionSink = hookBus
	// 事件驱动自愈规则引擎（默认关闭；需 hook-chains.json 且 MIZAR_ENABLE_HOOK_CHAINS=1）。
	// 产出动作经 hookbus.ParseActions 校验后写入受控队列，不直接执行 shell。
	chainEngine := hookchains.NewFromFile("")
	a.Hooks.HookChains = hookChainAdapter{chainEngine}
	a.SubAgents.SetPolicyLimits(func() (int, int) {
		ms, ts := hookBus.PendingDelegationLimit()
		if a.Policy != nil {
			pc := a.PolicyContext("PreDelegation", 0)
			if d, ok := a.Policy.Decide("policy_pre_delegation", a.PolicyCtxJSON(pc)); ok && d != nil {
				if d.MaxSubagentSteps > 0 && (ms == 0 || d.MaxSubagentSteps < ms) {
					ms = d.MaxSubagentSteps
				}
				if d.TimeoutSubagentSecs > 0 && (ts == 0 || d.TimeoutSubagentSecs < ts) {
					ts = d.TimeoutSubagentSecs
				}
			}
		}
		return ms, ts
	})
	bridgeHook := func(evt string) agent.HookFunc {
		return func(ctx *agent.HookContext) error {
			// 注入只读遥测指标到 ctxJSON（策略可据此自适应，且不暴露消息历史）。
			ctxJSON := plugins.MarshalCtx(ctx)
			var m map[string]any
			if err := json.Unmarshal([]byte(ctxJSON), &m); err == nil {
				m["metrics"] = hookBus.MetricsQuery(200)
				if b, err := json.Marshal(m); err == nil {
					ctxJSON = string(b)
				}
			}
			_, errs := pm.FireHook(evt, ctxJSON)
			for _, e := range errs {
				log.Printf("插件 hook %s: %v", evt, e)
			}
			return nil
		}
	}
	a.Hooks.
		OnRunStart(bridgeHook("RunStart")).
		OnRunEnd(bridgeHook("RunEnd")).
		OnStepStart(bridgeHook("StepStart")).
		OnStepEnd(bridgeHook("StepEnd")).
		OnLLMRequest(bridgeHook("LLMRequest")).
		OnLLMResponse(bridgeHook("LLMResponse")).
		OnToolCall(bridgeHook("ToolCall")).
		OnToolResult(bridgeHook("ToolResult")).
		OnCompactionBefore(bridgeHook("CompactionBefore")).
		OnCompactionAfter(bridgeHook("CompactionAfter")).
		OnError(bridgeHook("Error"))

	// 内置 /provider 命令：多供应商收藏夹（add/del/use/list）与切换（实现见 providercmd.go）
	a.Commands.Register(newProviderCommand(client, a, ctxWindow))
	// 内置 /model 命令：查看/切换模型（实现见 modelcmd.go）。
	// TUI 下输入 /model 会额外弹出 ↑↓ 选择器（见 tui.go 的 modelPickerActive 分支）。
	// modelCache（进程级，见 modelcmd.go）：执行 /model 时顺手缓存模型清单，
	// Tab 补全只读缓存（不带网络请求）。
	a.Commands.Register(newModelCommand(
		"查看/列出模型（/model 列出供应商可用模型，TUI 下可 ↑↓ 选择）或切换（/model <name>）",
		modelCache.Wrap(func() ([]string, error) {
			return config.ListModels(client.BaseURL, client.APIKey, client.UserAgent())
		}),
		func() string { return client.Model },
		func(name string) (string, error) {
			old := client.Model
			client.Model = name
			// 持久化到 config.json（配置损坏时中止，避免把整份配置覆盖掉）
			cfg, err := config.LoadForWrite(config.DefaultPath())
			if err != nil {
				return "", fmt.Errorf("模型已切换为 %s，但配置无法写回: %w", name, err)
			}
			cfg.BaseURL = client.BaseURL
			cfg.Model = client.Model
			cfg.APIKey = client.APIKey
			// 注意：**不要**把 *ctxWindow 写回 cfg.ContextWindow ——
			// *ctxWindow 现在是「按当前模型算出的生效值」，写回全局字段等于
			// 把模型专属值悄悄变成全局默认值，回头换模型就串了。
			cfg.ThinkingLevel = client.ThinkingEnabled()
			cfg.UserAgent = client.UserAgent()
			if err := config.Save(config.DefaultPath(), cfg); err != nil {
				log.Printf("/model 持久化失败: %v", err)
				return "", fmt.Errorf("模型已切换为 %s 但写入配置失败: %w", name, err)
			}
			// 换模型必须重算上下文窗口（模型专属 → provider 覆盖 → 全局 → 默认）。
			// 不重算的话：从 1M 的模型切到 32K 的模型，压缩触发线还按 1M 算 → 撞 400。
			w := applyEffectiveWindow(cfg, client.Model, ctxWindow, a)
			// 若当前生效的是收藏夹里的 provider，把模型名同步进去（下次 use 时恢复）
			syncActiveProviderModel(client.Model)
			return fmt.Sprintf("✓ 模型已切换: %s → %s\n  上下文窗口: %d（来源: %s）",
				old, name, w, windowSource(cfg, client.Model)), nil
		},
	))
	// 内置 /shell 命令：手动切换命令执行器（详见 shellcmd.go）。
	// 切换后刷新系统提示（「命令行环境」一节要跟着变），并持久化到 config.json。
	a.Commands.Register(newShellCommand(persistShell, a.ReloadTools))
	// 内置 /mouse 命令：运行期开关鼠标上报（详见 mousecmd.go）。
	a.Commands.Register(newMouseCommand(persistMouse))
	// 内置 /zig 命令：释放/管理内嵌 Zig 工具链（详见 zigcmd.go）
	registerZigCommand(a)
	// 内置 /repomap 命令：直接看仓库地图（详见 repomapcmd.go）
	registerRepoMapCommand(a)
	// 内置 /apikey 命令：查看/设置 API Key（与 /provider 配合使用）
	a.Commands.Register(agent.Command{
		Name:        "apikey",
		Description: "查看当前 API Key（/apikey）或设置（/apikey <key>）",
		Run: func(args string) (string, error) {
			args = strings.TrimSpace(args)
			if args == "" {
				keyMask := "<未设置>"
				if client.APIKey != "" {
					keyMask = fmt.Sprintf("%s...%s", client.APIKey[:2], client.APIKey[len(client.APIKey)-2:])
				}
				return fmt.Sprintf("当前 API Key: %s\n当前供应商: %s\n设置方法: /apikey <key>（或 /provider <baseURL> <key> 一步到位）", keyMask, client.BaseURL), nil
			}
			old := client.APIKey
			client.APIKey = args
			// 持久化（并同步当前生效 provider 收藏项）；配置损坏时拒绝写回
			cfg, err := config.LoadForWrite(config.DefaultPath())
			if err != nil {
				return "", fmt.Errorf("API Key 已在内存生效，但配置无法写回: %w", err)
			}
			cfg.BaseURL = client.BaseURL
			cfg.Model = client.Model
			cfg.APIKey = client.APIKey
			// 同上：生效窗口不写回全局字段（见 /model 分支的说明）。
			cfg.ThinkingLevel = client.ThinkingEnabled()
			cfg.UserAgent = client.UserAgent()
			if p := cfg.FindProvider(cfg.ActiveProvider); p != nil {
				p.APIKey = client.APIKey
			}
			if err := config.Save(config.DefaultPath(), cfg); err != nil {
				log.Printf("/apikey 持久化失败: %v", err)
			}
			if old == "" {
				return "✓ API Key 已设置", nil
			}
			return "✓ API Key 已更新", nil
		},
	})
	// 内置 /reload 命令：重载 ~/.mizar/config.json + 插件热重载
	a.Commands.Register(agent.Command{
		Name:        "reload",
		Description: "重载 ~/.mizar/config.json 与插件（/reload）",
		Ack:         "正在重载配置与插件…",
		Run: func(args string) (string, error) {
			cfg, err := config.Load(config.DefaultPath())
			if err != nil || cfg.BaseURL == "" {
				return "", fmt.Errorf("重载失败: %v（检查 %s）", err, config.DefaultPath())
			}
			// 应用配置到客户端
			client.BaseURL = cfg.BaseURL
			client.APIKey = cfg.APIKey
			client.Model = cfg.Model
			client.SetUserAgent(cfg.UserAgent)
			runtimeMCPRegistry.SetUserAgent(cfg.UserAgent)
			if cfg.ThinkingStr() != "off" {
				client.SetThinkingLevel(cfg.ThinkingStr())
			} else {
				client.SetThinkingLevel("")
			}
			// 应用上下文窗口：按新模型重算（模型专属 → provider 覆盖 → 全局 → 默认）
			w := applyEffectiveWindow(cfg, client.Model, ctxWindow, a)
			// 插件热重载 + 命令同步 + 系统提示缓存失效（统一逻辑见 reloadPlugins）
			pluginSummary := reloadPlugins(pm, a)
			// Prompt 模板热重载
			promptReg.Reload()
			// 汇总
			var sb strings.Builder
			fmt.Fprintf(&sb, "✓ 配置已重载: model=%s window=%d（来源: %s）thinking=%s\n",
				cfg.Model, w, windowSource(cfg, client.Model), cfg.ThinkingStr())
			fmt.Fprintf(&sb, "%s\n", pluginSummary)
			return sb.String(), nil
		},
	})
	// 内置 /skills 命令：列出技能、启用/禁用（2026-11-15 审计修复：
	// 周报里写着「回复『禁用 <技能名>』可将其禁用」，但此前没有任何代码解析这句话，
	// 禁用名单还被错传给 SetDisabledTools（那是屏蔽工具用的）。现在提供正式入口。）
	a.Commands.Register(agent.Command{
		Name:        "skills",
		Description: "技能列表与启停（/skills 列出 ｜ /skills disable <名> 禁用 ｜ /skills enable <名> 启用 ｜ /skills stats 使用统计）",
		Run: func(args string) (string, error) {
			fields := strings.Fields(strings.TrimSpace(args))
			sub := ""
			if len(fields) > 0 {
				sub = strings.ToLower(fields[0])
			}
			switch sub {
			case "", "list":
				all := skm.All()
				if len(all) == 0 {
					return "（无技能）", nil
				}
				var sb strings.Builder
				fmt.Fprintf(&sb, "技能 %d 个（禁用的不列出；/skills disable <名> 可禁用）：\n", len(all))
				for _, sk := range all {
					cat := sk.Category
					if cat == "" {
						cat = "未分类"
					}
					fmt.Fprintf(&sb, "  • %-24s [%s] %s\n", sk.Name, cat, truncateStr(sk.Description, 60))
				}
				if dis := stats.DisabledNames(); len(dis) > 0 {
					fmt.Fprintf(&sb, "\n🔕 已禁用 %d 个：%s\n", len(dis), strings.Join(dis, ", "))
				}
				return strings.TrimSpace(sb.String()), nil
			case "stats":
				topN := 10
				if cfg, err := config.Load(config.DefaultPath()); err == nil {
					topN = cfg.SkillStatsTop()
				}
				return stats.Report(topN), nil
			case "disable", "off":
				if len(fields) < 2 {
					return "", fmt.Errorf("用法: /skills disable <技能名>")
				}
				name := fields[1]
				if _, ok := skm.Get(name); !ok && !stats.IsDisabled(name) {
					return "", fmt.Errorf("技能 %q 不存在（/skills 查看）", name)
				}
				stats.SetDisabled(name, true)
				skm.SetDisabledFromList(stats.DisabledNames())
				builtins.SetDisabledSkills(stats.DisabledNames())
				a.SetSkillsPrompt(renderSkillsPrompt(skm, cfgSkillMode(), skOpt))
				a.ReloadTools() // 让系统提示重建（技能索引段变化）
				return fmt.Sprintf("✓ 已禁用技能 %s（不再注入系统提示，skill 工具也拒读；/skills enable %s 可恢复）", name, name), nil
			case "enable", "on":
				if len(fields) < 2 {
					return "", fmt.Errorf("用法: /skills enable <技能名>")
				}
				name := fields[1]
				stats.SetDisabled(name, false)
				skm.SetDisabledFromList(stats.DisabledNames())
				builtins.SetDisabledSkills(stats.DisabledNames())
				skm.LoadAll() // 重新加载磁盘技能（可能之前根本没加载到内存）
				a.SetSkillsPrompt(renderSkillsPrompt(skm, cfgSkillMode(), skOpt))
				a.ReloadTools()
				return fmt.Sprintf("✓ 已启用技能 %s", name), nil
			default:
				return "", fmt.Errorf("用法: /skills ｜ /skills disable <名> ｜ /skills enable <名> ｜ /skills stats")
			}
		},
	})
	// 内置 /new 命令：直接创建新会话（= /session new 快捷方式）
	a.Commands.Register(agent.Command{
		Name:        "new",
		Description: "直接创建新会话（清空上下文并换新 session id，相当于 /session new）",
		Timeout:     10 * time.Second,
		Run: func(args string) (string, error) {
			*sessionID = uuid.New().String()
			a.Initial = nil
			short := *sessionID
			if len(short) > 8 {
				short = short[:8]
			}
			log.Printf("切换到新会话: %s", short)
			return fmt.Sprintf("✓ 新会话: %s", short), nil
		},
	})
	// 内置 /reset 命令：清空会话上下文（参照 pi 的 /new）
	a.Commands.Register(agent.Command{
		Name:        "reset",
		Description: "重置会话上下文（清空历史，保留配置/插件）",
		Run: func(args string) (string, error) {
			a.Reset()
			return "✓ 会话已重置（历史已清空）", nil
		},
	})
	// 内置 /plan 命令：进入/退出计划模式（复刻 dsh plan-mode）
	a.Commands.Register(agent.Command{
		Name:        "plan",
		Description: "计划模式（/plan 进入 ｜ /plan status 查看 ｜ /plan off 或 /plan exit 退出 ｜ /plan <指令> 附带规划指引）",
		Run: func(args string) (string, error) {
			arg := strings.TrimSpace(args)
			switch {
			case agent.IsModeExitArg(arg):
				a.PlanMode.Exit()
				return "✓ 已退出计划模式。模型可直接执行任务（之后仍可 /plan 重新进入）。", nil
			case strings.EqualFold(arg, "status") || arg == "状态" || arg == "查看":
				if !a.PlanMode.IsActive() {
					return "当前未处于计划模式。输入 /plan 进入。", nil
				}
				return "当前处于计划模式。\n  · 正常流程：模型调用 exit_plan_mode 工具提交计划，你在弹窗里选 Approve / Keep planning\n  · 想强行退出（不审批）：输入 /plan off（或 /plan exit）\n  · 当前规划指引：" + a.PlanMode.Guidance(), nil
			}
			guidance := ""
			if !agent.IsModeEnterArg(arg) {
				guidance = arg
			}
			a.PlanMode.Enter(guidance)
			// 进入即开跑：否则用户还得再打一句「开始」模型才开始探索方案（见 RequestKickoff）。
			a.Commands.RequestKickoff(agent.PlanKickoff)
			msg := "✓ 已进入计划模式（已自动开跑，无需再发「开始」）。模型将先探索设计方案，再调用 exit_plan_mode 工具提交计划供你审批。"
			if guidance != "" {
				msg += fmt.Sprintf("\n规划指引：%s", guidance)
			}
			msg += "\n\n退出方式：\n  · 审批时选 Approve（自动退出并开始执行）\n  · 随时输入 /plan off（或 /plan exit）强制退出"
			return msg, nil
		},
	})
	// 内置 /grill 命令：拷问模式（动手前把需求问到没有歧义）
	a.Commands.Register(agent.Command{
		Name:        "grill",
		Description: "拷问模式（/grill 进入 ｜ /grill status 查看 ｜ /grill off 或 /grill exit 退出 ｜ /grill <指令> 自定义拷问重点）",
		Run: func(args string) (string, error) {
			arg := strings.TrimSpace(args)
			switch {
			case agent.IsModeExitArg(arg):
				a.GrillMode.Exit()
				return "✓ 已退出拷问模式。模型可直接按现有理解动手（之后仍可 /grill 重新进入）。", nil
			case strings.EqualFold(arg, "status") || arg == "状态" || arg == "查看":
				if !a.GrillMode.IsActive() {
					return "当前未处于拷问模式。输入 /grill 进入。", nil
				}
				return "当前处于拷问模式：模型会先用 ask_user_question 追问需求（每轮最多 3 问，每题带字母选项），\n需求收敛后输出「确认清单 + 风险与默认假设」并停下等指令。\n  · 退出：/grill off（或 /grill exit）\n  · 想直接看方案：先 /grill off 再 /plan", nil
			}
			guidance := ""
			if !agent.IsModeEnterArg(arg) {
				guidance = arg
			}
			a.GrillMode.Enter(guidance)
			// 进入即开跑：否则用户还得再打一句「开始」模型才开始追问（见 RequestKickoff）。
			a.Commands.RequestKickoff(agent.GrillKickoff)
			msg := "✓ 已进入拷问模式（已自动开跑，无需再发「开始」）。模型会先复述理解，再用 ask_user_question 逐层追问（每轮最多 3 问，每题给字母选项，直接回选项字母即可）。"
			if guidance != "" {
				msg += fmt.Sprintf("\n拷问重点：%s", guidance)
			}
			msg += "\n\n退出方式：\n  · 需求问完会自动停（输出确认清单，不会自己开工）\n  · 随时输入 /grill off（或 /grill exit）强制退出"
			return msg, nil
		},
	})
	// 内置 /goal 命令：会话目标管理（复刻 pi-goal）
	a.Commands.Register(agent.Command{
		Name:        "goal",
		Description: "会话目标管理（/goal <目标> 创建 ｜ /goal status 查看 ｜ /goal pause/resume/complete/clear 操作）",
		Run: func(args string) (string, error) {
			if a.GoalService == nil {
				return "⚠ GoalService 未初始化", nil
			}
			arg := strings.TrimSpace(args)
			// 无参数或 status：显示当前目标
			if arg == "" || arg == "status" || arg == "查看" || arg == "状态" {
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 当前没有活跃目标。使用 /goal <目标描述> 创建新目标。", nil
				}
				phaseLabel := map[agent.GoalPhase]string{
					agent.GoalPending:    "待处理",
					agent.GoalInProgress: "进行中",
					agent.GoalPaused:     "已暂停",
					agent.GoalCompleted:  "已完成",
					agent.GoalBlocked:    "已阻塞",
				}
				label := phaseLabel[g.Phase]
				if g.BlockedReason != "" {
					label += fmt.Sprintf("（%s）", g.BlockedReason)
				}
				msg := fmt.Sprintf("🎯 当前目标\n  目标：%s\n  状态：%s\n  轮次：%d",
					g.Objective, label, g.RoundsStarted)
				if g.MaxGoalRounds > 0 {
					msg += fmt.Sprintf("（上限 %d 轮）", g.MaxGoalRounds)
				}
				return msg, nil
			}
			fields := strings.Fields(arg)
			action := fields[0]
			switch action {
			case "pause", "暂停":
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。先用 /goal <目标> 创建。", nil
				}
				if err := a.GoalService.Update(g.ID, fmt.Sprintf("%d", g.Revision), "pause", "", 0, ""); err != nil {
					return fmt.Sprintf("✗ 暂停失败：%v", err), nil
				}
				return "✓ 目标已暂停。使用 /goal resume 恢复。", nil
			case "resume", "恢复":
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				if err := a.GoalService.Update(g.ID, fmt.Sprintf("%d", g.Revision), "resume", "", 0, ""); err != nil {
					return fmt.Sprintf("✗ 恢复失败：%v", err), nil
				}
				return "✓ 目标已恢复执行。", nil
			case "complete", "完成":
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				if err := a.GoalService.Update(g.ID, fmt.Sprintf("%d", g.Revision), "complete", "", 0, ""); err != nil {
					return fmt.Sprintf("✗ 标记完成失败：%v", err), nil
				}
				return "✓ 目标已标记为完成。", nil
			case "clear", "清除", "删除":
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				// 将目标设为 completed 来清除
				if err := a.GoalService.Update(g.ID, fmt.Sprintf("%d", g.Revision), "complete", "", 0, ""); err != nil {
					return fmt.Sprintf("✗ 清除失败：%v", err), nil
				}
				return "✓ 目标已清除。", nil
			case "blocked", "阻塞":
				reason := ""
				if len(fields) > 1 {
					reason = strings.Join(fields[1:], " ")
				}
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				if err := a.GoalService.Update(g.ID, fmt.Sprintf("%d", g.Revision), "blocked", "", 0, reason); err != nil {
					return fmt.Sprintf("✗ 标记阻塞失败：%v", err), nil
				}
				return fmt.Sprintf("✓ 目标已标记为阻塞。原因：%s", reason), nil
			case "gate", "门禁":
				// /goal gate add <command> 或 /goal gate remove
				if len(fields) < 2 {
					return "用法: /goal gate add <命令>  或  /goal gate remove", nil
				}
				sub := fields[1]
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				if sub == "add" {
					cmd := strings.Join(fields[2:], " ")
					if err := a.GoalService.AddGate(cmd, 0, 0); err != nil {
						return fmt.Sprintf("✗ 添加门禁失败：%v", err), nil
					}
					return fmt.Sprintf("✓ 已添门禁: %s", cmd), nil
				} else if sub == "remove" {
					if err := a.GoalService.RemoveGate(); err != nil {
						return fmt.Sprintf("✗ 移除门禁失败：%v", err), nil
					}
					return "✓ 已移除最后一条门禁。", nil
				}
				return "用法: /goal gate add <命令>  或  /goal gate remove", nil
			case "subgoal", "子目标":
				if len(fields) < 2 {
					return "用法: /goal subgoal add <描述>  或  /goal subgoal clear", nil
				}
				g := a.GoalService.Get()
				if g == nil {
					return "✗ 没有活跃目标。", nil
				}
				sub := fields[1]
				if sub == "add" {
					text := strings.Join(fields[2:], " ")
					if err := a.GoalService.AddSubgoal(text); err != nil {
						return fmt.Sprintf("✗ 添加子目标失败：%v", err), nil
					}
					return fmt.Sprintf("✓ 已添加子目标: %s", text), nil
				} else if sub == "clear" {
					if err := a.GoalService.ClearSubgoals(); err != nil {
						return fmt.Sprintf("✗ 清除子目标失败：%v", err), nil
					}
					return "✓ 已清除所有子目标。", nil
				}
				return "用法: /goal subgoal add <描述>  或  /goal subgoal clear", nil
			default:
				// 当作新目标 objective 处理
				objective := arg
				// 解析可选的 max_goal_rounds：/goal <目标> --rounds 10
				maxRounds := 0
				for i, f := range fields {
					if f == "--rounds" && i+1 < len(fields) {
						var n int
						fmt.Sscanf(fields[i+1], "%d", &n)
						if n > 0 {
							maxRounds = n
						}
					}
				}
				if err := a.GoalService.Create(objective, maxRounds); err != nil {
					return fmt.Sprintf("✗ 创建目标失败：%v\n提示：创建目标需要当前回合有直接的人类消息（不要通过工具调用触发）。", err), nil
				}
				g := a.GoalService.Get()
				msg := fmt.Sprintf("✓ 目标已创建\n  ID：%s\n  目标：%s\n  状态：待处理", g.ID, g.Objective)
				if maxRounds > 0 {
					msg += fmt.Sprintf("\n  轮次上限：%d", maxRounds)
				}
				return msg, nil
			}
		},
	})
	// 内置 /todos 命令：查看待办清单（pi 式 todo 工具的状态展示）
	a.Commands.Register(agent.Command{
		Name:        "todos",
		Description: "查看当前待办清单（todo 工具创建的待办）",
		Run: func(args string) (string, error) {
			return builtins.RenderPiTodos(), nil
		},
	})
	// 内置 /subagents 命令：查看子任务派发记录与状态（delegate_task 派发的子代理）
	a.Commands.Register(agent.Command{
		Name:        "subagents",
		Description: "查看子任务列表与状态（delegate_task 派发的子代理，含运行中/已完成/失败与结果摘要）",
		Run: func(args string) (string, error) {
			if a.SubAgents == nil {
				return "子代理功能未启用", nil
			}
			return a.SubAgents.RenderSubagentsForHuman(), nil
		},
	})
	// 内置 /stop 命令：立即停止当前任务（TUI 与 WebUI 通用；WebUI 在前端拦截，不进入这里）
	a.Commands.Register(agent.Command{
		Name:        "stop",
		Description: "立即停止当前任务（等同 ESC 取消，但无需确认；同时丢弃排队消息）。别名 /abort",
		Run: func(args string) (string, error) {
			// TUI 下由 tuiStopTask 在事件循环里打印提示（含丢弃排队条数），
			// 这里返回空串避免重复打印。
			if tuiStopTask != nil {
				tuiStopTask()
				return "", nil
			}
			// 非 TUI（经典交互 / server）：直接中止循环
			if !a.Running() {
				return "当前没有正在运行的任务", nil
			}
			a.Abort()
			a.ClearSteer()
			return "⏹ 已请求停止当前任务（当前步骤结束后退出）", nil
		},
	})
	// /abort 别名
	a.Commands.Register(agent.Command{
		Name:        "abort",
		Description: "同 /stop：立即停止当前任务",
		Run: func(args string) (string, error) {
			if tuiStopTask != nil {
				tuiStopTask()
				return "", nil
			}
			if !a.Running() {
				return "当前没有正在运行的任务", nil
			}
			a.Abort()
			a.ClearSteer()
			return "⏹ 已请求停止当前任务（当前步骤结束后退出）", nil
		},
	})
	// 内置 /queue 命令：把消息排队，等本轮任务结束后自动发送（区别于默认的「插嘴」）。
	// TUI 在 submitInput 里就地拦截（队列是 TUI 内部状态，见 handleQueueCommand）；
	// 这里主要提供给 /help 与 Tab 补全的可见性，并给经典 REPL / WebUI 一个等价语义：
	// 它们没有「运行中输入」的插嘴通道，命令执行完把消息当普通输入发出去即可
	// （RequestKickoff → 各入口 TakeKickoff 后开始新一轮）。
	a.Commands.Register(agent.Command{
		Name:        "queue",
		Description: "排队发送：/queue <消息> 不打断当前任务，本轮结束后自动发送（任务中直接发消息=插嘴）",
		Run: func(args string) (string, error) {
			args = strings.TrimSpace(args)
			if args == "" {
				return "用法：/queue <消息> —— 任务运行中把消息排队，本轮结束后自动发送（不打断当前任务）", nil
			}
			a.Commands.RequestKickoff(args)
			return "", nil
		},
	})
	// 内置 /quit 命令：退出交互模式
	// 注意：真正退出由 TUI/interactive 的拦截器负责（先打印续接提示再退出），
	// 此命令只作为文档/帮助入口与兜底返回值，不再 os.Exit（否则续接提示永不显示）。
	a.Commands.Register(agent.Command{
		Name:        "quit",
		Description: "退出交互模式",
		Run: func(args string) (string, error) {
			return "再见", nil
		},
	})
	// 内置 /color 命令：查看/设置聊天颜色（/color 查看 ｜ /color user <颜色> ｜ /color ai <颜色>）
	a.Commands.Register(agent.Command{
		Name:        "color",
		Description: "查看/设置聊天颜色（/color 查看 ｜ /color user <颜色> ｜ /color ai <颜色> ｜ /color reset 恢复默认）",
		Run: func(args string) (string, error) {
			cfg, err := config.Load(config.DefaultPath())
			if err != nil {
				return "", fmt.Errorf("读取配置失败: %v", err)
			}
			userColor := cfg.UserColor
			aiColor := cfg.AiColor
			if userColor == "" {
				userColor = "white"
			}
			if aiColor == "" {
				aiColor = "green"
			}
			args = strings.TrimSpace(args)
			if args == "" {
				return fmt.Sprintf(`当前颜色设置:
  用户消息颜色: %s
  AI 回复颜色: %s

可用颜色: black, red, green, yellow, blue, magenta, cyan, white, grey, default

示例:
  /color user blue    设置用户消息为蓝色
  /color ai cyan      设置 AI 回复为青色
  /color reset        恢复默认颜色（用户 white, AI green）`, userColor, aiColor), nil
			}
			fields := strings.Fields(args)
			if len(fields) < 2 {
				return "", fmt.Errorf("用法: /color <user|ai|reset> [<颜色>]\n示例: /color user blue  或 /color reset")
			}
			target := fields[0]
			color := ""
			if len(fields) > 1 {
				color = fields[1]
			}
			// 验证颜色值
			validColors := map[string]bool{
				"black": true, "red": true, "green": true, "yellow": true,
				"blue": true, "magenta": true, "cyan": true, "white": true,
				"grey": true, "default": true,
			}
			if color != "" && !validColors[color] {
				return "", fmt.Errorf("无效颜色 %q，可用: black, red, green, yellow, blue, magenta, cyan, white, grey, default", color)
			}
			switch target {
			case "user":
				if color == "" {
					return "", fmt.Errorf("用法: /color user <颜色>，示例: /color user blue")
				}
				cfg.UserColor = color
				if err := config.Save(config.DefaultPath(), cfg); err != nil {
					return "", fmt.Errorf("保存失败: %v", err)
				}
				return fmt.Sprintf("✓ 用户消息颜色已设置为: %s（下次启动生效，当前会话需重启 TUI）", color), nil
			case "ai":
				if color == "" {
					return "", fmt.Errorf("用法: /color ai <颜色>，示例: /color ai cyan")
				}
				cfg.AiColor = color
				if err := config.Save(config.DefaultPath(), cfg); err != nil {
					return "", fmt.Errorf("保存失败: %v", err)
				}
				return fmt.Sprintf("✓ AI 回复颜色已设置为: %s（下次启动生效，当前会话需重启 TUI）", color), nil
			case "reset":
				cfg.UserColor = ""
				cfg.AiColor = ""
				if err := config.Save(config.DefaultPath(), cfg); err != nil {
					return "", fmt.Errorf("保存失败: %v", err)
				}
				return "✓ 颜色已恢复默认（用户 white, AI green）", nil
			default:
				return "", fmt.Errorf("未知目标 %q，支持: user, ai, reset", target)
			}
		},
	})
	// 内置 /think 命令：查看/切换思考等级（auto/off/low/medium/high）
	a.Commands.Register(agent.Command{
		Name:        "think",
		Description: "查看/切换思考等级（/think 查看 ｜ /think auto/off/low/medium/high 设置 ｜ /think cycle 循环切换）",
		Run: func(args string) (string, error) {
			args = strings.TrimSpace(args)
			if args == "" {
				return fmt.Sprintf("当前思考等级: %s\n等级说明:\n  auto   — 不传 thinking 参数，由模型自行决定\n  off    — 关闭思考\n  low    — 低强度思考（最快，推理 effort=low）\n  medium — 中等强度思考（默认推荐）\n  high   — 高强度思考（推理 effort=high）\n  xhigh  — 超高强度思考（推理 effort=xhigh，需网关支持）\n  max    — 最大强度思考（推理 effort=max，需网关支持）", client.ThinkingEnabled()), nil
			}
			supported := []string{"auto", "off", "low", "medium", "high", "xhigh", "max", "cycle"}
			for _, s := range supported {
				if args == s {
					switch s {
					case "cycle":
						newLevel := client.ToggleThinking()
						// 持久化（配置损坏时中止，避免整份覆盖）
						cfg, err := config.LoadForWrite(config.DefaultPath())
						if err != nil {
							return fmt.Sprintf("✓ 思考等级已切换: %s（未持久化: %v）", newLevel, err), nil
						}
						cfg.ThinkingLevel = newLevel
						if err := config.Save(config.DefaultPath(), cfg); err != nil {
							log.Printf("/think 持久化失败: %v", err)
						}
						return fmt.Sprintf("✓ 思考等级已切换: %s", newLevel), nil
					default:
						client.SetThinking(s)
						cfg, err := config.LoadForWrite(config.DefaultPath())
						if err != nil {
							return fmt.Sprintf("✓ 思考等级已设置为: %s（未持久化: %v）", s, err), nil
						}
						cfg.ThinkingLevel = s
						if err := config.Save(config.DefaultPath(), cfg); err != nil {
							log.Printf("/think 持久化失败: %v", err)
						}
						return fmt.Sprintf("✓ 思考等级已设置为: %s", s), nil
					}
				}
			}
			return "", fmt.Errorf("未知参数 %q，支持: auto/off/low/medium/high/xhigh/max/cycle", args)
		},
	})
	// 内置 /help 命令：列出所有可用命令（纯文本格式，TUI/readline 通用）
	a.Commands.Register(agent.Command{
		Name:        "help",
		Description: "列出所有可用命令",
		Run: func(args string) (string, error) {
			cmds := a.Commands.List()
			var sb strings.Builder
			sb.WriteString("可用命令：\n")
			for _, c := range cmds {
				sb.WriteString(fmt.Sprintf("  /%-12s %s", c.Name, c.Description))
				if c.PluginFile != "" {
					sb.WriteString("（插件：" + c.PluginFile + "）")
				}
				sb.WriteString("\n")
			}
			return sb.String(), nil
		},
	})
	// 内置 /plugins 命令：插件管理的统一入口（合并原 /list_plugins、/enable_plugin、
	// /disable_plugin、/reload_plugins 四个分散命令——它们本来就是同一件事的不同动作）。
	//
	// 为什么要合并：四个平级命令挤在 /help 里，用户得先记住「我要做的是列/启/禁/重载
	// 哪一种」再回忆对应命令名；而它们的对象都是「插件」。收敛到一个 /plugins
	// 下面带子命令，符合 /skills、/permission、/trust、/memory 已经形成的惯例。
	// 旧命令名保留为别名（见下方 alias 注册），老脚本/习惯不受影响。
	a.Commands.Register(agent.Command{
		Name: "plugins",
		Description: "插件管理（/plugins 列出 ｜ /plugins enable <名> ｜ /plugins disable <名> ｜ " +
			"/plugins reload 重载全部 ｜ /plugins info <名> 查看详情）。旧命令 /list_plugins、" +
			"/enable_plugin、/disable_plugin、/reload_plugins 仍可用（别名）",
		Run: runPluginsCommand(pm, a),
	})
	// 别名：保持向后兼容（老用户/文档/技能里写的旧命令名继续工作）。
	// 旧命令参数是「插件名」而 /plugins 是「子命令+插件名」，位置不同，
	// 所以用 runPluginsAlias 补上隐含子命令（/enable_plugin X → enable X）。
	a.Commands.Register(agent.Command{
		Name:        "list_plugins",
		Description: "（已并入 /plugins，此名为兼容别名）",
		Run:         runPluginsAlias(pm, a, ""),
	})
	a.Commands.Register(agent.Command{
		Name:        "enable_plugin",
		Description: "（已并入 /plugins enable，此名为兼容别名）",
		Run:         runPluginsAlias(pm, a, "enable"),
	})
	a.Commands.Register(agent.Command{
		Name:        "disable_plugin",
		Description: "（已并入 /plugins disable，此名为兼容别名）",
		Run:         runPluginsAlias(pm, a, "disable"),
	})
	a.Commands.Register(agent.Command{
		Name:        "reload_plugins",
		Description: "（已并入 /plugins reload，此名为兼容别名）",
		Run:         runPluginsAlias(pm, a, "reload"),
	})

	// 内置 /config 命令：查看/修改运行配置（对齐 pi 的 /config）
	a.Commands.Register(agent.Command{
		Name:        "checkupdate",
		Description: "检查是否有新版本（/checkupdate，只提醒不自动更新）",
		Timeout:     45 * time.Second,
		Ack:         "正在检查更新…",
		Run: func(args string) (string, error) {
			info, err := fetchSiteInfo(updateSiteURL, 20*time.Second, client.UserAgent())
			return formatUpdateReport(version, info, err), nil
		},
	})
	// 内置 /update：下载新版本并替换当前二进制（GitHub + Gitee 双源，优先 Gitee 直连）。
	// `/update` 取 base 版（UPX 压过，~24MB）；`/update full` 取内嵌 Zig 的 full 版。
	a.Commands.Register(agent.Command{
		Name:        "update",
		Description: "下载并替换为新版本（/update 取 base 版；/update full 取内嵌 Zig 的 full 版）",
		Timeout:     15 * time.Minute,
		Ack:         "正在检查并下载新版本…",
		Run: func(args string) (string, error) {
			return runUpdate(strings.Contains(strings.ToLower(args), "full"), client.UserAgent())
		},
	})
	a.Commands.Register(agent.Command{
		Name:        "chat",
		Description: "直连对话：不注入任何提示词直接问模型（/chat <内容>，不带会话历史、不落盘）",
		Timeout:     10 * time.Minute,
		Ack:         "正在请求模型…",
		Run: func(args string) (string, error) {
			q := strings.TrimSpace(args)
			if q == "" {
				return "用法: /chat <内容>\n\n不注入系统提示词/工具/技能/会话历史，只把这句话直接发给当前模型（沿用当前思考等级）。\n适合临时问答、模型自检、对照「无提示词」下的原始回答。", nil
			}
			reply, err := client.AIChat(llm.AIChatRequest{
				Messages: []llm.AIChatMsg{{Role: "user", Content: q}},
			})
			if err != nil {
				return "", fmt.Errorf("直连对话请求失败: %w", err)
			}
			return strings.TrimSpace(reply), nil
		},
	})
	// 内置 /config 命令：查看/修改所有运行配置（表驱动，见 configcmd.go）。
	// 新增配置项只需在此注册表追加一条；provider 相关（base_url/api_key/model/
	// providers/active_provider）不在此管，仍由 /provider /model /apikey 处理。
	cfgFields := []cfgField{
		{
			key: "thinking_level", alias: []string{"thinking"}, typ: "enum",
			enum: []string{"auto", "off", "low", "medium", "high", "xhigh", "max"},
			desc: "思考等级",
			get:  func(cfg *config.Config) string { return client.ThinkingEnabled() },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v, err := validEnum(raw, []string{"auto", "off", "low", "medium", "high", "xhigh", "max"})
				if err != nil {
					return "", err
				}
				cfg.ThinkingLevel = v
				client.SetThinkingLevel(v)
				return "思考等级已设为 " + v, nil
			},
		},
		{
			key: "thinking_style", typ: "enum",
			enum: []string{"effort", "both", "thinking", "none"},
			desc: "思考参数下发方式（effort=只发标准 reasoning_effort）",
			get:  func(cfg *config.Config) string { return orDefault(cfg.ThinkingStyle, "effort") },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v, err := validEnum(raw, []string{"effort", "both", "thinking", "none"})
				if err != nil {
					return "", err
				}
				cfg.ThinkingStyle = v
				client.SetThinkingStyle(v)
				return "思考参数方式已设为 " + v, nil
			},
		},
		{
			key: "api_mode", typ: "enum",
			enum: []string{"chat", "responses"},
			desc: "LLM 接口协议（chat 默认=Chat Completions；responses=OpenAI Responses API POST /responses）",
			get:  func(cfg *config.Config) string { return client.APIModeName() },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v, err := validEnum(raw, []string{"chat", "responses"})
				if err != nil {
					return "", err
				}
				cfg.APIMode = v
				client.SetAPIMode(v)
				if v == "responses" {
					return "LLM 接口协议已设为 responses（将调用 " + client.BaseURL + "/responses）", nil
				}
				return "LLM 接口协议已设为 chat（Chat Completions）", nil
			},
		},
		{
			key: "context_window", alias: []string{"窗口"}, typ: "int",
			desc: "全局上下文窗口 token（压缩触发线；模型专属值见 model_context_windows）",
			get: func(cfg *config.Config) string {
				// 显示「实际生效值」+ 来源，而不是只吐全局变量：按模型取值后，
				// 光看 *ctxWindow 会让人以为全局改了就一定生效（其实模型专属优先）。
				return fmt.Sprintf("%d（来源: %s）", *ctxWindow, windowSource(cfg, client.Model))
			},
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || n < 4096 || n > 10_000_000 {
					return "", fmt.Errorf("context_window 需为 4096-10000000 的整数")
				}
				cfg.ContextWindow = n
				// 改完全局值也要按当前模型重算：若该模型有专属值，实际生效的仍是专属值。
				w := applyEffectiveWindow(cfg, client.Model, ctxWindow, a)
				if w != n {
					return fmt.Sprintf("上下文窗口全局值已设为 %d，但当前模型 %s 有专属值，实际生效 %d（来源: %s）",
						n, client.Model, w, windowSource(cfg, client.Model)), nil
				}
				return fmt.Sprintf("上下文窗口已设为 %d", w), nil
			},
		},
		{
			key: "model_context_windows", alias: []string{"模型窗口"}, typ: "string",
			desc: "按模型的上下文窗口，如 gpt-4o=128000,qwen3=262144（= 号后可跟 default 删除该项；all 清空）",
			get:  func(cfg *config.Config) string { return renderModelWindows(cfg) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				msg, err := applyModelWindows(cfg, raw)
				if err != nil {
					return "", err
				}
				// 改完立刻按当前模型重算生效窗口
				w := applyEffectiveWindow(cfg, client.Model, ctxWindow, a)
				return fmt.Sprintf("%s\n当前模型 %s 生效窗口: %d（来源: %s）",
					msg, client.Model, w, windowSource(cfg, client.Model)), nil
			},
		},
		{
			key: "max_output", typ: "int",
			desc: "模型单次输出上限 token（0=未知；用于摘要预算）",
			get:  func(cfg *config.Config) string { return fmt.Sprintf("%d", cfg.MaxOutput) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || n < 0 || n > 1_000_000 {
					return "", fmt.Errorf("max_output 需为 0-1000000 的整数")
				}
				cfg.MaxOutput = n
				if a.Compactor != nil {
					a.Compactor.MaxSummaryTokens = agent.EffectiveSummaryTokens(n, 0)
				}
				return fmt.Sprintf("max_output 已设为 %d（摘要预算随之调整）", n), nil
			},
		},
		{
			key: "max_steps", typ: "int",
			desc: "最大循环步数（-1=无限）",
			get: func(cfg *config.Config) string {
				ms := a.MaxSteps
				if ms < 0 {
					return "-1(无限)"
				}
				return fmt.Sprintf("%d", ms)
			},
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || (n < 1 && n != -1) || n > 1000 {
					return "", fmt.Errorf("max_steps 需为 -1(无限) 或 1-1000 的整数")
				}
				a.MaxSteps = n
				cfg.MaxSteps = n
				return fmt.Sprintf("最大步数已设为 %d", n), nil
			},
		},
		{
			key: "retry_max_retries", typ: "int",
			desc: "LLM 失败最大重试次数（0=默认2）",
			get:  func(cfg *config.Config) string { return fmt.Sprintf("%d", cfg.RetryMaxRetries) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || n < 0 || n > 20 {
					return "", fmt.Errorf("retry_max_retries 需为 0-20 的整数")
				}
				cfg.RetryMaxRetries = n
				if a.Tuner != nil {
					a.Tuner.WithRetryConfig(n, cfg.RetryBaseDelayMs)
				}
				return fmt.Sprintf("重试次数已设为 %d", n), nil
			},
		},
		{
			key: "retry_base_delay_ms", typ: "int",
			desc: "LLM 重试初始退避毫秒（0=默认1000）",
			get:  func(cfg *config.Config) string { return fmt.Sprintf("%d", cfg.RetryBaseDelayMs) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || n < 0 || n > 60_000 {
					return "", fmt.Errorf("retry_base_delay_ms 需为 0-60000 的整数")
				}
				cfg.RetryBaseDelayMs = n
				if a.Tuner != nil {
					a.Tuner.WithRetryConfig(cfg.RetryMaxRetries, n)
				}
				return fmt.Sprintf("重试退避已设为 %dms", n), nil
			},
		},
		{
			key: "skill_evolution", alias: []string{"evolve", "回顾", "自学习"}, typ: "optbool",
			desc: "技能自动沉淀/后台复盘（on/off）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.SkillEvolution, true) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.SkillEvolution); err != nil {
					return "", err
				}
				if a.BgReview != nil {
					a.BgReview.SetEnabled(cfg.SkillEvolutionEnabled())
				}
				return "后台自学习（回顾）已" + onOffStr(cfg.SkillEvolutionEnabled()), nil
			},
		},
		{
			key: "skill_stats_enabled", typ: "optbool",
			desc: "技能使用统计 + 周报（on/off）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.SkillStatsEnabled, true) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.SkillStatsEnabled); err != nil {
					return "", err
				}
				return "技能统计周报已" + onOffStr(cfg.SkillStatsOn()), nil
			},
		},
		{
			key: "skill_stats_top_n", typ: "int",
			desc: "周报建议禁用技能数（0=默认10）",
			get:  func(cfg *config.Config) string { return fmt.Sprintf("%d", cfg.SkillStatsTopN) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				n, err := parseIntStrict(raw)
				if err != nil || n < 0 || n > 1000 {
					return "", fmt.Errorf("skill_stats_top_n 需为 0-1000 的整数")
				}
				cfg.SkillStatsTopN = n
				return fmt.Sprintf("周报建议数已设为 %d", n), nil
			},
		},
		{
			key: "skill_inject_mode", typ: "enum",
			enum: []string{"index", "full"},
			desc: "技能注入模式（index=仅索引缓存友好 / full=全量正文）",
			get:  func(cfg *config.Config) string { return orDefault(cfg.SkillInjectMode, "index") },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v, err := validEnum(raw, []string{"index", "full"})
				if err != nil {
					return "", err
				}
				cfg.SkillInjectMode = v
				a.SetSkillsPrompt(renderSkillsPrompt(skm, v, skOpt))
				a.ReloadTools()
				return "技能注入模式已设为 " + v, nil
			},
		},
		{
			key: "security_redact", typ: "optbool",
			desc: "敏感信息脱敏（on/off，默认开）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.SecurityRedact, true) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.SecurityRedact); err != nil {
					return "", err
				}
				redact.SetEnabled(cfg.SecurityRedactOn())
				return "敏感信息脱敏已" + onOffStr(cfg.SecurityRedactOn()), nil
			},
		},
		{
			key: "image_read", typ: "optbool",
			desc: "图片读取（read 回传视觉附件，需多模态网关）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.ImageRead, false) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.ImageRead); err != nil {
					return "", err
				}
				agent.SetImageVisionEnabled(cfg.ImageReadOn())
				return "图片读取已" + onOffStr(cfg.ImageReadOn()), nil
			},
		},
		{
			key: "tool_inject_mode", typ: "enum",
			enum: []string{"full", "index"},
			desc: "工具注入模式（full=全量 / index=索引+按需 tool_search）",
			get:  func(cfg *config.Config) string { return a.ToolInjectMode() },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v, err := validEnum(raw, []string{"full", "index"})
				if err != nil {
					return "", err
				}
				cfg.ToolInjectMode = v
				a.SetToolInjectMode(v)
				return "工具注入模式已设为 " + v, nil
			},
		},
		{
			key: "memory_enabled", alias: []string{"memory"}, typ: "optbool",
			desc: "结构化长期记忆自动注入（on/off）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.MemoryEnabled, true) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.MemoryEnabled); err != nil {
					return "", err
				}
				memInject = cfg.MemoryOn()
				if memInject {
					refreshMemPrompt()
				} else {
					a.SetMemoryPrompt("")
				}
				return "记忆自动注入已" + onOffStr(memInject), nil
			},
		},
		{
			key: "user_agent", alias: []string{"ua"}, typ: "string",
			desc: "自定义 User-Agent（- 清除，恢复默认）",
			get: func(cfg *config.Config) string {
				ua := client.UserAgent()
				if ua == "" {
					return "(默认)"
				}
				return ua
			},
			apply: func(cfg *config.Config, raw string) (string, error) {
				ua := strings.TrimSpace(raw)
				if isUnsetToken(ua) {
					ua = ""
				}
				if strings.ContainsAny(ua, "\r\n") {
					return "", fmt.Errorf("user_agent 不能包含换行符")
				}
				client.SetUserAgent(ua)
				if runtimeMCPRegistry != nil {
					runtimeMCPRegistry.SetUserAgent(ua)
				}
				cfg.UserAgent = ua
				if ua == "" {
					return "自定义 UA 已清除（恢复默认）", nil
				}
				return fmt.Sprintf("自定义 UA 已设为 %q", ua), nil
			},
		},
		{
			key: "cache_miss_notice", typ: "optbool",
			desc: "缓存命中率显著下跌提示（on/off）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.CacheMissNotice, false) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.CacheMissNotice); err != nil {
					return "", err
				}
				on := cfg.CacheMissNotice != nil && *cfg.CacheMissNotice
				agent.SetCacheMissNoticeEnabled(on)
				return "缓存下跌提示已" + onOffStr(on), nil
			},
		},
		{
			key: "diag_log", typ: "optbool",
			desc: "诊断日志落盘（on/off，默认开）",
			get:  func(cfg *config.Config) string { return optBoolStr(cfg.DiagLog, true) },
			apply: func(cfg *config.Config, raw string) (string, error) {
				if err := setOptBool(raw, &cfg.DiagLog); err != nil {
					return "", err
				}
				on := cfg.DiagLog == nil || *cfg.DiagLog
				diag.Init(on)
				return "诊断日志已" + onOffStr(on), nil
			},
		},
		{
			key: "permission_mode", alias: []string{"permission"}, typ: "enum",
			enum: []string{"auto", "default", "acceptEdits", "plan"},
			desc: "权限门禁模式（也可用 /permission）",
			get: func(cfg *config.Config) string {
				if a.Permission != nil {
					return string(a.Permission.Mode())
				}
				return orDefault(cfg.PermissionMode, "auto")
			},
			apply: func(cfg *config.Config, raw string) (string, error) {
				if a.Permission == nil {
					return "", fmt.Errorf("权限门禁未启用")
				}
				m, ok := agent.ParsePermissionMode(raw)
				if !ok {
					return "", fmt.Errorf("需为 auto / default / acceptEdits / plan")
				}
				a.Permission.SetMode(m)
				cfg.PermissionMode = string(m)
				return "权限模式已设为 " + string(m), nil
			},
		},
		{
			key: "user_color", typ: "string",
			desc: "TUI 用户消息颜色（- 清除用默认）",
			get:  func(cfg *config.Config) string { return orDefault(cfg.UserColor, "(默认)") },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v := strings.TrimSpace(raw)
				if isUnsetToken(v) {
					v = ""
				}
				cfg.UserColor = v
				return "用户消息颜色已设置（重启 TUI 生效）", nil
			},
		},
		{
			key: "ai_color", typ: "string",
			desc: "TUI AI 回复颜色（- 清除用默认）",
			get:  func(cfg *config.Config) string { return orDefault(cfg.AiColor, "(默认)") },
			apply: func(cfg *config.Config, raw string) (string, error) {
				v := strings.TrimSpace(raw)
				if isUnsetToken(v) {
					v = ""
				}
				cfg.AiColor = v
				return "AI 回复颜色已设置（重启 TUI 生效）", nil
			},
		},
	}
	a.Commands.Register(newConfigCommand(cfgFields))
	// 内置 /permission 命令：查看/切换权限门禁（GAP-S2，内存即时生效 + config 持久化）
	a.Commands.Register(agent.Command{
		Name:        "permission",
		Description: "查看/切换权限门禁（/permission 查看 ｜ /permission auto|default|acceptEdits|plan ｜ /permission reset 清审批缓存）。注意：plan 权限模式 ≠ /plan 计划模式",
		Run: func(args string) (string, error) {
			if a.Permission == nil {
				return "权限门禁未启用", nil
			}
			args = strings.TrimSpace(args)
			if args == "" {
				mode := a.Permission.Mode()
				hint := ""
				switch mode {
				case agent.PermAuto:
					hint = "全部工具放行（现行为，出厂默认）"
				case agent.PermDefault:
					hint = "只读工具放行；写类（edit/write 等）与 bash 危险命令执行前弹确认"
				case agent.PermAcceptEdits:
					hint = "写类放行；仅 bash 危险命令（rm -rf / git push --force 等）执行前弹确认"
				case agent.PermPlan:
					hint = "只读放行；写类与危险命令直接拒绝（不询问）。注意：这是权限模式，与 /plan 计划模式是两回事"
				}
				return fmt.Sprintf(`权限门禁: %s
  %s
  已批准「本会话允许」: %d 条（/permission reset 清空）
切换: /permission auto|default|acceptEdits|plan（立即生效并持久化到 config.json）`, mode, hint, a.Permission.ApprovalCount()), nil
			}
			if args == "reset" {
				n := a.Permission.ResetApprovals()
				return fmt.Sprintf("✓ 已清空 %d 条「本会话允许」审批记录", n), nil
			}
			if m, ok := agent.ParsePermissionMode(args); ok {
				a.Permission.SetMode(m)
				cfg, err := config.LoadForWrite(config.DefaultPath())
				if err != nil {
					return fmt.Sprintf("✓ 模式已切换为 %s（内存生效），但配置无法写回: %v", m, err), nil
				}
				cfg.PermissionMode = string(m)
				if err := config.Save(config.DefaultPath(), cfg); err != nil {
					return fmt.Sprintf("✓ 模式已切换为 %s（内存生效），但持久化失败: %v", m, err), nil
				}
				return fmt.Sprintf("✓ 权限模式已切换为 %s（立即生效，主代理与子代理共用同一门禁；已持久化到 %s）", m, config.DefaultPath()), nil
			}
			return "", fmt.Errorf("用法: /permission 查看 ｜ /permission auto|default|acceptEdits|plan ｜ /permission reset")
		},
	})
	// 内置 /hooks 命令：查看用户级 hooks 配置（C-6，只读展示 + 用法提示）
	a.Commands.Register(agent.Command{
		Name:        "hooks",
		Description: "查看用户级 hooks（config.json hooks 段，shell 命令响应工具事件；修改 config 后重启生效）",
		Run: func(args string) (string, error) {
			cfg, err := config.Load(config.DefaultPath())
			if err != nil {
				return "", fmt.Errorf("读取配置失败: %v", err)
			}
			if cfg.Hooks.Empty() {
				return `（未配置用户级 hooks）
在 config.json（` + config.DefaultPath() + `）加 hooks 段，用 shell 命令响应工具事件：
  "hooks": {
    "pre_tool_use":  [{"command": "检查脚本.sh", "timeout_ms": 10000}],
    "post_tool_use": [{"command": "审计脚本.sh"}]
  }
上下文经 stdin 传 JSON（tool/args/session/cwd；另注入 MIZAR_HOOK=1 环境变量）。
pre_tool_use 裁决：stdout 输出 {"decision":"deny","reason":"..."} 或 {"decision":"rewrite","tool":"...","args":"..."}；
exit 2 = 拒绝（stderr 作为原因）；其它非零/超时 = 记日志放行，不阻塞主流程。`, nil
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "用户级 hooks（%s）：\n", config.DefaultPath())
			for _, h := range cfg.Hooks.PreToolUse {
				fmt.Fprintf(&sb, "  pre_tool_use:  %s（超时 %dms）\n", h.Command, h.TimeoutMs)
			}
			for _, h := range cfg.Hooks.PostToolUse {
				fmt.Fprintf(&sb, "  post_tool_use: %s（超时 %dms）\n", h.Command, h.TimeoutMs)
			}
			sb.WriteString("\n裁决: stdout JSON {\"decision\":\"deny|rewrite\",\"reason\":...} 或 exit 2；失败放行不阻塞主流程")
			return sb.String(), nil
		},
	})
	// 内置 /learn 命令：学习闭环可视化（H-7）——技能图谱 + 反思。
	a.Commands.Register(agent.Command{
		Name: "learn",
		Description: "学习闭环：/learn graph 看技能与记忆的关联图谱 ｜ /learn reflect 反思哪些技能是孤岛/该沉淀。" +
			"（技能图谱收录「被使用过或 agent 创建」的技能 + 全部结构化记忆）",
		Run: func(args string) (string, error) {
			sub := strings.TrimSpace(args)
			// 重新加载技能目录（模型/用户可能刚用 skill_manage 写了新技能，
			// 内存里的 skm 不会自动刷新——图谱要看最新状态必须重扫）。
			skm.LoadAll()
			// 组装当前图谱
			memMap, _ := memStore.List("")
			gr := learninggraph.Build(skm.All(), stats.UsesSnapshot(), memMap)
			switch {
			case sub == "" || sub == "graph" || sub == "图谱":
				return reflect.RenderGraph(gr), nil
			case sub == "reflect" || sub == "反思":
				// 统计最近工具使用（从 stats 里拿不到工具计数，用 u 的 Pending 无法——
				// 这里以技能使用次数为代理，工具计数缺省为空，仍能覆盖技能/记忆维度）
				toolUsageMu.Lock()
				tu := make(map[string]int, len(toolUsage))
				for k, v := range toolUsage {
					tu[k] = v
				}
				toolUsageMu.Unlock()
				act := reflect.Activity{Graph: gr, SkillCounts: stats.UsesSnapshot(), ToolCounts: tu}
				ins := reflect.Heuristic(act)
				return reflect.Render(ins), nil
			case sub == "json":
				b, err := json.MarshalIndent(gr, "", "  ")
				if err != nil {
					return "", err
				}
				return string(b), nil
			default:
				return "", fmt.Errorf("用法: /learn graph ｜ /learn reflect ｜ /learn json")
			}
		},
	})
	// 内置 /search 命令：跨会话全文搜索（H-1，session_search 工具的斜杠入口）
	a.Commands.Register(agent.Command{
		Name:        "search",
		Description: "跨会话全文搜索（/search <关键词> ｜ /search 列出已索引会话）。会话内容按 FTS5 增量索引，中文/英文可搜",
		Ack:         "正在检索会话…",
		Run: func(args string) (string, error) {
			if ssIdx == nil {
				return "", fmt.Errorf("会话搜索索引不可用（见启动日志）")
			}
			q := strings.TrimSpace(args)
			if _, err := ssIdx.Sync(sessAbs); err != nil {
				return "", fmt.Errorf("索引同步失败: %v", err)
			}
			if q == "" {
				list, err := ssIdx.Sessions(30)
				if err != nil {
					return "", err
				}
				if len(list) == 0 {
					return "（尚无已索引会话）", nil
				}
				var sb strings.Builder
				fmt.Fprintf(&sb, "已索引 %d 个会话（/search <关键词> 检索）：\n", len(list))
				for _, si := range list {
					scope := si.Scope
					if scope == "" {
						scope = "(平铺)"
					}
					short := si.SessionID
					if len(short) > 8 {
						short = short[:8]
					}
					fmt.Fprintf(&sb, "  %s  %s  %d 条  %s\n", short, scope, si.Messages, si.LastTs)
				}
				return strings.TrimSpace(sb.String()), nil
			}
			hits, err := ssIdx.Search(q, 20)
			if err != nil {
				return "", err
			}
			if len(hits) == 0 {
				return fmt.Sprintf("未找到与「%s」相关的历史消息", q), nil
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "找到 %d 条命中：\n", len(hits))
			for _, h := range hits {
				role := h.Role
				if h.Tool != "" {
					role = "tool:" + h.Tool
				}
				short := h.SessionID
				if len(short) > 8 {
					short = short[:8]
				}
				fmt.Fprintf(&sb, "  [%s#%d] (%s) %s\n", short, h.Seq, role, strings.TrimSpace(h.Snippet))
			}
			return strings.TrimSpace(sb.String()), nil
		},
	})
	// 内置 /export 命令：把当前会话导出为自包含 HTML（P-6）
	a.Commands.Register(agent.Command{
		Name:        "export",
		Description: "把当前会话导出为自包含 HTML（/export [输出路径]，默认 ~/mizar-session-<id>.html）",
		Ack:         "正在导出会话 HTML…",
		Run: func(args string) (string, error) {
			out := strings.TrimSpace(args)
			sid := *sessionID
			if sid == "" {
				return "", fmt.Errorf("当前无会话（尚未产生消息）")
			}
			msgs, err := st.Load(sid)
			if err != nil {
				return "", fmt.Errorf("读取会话失败: %v", err)
			}
			title := "Mizar 会话"
			if titleCache != nil {
				if t := titleCache.Get(sid); t != "" {
					title = t
				}
			}
			html := exporter.ToHTML(msgs, exporter.Options{Title: title, SessionID: sid})
			if out == "" {
				out = "~/mizar-session-" + shortSID(sid) + ".html"
			}
			if strings.HasPrefix(out, "~/") {
				if home, herr := os.UserHomeDir(); herr == nil {
					out = filepath.Join(home, strings.TrimPrefix(out, "~/"))
				}
			}
			if err := os.WriteFile(out, []byte(html), 0o644); err != nil {
				return "", fmt.Errorf("写入失败: %v", err)
			}
			return fmt.Sprintf("✓ 已导出 %d 条消息到 %s", len(msgs), out), nil
		},
	})
	// 内置 /trust 命令：查看/管理项目信任记录（P-5 简化版）
	a.Commands.Register(agent.Command{
		Name:        "trust",
		Description: "查看/管理项目信任记录（/trust 查看 ｜ /trust reset 重问当前项目 ｜ /trust path <路径> 查看指定项目）",
		Run: func(args string) (string, error) {
			fields := strings.Fields(strings.TrimSpace(args))
			sub := ""
			if len(fields) > 0 {
				sub = strings.ToLower(fields[0])
			}
			switch sub {
			case "", "list", "show":
				return trust.Describe(trustStore), nil
			case "reset":
				target := wd
				if len(fields) > 1 {
					target = fields[1]
				}
				if err := trustStore.Reset(target); err != nil {
					return "", err
				}
				return fmt.Sprintf("✓ 已清除 %s 的信任记录，下次启动重新询问", target), nil
			default:
				return "", fmt.Errorf("用法: /trust ｜ /trust reset [路径]")
			}
		},
	})
	// 内置 /memory 命令：查看/管理结构化长期记忆（C-7，~/.mizar/memory/MEMORY.md）
	a.Commands.Register(agent.Command{
		Name: "memory",
		Description: "查看/管理结构化长期记忆（/memory 查看 ｜ /memory add <类别> <内容> ｜ " +
			"/memory rm <类别> <序号> ｜ /memory clear [类别]）。类别: user/feedback/project/reference",
		Run: func(args string) (string, error) {
			args = strings.TrimSpace(args)
			fields := strings.Fields(args)
			sub := ""
			if len(fields) > 0 {
				sub = strings.ToLower(fields[0])
			}
			switch sub {
			case "", "list", "show":
				m, err := memStore.List("")
				if err != nil {
					return "", err
				}
				var sb strings.Builder
				fmt.Fprintf(&sb, "结构化记忆（全局 %s", memStore.Path())
				if projMem != nil {
					fmt.Fprintf(&sb, "；项目 %s", projMem.Path())
				}
				sb.WriteString("）：\n")
				total := 0
				for _, cat := range memory.Categories() {
					items := m[cat]
					// project 分类展示项目记忆文件的内容
					if cat == memory.CategoryProject && projMem != nil {
						if pm, err := projMem.List(cat); err == nil {
							items = pm[cat]
						}
					}
					if len(items) == 0 {
						continue
					}
					fmt.Fprintf(&sb, "\n[%s]\n", cat)
					for i, it := range items {
						fmt.Fprintf(&sb, "  %d. %s\n", i+1, it)
						total++
					}
				}
				if total == 0 {
					return "（结构化记忆为空）\n用 /memory add <类别> <内容> 或让模型调用 memory 工具记录；" +
						"\n类别: user/feedback/project/reference。project 按项目路径分文件，其余进全局（写入需谨慎）。", nil
				}
				sb.WriteString("\n（修改后用 /memory 核对；模型也可通过 memory 工具读写）")
				return sb.String(), nil
			case "add":
				if len(fields) < 3 {
					return "", fmt.Errorf("用法: /memory add <类别> <内容>（类别: user/feedback/project/reference）")
				}
				cat := memory.NormalizeCategory(fields[1])
				text := strings.TrimSpace(strings.TrimPrefix(args, fields[0]+" "+fields[1]))
				t := memStore
				if cat == memory.CategoryProject && projMem != nil {
					t = projMem
				}
				if err := t.Add(cat, text); err != nil {
					return "", err
				}
				refreshMemPrompt()
				return fmt.Sprintf("✓ 已记入 %s 分类（%s；当轮起注入系统提示）", cat, t.Path()), nil
			case "rm", "remove", "delete":
				if len(fields) < 3 {
					return "", fmt.Errorf("用法: /memory rm <类别> <序号>（序号取自 /memory 列表）")
				}
				idx, err := strconv.Atoi(fields[2])
				if err != nil {
					return "", fmt.Errorf("序号必须是数字: %q", fields[2])
				}
				t := memStore
				if memory.NormalizeCategory(fields[1]) == memory.CategoryProject && projMem != nil {
					t = projMem
				}
				ok, err := t.Remove(fields[1], idx)
				if err != nil {
					return "", err
				}
				if !ok {
					return "", fmt.Errorf("删除失败")
				}
				refreshMemPrompt()
				return "✓ 已删除", nil
			case "clear":
				target := ""
				if len(fields) > 1 {
					target = fields[1]
				}
				if err := memStore.Clear(target); err != nil {
					return "", err
				}
				if projMem != nil && (target == "" || memory.NormalizeCategory(target) == memory.CategoryProject) {
					if err := projMem.Clear(target); err != nil {
						return "", err
					}
				}
				refreshMemPrompt()
				if target == "" {
					return "✓ 已清空全部结构化记忆", nil
				}
				return fmt.Sprintf("✓ 已清空 %s 分类", memory.NormalizeCategory(target)), nil
			default:
				return "", fmt.Errorf("用法: /memory ｜ /memory add <类别> <内容> ｜ /memory rm <类别> <序号> ｜ /memory clear [类别]")
			}
		},
	})
	// 内置 /cd 命令：显式切换工作目录（TUI / WebUI / 网关共用，见 internal/agent/workdir.go）
	a.Commands.Register(agent.Command{
		Name:        "cd",
		Description: "切换工作目录（/cd <path>；/cd 查看当前目录；支持 ~ 和相对路径）",
		ArgComplete: func(args string) []string {
			done, _ := splitArgs(args)
			base := ""
			if len(done) > 0 {
				base = done[len(done)-1]
			}
			dir := filepath.Dir(base)
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(agent.WorkDirs().Current(), dir)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil
			}
			var out []string
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				cand := e.Name()
				if base != "" && (strings.HasSuffix(base, string(filepath.Separator)) || strings.HasSuffix(base, "/")) {
					cand = base + e.Name()
				}
				out = append(out, cand)
			}
			return out
		},
		Run: func(args string) (string, error) {
			arg := strings.TrimSpace(args)
			if arg == "" {
				return fmt.Sprintf("当前工作目录: %s", agent.WorkDirs().Current()), nil
			}
			// 只允许一个路径参数；带空格的路径请加引号（避免 "/path 看看" 误切）
			fields := strings.Fields(arg)
			if len(fields) > 1 {
				return "", fmt.Errorf("用法: /cd <目录路径>（路径含空格请用引号；/cd 查看当前目录）")
			}
			dir, err := agent.WorkDirs().Set(fields[0])
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("✓ 已切换工作目录: %s", dir), nil
		},
	})
	// 内置 /compact 命令：手动触发上下文压缩
	a.Commands.Register(agent.Command{
		Name:        "compact",
		Description: "压缩上下文（/compact 或 /compact <摘要指引>）",
		Timeout:     10 * time.Minute,
		Ack:         "收到压缩指令，正在压缩上下文…",
		Run: func(args string) (string, error) {
			if a.Compactor == nil {
				return "✗ 会话压缩未启用（启动时使用了 --no-compact）", nil
			}
			msgs := a.Initial
			if len(msgs) <= 1 {
				return "✗ 消息不足，无需压缩", nil
			}
			est := agent.EstimateMessages(msgs)
			var sb strings.Builder
			fmt.Fprintf(&sb, "当前估算: %d tokens（%d 条消息）\n", est, len(msgs))
			// 手动压缩：无条件执行。用户主动敲 /compact 即表示需要压缩，
			// 不再判断阈值、不需要 force 关键字。参数（若有）一律视为摘要指引。
			customPrompt := strings.TrimSpace(args)
			// 用自定义指令替换 Summarize 以生成结构化摘要
			origSummarize := a.Compactor.Summarize
			customUsed := false
			if customPrompt != "" {
				a.Compactor.Summarize = func(ms []agent.Message) (string, error) {
					base, err := origSummarize(ms)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("%s\n\n额外要求：%s", base, customPrompt), nil
				}
				customUsed = true
			}
			// 强制压缩：保留最近约 KeepRecentTokens；估算不足时按条数折半兜底。
			newMsgs, err := a.Compactor.CompactForce(msgs, a.Compactor.KeepRecentTokens)
			if customUsed {
				a.Compactor.Summarize = origSummarize // 恢复
			}
			if err != nil {
				return "", fmt.Errorf("压缩失败: %v", err)
			}
			// 检查是否实际切分（新列表包含 KindSummary 消息则已切分）
			cutOccurred := false
			for _, m := range newMsgs {
				if m.Kind == agent.KindSummary {
					cutOccurred = true
					break
				}
			}
			if !cutOccurred {
				return sb.String() + "  无需压缩（消息结构不允许切分）", nil
			}
			a.Initial = newMsgs
			newEst := agent.EstimateMessages(newMsgs)
			reduced := est - newEst
			fmt.Fprintf(&sb, "✓ 已压缩: %d → %d tokens（节省 %d tokens, %.1f%%）\n", est, newEst, reduced, float64(reduced)/float64(est)*100)

			// 落盘压缩记录：不落盘的话退出/重启后 Load 又把全量历史读回来（白压一遍），
			// 历史里的超大消息（如一条 3MB 的 grep 结果）会让占用原地弹回去。
			if dropped, summary := compactionDelta(msgs, newMsgs); dropped > 0 {
				if a.OnCompact != nil {
					a.OnCompact(summary, dropped, est)
				} else if sid := *sessionID; sid != "" && st != nil {
					if err := st.AppendCompaction(sid, summary, dropped, est); err != nil {
						diag.Logf("compact", "压缩记录落盘失败: %v", err)
					}
				}
			}
			return sb.String(), nil
		},
	})
	// 内置 /save 命令：将当前配置持久化到 ~/.mizar/config.json
	a.Commands.Register(agent.Command{
		Name:        "save",
		Description: "将当前配置保存到 ~/.mizar/config.json",
		Run: func(args string) (string, error) {
			cfg, err := config.LoadForWrite(config.DefaultPath())
			if err != nil {
				return "", fmt.Errorf("配置无法写回: %w", err)
			}
			cfg.BaseURL = client.BaseURL
			cfg.Model = client.Model
			cfg.APIKey = client.APIKey
			// 同上：生效窗口不写回全局字段（见 /model 分支的说明）。
			cfg.ThinkingLevel = client.ThinkingEnabled()
			cfg.UserAgent = client.UserAgent()
			if err := config.Save(config.DefaultPath(), cfg); err != nil {
				return "", fmt.Errorf("保存失败: %v", err)
			}
			return fmt.Sprintf("✓ 配置已保存: %s", config.DefaultPath()), nil
		},
	})
	// 内置 /mcp 命令：查看/管理 MCP server
	// Timeout 必须覆盖 OAuth 授权的等待时长（默认 5 分钟），否则 TUI 的
	// DispatchAsync 默认 5s 会先报「执行超时」，用户在浏览器里点完授权回来只看到超时。
	a.Commands.Register(agent.Command{
		Name:        "mcp",
		Description: "MCP server 管理（/mcp list 列出现状 ｜ /mcp add <name> <url|command> [args...] [--oauth] ｜ /mcp scan 扫描其它客户端的 MCP 配置 ｜ /mcp import [序号...|all] [--overwrite] 导入 ｜ /mcp auth <name> 走 OAuth 授权 ｜ /mcp unauth <name> 清 token ｜ /mcp remove <name> ｜ /mcp test <name> ｜ /mcp verify <name> ｜ /mcp reload）",
		Timeout:     6 * time.Minute,
		Ack:         "MCP 操作中…（/mcp auth 会打开浏览器等待授权回调，最长 5 分钟）",
		Run:         runMCPCommand,
	})
	if !*noCompact {
		client2 := client // SummarizeMessages 用同一客户端
		// 摘要输出预算：跟随模型 output limit（配置可选手填），未知时回退 1500。
		// 对齐 pi 1.4.0：固定小上限会让推理模型报 "generation hit the token cap"。
		modelMaxOutput := 0
		if cfg, err := config.Load(config.DefaultPath()); err == nil {
			modelMaxOutput = cfg.MaxOutput
		}
		summaryTokens := agent.EffectiveSummaryTokens(modelMaxOutput, 0)
		a.Compactor = agent.DefaultCompactor(func(msgs []agent.Message) (string, error) {
			// tools 传主循环本轮的同一份清单：tools 段排在 prompt 最前，
			// 与主请求不一致 → 摘要请求前缀从第一字节就分叉 → 100% miss
			// （实测：缺 tools 命中 0%，补上 99%；一次 54 万 token 差 26 倍价钱）。
			return client2.SummarizeMessages(msgs, summaryTokens, a.ActiveTools())
		})
		a.Compactor.MaxSummaryTokens = summaryTokens
		// 统一走 TuneForWindow：双向自适应 reserve/keep，大窗口放大 keep 养长缓存前缀。
		a.Compactor.TuneForWindow(*ctxWindow)
		log.Printf("会话压缩开启 (window=%d, reserve=%d, keep=%d)", a.Compactor.ContextWindow, a.Compactor.ReserveTokens, a.Compactor.KeepRecentTokens)
	}

	// 启动时打印缓存统计（首次调用 SystemPrompt() 后会在运行时更新）
	if a.CacheStats() != nil {
		log.Printf("%s", a.CacheStats().Summary())
	}

	if *sessionID != "" {
		msgs, err := st.Load(*sessionID)
		if err == nil && len(msgs) > 0 {
			// 恢复子任务句柄（GAP-S4）：从全量历史回放终态快照（LoadRaw 穿透压缩
			// 裁剪，快照不丢），再把标记消息从上下文剔除——只服务于状态重建，不进模型视野。
			if raw, rerr := st.LoadRaw(*sessionID); rerr == nil {
				a.SubAgents.RestoreFromMessages(raw)
			}
			msgs = agent.StripSubagentStateMessages(msgs)
			if len(msgs) > *history {
				msgs = msgs[len(msgs)-*history:]
			}
			a.Initial = msgs
			// 恢复 pi 式 todo 状态：回放会话历史中的 todo 工具结果（参照 pi reconstructState）
			builtins.SetTodosFromHistory(msgs)
			log.Printf("恢复会话 %s: %d 条历史", *sessionID, len(msgs))
		}
	}

	if *task != "" {
		// ask_user_question：stdin 是终端时提供文本选项作答；
		// 非终端（管道/CI）保持 nil → 工具走「无交互界面，请自行决策」降级提示。
		if isTerminal(os.Stdin) {
			stdinReader := bufio.NewReader(os.Stdin)
			askUser := func(questionsJSON string) (string, error) {
				return askUserText(questionsJSON, os.Stdout, func(p string) (string, error) {
					return readLineFromStdin(stdinReader, p)
				})
			}
			builtins.SetAskUser(askUser)
			agent.SetPlanAskUser(askUser)
		}
		// 实时输出：模型每步调工具前先说一句说明，再执行。让用户看到“为何执行这些命令”，便于判断是否打断。
		if a.Hooks != nil {
			a.Hooks.OnToolCall(func(ctx *agent.HookContext) error {
				if ctx.Reason != "" {
					fmt.Printf("🧠 %s\n", ctx.Reason)
				}
				fmt.Printf("🔧 %s(%s)\n", ctx.Tool, truncateArgs(ctx.Args))
				return nil
			})
			a.Hooks.OnToolResult(func(ctx *agent.HookContext) error {
				if ctx.Err != nil {
					fmt.Printf("❌ %s 失败: %v\n", ctx.Tool, ctx.Err)
				} else if ctx.Result != "" {
					res := builtins.StripTodoMarker(ctx.Result)
					res = strings.TrimSpace(res)
					if len(res) > 300 {
						res = res[:297] + "..."
					}
					fmt.Printf("✅ %s → %s\n", ctx.Tool, res)
				}
				return nil
			})
		}
		// 工具交换收集：任务结束落盘（与 TUI/interactive 一致）
		var exchanges []agent.Message
		// 任务书运行记录：过程（工具调用）与最终结果落盘，供 /tasks 查看
		var runRec *systask.Run
		var runTrace []systask.TraceItem
		if taskBook != nil {
			if rec, err := systask.BeginRun(taskBook.Name, *sessionID); err != nil {
				log.Printf("任务记录创建失败（不影响执行）: %v", err)
			} else {
				runRec = rec
			}
		}
		a.OnToolExchange = func(tool, args, callID, reply, reason, out string, err error) {
			exchanges = append(exchanges, agent.ToolExchangeMessagesWith(callID, reply, tool, args, reason, out, err)...)
			if runRec != nil {
				ti := systask.TraceItem{At: time.Now().Format("15:04:05"), Tool: tool, Args: truncateArgs(args), Reason: reason}
				if err != nil {
					ti.Error = err.Error()
				} else {
					ti.Result = out
				}
				runTrace = append(runTrace, ti)
			}
		}
		// 压缩记录：追加式落盘（不改写历史），下次续接时重建为 summary + 保留范围。
		// 对齐 pi 的 CompactionEntry —— 否则压缩成果只活在内存，跨进程续接会重复压缩。
		if *sessionID != "" {
			a.OnCompact = func(summary string, dropped, tokensBefore int) {
				if err := st.AppendCompaction(*sessionID, summary, dropped, tokensBefore); err != nil {
					log.Printf("压缩记录落盘失败: %v", err)
					return
				}
				log.Printf("压缩记录已落盘: 摘要掉 %d 条消息（压缩前约 %d token）", dropped, tokensBefore)
			}
			// 自愈降级落盘：上下文溢出被应急裁剪后，把「保留起点」写进会话，
			// 否则用户退出再进来会重新加载全量历史、再撞一次 400。
			a.OnEmergencyTrim = func(pct, keptMsgs int) {
				// 保留起点 = 已落盘的消息数 - 本轮保留数（裁剪只发生在历史段内）。
				raw, err := st.LoadRaw(*sessionID)
				if err != nil {
					log.Printf("自愈记录落盘失败（读取会话）: %v", err)
					return
				}
				firstKept := len(raw) - keptMsgs
				if firstKept < 0 {
					firstKept = 0
				}
				if err := st.AppendEmergencyTrim(*sessionID, firstKept, 0, pct); err != nil {
					log.Printf("自愈记录落盘失败: %v", err)
					return
				}
				log.Printf("⚠ 自愈降级已落盘: 裁剪 %d%%，保留起点 %d（共 %d 条历史）", pct, firstKept, len(raw))
			}
		}
		reply, err := a.Run(*task)
		a.OnToolExchange = nil
		if err != nil {
			// AI 环节失败（LLM 挂了/限流/余额/端点不通）时，若任务书配了
			// fallback_script，改跑那个不依赖 AI 的脚本 —— 定时任务至少还能
			// 报个平安，而不是只留一条报错。
			if taskBook != nil && strings.TrimSpace(taskBook.FallbackScript) != "" {
				log.Printf("AI 环节失败，改跑兜底脚本 %s: %v", taskBook.FallbackScript, err)
				text, failed := runFallbackScript(taskBook, err)
				if runRec != nil {
					_ = systask.FinishRun(runRec, text, runTrace, err)
				}
				notifyTaskbookRaw(taskBook, text, failed, *gwConfig)
				fmt.Println(text)
				os.Exit(1) // 仍然失败退出：调度器/日志里要能看出这轮不完整
			}
			if runRec != nil {
				_ = systask.FinishRun(runRec, reply, runTrace, err)
			}
			notifyTaskbook(taskBook, "", err, *gwConfig)
			log.Fatalf("执行失败: %v", err)
		}
		if runRec != nil {
			if err := systask.FinishRun(runRec, reply, runTrace, nil); err != nil {
				log.Printf("任务记录落盘失败: %v", err)
			} else {
				log.Printf("任务记录已保存: %s", filepath.Join(systask.RunsDir(), taskBook.Name, runRec.ID+".json"))
			}
		}
		notifyTaskbook(taskBook, reply, nil, *gwConfig)
		fmt.Println("\n=== 最终回答 ===")
		fmt.Println(reply)
		if *sessionID != "" {
			st.Append(*sessionID, agent.Message{Role: agent.RoleUser, Content: *task})
			for _, msg := range exchanges {
				_ = st.Append(*sessionID, msg)
			}
			st.Append(*sessionID, agent.Message{Role: agent.RoleAssistant, Content: reply})
			// 首次会话：用首条 user 消息推导标题
			if titleCache.Get(*sessionID) == "" {
				if t := session.DeriveTitle([]agent.Message{{Role: agent.RoleUser, Content: *task}}); t != "" {
					_ = titleCache.Set(*sessionID, t)
				}
			}
			log.Printf("会话 %s 已保存", *sessionID)
			_ = st.SetLast(*sessionID)
			short := *sessionID
			if len(short) > 8 {
				short = short[:8]
			}
			fmt.Printf("\n会话 %s: 用 mizar -session %s 续接（或 mizar -c 续接最后一次退出的会话）\n", short, *sessionID)
		}
		return
	}

	// IM 网关模式（在飞书等第三方 IM 里驱动 Agent）
	if *gwScan || *gwProbe || *gwOn {
		gwCfgPath := *gwConfig
		if gwCfgPath == "" {
			gwCfgPath = gateway.Path()
		}
		gwCfg, err := gateway.LoadConfig(gwCfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "\n❌ 网关配置读取失败 (%s): %v\n", gwCfgPath, err)
			fmt.Fprintf(os.Stderr, "   文件内容不是合法 JSON？可以先删掉让它重新生成。\n")
			os.Exit(1)
		}
		gateway.SetVersion(versionString())

		// 扫码建应用：把「去开发者后台建应用 + 复制凭据」压缩成扫一次码。
		if *gwScan {
			ctx, cancel := ctxpkg.WithCancel(ctxpkg.Background())
			defer cancel()
			go func() {
				sigCh := make(chan os.Signal, 1)
				signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
				<-sigCh
				fmt.Printf("\n已取消。\n")
				os.Exit(0)
			}()
			fmt.Printf("\n📱 正在向飞书申请二维码（应用名：%s）…\n\n", *gwScanName)
			res, err := gateway.ScanApp(ctx, gateway.ScanAppOptions{
				AppName: *gwScanName,
				OnQR: func(u string, expiresIn int) {
					fmt.Println("用飞书「扫一扫」下面这个二维码（约 " + strconv.Itoa(expiresIn/60) + " 分钟内有效）：")
					fmt.Println()
					if err := gateway.PrintQR(os.Stdout, u); err != nil {
						fmt.Printf("二维码渲染失败（%v），请手动打开：\n", err)
					}
					fmt.Println(u)
					fmt.Println("\n等待你在飞书里确认…")
				},
				OnStatus: func(st string) {
					if st == "domain_switched" {
						fmt.Println("（检测到你的租户属于国际版 Lark，已切换域名继续）")
					}
				},
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "\n❌ 扫码创建失败: %v\n", err)
				os.Exit(1)
			}
			if gwCfg.Feishu == nil {
				gwCfg.Feishu = &gateway.FeishuConfig{}
			}
			gwCfg.Feishu.AppID = res.AppID
			gwCfg.Feishu.AppSecret = res.AppSecret
			gwCfg.Feishu.Domain = res.Domain
			gwCfg.Feishu.Enabled = true
			gwCfg.Enabled = true
			if res.OpenID != "" && !slices.Contains(gwCfg.Access.AllowedUsers, res.OpenID) {
				gwCfg.Access.AllowedUsers = append(gwCfg.Access.AllowedUsers, res.OpenID)
			}
			if err := gateway.SaveConfig(gwCfgPath, gwCfg); err != nil {
				fmt.Fprintf(os.Stderr, "\n❌ 凭据写入 %s 失败: %v\n", gwCfgPath, err)
				os.Exit(1)
			}
			fmt.Printf("\n✅ 应用已创建：app_id=%s（域名 %s）\n", res.AppID, res.Domain)
			fmt.Printf("   凭据已写入 %s（权限 600）\n", gwCfgPath)
			if res.OpenID != "" {
				fmt.Printf("   已把你的 user id %s 加进白名单\n", res.OpenID)
			}

			// 立刻自检：PersonalAgent 模板创建的应用，飞书后端已经代配好
			// bot 能力、IM 权限、事件订阅和长连接方式——扫完码就能用。
			// 这里去**验证**并如实报告，能省的配置就不让用户去后台点。
			ad := gateway.NewFeishu(gwCfg.Feishu, gwCfg.Feishu.Domain, nil, log.Printf)
			ctx2, cancel2 := ctxpkg.WithTimeout(ctxpkg.Background(), 25*time.Second)
			pf := ad.Preflight(ctx2)
			cancel2()
			if pf.BotName != "" {
				fmt.Printf("\n   机器人：%s（open_id %s）\n", pf.BotName, pf.BotOpenID)
			}
			switch {
			case pf.Ready():
				fmt.Println("\n   ✅ 飞书已为这个应用自动配好：bot 能力 · 消息权限 · 事件订阅 · 长连接")
				fmt.Println("      也就是说——不用再去开发者后台改任何东西。")
				fmt.Println("\n   直接启动即可：")
				fmt.Println("      mizar -gateway")
				fmt.Println("   然后在飞书里搜索上面的机器人名，给它发一句「你好」。")
			default:
				if pf.TokenErr != nil {
					fmt.Fprintf(os.Stderr, "\n   ⚠️ 凭据校验失败：%v\n", pf.TokenErr)
				}
				if pf.TokenOK && !pf.WSOK {
					fmt.Printf("\n   ⚠️ 还没拿到长连接地址（%v）\n", pf.WSErr)
					if hint := gateway.WSHint(pf.WSErr); hint != "" {
						fmt.Printf("      原因：%s\n", hint)
					}
					fmt.Println("      说明事件订阅方式还没设成长连接，需要点两下（只在这一次）：")
					fmt.Println("      1) 权限：点下面链接一次确认（即时生效，无需发版）：")
					fmt.Println("         " + gateway.AuthLink(res.AppID, res.Domain, nil))
					fmt.Println("      2) 事件订阅：https://open.feishu.cn/app 选中这个应用 → 事件与回调 → 事件配置：")
					fmt.Println("         订阅方式选「使用长连接接收事件」，添加事件「接收消息 im.message.receive_v1」→ 保存")
					fmt.Println("         （保存时本机必须已有在线长连接：先跑 mizar -gateway，再回来保存）")
				}
			}
			return
		}

		// 自检：凭据 / 机器人身份 / 长连接 三项全查，部署前排障用。
		if *gwProbe {
			if gwCfg.Feishu == nil || gwCfg.Feishu.AppID == "" || gwCfg.Feishu.AppSecret == "" {
				fmt.Fprintf(os.Stderr, "\n❌ 未配置飞书凭据。先跑 `mizar -gw-scan` 扫码建应用，")
				fmt.Fprintf(os.Stderr, "   或在 %s 里写 feishu.app_id / feishu.app_secret\n", gwCfgPath)
				os.Exit(1)
			}
			ad := gateway.NewFeishu(gwCfg.Feishu, gwCfg.Feishu.Domain, nil, log.Printf)
			ctx, cancel := ctxpkg.WithTimeout(ctxpkg.Background(), 25*time.Second)
			pf := ad.Preflight(ctx)
			cancel()
			fmt.Printf("\n飞书自检（app_id=%s, 域名 %s）\n", gwCfg.Feishu.AppID, gwCfg.Feishu.Domain)
			fmt.Printf("  凭据/tenant_token ：%s\n", tick(pf.TokenOK, pf.TokenErr))
			fmt.Printf("  机器人身份        ：%s\n", botLine(pf))
			if pf.TokenOK {
				fmt.Printf("  长连接（事件订阅）：%s\n", tick(pf.WSOK, pf.WSErr))
				if hint := gateway.WSHint(pf.WSErr); hint != "" {
					fmt.Printf("                      → %s\n", hint)
				}
			} else {
				fmt.Printf("  长连接（事件订阅）：— 凭据没通过，先修上面那项再看\n")
			}
			if !pf.Ready() {
				fmt.Println("\n  → 未就绪。扫码创建（-gw-scan）的应用通常无需再配置；")
				fmt.Println("    若这里是手动建的旧应用，按提示补权限与事件订阅：")
				fmt.Println("    " + gateway.AuthLink(gwCfg.Feishu.AppID, gwCfg.Feishu.Domain, nil))
				os.Exit(1)
			}
			fmt.Printf("\n✅ 就绪，可直接 `mizar -gateway`（配置：%s）\n", gwCfg.Summary())
			return
		}

		if !gwCfg.Ready() {
			fmt.Fprintf(os.Stderr, "\n❌ 网关没有可用平台（%s）\n", gwCfgPath)
			fmt.Fprintf(os.Stderr, "   先跑 `mizar -gw-scan` 扫码建一个飞书自建应用，")
			fmt.Fprintf(os.Stderr, "   或在配置里手写 feishu.app_id / feishu.app_secret\n")
			os.Exit(1)
		}
		// 网关专属工作目录：Agent 的 read/write/bash 都在这个目录里操作。
		// 默认沿用启动目录；配置里指向某个仓库，就能「在群里让 Agent 改那个项目」。
		if gwCfg.WorkDir != "" {
			gwWd := gwCfg.WorkDir
			if abs, err := filepath.Abs(gwWd); err == nil {
				gwWd = abs
			}
			if _, err := os.Stat(gwWd); err != nil {
				fmt.Fprintf(os.Stderr, "\n❌ 网关 workdir 不可用 (%s): %v\n", gwWd, err)
				os.Exit(1)
			}
			a.WorkDir = gwWd
			wd = gwWd
			a.RepoMapPrompt = agent.RepoMapSummary(gwWd)
			agent.WorkDirs().Init(gwWd)
			// BgReview 在前面（约 1850 行）就按启动目录创建了，这里同步到网关 workdir，
			// 否则复盘仍按家目录产出 project-<家目录名> 技能。SetWorkDir 自带 nil 保护。
			a.BgReview.SetWorkDir(gwWd)
		}
		gwStore := session.New(sessAbs)
		if key := session.EncodePathKey(wd); key != "" {
			gwStore = gwStore.Scoped(key)
		}
		gw := gateway.New(gateway.Options{
			Template:   a,
			Store:      gwStore,
			Config:     gwCfg,
			Version:    versionString(),
			Logf:       log.Printf,
			ConfigPath: gwCfgPath,
		})
		// 提问通路接到聊天里：模型问「用哪个分支」时，问题会发到当前在跑的那个会话，
		// 用户回个数字就继续（三处通路都走同一个入口）。
		builtins.SetAskUser(gw.AskUser)
		if a.Permission != nil {
			a.Permission.SetAskUser(gw.AskUser)
		}
		agent.SetPlanAskUser(gw.AskUser)
		// 外部输入注入（宿主函数 ai_input → A2A 自动模式等）：喂进 IM 网关的 AI 输入。
		registerAIInput(gw.SubmitAutoInput)
		// 忙闲探测 / 直接显示（is_busy / ui_say 宿主函数）的 IM 网关接收端。
		registerUIBusy(gw.IsBusy)
		registerUISay(gw.SayHome)
		gwAd := gateway.NewFeishu(gwCfg.Feishu, gwCfg.Feishu.Domain, func(in gateway.Inbound) { _ = gw.Handle(in) }, log.Printf)
		gw.Register(gwAd)
		// 后台作业/通知改走 IM（配了主渠道才接，否则保持原行为）
		if gwCfg.Feishu.HomeChannel != "" {
			registerUINotice(func(_, text string) { _ = gw.NotifyHome(text) })
		}
		// 风险提示：IM 是「隔着网络发指令」，而出厂权限模式是 auto（全放行）。
		// 放行全租户成员 + 全放行 = 整个企业里任何人都能让这台机器跑任意命令。
		if gwCfg.Access.AllowAll && a.Permission != nil && a.Permission.Mode() == agent.PermAuto {
			fmt.Printf("\n⚠️  高风险组合：access.allow_all=true 且权限模式 auto（全放行）。\n")
			fmt.Printf("    这意味着企业里任何人都能让这台服务器执行命令。建议二选一：\n")
			fmt.Printf("      · 只放行自己：在 %s 的 access.allowed_users 里填 open_id，并关掉 allow_all\n", gwCfgPath)
			fmt.Printf("      · 收紧权限：mizar 里 /permission default（写类与 bash 危险命令会先在聊天里问你）\n\n")
		}
		fmt.Printf("\n✅ IM 网关正在运行：%s\n", gwCfg.Summary())
		fmt.Printf("   工作目录: %s\n", wd)
		fmt.Printf("   会话历史: %s（飞书里 /id 看会话 id，回服务器 mizar -session <id> 可续接）\n", sessAbs)
		fmt.Printf("   机器人只回白名单用户；任务跑着时直接发消息=实时纠正，/stop 停止，/help 看指令\n")
		fmt.Printf("   Ctrl+C 停止\n\n")
		gwCtx, gwCancel := ctxpkg.WithCancel(ctxpkg.Background())
		go func() {
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
			<-sigCh
			fmt.Printf("\n⏹ 收到退出信号，正在关闭网关…\n")
			gwCancel()
			time.Sleep(300 * time.Millisecond) // 给在途投递一点收尾时间
			fmt.Printf("✓ 已退出\n")
			os.Exit(0)
		}()
		if err := gw.Serve(gwCtx); err != nil {
			fmt.Fprintf(os.Stderr, "\n❌ 网关异常退出: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Server 模式（持久运行 daemon）
	if *serve {
		cfg := server.NewConfig(*addr, *token)
		cfg.SetAll(*httpOn, *rpcOn, *wsOn)
		// Web UI 状态栏也显示构建标识（win10-native / win7-compat），便于现场分辨。
		cfg.Version = versionString()
		// Web UI 状态栏：MCP 连接统计（对齐 TUI 项目行）
		cfg.MCPStats = func() (int, int) {
			if runtimeMCPRegistry == nil {
				return 0, 0
			}
			return runtimeMCPRegistry.Stats()
		}
		// WebUI 资产管理回调（技能 / 插件）：技能库与插件管理器都在 main 包，
		// server 拿不到，注入进去让 /web/api/skills、/web/api/plugins 能用。
		// 此前 WebUI 里这两类能力零界面，只能敲斜杠命令看纯文本（2026-12-30 审计）。
		cfg.SkillsList = func() []server.SkillItem {
			all, dis := skm.AllWithDisabled()
			uses := stats.UsesSnapshot()
			out := make([]server.SkillItem, 0, len(all))
			for _, sk := range all {
				out = append(out, server.SkillItem{
					Name: sk.Name, Category: sk.Category, Description: sk.Description,
					Path: sk.Path, Disabled: dis[sk.Name], Uses: uses[sk.Name],
				})
			}
			return out
		}
		cfg.SkillsSetDisabled = func(name string, disabled bool) error {
			if _, ok := skm.Get(name); !ok {
				return fmt.Errorf("技能 %q 不存在", name)
			}
			stats.SetDisabled(name, disabled)
			skm.SetDisabledFromList(stats.DisabledNames())
			builtins.SetDisabledSkills(stats.DisabledNames())
			a.SetSkillsPrompt(renderSkillsPrompt(skm, cfgSkillMode(), skOpt))
			a.ReloadTools()
			return nil
		}
		cfg.PluginsList = func() []server.PluginItem {
			loaded := map[string]bool{}
			for _, f := range pm.LoadedPlugins() {
				loaded[f] = true
			}
			tools := map[string][]string{}
			for _, t := range pm.Tools() {
				tools[t.PluginFile] = append(tools[t.PluginFile], t.Name)
			}
			cmds := map[string][]string{}
			for _, c := range pm.Commands() {
				cmds[c.PluginFile] = append(cmds[c.PluginFile], "/"+c.Name)
			}
			files := pm.PluginFiles()
			sort.Strings(files)
			out := make([]server.PluginItem, 0, len(files))
			for _, f := range files {
				out = append(out, server.PluginItem{
					Name: f, Version: pm.PluginVersion(f),
					Loaded: loaded[f], Disabled: pm.PluginDisabled(f),
					Tools: tools[f], Commands: cmds[f],
				})
			}
			return out
		}
		cfg.PluginsSetDisabled = func(name string, disabled bool) error {
			if disabled {
				pm.SetPluginDisabled(name, true)
				a.Commands.SyncFromPlugins(pluginAgentCommands(pm))
				a.ReloadTools()
				return nil
			}
			if pm.PluginDisabled(name) {
				pm.SetPluginDisabled(name, false)
				reloadPlugins(pm, a)
			}
			return nil
		}
		cfg.PluginsReload = func() string { return reloadPlugins(pm, a) }
		// Web UI：启用 + 登录鉴权（密码优先取配置，空则随机生成并写回）
		webCfg := &config.WebConfig{}
		diskCfg, diskErr := config.Load(config.DefaultPath())
		if diskErr != nil {
			// 配置坏了就别写回：否则会把整份配置覆盖成只剩 web 段。
			log.Printf("Web 配置读取失败，本次不写回密码（请修好 %s）: %v", config.DefaultPath(), diskErr)
			diskCfg = nil
		}
		if diskCfg != nil && diskCfg.Web != nil {
			webCfg = diskCfg.Web
		}
		genPwd := false
		if webCfg.Password == "" {
			webCfg.Password = randPassword(12)
			genPwd = true
		}
		if webCfg.Username == "" {
			webCfg.Username = "admin"
		}
		if genPwd && diskCfg != nil {
			diskCfg.Web = webCfg
			if err := config.Save(config.DefaultPath(), diskCfg); err != nil {
				log.Printf("Web UI 密码写回配置失败: %v", err)
			} else {
				// 把生成的随机密码直接打到控制台：否则（尤其 Windows 双击/终端）
				// 用户只能去 ~/.mizar/config.json 里翻。
				log.Printf("Web UI 首次启动：已生成登录密码 %s（用户 %s），已写入 %s",
					webCfg.Password, webCfg.Username, config.DefaultPath())
			}
		}
		cfg.Web = server.WebAuth{Enabled: true, Username: webCfg.Username, Password: webCfg.Password, FrontendDir: webCfg.FrontendDir}
		// 跨会话并发上限：config.json 的 max_concurrent_runs（0=不限）。
		// 之前 server.Config 有这个字段却从没赋值，限流形同虚设。
		if diskCfg != nil {
			cfg.MaxConcurrentRuns = diskCfg.MaxConcurrentRuns
		}
		srv := server.New(cfg, a, st)
		// 外部输入注入（宿主函数 ai_input → A2A 自动模式等）：喂进 Server 模式的 AI 输入。
		registerAIInput(srv.SubmitAutoInput)
		// 忙闲探测 / 直接显示（is_busy / ui_say 宿主函数）的 Server 接收端。
		registerUIBusy(srv.IsBusy)
		registerUISay(srv.SayNotice)
		// /cd 切换工作目录后状态栏即时刷新（status 读 s.agent.WorkDir）
		srv.WireWorkDirHook()
		// Web 问答通道：把 ask_user_question / exit_plan_mode 的阻塞回调
		// 接到 WebUI 弹窗（之前 Server 模式这两个工具只能降级为「请自行决策」）。
		// 不设超时——用户可能很久才回来选，题目过期比多等更糟。
		builtins.SetAskUser(srv.AskUser)
		// 权限门禁确认（GAP-S2）：走同一 WebUI 弹窗通路（askBroker 多槽支持并发）
		a.Permission.SetAskUser(srv.AskUser)
		agent.SetPlanAskUser(srv.AskUser)
		// 应用持久化的 Web UI 设置（模型/参数/思考等级）
		srv.ApplyStoredSettings()
		// 插件 ws_emit 能力：注入 Server 广播
		host.WSEmit = func(event, dataJSON string) { srv.EmitToWS(event, dataJSON) }
		// 后台自学习等轻提示 → WebUI（走既有 notice 事件，前端渲染为系统提示行）。
		registerUINotice(func(convID, text string) {
			srv.EmitNotice(convID, text) // convID 为空时 EmitNotice 广播
		})
		// 子任务进度推送（GAP-S3 收尾）：delegate_task 派发的运行中子任务
		// 每步进度实时广播到 /ws（event=subagent_progress, data={id,line}）。
		// 不进回放日志（无 conversation_id，子代理管理器进程级共享、跨会话）；
		// 断线重连后由 get_subagent / /subagents 兜底补查终态。
		if a.SubAgents != nil {
			a.SubAgents.SetOnProgress(func(id, line string) {
				srv.EmitToWS("subagent_progress", fmt.Sprintf(`{"id":%q,"line":%q}`, id, line))
			})
		}
		// 强制重载使 ws_emit 对已加载插件生效。
		// 重载会 Close 旧引擎，必须同步命令注册表（reloadPlugins 同一套路径）：
		// 否则注册表里的 Run 闭包仍指向已关闭的引擎，/market 这类插件命令
		// 一调用就报 "engine closed"（Windows GUI 实测复现）。
		reloadPlugins(pm, a)
		log.Printf("Server 模式启动: %s (http=%v rpc=%v ws=%v)", *addr, *httpOn, *rpcOn, *wsOn)
		log.Printf("  OpenAI 兼容:   POST %s/v1/chat/completions", *addr)
		log.Printf("  JSON-RPC 2.0:   POST %s/rpc (agent.run/steer/abort)", *addr)
		log.Printf("  WebSocket:      %s/ws (实时事件 + 快速纠正)", *addr)
		log.Printf("  admin:          GET %s/admin/status  POST %s/admin/switch", *addr, *addr)
		log.Printf("  Web UI:         http://%s/web/  (登录用户: %s)", hostPort(*addr), webCfg.Username)
		// 登录密码一律在启动时打印（所有平台/分支一致）：否则用户只能去
		// ~/.mizar/config.json 里翻 web.password，现场排查很痛苦。
		if genPwd {
			log.Printf("  Web UI 登录密码: %s（首次启动随机生成，已写入 %s）", webCfg.Password, config.DefaultPath())
		} else {
			log.Printf("  Web UI 登录密码: %s（来自 %s 的 web.password）", webCfg.Password, config.DefaultPath())
		}
		// 先探测端口可用性，避免"正在运行"横幅后跟启动失败的尴尬
		probe, err := net.Listen("tcp", *addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "\n❌ Server 启动失败: %v\n", err)
			fmt.Fprintf(os.Stderr, "   端口被占用? 用 -addr 指定其他端口，例如: -addr :3005\n")
			fmt.Fprintf(os.Stderr, "   查看占用: ss -tlnp | grep %s\n", strings.TrimPrefix(*addr, ":"))
			os.Exit(1)
		}
		probe.Close()
		// 正常运行中横幅（Start 内部阻塞，必须打印在调用前）
		fmt.Printf("\n✅ Mizar Server 正在运行: %s\n", *addr)
		fmt.Printf("   OpenAI 兼容: POST %s/v1/chat/completions\n", *addr)
		fmt.Printf("   JSON-RPC:    POST %s/rpc   WebSocket: %s/ws\n", *addr, *addr)
		fmt.Printf("   Web UI:      http://%s/web/  (用户 %s)\n", hostPort(*addr), webCfg.Username)
		if genPwd {
			// 首次启动随机生成的登录密码直接打印出来（Windows 也看得到），
			// 无需再去 ~/.mizar/config.json 里找。
			fmt.Printf("   登录密码:    %s  （首次启动随机生成，已写入 %s）\n", webCfg.Password, config.DefaultPath())
		} else {
			// 已配置的密码同样打印：所有平台/分支统一展示，省得去翻配置文件。
			fmt.Printf("   登录密码:    %s  （来自 %s 的 web.password）\n", webCfg.Password, config.DefaultPath())
		}
		fmt.Printf("   Ctrl+C 停止服务\n\n")
		// 自动打开浏览器直达 Web UI（降低门槛：双击 exe 即用，无需手输账号密码）。
		// 用一次性 ticket 免登：URL 里不含明文密码，ticket 30 秒有效且用后即焚。
		// 延迟 400ms 等 srv.Start() 真正开始监听，避免浏览器抢跑连不上。
		if ticket := srv.NewLoginTicket(); ticket != "" {
			openURL := "http://" + hostPort(*addr) + "/web/login-ticket?ticket=" + ticket
			if guiMode {
				// -mode gui：用原生窗口（Windows: Edge WebView2）承载 Web UI，不碰系统浏览器。
				// 窗口关闭 = 用户要退出 → 优雅关服务（Start 随即返回 ErrServerClosed，main 结束）。
				if guiHelp := guiUnsupportedNudge(); guiHelp != "" {
					log.Printf("%s", guiHelp)
				}
				fmt.Printf("   正在打开应用窗口（-mode gui），关闭窗口即退出…\n\n")
				go func() {
					waitPortReady(hostPort(*addr), 5*time.Second)
					if err := runGUIWindow(openURL); err != nil {
						// 打不开窗口不算失败：退回原来的默认浏览器路径，地址也已打印。
						log.Printf("原生窗口不可用（%v），回退默认浏览器", err)
						if err := builtins.OpenInBrowser(openURL); err != nil {
							log.Printf("自动打开浏览器失败（请手动访问上面地址）: %v", err)
						}
						return
					}
					ctxG, cancelG := ctxpkg.WithTimeout(ctxpkg.Background(), 5*time.Second)
					defer cancelG()
					if err := srv.Shutdown(ctxG); err != nil {
						log.Printf("关闭服务异常: %v", err)
					}
				}()
			} else {
				fmt.Printf("   正在打开浏览器: %s\n\n", openURL)
				go func() {
					time.Sleep(400 * time.Millisecond)
					if err := builtins.OpenInBrowser(openURL); err != nil {
						// 打不开不算失败：地址已打印，用户可手动复制；ticket 过期会自动回登录页。
						log.Printf("自动打开浏览器失败（请手动访问上面地址）: %v", err)
					}
				}()
			}
		}
		// 优雅退出（2026-11-15 审计修复）：Server.Shutdown 此前全仓零调用，
		// 也没有任何信号处理 → Ctrl+C 直接杀进程，会话/DB/插件服务器来不及收尾。
		go func() {
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
			<-sigCh
			fmt.Printf("\n⏹ 收到退出信号，正在关闭服务…\n")
			ctx, cancel := ctxpkg.WithTimeout(ctxpkg.Background(), 5*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "关闭异常: %v\n", err)
			}
			// 关掉会话搜索索引等资源（若已打开）
			if ssIdx != nil {
				_ = ssIdx.Close()
			}
			fmt.Printf("✓ 已退出\n")
			os.Exit(0)
		}()
		if err := srv.Start(); err != nil {
			// 主动 Shutdown（上面信号处理）会让 ListenAndServe 返回
			// http.ErrServerClosed —— 这是正常退出，不是异常。
			// 之前的实现把它当成错误打印「❌ Server 运行异常退出」并以 1 退出，
			// 在 systemd/supervisor 下会被误判为崩溃并触发无意义重启。
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			fmt.Fprintf(os.Stderr, "\n❌ Server 运行异常退出: %v\n", err)
			os.Exit(1)
		}
		// Start 正常情况不会走到这里（ListenAndServe 阻塞）；走到说明服务已退出
		return
	}

	// TUI 模式关闭 verbose 日志输出到 stderr
	if *tui {
		a.VerboseLog = nil
	}
	// 内置 /sessions 命令：列出当前路径下的所有会话（含标题）
	a.Commands.Register(agent.Command{
		Name:        "sessions",
		Description: "列出当前路径下的所有会话 ID（短 ID 前 8 位，含自动/用户标题）",
		Run: func(args string) (string, error) {
			ids := st.List()
			if len(ids) == 0 {
				return "（无会话）", nil
			}
			titles := titleCache.ListAll()
			var sb strings.Builder
			for _, id := range ids {
				suffix := ""
				if id == *sessionID {
					suffix = " ← 当前"
				}
				short := id
				if len(id) > 8 {
					short = id[:8]
				}
				title := titles[id]
				if title == "" {
					title = "(无标题)"
				}
				fmt.Fprintf(&sb, "  %-12s  %-40s%s\n", short, title, suffix)
			}
			fmt.Fprintf(&sb, "\n当前会话: %s\n", *sessionID)
			fmt.Fprintf(&sb, "续接会话: /session <id> 或 mizar -session <id>（mizar -c 续接最后一次退出的会话）\n")
			return sb.String(), nil
		},
	})
	// 内置 /session 命令：切换当前会话
	a.Commands.Register(agent.Command{
		Name:        "session",
		Description: "切换会话（/session 当前 ｜ /session <id> 续接 ｜ /session new 新建）",
		Run: func(args string) (string, error) {
			aargs := strings.TrimSpace(args)
			if aargs == "" || aargs == "current" || aargs == "当前" {
				short := *sessionID
				if len(short) > 8 {
					short = short[:8]
				}
				return fmt.Sprintf("当前会话: %s", short), nil
			}
			if aargs == "new" || aargs == "新建" {
				*sessionID = uuid.New().String()
				a.Initial = nil
				short := *sessionID
				if len(short) > 8 {
					short = short[:8]
				}
				log.Printf("切换到新会话: %s", short)
				return fmt.Sprintf("✓ 新会话: %s", short), nil
			}
			// 尝试加载指定会话（支持完整 ID 或前缀匹配）
			msgs, err := st.Load(aargs)
			if err != nil {
				// 尝试短 ID 前缀匹配
				found := false
				for _, id := range st.List() {
					if strings.HasPrefix(id, aargs) {
						msgs, err = st.Load(id)
						if err == nil {
							*sessionID = id
							found = true
							break
						}
					}
				}
				if !found {
					return "", fmt.Errorf("会话 %q 不存在: %v", aargs, err)
				}
			}
			if err == nil && len(msgs) > 0 {
				// 恢复子任务句柄（GAP-S4）+ 剔除标记消息（与启动恢复同款）
				if raw, rerr := st.LoadRaw(*sessionID); rerr == nil {
					a.SubAgents.RestoreFromMessages(raw)
				}
				msgs = agent.StripSubagentStateMessages(msgs)
				if len(msgs) > *history {
					msgs = msgs[len(msgs)-*history:]
				}
				a.Initial = msgs
				builtins.SetTodosFromHistory(msgs)
				log.Printf("切换到会话 %s: %d 条历史", *sessionID, len(msgs))
			}
			short := *sessionID
			if len(short) > 8 {
				short = short[:8]
			}
			return fmt.Sprintf("✓ 切换到会话: %s", short), nil
		},
	})

	// 内置 /fork 命令：从当前历史派生新会话分支（P-2，核心逻辑在 forkcmd.go）
	a.Commands.Register(agent.Command{
		Name:        "fork",
		Description: "从当前会话历史分叉出新会话（/fork 全量 ｜ /fork <n> 只保留前 n 条消息），源会话保持不变",
		Run: func(args string) (string, error) {
			return forkSession(a, st, titleCache, sessionID, args)
		},
	})

	// 内部命令参数 Tab 补全（全部命令挂载一次：有列举值的给候选，纯自由文本的
	// 回退显示用法描述）。放在所有 Register 之后，避免每处注册都写一行补全器。
	attachCommandCompleters(a.Commands, newCommandCompleters(cmdCompleteDeps{
		configFields: cfgFields,
		templates:    func() []string { return promptReg.List() },
		plugins: func() []string {
			if pm == nil {
				return nil
			}
			return pm.PluginFiles()
		},
		sessions: func() []string { return st.List() },
		skills: func() []string {
			var out []string
			for _, sk := range skm.All() {
				out = append(out, sk.Name)
			}
			return out
		},
		mcpServers: func() []string {
			var out []string
			for _, c := range mcpConfs {
				out = append(out, c.Name)
			}
			return out
		},
		tasks: func() []string {
			tbs, err := systask.LoadDir(*taskbookDir)
			if err != nil {
				return nil
			}
			var out []string
			for _, tb := range tbs {
				out = append(out, tb.Name)
			}
			return out
		},
		models: func() []string { return modelCache.Snapshot() },
		shells: func() []string {
			var out []string
			for _, sh := range shell.Candidates() {
				out = append(out, sh.Name)
			}
			return out
		},
	}))

	// 交互模式
	// 未配置供应商时给出引导（banner 末尾追加提示）
	if cfg, err := config.Load(config.DefaultPath()); err != nil || cfg.BaseURL == "" {
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["base-url"] {
			startupHint = fmt.Sprintf(
				"  ⚠ 尚未配置 LLM 供应商（baseURL + API Key），当前使用默认地址 %s\n"+
					"  在对话中配置（修改后自动保存到 %s）：\n"+
					"    /provider <baseURL> <apiKey>   一次设置 base URL 与 API Key\n"+
					"    /model <name>                   选择模型\n"+
					"  或命令行启动: mizar -base-url <baseURL> -api-key <key> -model <model>\n"+
					"  查看当前配置: /provider  ｜ 全部命令: /help",
				*baseURL, config.DefaultPath())
		}
	}
	// 启动时异步检查新版本（GitHub + Gitee），有更新就推一条轻提示（不阻塞启动）。
	startupUpdateCheck(client.UserAgent())
	if *tui {
		diag.Logf("tui", "runTUI 会话=%s logs=%s", *sessionID, diag.Path())
		// 传指针：/session 切换、/fork 分叉在 TUI 内执行后，落盘目标立即跟随
		// （此前传值拷贝，TUI 内切换会话后仍写旧文件——既有错位缺陷）
		runTUI(a, st, sessionID, titleCache, mcpReg.Stats)
		diag.Logf("tui", "runTUI 返回，进程结束")
	} else {
		// 与 runTUI 同理：传指针，交互模式内 /session //fork 切换后落盘跟随
		interactive(a, st, sessionID)
	}

	// 退出时记录当前会话 ID，供下次 `mizar -c` 直接续接最后一次（已退出的）会话。
	// 仅记录已落盘（有消息）的会话，避免记录空会话后 -c 续接不到内容。
	if *sessionID != "" && st != nil && st.Exists(*sessionID) {
		if err := st.SetLast(*sessionID); err != nil {
			log.Printf("记录最后会话失败: %v", err)
		}
	}
}

// mcpNames 返回 MCP server 名列表（日志用）。
// selfConfigGuide 生成系统提示里的「自身配置」指路段。
//
// 为什么需要：agent 运行时看不到源码，被问「怎么配 mizar / 网关要哪些字段」时
// 只能猜字段名——而写错的字段会被静默忽略（JSON 解析宽容），改完不生效还查不出原因。
// 这里只放「去哪看」的指针（约 8 行），字段表本体在内置技能 mizar-config 里，
// 按任务相关性注入，不常驻上下文。
func selfConfigGuide() string {
	return "\n## Mizar 自身配置（改自己的配置前先看这里）\n\n" +
		"配置都在 ~/.mizar/：config.json（LLM/运行设置）、gateway.json（飞书 IM 网关）、\n" +
		"mcp.json（MCP server）、AGENTS.md（全局提示）、skills/、extensions/、taskbooks/。\n" +
		"**字段名照抄，别自创**——写错的键会被静默忽略。改完要重启（/config 改的立即生效）。\n\n" +
		"字段表、命令行开关、斜杠命令、环境变量与常见配方：用 read 读技能\n" +
		"`~/.mizar/skills/mizar-config/SKILL.md`（或 skill 工具按名加载 mizar-config）。\n" +
		"不确定现值时直接 cat 那个 json，别凭记忆。\n"
}

// mcpPromptGuide 生成系统提示里的「MCP 能力」段。// mcpPromptGuide 生成系统提示里的「MCP 能力」段。
//
// 为什么需要它：MCP server 的工具不会出现在 agent 的工具列表里，只能经 mcp_call
// 元工具转发。若不在系统提示里点名，模型往往看不见这些能力——或者看见旁边还有
// 一个本地记忆插件（mem_search 连 SQLite 空库）就先用了它，查空后误判「没有记忆」，
// 转而去问用户。2026-12-11 用干净 HOME 实测复现过该失败路径。
// 无 MCP server 时返回空串，不污染提示。
func mcpPromptGuide(confs []engine.MCPServerConf) string {
	if len(confs) == 0 {
		return ""
	}
	names := mcpNames(confs)
	var sb strings.Builder
	sb.WriteString("\n## 已接入的 MCP 能力（经 mcp_call 调用）\n")
	sb.WriteString("本机配置了 MCP server：" + names + "。这些 server 的工具**不在**上面的工具列表里，\n")
	sb.WriteString("必须用元工具转发：`mcp_call {\"server\":\"<名>\",\"tool\":\"<工具>\",\"args\":{...}}`；\n")
	sb.WriteString("不确定工具名先调 `mcp_tools {\"server\":\"<名>\"}`（省略 server 列出全部）。\n")
	// 记忆类 MCP（HMEM 等）额外强调后端优先级：本地插件查空 ≠ 没记忆。
	if hasMemoryMCP(confs) {
		sb.WriteString("\n### 记忆后端优先级（重要）\n")
		sb.WriteString("- 需要检索/写入长期记忆时，**优先走 MCP 的记忆工具**（如 `memory_search` / `memory_write`），\n")
		sb.WriteString("  不要先入为主地只用本地记忆插件 `mem_search` / `mem_write`。\n")
		sb.WriteString("- 若本地记忆工具返回「暂无记忆」或明显与事实不符，**不要据此断定没有记忆**：\n")
		sb.WriteString("  那是另一个后端（可能是空库），改用 MCP 的记忆工具再查一次。\n")
		sb.WriteString("- 不要为了查记忆去改插件文件、禁用插件或改配置——先换调用方式。\n")
	}
	return sb.String()
}

// hasMemoryMCP 判断配置里是否有记忆类 MCP server（名字含 memory / hmem）。
func hasMemoryMCP(confs []engine.MCPServerConf) bool {
	for _, c := range confs {
		n := strings.ToLower(c.Name)
		if strings.Contains(n, "mem") || strings.Contains(n, "hmem") {
			return true
		}
	}
	return false
}

func mcpNames(servers []engine.MCPServerConf) string {
	names := make([]string, 0, len(servers))
	for _, s := range servers {
		names = append(names, s.Name)
	}
	return strings.Join(names, ", ")
}

// persistMCPServers 把列表写回 ~/.mizar/mcp.json，并让运行时立即生效：
// 顺带把 config.json 里旧位置的 mcp_servers 迁移过来并清空，避免两份配置打架。
func persistMCPServers(servers []engine.MCPServerConf) (string, error) {
	path, err := config.SaveMCPServers(servers)
	if err != nil {
		return "", fmt.Errorf("保存 %s 失败: %w", path, err)
	}
	migrated := config.ClearLegacyMCPServers()
	if runtimeMCPRegistry != nil {
		runtimeMCPRegistry.Reload(servers)
	}
	if migrated {
		return path + "（已迁移 config.json 里旧的 mcp_servers 并清空）", nil
	}
	return path, nil
}

// renderSkillsPrompt 按当前注入模式（index/full）重新渲染技能提示段。
//
// index 模式必须与启动路径（main 里 RenderRelevant("", skOpt)）渲染同一段：
// 旧实现这里回的是 RenderIndex() —— 全部技能索引、不过 CurrentProject 过滤，
// 14005 字符 vs 762 字符（18.4 倍），且把 15 个「其它项目」的 project-* 技能
// 也塞进来（正是 2026-11-16 修过的「模型误认工作目录」bug）。
// 任一次技能沉淀 / 禁用启用 / 切模式都会走到这里，于是整段提示一秒变大。
func renderSkillsPrompt(skm *skills.Manager, mode string, opt skills.RelevanceOptions) string {
	if mode == "full" {
		return skm.RenderAll()
	}
	return skm.RenderRelevant("", opt)
}

// cfgSkillMode 返回技能注入模式（默认 index，缓存友好；仅显式 full 才全量正文）。
// config 读取失败也回退 index——全量正文会把所有技能塞进 system，且随技能增删抖动前缀。
func cfgSkillMode() string {
	if cfg, err := config.Load(config.DefaultPath()); err == nil && !cfg.SkillInjectIsIndex() {
		return "full"
	}
	return "index"
}

// truncateStr 按字符数截断（多字节安全）。
func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// shortSID 返回会话 id 前 8 位（展示用）。
// compactionDelta 算出手动 /compact 的结果相对原消息列表「摘要掉了前面多少条」
// 与摘要文本。dropped 的口径与自动压缩一致：只数非摘要消息（会话文件里不存摘要行，
// 这样 first_kept_index 才和文件里的消息下标对得上）。
func compactionDelta(old, out []agent.Message) (dropped int, summary string) {
	sumIdx := -1
	for i, m := range out {
		if m.Kind == agent.KindSummary {
			summary, sumIdx = m.Content, i
			break
		}
	}
	if sumIdx < 0 {
		return 0, ""
	}
	kept := len(out) - sumIdx - 1
	cut := len(old) - kept
	if cut < 0 {
		cut = 0
	}
	if cut > len(old) {
		cut = len(old)
	}
	for _, m := range old[:cut] {
		if m.Kind != agent.KindSummary {
			dropped++
		}
	}
	return dropped, summary
}

func shortSID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// findMizarDir 从 workDir 向上递归查找包含 .mizar/prompts/ 的项目目录。
// 空字符串表示未找到。
func findMizarDir(dir string) string {
	for {
		candidate := filepath.Join(dir, ".mizar", "prompts")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// tick 打印自检项的对勾/叉号。
func tick(ok bool, err error) string {
	if ok {
		return "✅ 正常"
	}
	if err != nil {
		return "❌ " + err.Error()
	}
	return "❌ 失败"
}

// botLine 打印机器人身份行。
func botLine(pf *gateway.PreflightResult) string {
	if pf.BotName == "" && pf.BotOpenID == "" {
		return "（读不到，但不影响收发）"
	}
	if pf.BotName == "" {
		return pf.BotOpenID
	}
	return pf.BotName + "（open_id " + pf.BotOpenID + "）"
}
