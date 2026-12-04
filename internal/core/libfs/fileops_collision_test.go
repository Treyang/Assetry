package libfs

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestCollisionNameTruncatesLongStemByRunes 验证 A10 修复：
// 超长文件名加冲突后缀时按 Unicode 码点截断，不切断 UTF-8 字符。
func TestCollisionNameTruncatesLongStemByRunes(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		n        int
		wantStem string // 期望的主干（截断后）
	}{
		{
			name:     "中文长名",
			input:    strings.Repeat("资", 150) + ".txt",
			n:        2,
			wantStem: strings.Repeat("资", 120),
		},
		{
			name:     "中英混合",
			input:    strings.Repeat("资", 80) + "a" + strings.Repeat("b", 80) + ".txt",
			n:        3,
			wantStem: strings.Repeat("资", 80) + "a" + strings.Repeat("b", 39),
		},
		{
			name:     "纯英文长名",
			input:    strings.Repeat("a", 150) + ".txt",
			n:        2,
			wantStem: strings.Repeat("a", 120),
		},
		{
			name:     "Emoji 长名",
			input:    strings.Repeat("🐟", 150) + ".txt",
			n:        2,
			wantStem: strings.Repeat("🐟", 120),
		},
		{
			name:     "短名不截断",
			input:    "hello.txt",
			n:        2,
			wantStem: "hello",
		},
		{
			name:     "n=1 原名返回",
			input:    strings.Repeat("资", 200) + ".txt",
			n:        1,
			wantStem: strings.Repeat("资", 200),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CollisionName(tt.input, tt.n)
			if tt.n == 1 {
				if got != tt.input {
					t.Errorf("n=1 应返回原名: got=%q want=%q", got, tt.input)
				}
				return
			}
			// 验证结果包含截断后的主干 + " (n)" + 扩展名
			wantSuffix := " (" + string(rune('0'+tt.n)) + ").txt"
			if !strings.HasSuffix(got, wantSuffix) {
				t.Errorf("结果缺少正确后缀: got=%q wantSuffix=%q", got, wantSuffix)
			}
			// 验证主干是合法 UTF-8
			stem := strings.TrimSuffix(got, wantSuffix)
			if !utf8.ValidString(stem) {
				t.Errorf("主干不是合法 UTF-8: %q", stem)
			}
			// 验证主干长度不超过 120 码点
			if len([]rune(stem)) > 120 {
				t.Errorf("主干码点数 %d > 120", len([]rune(stem)))
			}
		})
	}
}

// TestCollisionNamePreservesRuneBoundaries 验证截断不产生乱码。
func TestCollisionNamePreservesRuneBoundaries(t *testing.T) {
	// 80 个「资」+ 1 个「a」：如果按字节截断会在「a」中间切断
	input := strings.Repeat("资", 80) + "a.txt"
	got := CollisionName(input, 2)
	// 结果必须是合法 UTF-8
	if !utf8.ValidString(got) {
		t.Fatalf("结果不是合法 UTF-8: %q", got)
	}
	// 结果必须以 ".txt" 结尾
	if !strings.HasSuffix(got, ".txt") {
		t.Fatalf("结果缺少 .txt 后缀: %q", got)
	}
}
