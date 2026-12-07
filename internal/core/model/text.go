package model

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

func TruncateUTF8Bytes(b []byte, max int) string {
	if len(b) <= max {
		return string(b)
	}
	cut := b[:max]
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
		switch {
		case r == '<':
			depth++
		case r == '>' && depth > 0:
			depth--
		case depth == 0:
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
