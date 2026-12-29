package main

import "strings"

// effectiveRunMode 决定本次启动的实际运行模式。
// 优先级：-serve/-gateway 显式 flag > -mode > config.run_mode > 平台默认（Windows=gui，其余=interactive）。
// 返回 "serve" | "gateway" | "gui" | "interactive"。抽成纯函数便于矩阵测试。
func effectiveRunMode(modeFlag, cfgRunMode, goos string, serveFlag, gatewayFlag bool) string {
	if serveFlag {
		return "serve"
	}
	if gatewayFlag {
		return "gateway"
	}
	if m := normalizeRunMode(modeFlag); m != "" {
		return m
	}
	if m := normalizeRunMode(cfgRunMode); m != "" {
		return m
	}
	if goos == "windows" {
		// gui：起 Web UI 后直接用原生窗口打开（WebView2），双击 exe 就是个应用窗口；
		// WebView2 不可用 / 非 Windows 时 gui 分支会回退到默认浏览器，不会卡住。
		return "gui"
	}
	return "interactive"
}

// normalizeRunMode 规范化运行模式字符串（接受若干别名），未知/空值返回空串。
func normalizeRunMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "serve", "server", "web", "webui":
		return "serve"
	case "gateway", "gw":
		return "gateway"
	case "gui", "desktop", "window", "app":
		// 原生窗口外壳（Windows: Edge WebView2 承载 Web UI，不依赖系统浏览器）
		return "gui"
	case "cli", "interactive", "tui", "terminal":
		return "interactive"
	}
	return ""
}
