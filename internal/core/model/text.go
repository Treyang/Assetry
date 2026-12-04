package model

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// TruncateUTF8Bytes 把字节串截断到不超过 max，且不切断末尾的 UTF-8 多字节字符。
func TruncateUTF8Bytes(b []byte, max int) string {
	if len(b) <= max {
		return string(b)
	}
	cut := b[:max]
	// 回退到合法 UTF-8 边界（最多回退 3 字节）
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut)
}

// IsSearchableTextKind 判定哪些类型的正文会进入搜索。
func IsSearchableTextKind(kind AssetKind) bool {
	switch kind {
	case AssetKindText, AssetKindCode, AssetKindWeb:
		return true
	default:
		return false
	}
}

// StripHTMLTags 粗粒度去除 HTML 标签（仅用于搜索正文，不追求 DOM 级正确）。
func StripHTMLTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		if r == '<' {
			depth++
			continue
		}
		if r == '>' && depth > 0 {
			depth--
			continue
		}
		if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ParseHTTPURL 校验并返回规范的 http/https URL（拒绝含空白或缺少 host 的地址）。
func ParseHTTPURL(raw string) (*url.URL, bool) {
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return nil, false
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, false
	}
	return u, true
}
