//go:build !windows

package main

import "errors"

// runGUIWindow 目前只有 Windows 有 WebView2 外壳。
// 其它平台返回错误，调用方会回退到默认浏览器（-mode serve 的行为）。
func runGUIWindow(url string) error {
	return errors.New("gui 模式目前仅支持 Windows（其它平台请用 -mode serve 由浏览器打开 Web UI）")
}

// guiUnsupportedNudge 非 Windows 平台上一句提示（免得用户以为 -mode gui 生效了）。
func guiUnsupportedNudge() string {
	return "提示: -mode gui 的原生窗口外壳目前仅支持 Windows，本平台回退为浏览器打开 Web UI"
}
