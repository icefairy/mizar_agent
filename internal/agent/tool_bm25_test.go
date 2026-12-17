package agent

import (
	"strings"
	"testing"

	"mizar/internal/plugins"
)

// TestBM25RanksNameMatchFirst 名字命中应排在仅描述命中之前。
func TestBM25RanksNameMatchFirst(t *testing.T) {
	idx := newBM25Index([]plugins.Tool{
		{Name: "kb_search_documents", Description: "语义搜索知识库"},
		{Name: "anysearch", Description: "联网搜索网页"},
		{Name: "db_query", Description: "执行查询 SQL（SELECT）"},
	})
	got := idx.search("db_query", 5)
	if len(got) == 0 || got[0].Name != "db_query" {
		t.Fatalf("精确名字应排第一，got %v", names(got))
	}
}

// TestBM25ChineseNoWordBoundary 中文没有词边界：整句查询也要能命中（子串版按空格切会全灭）。
func TestBM25ChineseNoWordBoundary(t *testing.T) {
	idx := newBM25Index([]plugins.Tool{
		{Name: "kb_search_documents", Description: "语义搜索知识库"},
		{Name: "db_query", Description: "执行查询 SQL（SELECT）"},
		{Name: "screenshot", Description: "屏幕截图保存为 PNG"},
	})
	if got := names(idx.search("知识库", 3)); len(got) == 0 || got[0] != "kb_search_documents" {
		t.Errorf("「知识库」应命中 kb_search_documents，got %v", got)
	}
	if got := names(idx.search("帮我查一下数据库里的东西", 3)); len(got) == 0 || got[0] != "db_query" {
		t.Errorf("整句中文应命中 db_query，got %v", got)
	}
}

// TestBM25IDFPrefersRareTerm 稀有词权重高于「参数」「何时用」这类人人皆有的噪声词。
func TestBM25IDFPrefersRareTerm(t *testing.T) {
	idx := newBM25Index([]plugins.Tool{
		{Name: "a", Description: "参数: x。何时用：参数需要填的时候。"},
		{Name: "b", Description: "参数: y。何时用：参数需要填的时候。"},
		{Name: "c", Description: "参数: z。何时用：参数需要填的时候。"},
		{Name: "kb_add", Description: "参数: title。往知识库添加文档。"},
	})
	got := names(idx.search("参数 知识库", 3))
	if len(got) == 0 || got[0] != "kb_add" {
		t.Errorf("噪声词不该盖过稀有词，got %v", got)
	}
}

// TestBM25LengthNorm 同样的词频下，短描述应排在「相关性一样但塞了大量无关内容」的长描述之前。
func TestBM25LengthNorm(t *testing.T) {
	pad := strings.Repeat("窗口控件枚举与激活、OCR 识别界面文字、合成键盘输入。", 20)
	idx := newBM25Index([]plugins.Tool{
		{Name: "screenshot", Description: "屏幕截图保存为 PNG"},
		{Name: "pc_ocr", Description: "屏幕截图保存为 PNG。" + pad},
	})
	got := names(idx.search("截图 PNG", 3))
	if len(got) == 0 || got[0] != "screenshot" {
		t.Errorf("同样的词频下短描述应胜出（长度归一化），got %v", got)
	}
}

// TestBM25EmptyQuery 空查询 / 无命中返回空（不能瞎给结果）。
func TestBM25EmptyQuery(t *testing.T) {
	idx := newBM25Index([]plugins.Tool{{Name: "db_query", Description: "执行查询 SQL"}})
	if got := idx.search("   ", 5); len(got) != 0 {
		t.Errorf("空查询应无结果，got %v", names(got))
	}
	if got := idx.search("zzzzqqqq", 5); len(got) != 0 {
		t.Errorf("无关查询应无结果，got %v", names(got))
	}
}

func names(ts []plugins.Tool) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Name
	}
	return out
}
