// 工具检索的 BM25 打分（2026-12-17）。
//
// 为什么换掉子串匹配：原来 searchToolsByKeyword 是「term 在名称里 +3、在描述里 +1」
// 的加法打分，问题有三个：
//  1. 没有长度归一化 —— 描述长的工具（anysearch_extract 那种一大段中文）天然刷分高；
//  2. 没有 IDF —— 几乎所有描述都含「参数」「何时用」这类词，命中了也给分，等于噪声；
//  3. 中文没有词边界 —— 「数据库的查询」按空格切是一个 token，一个工具都匹配不上。
//
// BM25 一次性解决前两个：tf 饱和 + 文档长度归一化 + IDF 权重。分词沿用技能检索
// 那套（CJK unigram+bigram、ASCII 整词），实测够用且零依赖。
//
// 刻意不引第三方包：这里只对几十个工具打分，几十微秒的事，不值得为它拉一个分词词典。
package agent

import (
	"math"
	"sort"
	"strings"

	"mizar/internal/plugins"
)

// bm25 参数（Anthropic/hermes 与 Lucene 常用的默认值）。
const (
	bm25K1 = 1.2 // tf 饱和速度
	bm25B  = 0.75 // 文档长度归一化强度
)

// toolTokenize 中英混合分词（全部小写）。
//
//	CJK：单字 + 相邻两字（单字保证「库」这类能召回，bigram 是主要信号）
//	ASCII：长度 ≥2 的整词（"db_query" → "db"、"query"）
func toolTokenize(text string) []string {
	lower := strings.ToLower(text)
	var out []string
	var ascii []rune
	var cjk []rune

	flushASCII := func() {
		if len(ascii) >= 2 {
			out = append(out, string(ascii))
		}
		ascii = ascii[:0]
	}
	flushCJK := func() {
		for i := 0; i < len(cjk); i++ {
			out = append(out, string(cjk[i]))
			if i+1 < len(cjk) {
				out = append(out, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range lower {
		switch {
		case isCJKRune(r):
			flushASCII()
			cjk = append(cjk, r)
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			flushCJK()
			ascii = append(ascii, r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return out
}

// isCJKRune 判断是否中日韩统一表意文字（够用即可，不含扩展区 B+）。
func isCJKRune(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF)
}

// bm25Doc 一篇文档（一个工具）的词频统计。
type bm25Doc struct {
	tool plugins.Tool
	tf   map[string]int
	dl   int // 文档长度（token 数）
}

// bm25Index 建一次索引即可反复查询（工具在会话内基本不变）。
type bm25Index struct {
	docs  []bm25Doc
	df    map[string]int
	avgdl float64
}

// newBM25Index 用工具集建索引。
//
// 名称权重：名字里的 token 计 3 次 tf —— 名字是模型最可能输入的词
// （"db_query"、"mcp_call"），要压过描述里的同名词。
func newBM25Index(tools []plugins.Tool) *bm25Index {
	idx := &bm25Index{df: map[string]int{}}
	total := 0
	for _, t := range tools {
		tf := map[string]int{}
		for _, tok := range toolTokenize(t.Name) {
			tf[tok] += 3
		}
		for _, tok := range toolTokenize(t.Description) {
			tf[tok]++
		}
		dl := 0
		for _, n := range tf {
			dl += n
		}
		for tok := range tf {
			idx.df[tok]++
		}
		idx.docs = append(idx.docs, bm25Doc{tool: t, tf: tf, dl: dl})
		total += dl
	}
	if len(idx.docs) > 0 {
		idx.avgdl = float64(total) / float64(len(idx.docs))
	}
	return idx
}

// search 返回 BM25 得分 > 0 的工具（按分数降序，同分按名排序）。
func (idx *bm25Index) search(query string, limit int) []plugins.Tool {
	terms := toolTokenize(query)
	if len(terms) == 0 || len(idx.docs) == 0 {
		return nil
	}
	// 查询里去重（「数据库 数据库」不该算两次）
	seen := map[string]bool{}
	var qterms []string
	for _, t := range terms {
		if !seen[t] {
			seen[t] = true
			qterms = append(qterms, t)
		}
	}
	type scored struct {
		tool plugins.Tool
		score float64
	}
	var cands []scored
	n := float64(len(idx.docs))
	for _, d := range idx.docs {
		var s float64
		for _, qt := range qterms {
			f := d.tf[qt]
			if f == 0 {
				continue
			}
			// IDF：出现在越少文档里的词越值钱；全体都有的词（df==n）权重趋近于 0 但仍为正
			idf := math.Log(1 + (n-float64(idx.df[qt])+0.5)/(float64(idx.df[qt])+0.5))
			norm := 1 - bm25B + bm25B*float64(d.dl)/math.Max(idx.avgdl, 1)
			s += idf * (float64(f) * (bm25K1 + 1)) / (float64(f) + bm25K1*norm)
		}
		if s > 0 {
			cands = append(cands, scored{tool: d.tool, score: s})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].tool.Name < cands[j].tool.Name
	})
	if limit > 0 && len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]plugins.Tool, len(cands))
	for i, c := range cands {
		out[i] = c.tool
	}
	return out
}
