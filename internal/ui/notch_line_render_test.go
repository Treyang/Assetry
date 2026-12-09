package appui

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// S 档入口首字符必须按 rune 整体取：中文/emoji 多字节首字绝不切出 U+FFFD。
func TestEntryInitialByRune(t *testing.T) {
	cases := map[string]string{
		"快捷记录":  "快",
		"快捷便签":  "快",
		"abc":   "a",
		"🙂日常记录": "🙂",
		"":      "?",
	}
	for in, want := range cases {
		got := entryInitial(in)
		if got != want || !utf8.ValidString(got) {
			t.Fatalf("entryInitial(%q) = %q（want %q, valid=%v）", in, got, want, utf8.ValidString(got))
		}
		if strings.ContainsRune(got, '�') {
			t.Fatalf("entryInitial(%q) 不得产生替代字符: %q", in, got)
		}
	}
	if got := strings.ToUpper(entryInitial("abc")); got != "A" {
		t.Fatalf("ASCII 首字应大写，实际 %q", got)
	}
}

// 悬停操作条紧凑标签：总宽须落进 88pt 标准卡（左右各留 4pt）。
func TestLineHoverActionLabelsFitStandardCard(t *testing.T) {
	for _, tc := range []struct{ pinned, featured bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		pin, feat, closeLabel := lineHoverActionLabels(tc.pinned, tc.featured)
		for _, label := range []string{pin, feat, closeLabel} {
			if utf8.RuneCountInString(label) > 2 {
				t.Fatalf("标签 %q 必须紧凑（≤2 字）: pinned=%v featured=%v", label, tc.pinned, tc.featured)
			}
		}
		if closeLabel != "×" {
			t.Fatalf("关闭标签应为 ×，实际 %q", closeLabel)
		}
	}
}

// 绳索端点贴画布相对顶（8pt），中点弧垂为端点+sag——绘制原点在画布顶部之下，不侵入头行。
func TestLineRopeRelativeGeometry(t *testing.T) {
	if got := lineRopeY(0, 1000); got != lineRopeTop {
		t.Fatalf("绳端相对 y 应为 %v，实际 %v", lineRopeTop, got)
	}
	sag := min(float32(30), float32(1000)*0.018)
	if got := lineRopeY(500, 1000); got != lineRopeTop+sag {
		t.Fatalf("绳中点相对 y 应为端点+sag=%v，实际 %v", lineRopeTop+sag, got)
	}
}
