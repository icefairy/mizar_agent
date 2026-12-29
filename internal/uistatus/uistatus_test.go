package uistatus

import (
	"strings"
	"testing"
)

// TestSetListLine 基本写入/覆盖/删除 + Line 拼接。
func TestSetListLine(t *testing.T) {
	// 清理可能残留的段（包级全局，测试间共享）
	for _, it := range List() {
		Set(it.Key, "")
	}
	defer func() {
		for _, it := range List() {
			Set(it.Key, "")
		}
	}()

	if !Set("a2a", "peer 3 msg 2") {
		t.Fatal("首次写入应返回 true")
	}
	if Set("a2a", "peer 3 msg 2") {
		t.Fatal("同值写入应返回 false（不该触发重绘）")
	}
	if got := Get("a2a"); got != "peer 3 msg 2" {
		t.Fatalf("Get = %q", got)
	}
	if !Set("other", "x") {
		t.Fatal("第二个段写入应返回 true")
	}
	line := Line()
	if !strings.Contains(line, "peer 3 msg 2") || !strings.Contains(line, "|") {
		t.Fatalf("Line = %q", line)
	}
	// 删除
	if !Set("a2a", "") {
		t.Fatal("删除已有段应返回 true")
	}
	if Set("a2a", "") {
		t.Fatal("删除不存在的段应返回 false")
	}
	if got := Get("a2a"); got != "" {
		t.Fatalf("删除后 Get = %q", got)
	}
}

// TestOnChange 变化才回调；空 key 忽略。
func TestOnChange(t *testing.T) {
	for _, it := range List() {
		Set(it.Key, "")
	}
	var n int
	OnChange(func() { n++ })
	defer func() {
		// 清理
		for _, it := range List() {
			Set(it.Key, "")
		}
	}()

	Set("k", "v")
	if n != 1 {
		t.Fatalf("变化应回调 1 次，got %d", n)
	}
	Set("k", "v") // 同值
	if n != 1 {
		t.Fatalf("同值不应回调，got %d", n)
	}
	if Set("", "x") {
		t.Fatal("空 key 应被忽略")
	}
	if n != 1 {
		t.Fatalf("空 key 不应回调，got %d", n)
	}
}
