package repo

// cache.go —— 符号索引的磁盘缓存（P1）：只重算变更过的文件。
//
// 位置：$MIZAR_HOME/.mizar/cache/repomap/<sha1(绝对路径)>.json（默认 ~/.mizar/cache/repomap/）。
// 失效判据：**文件 size + mtime**（够便宜也够准——本仓库里内容变了 size/mtime 必变）。
// 为什么不用哈希：读全文算 sha 等于把「只重算变更文件」的收益吃掉一半。
// 论文侧的教训是「文件级哈希太钝」（会把所有 commit 都判失效）——这里按文件粒度，
// 一个文件没改就永远不重解析，已经足够细。
//
// 缓存是纯加速：读不到/坏了/版本不符都当没有，重新扫一遍即可，绝不影响正确性。

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

// cacheVersion 缓存格式版本；改了 Symbol 结构就 +1，老缓存自动作废。
const cacheVersion = 1

// cacheEntry 单个文件的缓存条目。
type cacheEntry struct {
	Size    int64    `json:"size"`
	Mtime   int64    `json:"mtime"`
	Lines   int      `json:"lines"`
	Symbols []Symbol `json:"symbols,omitempty"`
}

// cacheDoc 一个仓库的缓存文件内容。
type cacheDoc struct {
	Version int                   `json:"version"`
	Root    string                `json:"root"`
	Files   map[string]cacheEntry `json:"files"`
}

// cacheDir 返回缓存目录（可用 MIZAR_HOME 覆盖家目录，便于测试）。
func cacheDir() string {
	if h := os.Getenv("MIZAR_HOME"); h != "" {
		return filepath.Join(h, ".mizar", "cache", "repomap")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".mizar", "cache", "repomap")
}

// cachePath 该仓库的缓存文件路径；不可用（无家目录）返回空。
func cachePath(root string) string {
	dir := cacheDir()
	if dir == "" {
		return ""
	}
	sum := sha1.Sum([]byte(root))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// loadCache 读缓存；任何异常都返回 nil（当没有缓存）。
func loadCache(root string) *cacheDoc {
	p := cachePath(root)
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var doc cacheDoc
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	if doc.Version != cacheVersion || doc.Root != root || doc.Files == nil {
		return nil
	}
	return &doc
}

// saveCache 写缓存（失败静默：缓存只是加速，写不进去不该影响调用方）。
func saveCache(root string, doc *cacheDoc) {
	p := cachePath(root)
	if p == "" || doc == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = os.WriteFile(p, b, 0o644)
}

// LoadSymbols 为地图里的文件补上符号与行数（符号级地图的前提）。
//
// useCache=true 时先读磁盘缓存：size+mtime 没变就不重新解析该文件；
// 解析完把结果写回缓存。返回到缓存命中数（便于日志/测试判断缓存是否生效）。
func (rm *RepoMap) LoadSymbols(useCache bool) int {
	if rm == nil {
		return 0
	}
	var doc *cacheDoc
	if useCache {
		doc = loadCache(rm.Root)
		if doc == nil {
			doc = &cacheDoc{Version: cacheVersion, Root: rm.Root, Files: map[string]cacheEntry{}}
		}
	}
	hits := 0
	for i := range rm.Files {
		f := &rm.Files[i]
		if doc != nil {
			if e, ok := doc.Files[f.RelPath]; ok && e.Size == f.Size && e.Mtime == f.Mtime {
				f.Symbols, f.Lines = e.Symbols, e.Lines
				hits++
				continue
			}
		}
		src := readFileForSymbols(f.Path, f.Size)
		f.Lines = countLines(src)
		f.Symbols = SymbolsForFile(f.RelPath, f.Ext, src)
		if doc != nil {
			doc.Files[f.RelPath] = cacheEntry{
				Size: f.Size, Mtime: f.Mtime, Lines: f.Lines, Symbols: f.Symbols,
			}
		}
	}
	if doc != nil {
		// 顺手清理已不存在的文件条目，缓存文件不会无限长胖
		alive := make(map[string]bool, len(rm.Files))
		for i := range rm.Files {
			alive[rm.Files[i].RelPath] = true
		}
		for k := range doc.Files {
			if !alive[k] {
				delete(doc.Files, k)
			}
		}
		saveCache(rm.Root, doc)
	}
	return hits
}

// countLines 行数（空内容算 0）。
func countLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := 1
	for _, c := range src {
		if c == '\n' {
			n++
		}
	}
	if src[len(src)-1] == '\n' {
		n--
	}
	return n
}
