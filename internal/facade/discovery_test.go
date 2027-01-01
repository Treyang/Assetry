package facade

import (
	"assetry/internal/core/model"
	"context"
	"testing"
	"time"
)

func TestSearchAttributes(t *testing.T) {
	now := time.Date(2027, 1, 3, 9, 0, 0, 0, time.Local)
	pic := model.AssetItem{Kind: model.AssetKindImage, PixelWidth: 1080, PixelHeight: 1920, Ext: ".png", SizeBytes: 2 << 20, DominantColors: []string{"#328044"}, CreatedAt: now.AddDate(0, -1, 0)}
	for _, q := range []string{"竖版素材", "9:16素材", "竖版 素材", "9:16", "９：１６", "1080×1920", "绿色图片", "上个月的 PNG", "1MB以上", "1080p"} {
		p := parseDiscovery(q, now)
		if p.text != "" || !p.matches(pic) {
			t.Errorf("%s 解析失败 %+v", q, p)
		}
	}
	for _, q := range []string{"横图", "16:9", "蓝色", "昨天", "4K", "PDF", "10MB以上"} {
		if parseDiscovery(q, now).matches(pic) {
			t.Errorf("误命中 %s", q)
		}
	}
	if p := parseDiscovery("9:16 树", now); p.text != "树" || !p.matches(pic) {
		t.Fatal(p)
	}
	if p := parseDiscovery("“绿色”", now); p.text != "绿色" || !p.literal {
		t.Fatal(p)
	}
	if parseDiscovery("竖版", now).matches(model.AssetItem{AspectRatio: 0.6}) {
		t.Fatal("未知尺寸不能猜测")
	}
}

func TestDiscoveryLabelIsolation(t *testing.T) {
	f := newFixture(t)
	a, b := f.itemByRel(f.shelfUID, "cover.png"), f.itemByRel(f.shelfUID, "prompt-shot.png")
	f.store.AddTag(a.ID, "UI")
	f.store.AddTag(b.ID, "树")
	if _, err := f.store.EditTag("aliases", "UI", "界面"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if err := f.store.SetItemEmbedding(id, "image", "vision", []float32{1, 0}, "v"); err != nil {
			t.Fatal(err)
		}
	}
	f.store.SetOCRClient(&fakeHybridEmbedder{fail: true})
	check := func(query, related string, want ...string) {
		t.Helper()
		r, err := f.svc.Search(context.Background(), SearchRequest{Query: query, RelatedTag: related, SearchMode: "hybrid"})
		if err != nil {
			t.Fatal(err)
		}
		assertIDOrder(t, query+related, groupCoverIDs(r.Groups), want)
	}
	detail, err := f.svc.GetItem(context.Background(), b.ID)
	if err != nil || !tagHas(detail.SuggestedTags, "UI") || tagHas(detail.Tags, "UI") {
		t.Fatalf("建议与正式关联异常 %v %v", detail.SuggestedTags, err)
	}
	check("#ui", "", a.ID)
	check("#界面", "", a.ID)
	check("#UI #树", "")
	check("设计", "")
	check("", "UI", b.ID)
	if _, err := f.store.EditTag("reject", "UI", b.ID); err != nil {
		t.Fatal(err)
	}
	check("", "UI")
	detail, err = f.svc.GetItem(context.Background(), b.ID)
	if err != nil || tagHas(detail.SuggestedTags, "UI") {
		t.Fatalf("拒绝的建议重复出现 %v %v", detail.SuggestedTags, err)
	}
	check("#UI", "", a.ID)
}
