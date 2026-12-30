package tccboot

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestReleaseAndCompile 验证：内嵌归档能释放到缓存目录，且释放出的 tcc
// 能真的把一段 C 代码编成可执行文件并跑出版权输出。
func TestReleaseAndCompile(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过解压+编译")
	}
	t.Setenv("MIZAR_TCC_CACHE", t.TempDir())

	bin, err := Release(true)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if bin == "" {
		t.Fatal("Release 返回空路径")
	}
	if !Available() {
		t.Fatalf("Release 后 Available() 仍为 false（bin=%s）", bin)
	}
	// 幂等：第二次调用不应报错也不应重新解压。
	if bin2, err := Release(false); err != nil || bin2 != bin {
		t.Fatalf("重复 Release 结果异常: %q %v", bin2, err)
	}

	if runtime.GOOS == "windows" {
		t.Skip("Windows 上不做实际编译验证（交叉编译环境无法执行）")
	}

	src := filepath.Join(t.TempDir(), "hello.c")
	code := "#include <stdio.h>\n#include <stdarg.h>\n" +
		"void p(const char*f,...){va_list ap;va_start(ap,f);vprintf(f,ap);va_end(ap);}\n" +
		"int main(){p(\"tcc-ok %d\\n\",42);return 0;}\n"
	if werr := os.WriteFile(src, []byte(code), 0o644); werr != nil {
		t.Fatal(werr)
	}
	out := filepath.Join(t.TempDir(), "hello")
	cmd := exec.Command(bin, src, "-o", out)
	if b, cerr := cmd.CombinedOutput(); cerr != nil {
		t.Fatalf("tcc 编译失败: %v\n%s", cerr, b)
	}
	// 直接用包装脚本输出的产物跑一下。
	run := exec.Command(out)
	got, rerr := run.CombinedOutput()
	if rerr != nil {
		t.Fatalf("运行编译产物失败: %v\n%s", rerr, got)
	}
	if !strings.Contains(string(got), "tcc-ok 42") {
		t.Fatalf("输出不符: %q", string(got))
	}
}

// TestEnvInjectsPath 验证 Env() 会把 tcc 目录前置到 PATH，且未释放时自动释放。
func TestEnvInjectsPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MIZAR_TCC_CACHE", dir)

	env := Env([]string{"PATH=/usr/bin:/bin", "FOO=bar"})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "FOO=bar") {
		t.Fatalf("Env 丢失了原有变量: %v", env)
	}
	if !Available() {
		t.Fatal("Env 未触发自动释放")
	}
	want := filepath.Dir(Binary())
	if !strings.Contains(joined, want) {
		t.Fatalf("PATH 未包含 tcc 目录 %s: %v", want, env)
	}
	// PATH 必须前置（不是追加）。
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			if !strings.HasPrefix(strings.TrimPrefix(kv, "PATH="), want) {
				t.Fatalf("PATH 未前置: %s", kv)
			}
		}
	}
}

// TestTargetSupported 确保当前测试平台有对应内嵌归档（否则 CI 应知道缺包）。
func TestTargetSupported(t *testing.T) {
	plat, _, err := target()
	if err != nil {
		t.Skip(err.Error())
	}
	if _, size, ok := embeddedArchive(); !ok {
		t.Fatalf("二进制未内嵌 %s 的 tcc 归档", plat)
	} else if size < 10*1024 {
		t.Fatalf("内嵌归档过小（%d 字节），疑似损坏", size)
	}
}

// TestAllPlatformsEmbedded 要求四个平台归档都在库里，且解压后的关键文件齐全。
// 防止「加了 target 却忘了放归档」或归档被打错（少 include / 少 libtcc1.a）。
func TestAllPlatformsEmbedded(t *testing.T) {
	want := []string{"linux-amd64", "linux-arm64", "linux-arm", "windows-amd64"}
	for _, plat := range want {
		ext := ".tar.gz"
		if strings.HasPrefix(plat, "windows") {
			ext = ".zip"
		}
		archive := "tccdist/" + plat + ext
		if _, err := fs.Stat(FS, archive); err != nil {
			t.Fatalf("缺少内嵌归档 %s: %v", archive, err)
		}
		tmp := t.TempDir()
		if err := extractEmbedded(archive, tmp); err != nil {
			t.Fatalf("解压 %s 失败: %v", archive, err)
		}
		// 关键文件清单：编译器本体 + 运行时库 + 头文件目录。
		var must []string
		if strings.HasPrefix(plat, "windows") {
			must = []string{"tcc.exe", "include/stdio.h", "include/winapi/windows.h", "lib/libtcc1-64.a"}
		} else {
			must = []string{"bin/tcc", "bin/tcc.real", "lib/tcc/libtcc1.a", "lib/tcc/include/stddef.h"}
		}
		for _, rel := range must {
			p := filepath.Join(tmp, filepath.FromSlash(rel))
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				t.Fatalf("%s 解压后缺少 %s", archive, rel)
			}
		}
	}
}
