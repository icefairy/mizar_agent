package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeRejectsPathTraversal(t *testing.T) {
	bad := []string{"", "  ", ".", "..", "../etc", "a/b", "a\\b", "x y", "a:b", "~"}
	for _, s := range bad {
		if got := sanitize(s); got != "" {
			t.Errorf("sanitize(%q) = %q，应判为空（非法 profile 名）", s, got)
		}
	}
	ok := []string{"dev", "my-profile", "dev_2", "A.b", "0"}
	for _, s := range ok {
		if got := sanitize(s); got == "" {
			t.Errorf("sanitize(%q) 不该被拒", s)
		}
	}
}

func TestDirFollowsProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvName, "")

	SetName("")
	if got, want := Dir(), filepath.Join(home, ".mizar"); got != want {
		t.Fatalf("默认应回 ~/.mizar：got %q want %q", got, want)
	}
	SetName("dev")
	defer SetName("")
	if got, want := Dir(), filepath.Join(home, ".mizar", "profiles", "dev"); got != want {
		t.Fatalf("profile 目录不对：got %q want %q", got, want)
	}
}

func TestResolveArgBeatsEnv(t *testing.T) {
	t.Setenv(EnvName, "fromenv")
	if got := Resolve("fromarg"); got != "fromarg" {
		t.Fatalf("显式参数应优先：%q", got)
	}
	if got := Resolve(""); got != "fromenv" {
		t.Fatalf("无参数时用环境变量：%q", got)
	}
	if got := Resolve("../evil"); got != "fromenv" {
		t.Fatalf("非法参数应回退环境变量：%q", got)
	}
}

func TestListIgnoresDotDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvName, "")
	SetName("")
	root := ProfilesRoot()
	for _, d := range []string{"dev", "novel", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 非目录文件也不该算 profile
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := List()
	if strings.Join(got, ",") != "dev,novel" {
		t.Fatalf("List() = %v，应只有 dev,novel", got)
	}
}

func TestDirOfEmptyIsRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	SetName("")
	if got := DirOf(""); got != Root() {
		t.Fatalf("DirOf(\"\") 应为 Root：%q vs %q", got, Root())
	}
	if got, want := DirOf("novel"), filepath.Join(home, ".mizar", "profiles", "novel"); got != want {
		t.Fatalf("DirOf(novel) = %q，want %q", got, want)
	}
}
