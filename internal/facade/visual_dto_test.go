package facade

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildItemQueryColorsSortAndHybridFallback(t *testing.T) {
	q, err := buildItemQuery(SearchRequest{
		Query: "海", Colors: []string{"#FF0000", " #00ff00 "}, SortBy: "size_desc", SearchMode: "hybrid",
	})
	if err != nil {
		t.Fatalf("hybrid 应安全回落关键词路径: %v", err)
	}
	if len(q.Colors) != 2 || q.SortBy != "size_desc" {
		t.Fatalf("Colors/SortBy 未透传: %+v", q)
	}
	if _, err := buildItemQuery(SearchRequest{SortBy: "random"}); err == nil {
		t.Fatal("非法 SortBy 应报错")
	}
	if _, err := buildItemQuery(SearchRequest{SearchMode: "semantic"}); err == nil {
		t.Fatal("非法 SearchMode 应报错")
	}
}

func TestSearchCacheKeyIncludesColorsAndSort(t *testing.T) {
	base := SearchRequest{Query: "a"}
	withColor := base
	withColor.Colors = []string{"#ff0000"}
	withSort := base
	withSort.SortBy = "oldest"
	k0, k1, k2 := searchReqCacheKey(base), searchReqCacheKey(withColor), searchReqCacheKey(withSort)
	if k0 == k1 || k0 == k2 || k1 == k2 {
		t.Fatal("Colors/SortBy 必须进入缓存键，避免串话")
	}
}

func TestItemSummaryDTOVisualFieldsJSON(t *testing.T) {
	dto := ItemSummaryDTO{ID: "a-1", BlurHash: "L00000", DominantColors: []string{"#ff0000"}}
	data, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, key := range []string{"\"blurhash\":\"L00000\"", "\"dominantColors\":[\"#ff0000\"]"} {
		found := false
		for i := 0; i+len(key) <= len(s); i++ {
			if s[i:i+len(key)] == key {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("DTO JSON 缺少 %s: %s", key, s)
		}
	}
	empty, _ := json.Marshal(ItemSummaryDTO{ID: "a-2"})
	if string(empty) != "{\"id\":\"a-2\",\"uid\":\"\",\"title\":\"\",\"kind\":\"\",\"ext\":\"\",\"sizeBytes\":0,\"pixelWidth\":0,\"pixelHeight\":0,\"aspectRatio\":0,\"mountUid\":\"\",\"space\":\"\",\"assetTier\":\"\",\"tierLocked\":false,\"sourceUrl\":\"\",\"createdAt\":\"\",\"updatedAt\":\"\",\"mediaUrl\":\"\",\"thumbUrl\":\"\",\"ocrStatus\":\"\",\"missing\":false}" {
		t.Fatalf("无视觉数据时新字段应省略（向后兼容）: %s", empty)
	}
}

// TestTruncatePreviewText 覆盖 019 富占位节选：空白收口、按 rune 截断加省略号。
func TestTruncatePreviewText(t *testing.T) {
	if got := truncatePreviewText("  短文本  ", 300); got != "短文本" {
		t.Fatalf("短文本应原样收口，got %q", got)
	}
	long := ""
	for i := 0; i < 400; i++ {
		long += "字"
	}
	got := truncatePreviewText(long, 300)
	if r := []rune(got); len(r) != 301 || r[300] != '…' {
		t.Fatalf("长文本应截为 300 字加省略号，got %d runes", len(r))
	}
	data, err := json.Marshal(ItemSummaryDTO{ID: "a-9", PreviewText: "节选"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"previewText":"节选"`) {
		t.Fatalf("PreviewText 应进 JSON: %s", data)
	}
}

func TestPreferencesDTOVisualFieldsJSON(t *testing.T) {
	off := false
	density := 0.75
	dto := PreferencesDTO{ThemeMode: "dark", GridView: "list", GridDensity: &density, ShowCardTitles: &off, ThemePreset: "sage"}
	data, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, key := range []string{"\"themeMode\":\"dark\"", "\"gridView\":\"list\"", "\"gridDensity\":0.75", "\"showCardTitles\":false", "\"themePreset\":\"sage\""} {
		found := false
		for i := 0; i+len(key) <= len(s); i++ {
			if s[i:i+len(key)] == key {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("PreferencesDTO JSON 缺少 %s: %s", key, s)
		}
	}
}
