// Package tccboot 把 TinyCC(tcc) 工具链「随二进制内嵌、默认自动释放到本地缓存」。
//
// 设计要点（对标 internal/zigboot，但更简单——tcc 只有几百 KB）：
//   - 编译期：tccdist/ 下放各平台归档（linux-amd64.tar.gz / windows-amd64.zip），
//     由 go:embed 打进二进制，总计约 480KB。
//   - 运行期：bash 工具每次执行前调 Env()，若尚未释放则自动解压到
//     ~/.cache/mizar/tcc/<平台>/，并把可执行文件目录前置进 PATH，
//     于是子进程里直接敲 `tcc foo.c -o foo` 就能用，无需系统安装、无需联网。
//   - 归档来源：Linux 取 Debian/Ubuntu 的 tcc 0.9.27+git20200814 .deb（含 glibc
//     va_list 补丁，0.9.27 原始发行版在 glibc 下编不过 stdarg.h）；
//     Windows 取 savannah 官方 tcc-0.9.27-win64-bin.zip。
//   - 布局差异：Linux 的 tcc 需要 -B 指定 lib/include 目录，所以归档里放的是
//     bin/tcc（sh 包装脚本，自动加 -B../lib/tcc）+ bin/tcc.real；
//     Windows 版 tcc.exe 自己按 exe 所在目录找 include/lib，无需包装。
package tccboot

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

//go:embed all:tccdist
var FS embed.FS

// CacheDir 返回本地解压缓存根目录（默认 ~/.cache/mizar/tcc）。
// 环境变量 MIZAR_TCC_CACHE 可覆盖（便于测试隔离）。
func CacheDir() string {
	if v := os.Getenv("MIZAR_TCC_CACHE"); v != "" {
		return v
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return filepath.Join(".cache", "mizar", "tcc")
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "mizar", "tcc")
}

// target 返回 (平台标识, 归档扩展名, 是否支持)。
//
// 平台标识与归档名一一对应（tccdist/<平台标识><扩展名>）：
//
//	linux-amd64    Ubuntu tcc .deb 解包（含 glibc va_list 补丁）
//	linux-arm64    idem, aarch64
//	linux-arm      idem, armhf（32 位 ARM EABI5 hardfloat）
//	windows-amd64  savannah 官方 tcc-0.9.27-win64-bin.zip（tcc.exe 自定位 include/lib）
//
// Windows ARM64 官方没出 tcc 二进制，故不支持（可走 x64 模拟运行 windows-amd64 版）。
func target() (string, string, error) {
	switch runtime.GOOS {
	case "linux":
		switch runtime.GOARCH {
		case "amd64", "arm64", "arm":
			return "linux-" + runtime.GOARCH, ".tar.gz", nil
		}
		return "", "", fmt.Errorf("tcc 内嵌暂不支持平台 %s/%s", runtime.GOOS, runtime.GOARCH)
	case "windows":
		if runtime.GOARCH == "amd64" {
			return "windows-amd64", ".zip", nil
		}
		return "", "", fmt.Errorf("tcc 内嵌暂不支持平台 %s/%s（官方未出该平台 tcc）", runtime.GOOS, runtime.GOARCH)
	}
	return "", "", fmt.Errorf("tcc 内嵌暂不支持平台 %s/%s", runtime.GOOS, runtime.GOARCH)
}

// embeddedArchive 在 embed 里找当前平台归档；返回 (归档路径, 大小, 是否找到)。
//
// 先按精确文件名 tccdist/<平台标识><扩展名> 命中（唯一权威）；
// 找不到再退回「名字含平台标识 + 扩展名匹配」的模糊匹配——注意
// linux-arm 是 linux-arm64 的前缀，所以必须精确优先，否则 32 位 ARM 会拿错包。
func embeddedArchive() (string, int64, bool) {
	plat, ext, err := target()
	if err != nil {
		return "", 0, false
	}
	if info, serr := fs.Stat(FS, "tccdist/"+plat+ext); serr == nil && !info.IsDir() {
		return "tccdist/" + plat + ext, info.Size(), true
	}
	entries, ferr := fs.ReadDir(FS, "tccdist")
	if ferr != nil {
		return "", 0, false
	}
	// 退路：模糊匹配时取「平台标识最长」的那个，避免 linux-arm 抢 linux-arm64 的包。
	best := ""
	var bestSize int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !strings.HasSuffix(n, ext) || !strings.Contains(n, plat) {
			continue
		}
		if len(n) > len(best) {
			var size int64
			if info, ierr := e.Info(); ierr == nil {
				size = info.Size()
			}
			best, bestSize = "tccdist/"+n, size
		}
	}
	if best == "" {
		return "", 0, false
	}
	return best, bestSize, true
}

// Binary 返回释放后 tcc 可执行文件路径。
// Unix: <cache>/<plat>/bin/tcc（包装脚本）；Windows: <cache>/<plat>/tcc.exe。
func Binary() string {
	plat, _, err := target()
	if err != nil {
		plat = runtime.GOOS + "-" + runtime.GOARCH
	}
	dir := filepath.Join(CacheDir(), plat)
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "tcc.exe")
	}
	return filepath.Join(dir, "bin", "tcc")
}

// Available 报告 tcc 是否已释放到本地缓存（只做一次 stat，可频繁调用）。
func Available() bool {
	st, err := os.Stat(Binary())
	return err == nil && !st.IsDir()
}

// Env 保证 tcc 已释放，并把其目录前置到 PATH，返回新切片。
//
// 用途：让 Agent 的 bash 工具/插件 shell_exec 的子进程直接 `tcc x.c -o x`。
// 未释放则就地自动释放（失败静默降级：返回原 env，不影响 bash 正常执行）。
// 传入 env 不会被就地修改。
func Env(env []string) []string {
	if !Available() {
		if _, err := Release(false); err != nil {
			return env
		}
	}
	dir := filepath.Dir(Binary())
	out := make([]string, 0, len(env)+1)
	pathSet := false
	for _, kv := range env {
		name, val, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(name, "PATH") {
			if val == "" {
				out = append(out, name+"="+dir)
			} else {
				out = append(out, name+"="+dir+string(os.PathListSeparator)+val)
			}
			pathSet = true
			continue
		}
		out = append(out, kv)
	}
	if !pathSet {
		out = append(out, "PATH="+dir)
	}
	return out
}

// asyncOnce 防止多个 bash 调用并发触发重复解压。
var releaseMu sync.Mutex

// Release 把内嵌归档解压到缓存目录，返回 tcc 可执行文件路径。
// 已释放则直接复用（幂等）；force=true 先删旧目录再解压。
func Release(force bool) (string, error) {
	releaseMu.Lock()
	defer releaseMu.Unlock()

	plat, _, err := target()
	if err != nil {
		return "", err
	}
	dst := filepath.Join(CacheDir(), plat)
	bin := Binary()

	if !force && Available() {
		return bin, nil
	}
	if force {
		_ = os.RemoveAll(dst)
	}
	archive, _, ok := embeddedArchive()
	if !ok {
		return "", fmt.Errorf("此二进制未内嵌 %s 的 tcc 归档", plat)
	}
	// 原子解压：解到同级临时目录再 rename，避免中断留下半个文件被幂等短路误判。
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建缓存目录失败: %w", err)
	}
	tmp := dst + ".tmp"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	if err := extractEmbedded(archive, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	_ = os.RemoveAll(dst)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("安装 tcc 工具链失败: %w", err)
	}
	if runtime.GOOS != "windows" {
		// 包装脚本与真实二进制都要可执行。
		_ = os.Chmod(filepath.Join(dst, "bin", "tcc"), 0o755)
		_ = os.Chmod(filepath.Join(dst, "bin", "tcc.real"), 0o755)
	}
	if !Available() {
		return "", fmt.Errorf("解压完成但未找到 tcc 可执行文件: %s", bin)
	}
	return Binary(), nil
}

// Clean 删除本地解压缓存。
func Clean() error {
	return os.RemoveAll(CacheDir())
}

// extractEmbedded 按扩展名解压归档（.zip / .tar.gz）到 dst，剥掉顶层目录。
func extractEmbedded(archive, dst string) error {
	if strings.HasSuffix(archive, ".zip") {
		return extractZip(archive, dst)
	}
	return extractTarGz(archive, dst)
}

func extractTarGz(archive, dst string) error {
	f, err := FS.Open(archive)
	if err != nil {
		return fmt.Errorf("打开内嵌归档失败: %w", err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip 解压初始化失败: %w", err)
	}
	tr := tar.NewReader(zr)
	for {
		hdr, herr := tr.Next()
		if herr == io.EOF {
			return nil
		}
		if herr != nil {
			return fmt.Errorf("读取 tar 失败: %w", herr)
		}
		rel := stripTopDir(hdr.Name)
		if rel == "" {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, oerr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if oerr != nil {
				return oerr
			}
			if _, cerr := io.Copy(out, tr); cerr != nil {
				out.Close()
				return cerr
			}
			if cerr := out.Close(); cerr != nil {
				return cerr
			}
		}
	}
}

func extractZip(archive, dst string) error {
	data, err := FS.ReadFile(archive)
	if err != nil {
		return fmt.Errorf("读取内嵌归档失败: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("zip 解析失败: %w", err)
	}
	for _, zf := range zr.File {
		rel := stripTopDir(zf.Name)
		if rel == "" {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, oerr := zf.Open()
		if oerr != nil {
			return oerr
		}
		out, cerr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, zf.Mode()&0o777)
		if cerr != nil {
			rc.Close()
			return cerr
		}
		if _, cperr := io.Copy(out, rc); cperr != nil {
			out.Close()
			rc.Close()
			return cperr
		}
		out.Close()
		rc.Close()
	}
	return nil
}

// stripTopDir 去掉归档路径的第一段目录。
func stripTopDir(name string) string {
	name = strings.TrimPrefix(name, "./")
	idx := strings.IndexAny(name, "/\\")
	if idx < 0 {
		return ""
	}
	return name[idx+1:]
}
