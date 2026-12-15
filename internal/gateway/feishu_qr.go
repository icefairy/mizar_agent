package gateway

// 终端二维码渲染：扫码建应用时把 URL 直接画在终端上，
// 用户用飞书「扫一扫」就能打开授权页，不用手机敲一长串网址。
//
// 依赖 github.com/skip2/go-qrcode（纯 Go、无传递依赖），编译进二进制，
// 不违反「零运行时依赖」——它是编译期依赖，不是 node_modules。

import (
	"fmt"
	"io"
	"os"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// PrintQR 把 URL 渲染成终端二维码写到 w。
// 终端不支持 Unicode 时（用户设了 MIZAR_NO_UNICODE_QR）退化为打印 URL。
func PrintQR(w io.Writer, rawURL string) error {
	if strings.EqualFold(strings.TrimSpace(envNoUnicodeQR()), "1") {
		fmt.Fprintln(w, "（已关闭二维码渲染，请手动打开下面的地址）")
		fmt.Fprintln(w, rawURL)
		return nil
	}
	q, err := qrcode.New(rawURL, qrcode.Medium)
	if err != nil {
		return err
	}
	q.DisableBorder = false
	fmt.Fprintln(w, q.ToSmallString(false))
	return nil
}

func envNoUnicodeQR() string { return os.Getenv("MIZAR_NO_UNICODE_QR") }
