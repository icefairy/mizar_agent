package repo

// symbols.go —— 轻量符号抽取（文件内的函数/类型/类定义 + 行号区间）。
//
// 为什么需要：文件级地图只回答「项目有哪些文件」，模型还得挨个打开才知道
// 里面有什么。2026-11 的 AST-compressed 那篇论文实测：**签名 + 行号 + 按相关度
// 排序 + token 预算** 这一层最划算（2k token 下 file Acc@1 0.527，而函数片段 RAG
// 只有 0.380）——纯签名地图就够了，不需要 call graph（叠加反而负收益）。
//
// 取舍：
//   - Go 用 stdlib go/parser（零依赖、最准，能拿到 receiver 与类型名）；
//   - TS/JS/Python 用逐行正则（轻、够用，误差只是行号区间的尾巴）；
//   - 其它语言不抽（退化为文件级条目）。
//
// 只抽「顶层声明」：函数/方法/类型/类/接口/顶级常量变量，不抽局部变量。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Symbol 一个符号（顶层声明）。
type Symbol struct {
	Name string `json:"n"` // 名字（Go 方法带接收者基数，如 (*Agent).Run）
	Kind string `json:"k"` // func / method / type / class / interface / def / const / var
	Line int    `json:"l"` // 起始行（1-based）
	End  int    `json:"e"` // 结束行（近似）
	Sig  string `json:"s"` // 签名文本（单行，≤120 字符）
}

// maxSymFileSize 超过这个体积的文件不抽符号（生成物/压缩过的 JS 之类没意义）。
const maxSymFileSize = 512 * 1024

// maxSigLen 签名文本长度上限（输出预算友好）。
const maxSigLen = 120

// SymbolsForFile 抽取单个文件的符号；不支持的语言或不合适的文件返回 nil。
// src 为文件内容（调用方已读，避免二次 IO）。
func SymbolsForFile(relPath, ext string, src []byte) []Symbol {
	if len(src) == 0 || len(src) > maxSymFileSize {
		return nil
	}
	switch ext {
	case ".go":
		return goSymbols(relPath, src)
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return regexSymbols(src, jsPatterns)
	case ".py":
		return regexSymbols(src, pyPatterns)
	default:
		return nil
	}
}

// ── Go：go/parser ────────────────────────────────

func goSymbols(relPath string, src []byte) []Symbol {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, relPath, src, parser.SkipObjectResolution)
	if err != nil || f == nil {
		return nil
	}
	lines := lineIndex(src)
	var out []Symbol
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			kind := "func"
			name := decl.Name.Name
			if decl.Recv != nil && len(decl.Recv.List) > 0 {
				kind = "method"
				name = recvBase(decl.Recv.List[0].Type) + "." + name
			}
			start, end := posLines(fset, decl.Pos(), decl.End())
			out = append(out, Symbol{
				Name: name, Kind: kind, Line: start, End: end,
				Sig: signatureAt(lines, start),
			})
		case *ast.GenDecl:
			kind := strings.ToLower(decl.Tok.String()) // type / const / var / import
			if kind == "import" {
				continue
			}
			for _, sp := range decl.Specs {
				switch spec := sp.(type) {
				case *ast.TypeSpec:
					start, end := posLines(fset, spec.Pos(), spec.End())
					out = append(out, Symbol{
						Name: spec.Name.Name, Kind: "type", Line: start, End: end,
						Sig: signatureAt(lines, start),
					})
				case *ast.ValueSpec:
					start, end := posLines(fset, spec.Pos(), spec.End())
					for _, n := range spec.Names {
						if n.Name == "_" {
							continue
						}
						out = append(out, Symbol{
							Name: n.Name, Kind: kind, Line: start, End: end,
							Sig: signatureAt(lines, start),
						})
					}
				}
			}
		}
	}
	return out
}

// recvBase 把接收者类型化成一个基数：*Agent / Agent / *pkg.Agent → Agent。
func recvBase(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvBase(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.IndexExpr:
		return recvBase(t.X)
	case *ast.IndexListExpr:
		return recvBase(t.X)
	}
	return "?"
}

func posLines(fset *token.FileSet, start, end token.Pos) (int, int) {
	if !start.IsValid() {
		return 0, 0
	}
	s := fset.Position(start).Line
	e := s
	if end.IsValid() {
		e = fset.Position(end).Line
	}
	return s, e
}

// ── TS/JS/Python：逐行正则 ───────────────────────

type symPattern struct {
	re   *regexp.Regexp
	kind string
}

var jsPatterns = []symPattern{
	{regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)`), "func"},
	{regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`), "class"},
	{regexp.MustCompile(`^(?:export\s+)?interface\s+([A-Za-z_$][\w$]*)`), "interface"},
	{regexp.MustCompile(`^(?:export\s+)?type\s+([A-Za-z_$][\w$]*)\s*[=<]`), "type"},
	// 顶层 const/let/var 赋值（含箭头函数与普通常量；解构赋值不算）
	{regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=`), "const"},
}

var pyPatterns = []symPattern{
	{regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_]\w*)\s*\(`), "def"},
	{regexp.MustCompile(`^class\s+([A-Za-z_]\w*)`), "class"},
}

// regexSymbols 逐行匹配顶层声明（不缩进的行 = 顶层），并补上区间尾部。
func regexSymbols(src []byte, pats []symPattern) []Symbol {
	lines := strings.Split(string(src), "\n")
	var out []Symbol
	for i, raw := range lines {
		if raw == "" {
			continue
		}
		// 缩进的行 = 嵌套（方法/闭包），不算顶层符号
		if raw[0] == ' ' || raw[0] == '\t' {
			continue
		}
		line := strings.TrimRight(raw, "\r")
		for _, p := range pats {
			m := p.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			out = append(out, Symbol{
				Name: m[1], Kind: p.kind,
				Line: i + 1, End: i + 1, // 尾部稍后统一补齐
				Sig: clipSig(line),
			})
			break
		}
	}
	return fillEnds(out, len(lines))
}

// fillEnds 用「下一个符号的起始行 - 1」补区间尾部（无括号配对的近似解）。
func fillEnds(syms []Symbol, totalLines int) []Symbol {
	for i := range syms {
		if i+1 < len(syms) && syms[i+1].Line > syms[i].Line {
			syms[i].End = syms[i+1].Line - 1
		} else {
			syms[i].End = totalLines
		}
	}
	return syms
}

// ── 签名文本 ─────────────────────────────────────

// lineIndex 把源码切成行（保留原样，供按行号取签名）。
func lineIndex(src []byte) []string {
	lines := strings.Split(string(src), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	return lines
}

// signatureAt 从第 line 行（1-based）起取签名：粘到 `{` / `:` / `;` 或行号上限为止。
// 多行签名的 Go 函数（`func (a *Agent) Run(` 后换行）就靠这个拼回一行。
func signatureAt(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	var sb strings.Builder
	for i := line - 1; i < len(lines) && i < line+5; i++ {
		part := strings.TrimSpace(lines[i])
		if part == "" {
			break
		}
		// 收尾括号/花括号 = 上一条声明的结束（const 块里的 `)`），不属于签名的下一段
		if i > line-1 && (strings.HasPrefix(part, ")") || strings.HasPrefix(part, "}")) {
			break
		}
		// 到 `{` 就收尾（函数体/结构体开始）
		if idx := strings.IndexByte(part, '{'); idx >= 0 {
			sb.WriteString(strings.TrimSpace(part[:idx]))
			break
		}
		sb.WriteString(part)
		sb.WriteString(" ")
		if sb.Len() > maxSigLen*2 {
			break
		}
	}
	return clipSig(sb.String())
}

// clipSig 压空白 + 截断到 maxSigLen 字符（按 rune 截，避免把字截坏）。
func clipSig(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSuffix(s, "{")
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxSigLen {
		return string(r[:maxSigLen]) + "…"
	}
	return s
}

// IsTestFile 路径看起来是测试文件（打分时降权：测试通常不是改动的目标）。
func IsTestFile(relPath string) bool {
	base := strings.ToLower(filepath.Base(relPath))
	switch {
	case strings.HasSuffix(base, "_test.go"),
		strings.HasPrefix(base, "test_"), strings.HasSuffix(base, "_test.py"),
		strings.Contains(base, ".test."), strings.Contains(base, ".spec."),
		strings.HasSuffix(base, "_test.ts"), strings.HasSuffix(base, "_test.js"):
		return true
	}
	// 目录层面：__tests__ / test / tests / testdata / fixtures
	for _, seg := range strings.Split(filepath.ToSlash(strings.ToLower(relPath)), "/") {
		switch seg {
		case "__tests__", "test", "tests", "testdata", "fixtures", "e2e", "spec":
			return true
		}
	}
	return false
}

// readFileForSymbols 读文件内容（读不到就返回 nil，绝不报错中断扫描）。
func readFileForSymbols(path string, size int64) []byte {
	if size <= 0 || size > maxSymFileSize {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}
