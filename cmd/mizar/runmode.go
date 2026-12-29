package main

import "strings"

// effectiveRunMode 决定本次启动的实际运行模式。
// 优先级：-serve/-gateway 显式 flag > -mode > config.run_mode > 平台默认（Windows=serve，其余=interactive）。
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
		return "serve"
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
