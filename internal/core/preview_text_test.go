package core

import (
	"strings"
	"testing"
)

// TestTextExcerptsReturnsStoredBodyForTextItems 覆盖 019 乙：文本类条目按 id 批量取正文节选源，
// 图片类无正文不回、不存在/非法 id 不回。
func TestTextExcerptsReturnsStoredBodyForTextItems(t *testing.T) {
	store := newTestLibraryStore(t)
	mdID := s5IngestInPlaceFile(t, store, "日记.md", []byte("# 标题\n\n正文第一行内容在这里。\n第二行。"))
	img := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if img == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}

	out := store.TextExcerpts([]string{mdID, img.ID, "a-999999", "bogus", ""})
	got, ok := out[mdID]
	if !ok {
		t.Fatalf("文本条目应有节选，got keys=%v", out)
	}
	if !strings.Contains(got, "正文第一行内容在这里") {
		t.Fatalf("节选应包含正文首段，got %q", got[:min(len(got), 80)])
	}
	if v, present := out[img.ID]; present && strings.TrimSpace(v) != "" {
		t.Fatalf("图片条目不应有正文节选，got %q", v[:min(len(v), 40)])
	}
	if _, present := out["a-999999"]; present {
		t.Fatal("不存在的条目不应出现在节选映射中")
	}
}
