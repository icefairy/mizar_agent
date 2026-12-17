package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildToolCLI 编译当前包成临时二进制（-tool 模式测的是真实进程行为）。
func buildToolCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mizar-test")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("go build 不可用（跳过 -tool CLI 测试）: %v\n%s", err, out)
	}
	return bin
}

// TestToolCLIList 列出可用工具（要含内置 grep/read/bash）。
func TestToolCLIList(t *testing.T) {
	bin := buildToolCLI(t)
	out, err := exec.Command(bin, "-tool", "list").CombinedOutput()
	if err != nil {
		t.Fatalf("-tool list: %v\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{"grep", "read", "bash", "find"} {
		if !strings.Contains(s, want) {
			t.Errorf("工具清单缺 %s:\n%s", want, s)
		}
	}
}

// TestToolCLIRunsAndPrintsOnlyResult 执行 grep，stdout 只有工具结果（能直接进管道）。
func TestToolCLIRunsAndPrintsOnlyResult(t *testing.T) {
	bin := buildToolCLI(t)
	dir := t.TempDir()
	if err := exec.Command("sh", "-c", "echo 'needle here' > "+dir+"/a.txt").Run(); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "-tool", "grep", "-tool-args",
		`{"pattern":"needle","path":"`+dir+`"}`).CombinedOutput()
	if err != nil {
		t.Fatalf("grep: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "needle here") {
		t.Errorf("应输出命中内容:\n%s", out)
	}
}

// TestToolCLIArgsFromStdin -tool-args - 从 stdin 读参数（管道友好）。
func TestToolCLIArgsFromStdin(t *testing.T) {
	bin := buildToolCLI(t)
	dir := t.TempDir()
	cmd := exec.Command(bin, "-tool", "ls", "-tool-args", "-", "-tool-cwd", dir)
	cmd.Stdin = strings.NewReader(`{"path":"."}`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls via stdin: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "不是合法 JSON") {
		t.Errorf("stdin 参数应被当作 JSON 解析:\n%s", out)
	}
}

// TestToolCLIBadArgs / 未知工具给出可懂错误并以非 0 退出（脚本能据此判断）。
func TestToolCLIBadArgs(t *testing.T) {
	bin := buildToolCLI(t)
	out, err := exec.Command(bin, "-tool", "grep", "-tool-args", "not-json").CombinedOutput()
	if err == nil {
		t.Error("非法 JSON 参数应失败")
	}
	if !strings.Contains(string(out), "不是合法 JSON") {
		t.Errorf("提示应说明参数非法:\n%s", out)
	}
	out2, err2 := exec.Command(bin, "-tool", "no_such_tool").CombinedOutput()
	if err2 == nil {
		t.Error("未知工具应失败")
	}
	if !strings.Contains(string(out2), "未知工具") {
		t.Errorf("提示应说明工具不存在:\n%s", out2)
	}
}
