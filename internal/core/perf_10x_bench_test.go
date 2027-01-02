package core

import (
	"assetry/internal/core/model"
	"context"
	"fmt"
	"testing"
	"time"
)

func buildPerfBenchStore10k(b *testing.B) *LibraryStore {
	b.Helper()
	store := NewLibraryStore()
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	exts := []string{".png", ".jpg", ".webp", ".pdf", ".md", ".mp4", ".svg", ".figma"}
	tagsPool := []string{"ui", "design", "reference", "architecture", "lighting", "material", "icon", "typography", "motion", "grid", "color", "layout"}
	kinds := []model.AssetKind{model.AssetKindImage, model.AssetKindImage, model.AssetKindImage, model.AssetKindDoc, model.AssetKindNote, model.AssetKindImage}
	items := make([]model.AssetItem, 10000)
	for i := range items {
		ext := exts[i%len(exts)]
		kind := kinds[i%len(kinds)]
		var tags []string
		if i%5 != 0 {
			tags = []string{tagsPool[i%len(tagsPool)], tagsPool[(i*3+1)%len(tagsPool)]}
		}
		var srcURL string
		var space model.ItemSpace = model.ItemSpaceMount
		var mountUID string = "01J00000000000000000000001"
		var mountID int64 = 1
		if i%20 == 0 {
			space = model.ItemSpaceCollection
			mountUID = ""
			mountID = 0
			srcURL = fmt.Sprintf("https://x.com/designer/status/%d", 1800000000000000000+int64(i/4))
		}
		items[i] = model.AssetItem{
			ID:        fmt.Sprintf("%d", i+1),
			UID:       fmt.Sprintf("01JPERF%020d", i+1),
			Title:     fmt.Sprintf("Assetry Reference Item %05d %s", i, tagsPool[i%len(tagsPool)]),
			Note:      fmt.Sprintf("Sample note for item %d with searchable keyword alpha", i),
			Kind:      kind,
			Ext:       ext,
			Tags:      tags,
			Space:     space,
			AssetTier: model.AssetTierAsset,
			MountID:   mountID,
			MountUID:  mountUID,
			SourceURL: srcURL,
			SizeBytes: int64((i%500)+1) * 1024,
			CreatedAt: baseTime.Add(time.Duration(i) * time.Minute),
			UpdatedAt: baseTime.Add(time.Duration(i) * time.Minute),
		}
	}
	store.baseItems = items
	store.invalidateSearchCache()
	return store
}

func BenchmarkFilterItemsView10k_AllNewest(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	q := model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterMaterials}, SortBy: "newest"}
	b.ResetTimer()
	for b.Loop() {
		got := store.FilterItemsView(q)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkFilterItemsView10k_NameAsc(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	q := model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterMaterials}, SortBy: "name_asc"}
	b.ResetTimer()
	for b.Loop() {
		got := store.FilterItemsView(q)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkFilterItemsView10k_TagAndExt(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	q := model.ItemQuery{
		Filter: model.SidebarFilter{Kind: model.FilterMaterials},
		Tags:   []string{"design"},
		Exts:   []string{".png", ".jpg"},
		SortBy: "newest",
	}
	b.ResetTimer()
	for b.Loop() {
		got := store.FilterItemsView(q)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkAllTagsWithCounts10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	b.ResetTimer()
	for b.Loop() {
		got := store.AllTagsWithCounts()
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkTagCounts10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	items := store.baseItems
	b.ResetTimer()
	for b.Loop() {
		got := TagCounts(items)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkAllExtCounts10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	b.ResetTimer()
	for b.Loop() {
		got := store.AllExtCounts()
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkExtCounts10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	items := store.baseItems
	b.ResetTimer()
	for b.Loop() {
		got := ExtCounts(items)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkGroupItems10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	items := store.baseItems
	b.ResetTimer()
	for b.Loop() {
		got := model.GroupItems(items)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkMemorySearch10k(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	q := model.ItemQuery{Text: "reference lighting", SortBy: "newest"}
	b.ResetTimer()
	for b.Loop() {
		store.searchCache = nil
		store.searchIdxCache = nil
		store.filterViewCache = nil
		got := store.FilterItemsView(q)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkFilterItemsView10k_ColdTagAndExt(b *testing.B) {
	store := buildPerfBenchStore10k(b)
	q := model.ItemQuery{
		Filter: model.SidebarFilter{Kind: model.FilterMaterials},
		Tags:   []string{"design"},
		Exts:   []string{".png", ".jpg"},
		SortBy: "newest",
	}
	b.ResetTimer()
	for b.Loop() {
		store.filterViewCache = nil
		got := store.FilterItemsView(q)
		if len(got) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkLoadAllItems3k(b *testing.B) {
	store := newTestLibraryStore(b)
	seedSearchBenchItems(b, store, 3000)
	for i := 0; i < 10; i++ {
		_, _ = store.dbExec("INSERT OR IGNORE INTO tags(name) VALUES (?)", fmt.Sprintf("bench-tag-%d", i))
	}
	_, _ = store.dbExec("INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT i.id, t.id FROM items i JOIN tags t ON (i.id + t.id) % 5 = 0")
	loc := *store.CurrentLocation
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		items, err := store.newDBStore().loadAllItems(ctx, loc)
		cancel()
		if err != nil || len(items) != 3000 {
			b.Fatalf("loadAllItems: len=%d err=%v", len(items), err)
		}
	}
}
