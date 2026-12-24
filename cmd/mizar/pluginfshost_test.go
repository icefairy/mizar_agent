package main

import (
	"os"
	"path/filepath"
	"testing"

	"mizar/internal/profile"
)

// fs_write 必须自动创建父目录：Windows 首次运行 ~/.mizar/memory、~/.mizar/skills
// 都不存在，插件（memory / skill_market）假定这一步由宿主完成。
func TestPluginFSWriteCreatesParentDirs(t *testing.T) {
	base := t.TempDir()
	p := filepath.Join(base, "a", "b", "c", "file.txt")
	if err := pluginFSWrite(p, "hello"); err != nil {
		t.Fatalf("pluginFSWrite: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("文件未落地: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("内容不对: %q", b)
	}
}

// 已存在的文件应被覆盖（不是追加），父目录存在时也要正常。
func TestPluginFSWriteOverwrites(t *testing.T) {
	base := t.TempDir()
	p := filepath.Join(base, "f.txt")
	if err := pluginFSWrite(p, "v1"); err != nil {
		t.Fatal(err)
	}
	if err := pluginFSWrite(p, "v2"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "v2" {
		t.Fatalf("未覆盖: %q", b)
	}
}

// HOME 兜底：模拟 Windows（只有 USERPROFILE，没有 HOME）时，插件拿 HOME
// 必须得到真实家目录，而不是空串（否则会退化成 /root → D:\root）。
func TestPluginEnvHomeFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", home)

	if got := pluginEnv("HOME"); got != home {
		t.Fatalf("pluginEnv(HOME)=%q，期望 %q", got, home)
	}
}

// HOME 已设置时不应被 USERPROFILE 覆盖。
func TestPluginEnvHomeRespectsExisting(t *testing.T) {
	real := t.TempDir()
	other := t.TempDir()
	t.Setenv("HOME", real)
	t.Setenv("USERPROFILE", other)

	if got := pluginEnv("HOME"); got != real {
		t.Fatalf("pluginEnv(HOME)=%q，期望 %q", got, real)
	}
}

// 非 HOME 变量保持原样：不存在就是空串，不做任何兜底发明。
func TestPluginEnvOtherVarsUntouched(t *testing.T) {
	t.Setenv("MIZAR_TEST_NONEXIST", "")
	if got := pluginEnv("MIZAR_TEST_NONEXIST"); got != "" {
		t.Fatalf("不应兜底，得到 %q", got)
	}
	// 注意：环境变量值全空等同于未设置，这里只验证不报错且有确定返回值
	t.Setenv("MIZAR_TEST_YES", "1")
	if got := pluginEnv("MIZAR_TEST_YES"); got != "1" {
		t.Fatalf("普通变量读取错误: %q", got)
	}
}

// -profile dev 启动后，插件 env("MIZAR_PROFILE") 必须返回 dev，
// 否则 skill_market 等插件仍会把文件装到默认 ~/.mizar/skills。
func TestPluginEnvProfileInjection(t *testing.T) {
	t.Setenv(profile.EnvName, "")
	profile.SetName("")
	defer profile.SetName("")

	if got := pluginEnv(profile.EnvName); got != "" {
		t.Fatalf("默认 profile 应返回空: %q", got)
	}
	profile.SetName("dev")
	if got := pluginEnv(profile.EnvName); got != "dev" {
		t.Fatalf("-profile dev 应注入 dev: %q", got)
	}
	// 显式环境变量作为兜底（未通过 -profile 设置时）
	profile.SetName("")
	t.Setenv(profile.EnvName, "novel")
	if got := pluginEnv(profile.EnvName); got != "novel" {
		t.Fatalf("环境变量 profile 应透传: %q", got)
	}
}
