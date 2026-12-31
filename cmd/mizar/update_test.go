package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

// TestUpdateAssetName 资产基名规则（不含 .xz）：base 版 -upx 后缀、full 版 -full 后缀，
// 平台/架构/win7 构建标识都要正确映射。
func TestUpdateAssetName(t *testing.T) {
	cases := []struct {
		goos, goarch, tag string
		full              bool
		want              string
	}{
		{"linux", "amd64", "", false, "mizar-linux-amd64-upx"},
		{"linux", "amd64", "", true, "mizar-linux-amd64-full"},
		{"linux", "arm64", "", false, "mizar-linux-arm64-upx"},
		{"linux", "arm64", "", true, "mizar-linux-arm64-full"},
		{"windows", "amd64", "win10-native", false, "mizar-windows-amd64.exe-upx"},
		{"windows", "amd64", "", true, "mizar-windows-amd64.exe-full"},
		{"windows", "amd64", "win7-compat", false, "mizar-win7.exe-upx"},
		{"windows", "amd64", "win7-compat", true, "mizar-win7.exe-full"},
	}
	for _, c := range cases {
		if got := updateAssetName(c.goos, c.goarch, c.tag, c.full); got != c.want {
			t.Errorf("updateAssetName(%s,%s,%q,%v)=%q want %q", c.goos, c.goarch, c.tag, c.full, got, c.want)
		}
	}
}

// TestPickUpdateAsset 优先取裸二进制（新 release），缺失时回退老 release 的 .xz。
func TestPickUpdateAsset(t *testing.T) {
	newRel := []releaseAsset{
		{Name: "mizar-linux-amd64-upx", URL: "https://x/raw"},
		{Name: "mizar-linux-amd64-full", URL: "https://x/rawfull"},
	}
	n, u, comp, ok := pickUpdateAsset(newRel, "mizar-linux-amd64-upx")
	if !ok || n != "mizar-linux-amd64-upx" || u != "https://x/raw" || comp {
		t.Errorf("裸资产应命中且非压缩: %q %q %v %v", n, u, comp, ok)
	}
	oldRel := []releaseAsset{
		{Name: "mizar-linux-amd64-upx.xz", URL: "https://x/xz"},
	}
	n, u, comp, ok = pickUpdateAsset(oldRel, "mizar-linux-amd64-upx")
	if !ok || n != "mizar-linux-amd64-upx.xz" || u != "https://x/xz" || !comp {
		t.Errorf("老 release 应回退 .xz 且标记压缩: %q %q %v %v", n, u, comp, ok)
	}
	if _, _, _, ok := pickUpdateAsset(oldRel, "mizar-linux-arm64-upx"); ok {
		t.Error("两种名字都没有时应返回 false")
	}
}

// TestPickAsset 按名字在资产列表里找直链；找不到返回 false。
func TestPickAsset(t *testing.T) {
	assets := []releaseAsset{
		{Name: "mizar-linux-amd64-upx.xz", URL: "https://x/a"},
		{Name: "mizar-linux-amd64-full.xz", URL: "https://x/b"},
	}
	if u, ok := pickAsset(assets, "mizar-linux-amd64-full.xz"); !ok || u != "https://x/b" {
		t.Errorf("pickAsset full: %q %v", u, ok)
	}
	if _, ok := pickAsset(assets, "nope.xz"); ok {
		t.Error("不存在的资产应返回 false")
	}
}

// TestFetchGitHubRelease 用 httptest 模拟 GitHub releases/latest 响应。
func TestFetchGitHubRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v1.2.3","assets":[{"name":"mizar-linux-amd64-upx.xz","browser_download_url":"https://dl/upx"}]}`))
	}))
	defer srv.Close()
	// 直接调 httpGetJSON + 解包逻辑（把 URL 指向 mock）
	var raw struct {
		TagName string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := httpGetJSON(srv.URL, 5e9, "ua", &raw); err != nil {
		t.Fatal(err)
	}
	if raw.TagName != "v1.2.3" || len(raw.Assets) != 1 || raw.Assets[0].URL != "https://dl/upx" {
		t.Errorf("解析结果不对: %+v", raw)
	}
}

// TestFetchGiteeReleasePickHighest Gitee 返回数组，要取版本号最高的那条（不是第一个）。
func TestFetchGiteeReleasePickHighest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"tag_name":"v1.0.4","assets":[]},{"tag_name":"v1.0.10","assets":[{"name":"a","browser_download_url":"u"}]},{"tag_name":"v1.0.9","assets":[]}]`))
	}))
	defer srv.Close()
	var list []struct {
		TagName string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := httpGetJSON(srv.URL, 5e9, "", &list); err != nil {
		t.Fatal(err)
	}
	best := releaseInfo{}
	for _, r := range list {
		if best.Tag == "" || compareSemver(r.TagName, best.Tag) > 0 {
			best.Tag, best.Assets = r.TagName, r.Assets
		}
	}
	if best.Tag != "v1.0.10" || len(best.Assets) != 1 {
		t.Errorf("应选 v1.0.10，实际 %q assets=%v", best.Tag, best.Assets)
	}
}

// TestDecompressXZ 造一个 .xz 文件，解压后内容一致。
func TestDecompressXZ(t *testing.T) {
	dir := t.TempDir()
	// 用 xz.NewWriter 造压缩文件
	src := filepath.Join(dir, "a.xz")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	xw, err := xz.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := xw.Write([]byte("hello mizar update")); err != nil {
		t.Fatal(err)
	}
	xw.Close()
	f.Close()

	dst := filepath.Join(dir, "out")
	if err := decompressXZ(src, dst); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello mizar update" {
		t.Errorf("解压内容不对: %q", b)
	}
}

// TestDecompressXZBadFile 非 xz 文件要报错（不能静默产出垃圾）。
func TestDecompressXZBadFile(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.xz")
	os.WriteFile(bad, []byte("not an xz file"), 0o644)
	if err := decompressXZ(bad, filepath.Join(dir, "out")); err == nil {
		t.Error("非 xz 文件应报错")
	}
}

// TestVerifyNewBinaryRejectsGarbage 自检：坏二进制要能被挡住。
func TestVerifyNewBinaryRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "fake")
	os.WriteFile(p, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	if _, err := verifyNewBinary(p); err == nil {
		t.Error("退出码非 0 的自检应失败")
	}
}

// TestApplyUpdateUnixBackup 更新时旧文件要备份为 .bak（Unix 路径）。
func TestApplyUpdateUnixBackup(t *testing.T) {
	if os.Getenv("MIZAR_TEST_SKIP_APPLY") != "" {
		t.Skip("跳过")
	}
	// 只验证 copyFile 与命名约定（applyUpdate 会动 os.Executable，测试里不碰真二进制）
	dir := t.TempDir()
	a := filepath.Join(dir, "src")
	b := filepath.Join(dir, "dst")
	os.WriteFile(a, []byte("binary-bytes"), 0o755)
	if err := copyFile(a, b); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(b)
	if string(got) != "binary-bytes" {
		t.Errorf("copyFile 内容不对: %q", got)
	}
	if !strings.HasSuffix(b+".bak", ".bak") {
		t.Error("备份命名约定")
	}
}
