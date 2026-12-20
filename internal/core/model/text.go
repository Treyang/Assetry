package model

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func mapOr[K comparable, V any](m map[K]V, k K, def V) V {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}

func TruncateUTF8Bytes(b []byte, maxLen int) string {
	if len(b) <= maxLen {
		return string(b)
	}
	cut := b[:maxLen]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut)
}

func IsSearchableTextKind(kind AssetKind) bool {
	return kind == AssetKindText || kind == AssetKindCode || kind == AssetKindWeb
}

func StripHTMLTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		if r == '<' {
			depth++
		} else if r == '>' && depth > 0 {
			depth--
		} else if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func ParseHTTPURL(raw string) (*url.URL, bool) {
	lower := strings.ToLower(raw)
	if (!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://")) || strings.ContainsAny(raw, " \t\r\n") {
		return nil, false
	}
	u, err := url.Parse(raw)
	return u, err == nil && u.Host != ""
}
