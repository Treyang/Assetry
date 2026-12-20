package schema

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

type CorruptError struct{ Detail string }

func (e *CorruptError) Error() string     { return fmt.Sprintf("数据库损坏: %s", e.Detail) }
func NewCorruptError(detail string) error { return &CorruptError{Detail: detail} }

const sqliteConstraintCode = 19

func IsSQLiteUniqueConstraint(err error, contains string) bool {
	if err == nil {
		return false
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqliteConstraintCode {
		return contains == "" || strings.Contains(sqliteErr.Message, contains)
	}
	return contains != "" && strings.Contains(err.Error(), "UNIQUE constraint failed: "+contains)
}

func IsSQLiteRelPathUniqueConstraint(err error) bool {
	return IsSQLiteUniqueConstraint(err, "items.rel_path") ||
		IsSQLiteUniqueConstraint(err, "idx_items_mount_rel_path") ||
		IsSQLiteUniqueConstraint(err, "index 'idx_items_mount_rel_path'") ||
		(err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") && strings.Contains(err.Error(), "idx_items_mount_rel_path"))
}

func NullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func BuildFTSMatchQuery(keywords []string) (string, bool) {
	exprs := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		expr := BuildFTSMatchExpr(kw)
		if expr == "" {
			return "", false
		}
		exprs = append(exprs, expr)
	}
	return strings.Join(exprs, " AND "), len(exprs) > 0
}

func BuildFTSMatchExpr(kw string) string {
	var tokens []string
	for _, raw := range strings.Fields(TokenizeForFTS(kw)) {
		tokens = append(tokens, strings.Fields(strings.Map(func(r rune) rune {
			if strings.ContainsRune(`"*():^-+{}`, r) {
				return ' '
			}
			return r
		}, raw))...)
	}
	if len(tokens) == 0 {
		return ""
	}
	phrase := `"` + strings.Join(tokens, " ") + `"`
	if r := []rune(tokens[len(tokens)-1]); len(r) != 1 || !model.IsCJKRune(r[0]) {
		phrase += "*"
	}
	return phrase
}

func EscapeLikePattern(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func SingleRuneKeyword(keywords []string) (string, bool) {
	if len(keywords) == 1 {
		if kw := strings.TrimSpace(keywords[0]); utf8.RuneCountInString(kw) == 1 {
			return kw, true
		}
	}
	return "", false
}
