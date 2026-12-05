package schema

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

// CorruptError 标记数据库损坏（区别于权限/加载失败等普通错误）。
type CorruptError struct {
	Detail string
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("数据库损坏: %s", e.Detail)
}

// NewCorruptError 构造一条数据库损坏错误。
func NewCorruptError(detail string) error {
	return &CorruptError{Detail: detail}
}

// sqliteConstraintCode 是 SQLITE_CONSTRAINT 的主结果码。
const sqliteConstraintCode = 19

// IsSQLiteUniqueConstraint 判断错误是否是指定列/索引上的唯一约束冲突。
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

// IsSQLiteRelPathUniqueConstraint 判断错误是否是条目路径唯一约束冲突
// （兼容 V1–V3 单列 items.rel_path 与 V4 表达式索引 idx_items_mount_rel_path）。
func IsSQLiteRelPathUniqueConstraint(err error) bool {
	if IsSQLiteUniqueConstraint(err, "items.rel_path") ||
		IsSQLiteUniqueConstraint(err, "idx_items_mount_rel_path") ||
		IsSQLiteUniqueConstraint(err, "index 'idx_items_mount_rel_path'") {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") && strings.Contains(err.Error(), "idx_items_mount_rel_path")
}

// NullableString 把空字符串转为 SQL NULL（如 link/note 的 storage 与 rel_path）。
func NullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// BuildFTSMatchQuery 把用户关键词拼成 FTS5 查询表达式：每个关键词一个短语，短语之间 AND。
// 返回 ok = false 表示至少一个关键词在分词后没有可检索 token（纯符号等），此时整句无法可靠命中。
func BuildFTSMatchQuery(keywords []string) (string, bool) {
	exprs := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		expr := BuildFTSMatchExpr(kw)
		if expr == "" {
			return "", false
		}
		exprs = append(exprs, expr)
	}
	if len(exprs) == 0 {
		return "", false
	}
	return strings.Join(exprs, " AND "), true
}

// BuildFTSMatchExpr 把单个用户关键词转成转义后的 FTS5 短语表达式：
// 中文按单字展开成连续短语（资产 → "资 产"），中英混排沿用同一分词（资产2026 → "资 产 2026"*），
// 末词为非中文时加前缀匹配（assets → "assets"*）。返回空字符串表示该词没有可检索 token。
func BuildFTSMatchExpr(kw string) string {
	tokens := make([]string, 0, 8)
	for _, raw := range strings.Fields(TokenizeForFTS(kw)) {
		escaped := strings.Fields(escapeFTSToken(raw))
		if len(escaped) == 0 {
			// 该片段只由 FTS 语法字符组成（如 ***）：正文里本来也没有对应 token，跳过即可
			continue
		}
		tokens = append(tokens, escaped...)
	}
	if len(tokens) == 0 {
		return ""
	}
	phrase := `"` + strings.Join(tokens, " ") + `"`
	if !isSingleCJKToken(tokens[len(tokens)-1]) {
		phrase += "*"
	}
	return phrase
}

// isSingleCJKToken 判断 token 是否为单个中文字符（TokenizeForFTS 保证中文 token 只有一个字）。
func isSingleCJKToken(token string) bool {
	runes := []rune(token)
	return len(runes) == 1 && model.IsCJKRune(runes[0])
}

// escapeFTSToken 把 FTS5 查词语法字符替换为空格，防止用户输入被解释成 FTS 语法（注入）。
// 引号与星号分别是短语边界与前缀操作符，必须在进入引号前剔除；
// 替换成空格而非直接删除，保证 a-b / C++ 这类词按正文的同一分词边界拆开。
func escapeFTSToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"', '*', '(', ')', ':', '^', '-', '+', '{', '}':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// EscapeLikePattern 转义 LIKE 模式里的通配符与转义符本身（配合 ESCAPE 使用）。
func EscapeLikePattern(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '%', '_':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SingleRuneKeyword 判断是否为「单字查询」：只有一个关键词且只有一个字符。
func SingleRuneKeyword(keywords []string) (string, bool) {
	if len(keywords) != 1 {
		return "", false
	}
	kw := strings.TrimSpace(keywords[0])
	if utf8.RuneCountInString(kw) != 1 {
		return "", false
	}
	return kw, true
}
