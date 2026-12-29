//go:build windows

// mizar -mode gui 的原生窗口外壳：用 Edge WebView2 承载本地 Web UI，
// 让 Windows 用户不必再依赖系统默认浏览器（双击 exe 就是一个应用窗口）。
//
// 为什么选 go-webview2：纯 Go（无 cgo，保住 CGO_ENABLED=0 的静态构建链），
// 内嵌 WebView2Loader.dll（x64 约 134KB），API 只有 New/Navigate/Run 三行。
// Windows 10/11 自带 WebView2 Runtime（与 Edge 同源）；Win7 或精简系统没装时
// NewWithOptions 返回 nil → 调用方回退到默认浏览器打开，不阻塞使用。
package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"

	"mizar/internal/config"
)

// guiWindowTitle 应用窗口标题。
const guiWindowTitle = "开阳 Mizar"

// guiIconResID 窗口/任务栏图标在 exe 资源里的 ID（= RT_GROUP_ICON）。
// 由 rsrc 决定：cmd/mizar/rsrc_windows_amd64.syso 里 manifest 先分配 id=1、
// 图标组随后拿 id=2 —— 改 manifest 或图标顺序时要同步这里。
// 传 0 的话 go-webview2 会退回 LoadImage(32512)=IDI_APPLICATION 那个白纸图标。
const guiIconResID = 2

// guiUnsupportedNudge Windows 原生外壳可用，无需提示。
func guiUnsupportedNudge() string { return "" }

// runGUIWindow 在 WebView2 窗口里打开 url，阻塞到窗口被关闭。
//   - 返回 nil：窗口正常关闭（用户主动退出，调用方接着优雅关服务）；
//   - 返回 error：WebView2 不可用或创建失败，调用方回退到默认浏览器。
func runGUIWindow(url string) error {
	// 窗口必须在创建它的同一个 OS 线程上跑消息循环。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  guiDataPath(),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  guiWindowTitle,
			Width:  1280,
			Height: 860,
			IconId: guiIconResID,
			Center: true,
		},
	})
	if w == nil {
		return errors.New("WebView2 运行时不可用（未安装 Microsoft Edge WebView2 Runtime）")
	}
	// 窗口确实开起来了才藏控制台：否则回退浏览器时用户还需要看到日志里的地址。
	hideConsoleWindow()
	defer w.Destroy()
	w.Navigate(url)
	w.Run()
	return nil
}

// hideConsoleWindow 隐藏随 console 子系统 exe 一起弹出的黑框（双击 exe 时才干净）。
// 日志仍然写标准输出，只是看不见；排查时用 -mode serve 或重定向输出。
func hideConsoleWindow() {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	u32 := windows.NewLazySystemDLL("user32.dll")
	getConsoleWindow := k32.NewProc("GetConsoleWindow")
	showWindow := u32.NewProc("ShowWindow")
	if hwnd, _, _ := getConsoleWindow.Call(); hwnd != 0 {
		_, _, _ = showWindow.Call(hwnd, 0 /* SW_HIDE */)
	}
}

// guiDataPath WebView2 的用户数据目录（缓存/cookie），与 mizar 配置同处 ~/.mizar。
// 显式指定是为了避免默认落到 exe 同级目录（装在 Program Files 时不可写）。
func guiDataPath() string {
	dir := filepath.Join(filepath.Dir(config.DefaultPath()), "webview2")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return dir
}
