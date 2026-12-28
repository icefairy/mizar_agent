package utils

// 文件类型嗅探（按头部魔数）。
//
// 用途：grep / read 这类「按文本处理」的工具在碰到图片、可执行文件、压缩包、
// Office 文档时应该直接跳过，而不是把几 MB 的乱码当成「一行」吐给模型
// （历史教训：grep 扫到 PNG 内容，产出 3.4MB / ≈98 万 token 的单条工具结果，
// 直接把上下文撑爆，还让压缩压不下去）。
//
// 判定顺序（与 git / file(1) 的直觉一致）：
//  1. 头部魔数 —— 认得出来就定性（图片/可执行/压缩包/文档…），这是最可靠的；
//  2. 认不出来时看前面有没有 NUL 字节 —— 有基本就是二进制（传统的 isBinary 启发式）；
//  3. 都不是 → 当文本处理（「认不出来就试 cat」：宁可多搜一个文本文件，
//     也别把真正的文本漏掉）。

import "strings"

// binaryMagic 魔数表：前缀 → 中文类型名。
// 只放「看到这几个字节就能确定不是文本」的，避免误判正常文本。
var binaryMagic = []struct {
	magic []byte
	name  string
}{
	{[]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, "PNG 图片"},
	{[]byte{0xFF, 0xD8, 0xFF}, "JPEG 图片"},
	{[]byte("GIF87a"), "GIF 图片"},
	{[]byte("GIF89a"), "GIF 图片"},
	{[]byte{'I', 'I', 0x2A, 0x00}, "TIFF 图片"},
	{[]byte{'M', 'M', 0x00, 0x2A}, "TIFF 图片"},
	{[]byte{0x00, 0x00, 0x01, 0x00}, "ICO 图标"},
	{[]byte("%PDF-"), "PDF 文档"},
	{[]byte{'P', 'K', 0x03, 0x04}, "ZIP 压缩包 / Office 文档（docx/xlsx/pptx）"},
	{[]byte{'P', 'K', 0x05, 0x06}, "ZIP 空压缩包"},
	{[]byte{0x1F, 0x8B}, "gzip 压缩包"},
	{[]byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}, "7z 压缩包"},
	{[]byte("Rar!"), "RAR 压缩包"},
	{[]byte{0xFD, '7', 'z', 'X', 'Z', 0x00}, "xz 压缩包"},
	{[]byte{0x7F, 'E', 'L', 'F'}, "ELF 可执行文件"},
	{[]byte{'M', 'Z'}, "Windows PE 可执行文件（.exe/.dll）"},
	{[]byte{0xCF, 0xFA, 0xED, 0xFE}, "Mach-O 可执行文件"},
	{[]byte{0xCE, 0xFA, 0xED, 0xFE}, "Mach-O 可执行文件"},
	{[]byte{0xFE, 0xED, 0xFA, 0xCE}, "Mach-O 可执行文件"},
	{[]byte("SQLite format 3\x00"), "SQLite 数据库"},
	{[]byte("OggS"), "Ogg 音视频"},
	{[]byte("fLaC"), "FLAC 音频"},
	{[]byte("ID3"), "MP3 音频"},
	{[]byte{0x1A, 0x45, 0xDF, 0xA3}, "Matroska/WebM 视频"},
	{[]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, "旧版 Office 文档（doc/xls/ppt）"},
	{[]byte{0xCA, 0xFE, 0xBA, 0xBE}, "Java class 文件"},
	{[]byte{0x00, 0x61, 0x73, 0x6D}, "WebAssembly 模块"},
	{[]byte("BZh"), "bzip2 压缩包"},
}

// binaryExt 扩展名兜底：魔数认不出来时才看（有些格式头部没有强特征）。
var binaryExt = map[string]string{
	".png": "PNG 图片", ".jpg": "JPEG 图片", ".jpeg": "JPEG 图片", ".gif": "GIF 图片",
	".bmp": "BMP 图片", ".webp": "WebP 图片", ".ico": "ICO 图标", ".tif": "TIFF 图片",
	".tiff": "TIFF 图片",
	".pdf":  "PDF 文档", ".doc": "旧版 Word 文档", ".xls": "旧版 Excel 文档", ".ppt": "旧版 PPT 文档",
	".zip": "ZIP 压缩包", ".gz": "gzip 压缩包", ".tgz": "gzip 压缩包", ".bz2": "bzip2 压缩包",
	".xz": "xz 压缩包", ".7z": "7z 压缩包", ".rar": "RAR 压缩包", ".jar": "JAR 包",
	".exe": "Windows 可执行文件", ".dll": "Windows 动态库", ".so": "共享库", ".dylib": "动态库",
	".o": "目标文件", ".a": "静态库", ".class": "Java class 文件", ".wasm": "WebAssembly 模块",
	".mp3": "MP3 音频", ".wav": "WAV 音频", ".flac": "FLAC 音频", ".ogg": "Ogg 音频",
	".mp4": "MP4 视频", ".mkv": "MKV 视频", ".mov": "MOV 视频", ".avi": "AVI 视频",
	".webm": "WebM 视频",
	".ttf":  "TrueType 字体", ".otf": "OpenType 字体", ".woff": "WOFF 字体", ".woff2": "WOFF2 字体",
	".db": "数据库文件", ".sqlite": "SQLite 数据库", ".pyc": "Python 字节码",
}

// SniffKind 按头部魔数识别常见二进制类型，返回中文类型名；认不出返回 ("", false)。
func SniffKind(head []byte) (string, bool) {
	for _, m := range binaryMagic {
		if !hasPrefix(head, m.magic) {
			continue
		}
		// "MZ" 前缀太短（普通文本也可能以 MZ 开头）：再要求头部有 NUL 才算可执行文件
		if string(m.magic) == "MZ" && !hasNUL(head) {
			continue
		}
		return m.name, true
	}
	// 常见图片魔数的补充判定（顺序敏感，放在上面表后避免与其它前缀冲突）
	if len(head) >= 12 && hasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WEBP" {
		return "WebP 图片", true
	}
	if len(head) >= 12 && hasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WAVE" {
		return "WAV 音频", true
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		return "MP4/MOV 视频", true
	}
	return "", false
}

// IsBinary 判断一份文件内容（至少给出头部若干字节）是不是二进制。
//
//   - 名字（可空）：扩展名兜底，只在魔数认不出来时生效；
//   - 头部魔数 → 是二进制；
//   - 头部 8KB 内有 NUL 字节 → 是二进制（git 用的传统启发式）；
//   - 都认不出来 → 当文本（让 grep/read 照常按文本处理，宁可多搜也不漏）。
func IsBinary(head []byte, name string) bool {
	if _, ok := SniffKind(head); ok {
		return true
	}
	if hasNUL(head) {
		return true
	}
	if name != "" {
		if _, ok := binaryExt[strings.ToLower(extOf(name))]; ok {
			// 扩展名说是二进制，但魔数认不出（可能是截断/改名的文件）：
			// 只有「不像文本」时才判二进制——先看有没有控制字符。
			if looksControlHeavy(head) {
				return true
			}
		}
	}
	return false
}

// KindName 返回可读的类型名（魔数 → 扩展名 → "未知类型"）。
func KindName(head []byte, name string) string {
	if k, ok := SniffKind(head); ok {
		return k
	}
	if name != "" {
		if k, ok := binaryExt[strings.ToLower(extOf(name))]; ok {
			return k
		}
	}
	return "未知类型"
}

func hasPrefix(b, prefix []byte) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range prefix {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

// hasNUL 头部里有没有 NUL 字节：文本文件（UTF-8/GBK/UTF-16 除外）不会有。
func hasNUL(b []byte) bool {
	for _, c := range b {
		if c == 0x00 {
			return true
		}
	}
	return false
}

// looksControlHeavy 控制字符（除 \t\n\r）占比过高 → 大概率是二进制。
func looksControlHeavy(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	ctrl := 0
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			ctrl++
		}
	}
	return float64(ctrl)/float64(len(b)) > 0.10
}

// extOf 取扩展名（含点，转小写由调用方处理）。
func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
