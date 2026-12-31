package main

// 自动更新：启动时检查新版本 + /update 下载并替换二进制。
//
// 设计取舍（大道至简）：
//   - 版本源两个：GitHub Releases（海外）与 Gitee Releases（国内，快）。两者都查，取最高版本。
//     任一失败不影响另一个；都失败就静默（启动检查不打扰用户）。
//   - 下载优先走 Gitee（国内直连快），失败回退 GitHub。
//   - 资产命名：base 版带 -upx 后缀（UPX 压过，~28MB），full 版带 -full 后缀（内嵌 Zig）。
//     默认取 -upx；`/update full` 取 full 版。
//   - 发布资产已**不再 xz**（裸二进制直传），但老 release 上还是 .xz：下载时先找裸名，
//     找不到再回退 `<名>.xz` 并解压（兼容新旧两种 release）。
//   - 替换前先跑一次 `<新二进制> -version` 自检，确认不是坏包/错架构。
//   - Windows 上无法覆盖正在运行的 exe：写到 `<exe>.new` 并提示手动替换。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
)

const (
	githubReleasesLatest = "https://api.github.com/repos/icefairy/mizar_agent/releases/latest"
	githubReleasePage    = "https://github.com/icefairy/mizar_agent/releases"
	giteeReleasesAPI     = "https://gitee.com/api/v5/repos/icefairy/mizar/releases?per_page=5"
	giteeReleasePage     = "https://gitee.com/icefairy/mizar/releases"
)

// releaseAsset 一个可下载的资产（名字 + 直链）。
type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// releaseInfo 一次 Release 查询的结果。
type releaseInfo struct {
	Source string // "github" | "gitee"
	Tag    string // v1.0.5
	Assets []releaseAsset
}

// fetchGitHubRelease 查 GitHub 最新 release（公开 API，无需 token）。
func fetchGitHubRelease(timeout time.Duration, ua string) (releaseInfo, error) {
	var raw struct {
		TagName string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := httpGetJSON(githubReleasesLatest, timeout, ua, &raw); err != nil {
		return releaseInfo{}, err
	}
	if raw.TagName == "" {
		return releaseInfo{}, fmt.Errorf("github: 响应里没有 tag_name")
	}
	return releaseInfo{Source: "github", Tag: raw.TagName, Assets: raw.Assets}, nil
}

// fetchGiteeRelease 查 Gitee 最新 release（公开 API，无需 token）。
// Gitee 的 releases 接口返回数组（按创建时间倒序），取版本号最高的那条。
func fetchGiteeRelease(timeout time.Duration, ua string) (releaseInfo, error) {
	var list []struct {
		TagName string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := httpGetJSON(giteeReleasesAPI, timeout, ua, &list); err != nil {
		return releaseInfo{}, err
	}
	best := releaseInfo{Source: "gitee"}
	for _, r := range list {
		if r.TagName == "" {
			continue
		}
		if best.Tag == "" || compareSemver(r.TagName, best.Tag) > 0 {
			best.Tag = r.TagName
			best.Assets = r.Assets
		}
	}
	if best.Tag == "" {
		return releaseInfo{}, fmt.Errorf("gitee: 没有可用的 release")
	}
	return best, nil
}

// httpGetJSON GET 一个 JSON 端点并解码到 v。
func httpGetJSON(url string, timeout time.Duration, ua string, v any) error {
	cli := &http.Client{Timeout: timeout}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

// latestVersion 同时查 GitHub 与 Gitee，返回版本号最高的那个 release。
// 两个都失败才返回错误；只有一个成功就用那个。
func latestVersion(timeout time.Duration, ua string) (releaseInfo, error) {
	var (
		best   releaseInfo
		errs   []string
		gotOne bool
	)
	if gh, err := fetchGitHubRelease(timeout, ua); err == nil {
		best, gotOne = gh, true
	} else {
		errs = append(errs, "github: "+err.Error())
	}
	if ge, err := fetchGiteeRelease(timeout, ua); err == nil {
		if !gotOne || compareSemver(ge.Tag, best.Tag) > 0 {
			best, gotOne = ge, true
		}
	} else {
		errs = append(errs, "gitee: "+err.Error())
	}
	if !gotOne {
		return releaseInfo{}, fmt.Errorf("两个源都查不到: %s", strings.Join(errs, "; "))
	}
	return best, nil
}

// updateAssetName 按当前平台拼资产基名（不含 .xz）。
// full=true 取内嵌 Zig 的 full 版（-full 后缀）；否则取 UPX 压过的 base 版（-upx 后缀）。
// 新版 release 直传裸二进制；老 release 上同名带 .xz，由 pickUpdateAsset 回退匹配。
func updateAssetName(goos, goarch, buildTag string, full bool) string {
	var base string
	switch {
	case goos == "windows" && buildTag == "win7-compat":
		base = "mizar-win7.exe"
	case goos == "windows":
		base = "mizar-windows-amd64.exe"
	case goarch == "arm64":
		base = "mizar-linux-arm64"
	default:
		base = "mizar-linux-amd64"
	}
	if full {
		return base + "-full"
	}
	return base + "-upx"
}

// pickUpdateAsset 在资产列表里找可下载项：先找裸名（新 release），
// 找不到再回退 `<名>.xz`（老 release，下载后要解压）。
// 返回资产名、直链、以及是否为 xz 压缩包。
func pickUpdateAsset(assets []releaseAsset, baseName string) (name, url string, compressed, ok bool) {
	if u, found := pickAsset(assets, baseName); found {
		return baseName, u, false, true
	}
	xzName := baseName + ".xz"
	if u, found := pickAsset(assets, xzName); found {
		return xzName, u, true, true
	}
	return "", "", false, false
}

// pickAsset 在 release 资产列表里按名字找下载链接。
func pickAsset(assets []releaseAsset, name string) (string, bool) {
	for _, a := range assets {
		if a.Name == name {
			return a.URL, true
		}
	}
	return "", false
}

// downloadToFile 下载 url 到本地路径（覆盖）。
func downloadToFile(url, dst string, timeout time.Duration, ua string) error {
	cli := &http.Client{Timeout: timeout}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return err
	}
	return f.Sync()
}

// decompressXZ 解压 .xz 到目标路径（覆盖）。
func decompressXZ(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	xr, err := xz.NewReader(in)
	if err != nil {
		return fmt.Errorf("xz 解压初始化失败: %w", err)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, xr); err != nil {
		return err
	}
	return out.Sync()
}

// verifyNewBinary 跑一次 `<新二进制> -version` 自检，确认不是坏包/错架构。
func verifyNewBinary(path string) (string, error) {
	cmd := exec.Command(path, "-version")
	cmd.Env = append(os.Environ(), "MIZAR_SKIP_UPDATE_CHECK=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("自检失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// applyUpdate 用新二进制替换当前可执行文件。
// Unix: 备份旧文件为 <exe>.bak，再原子 rename 覆盖（正在运行的旧 inode 不受影响）。
// Windows: 运行中的 exe 不能覆盖 → 写到 <exe>.new 并返回提示。
func applyUpdate(newBin string) (msg string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, e := filepath.EvalSymlinks(exe); e == nil {
		exe = real
	}
	if runtime.GOOS == "windows" {
		dst := exe + ".new"
		if err := copyFile(newBin, dst); err != nil {
			return "", err
		}
		return fmt.Sprintf("已下载新版本到 %s。\n  Windows 下无法覆盖正在运行的 %s，请退出 mizar 后手动替换：\n    move /Y \"%s\" \"%s\"", dst, exe, dst, exe), nil
	}
	if err := copyFile(exe, exe+".bak"); err != nil {
		return "", fmt.Errorf("备份旧版本失败: %w", err)
	}
	tmp := exe + ".new"
	if err := copyFile(newBin, tmp); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, exe); err != nil {
		return "", fmt.Errorf("替换失败（旧版本已备份为 %s.bak）: %w", exe, err)
	}
	return fmt.Sprintf("已更新 %s（旧版本备份为 %s.bak，重启 mizar 生效）", exe, exe), nil
}

// copyFile 复制文件（保留权限位由调用方设）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// runUpdate 执行 /update 命令。
// full=true 下载内嵌 Zig 的 full 版；否则下载 UPX 压过的 base 版。
func runUpdate(full bool, ua string) (string, error) {
	gh, ghErr := fetchGitHubRelease(20*time.Second, ua)
	ge, geErr := fetchGiteeRelease(20*time.Second, ua)
	if ghErr != nil && geErr != nil {
		return fmt.Sprintf("✗ 检查更新失败: github=%v; gitee=%v\n  可稍后重试，或手动访问 %s", ghErr, geErr, giteeReleasePage), nil
	}
	info := ge
	if ghErr == nil && (geErr != nil || compareSemver(gh.Tag, ge.Tag) > 0) {
		info = gh
	}
	if compareSemver(info.Tag, version) <= 0 {
		return fmt.Sprintf("✓ 已是最新版本 %s", version), nil
	}

	baseName := updateAssetName(runtime.GOOS, runtime.GOARCH, buildTag, full)
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔔 发现新版本 %s（当前 %s），开始下载 %s …\n", info.Tag, version, baseName)

	tmpDir, err := os.MkdirTemp("", "mizar-update-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	archive := filepath.Join(tmpDir, baseName+".xz")
	newBin := filepath.Join(tmpDir, "mizar.new")

	// 下载：优先 Gitee（国内直连快），失败回退 GitHub。
	// 裸二进制（新 release）直接落到 newBin；老 release 的 .xz 先落 archive 再解压。
	var dlErr error
	unpacked := false
	for _, cand := range []struct {
		src    string
		assets []releaseAsset
	}{
		{"gitee", ge.Assets},
		{"github", gh.Assets},
	} {
		name, url, compressed, ok := pickUpdateAsset(cand.assets, baseName)
		if !ok {
			continue
		}
		dst := newBin
		if compressed {
			dst = archive
		}
		if err := downloadToFile(url, dst, 10*time.Minute, ua); err != nil {
			dlErr = fmt.Errorf("%s: %w", cand.src, err)
			continue
		}
		fmt.Fprintf(&sb, "  下载完成（%s 源，%s）\n", cand.src, name)
		if compressed {
			if err := decompressXZ(archive, newBin); err != nil {
				return sb.String() + fmt.Sprintf("✗ 解压失败: %v", err), nil
			}
		}
		unpacked = true
		break
	}
	if !unpacked {
		if dlErr == nil {
			dlErr = fmt.Errorf("两个源都没找到资产 %s", baseName)
		}
		return sb.String() + fmt.Sprintf("✗ 下载失败: %v", dlErr), nil
	}
	if err := os.Chmod(newBin, 0o755); err != nil {
		return sb.String() + fmt.Sprintf("✗ 设置权限失败: %v", err), nil
	}
	verOut, err := verifyNewBinary(newBin)
	if err != nil {
		return sb.String() + fmt.Sprintf("✗ 新版本自检失败，已放弃替换: %v", err), nil
	}
	fmt.Fprintf(&sb, "  自检通过: %s\n", verOut)

	msg, err := applyUpdate(newBin)
	if err != nil {
		return sb.String() + fmt.Sprintf("✗ 替换失败: %v", err), nil
	}
	return sb.String() + "✓ " + msg, nil
}

// startupUpdateCheck 启动时异步检查新版本，有更新就提示用户用 /update。
// 不阻塞启动；任何失败静默（网络不通/超时是常态）。
func startupUpdateCheck(ua string) {
	if os.Getenv("MIZAR_SKIP_UPDATE_CHECK") != "" {
		return
	}
	go func() {
		info, err := latestVersion(8*time.Second, ua)
		if err != nil || info.Tag == "" {
			return
		}
		if compareSemver(info.Tag, version) <= 0 {
			return
		}
		notifyUpdateNotice(fmt.Sprintf("发现新版本 %s（当前 %s），运行 /update 可更新", info.Tag, version))
	}()
}

// notifyUpdateNotice 把「发现新版本」提示送给当前 UI。
// TUI / WebUI / 网关各自注册了 uiNotice 接收者；经典 readline 模式没有接收者，直接打印。
func notifyUpdateNotice(text string) {
	deadline := time.Now().Add(12 * time.Second)
	for {
		uiNotices.mu.Lock()
		n := len(uiNotices.fns)
		uiNotices.mu.Unlock()
		if n > 0 {
			emitUINotice(text)
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("\n🔔 %s\n", text)
}
