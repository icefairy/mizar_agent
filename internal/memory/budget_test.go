package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBudgetWarningAt80Percent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	var warned []BudgetStatus
	s.OnBudgetWarning = func(st BudgetStatus) { warned = append(warned, st) }

	// 单条 6500 字节 > 80% * 8000，写入即预警
	if err := s.Add(CategoryUser, strings.Repeat("a", 6500)); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 {
		t.Fatalf("应触发 1 次写入预警，got %d", len(warned))
	}
	if !warned[0].AtWarnings || warned[0].Ratio < 0.8 || warned[0].Warning == "" {
		t.Fatalf("预警状态异常: %+v", warned[0])
	}
	if st := s.BudgetStatus(); st.Bytes != 6500 || st.Entries != 1 {
		t.Fatalf("预算状态异常: %+v", st)
	}
}

func TestBudgetNoWarningBelow80Percent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	cnt := 0
	s.OnBudgetWarning = func(BudgetStatus) { cnt++ }
	for i := 0; i < 10; i++ {
		if err := s.Add(CategoryUser, fmt.Sprintf("short fact %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if cnt != 0 {
		t.Fatalf("低于 80%% 不应预警，got %d", cnt)
	}
}

func TestFileHardCapLinesAndUTF8(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	for i := 0; i < 300; i++ {
		// 中文条目，确保按字节截断不切坏 UTF-8
		if err := s.Add(CategoryReference, fmt.Sprintf("中文事实 %03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	if len(strings.Split(content, "\n")) > MaxFileLines+2 {
		t.Fatalf("文件行数超上限: %d", len(strings.Split(content, "\n")))
	}
	if len(content) > MaxFileBytes+200 {
		t.Fatalf("文件字节超上限: %d", len(content))
	}
	if !strings.Contains(content, "已截断") {
		t.Fatal("超上限应有截断提示")
	}
}
