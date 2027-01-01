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

func TestFilterByTagRulesAndCacheKey(t *testing.T) {
	items := []model.AssetItem{
		{ID: "A", Tags: []string{"大头照", "DeepSeek"}},
		{ID: "B", Tags: []string{"DeepSeek"}},
		{ID: "C", Tags: []string{"大头照", "千问", "废稿"}},
	}
	got := filterByTagRules(items, []string{"大头照"}, []string{"DeepSeek", "千问", "Claude", "OpenAI"}, []string{"废稿"})
	if len(got) != 1 || got[0].ID != "A" {
		t.Fatalf("AI 大头照规则应仅命中 A，实际: %+v", got)
	}
	// 空槽与仅含空白字符串不限制结果。
	all := filterByTagRules(items, []string{"  "}, []string{""}, []string{" "})
	if len(all) != 3 {
		t.Fatalf("空/空白槽应放行全部条目，实际: %d", len(all))
	}
	// 仅 ANY / 仅 NOT 也须生效。
	anyOnly := filterByTagRules(items, nil, []string{"千问"}, nil)
	if len(anyOnly) != 1 || anyOnly[0].ID != "C" {
		t.Fatalf("仅 ANY=[千问] 应命中 C，实际: %+v", anyOnly)
	}
	notOnly := filterByTagRules(items, nil, nil, []string{"废稿"})
	if len(notOnly) != 2 {
		t.Fatalf("仅 NOT=[废稿] 应命中 2 项，实际: %d", len(notOnly))
	}
	// 缓存键应顺序无关且隔离不同 TagsAny / TagsNot 组合。
	k1 := searchReqCacheKey(SearchRequest{Tags: []string{"大头照"}, TagsAny: []string{"千问", "DeepSeek", "千问"}, TagsNot: []string{"废稿"}})
	k2 := searchReqCacheKey(SearchRequest{Tags: []string{"大头照"}, TagsAny: []string{"DeepSeek", "千问"}, TagsNot: []string{"废稿"}})
	k3 := searchReqCacheKey(SearchRequest{Tags: []string{"大头照"}, TagsAny: []string{"DeepSeek"}, TagsNot: []string{"废稿"}})
	k4 := searchReqCacheKey(SearchRequest{Tags: []string{"大头照"}, TagsAny: []string{"DeepSeek", "千问"}, TagsNot: []string{"草稿"}})
	if k1 != k2 {
		t.Fatalf("缓存键应对 TagsAny 去重排序无关: %q != %q", k1, k2)
	}
	if k1 == k3 || k1 == k4 {
		t.Fatalf("不同 TagsAny / TagsNot 组合缓存键必须不同: k1=%q k3=%q k4=%q", k1, k3, k4)
	}
}

func TestSearchTagRulesViaDiscover(t *testing.T) {
	f := newFixture(t)
	a := f.itemByRel(f.shelfUID, "cover.png")
	b := f.itemByRel(f.shelfUID, "prompt-shot.png")
	c := f.itemByRel(f.shelfUID, "note.md")
	f.store.AddTag(a.ID, "大头照")
	f.store.AddTag(a.ID, "DeepSeek")
	f.store.AddTag(b.ID, "DeepSeek")
	f.store.AddTag(c.ID, "大头照")
	f.store.AddTag(c.ID, "千问")
	f.store.AddTag(c.ID, "废稿")
	if _, err := f.store.EditTag("aliases", "DeepSeek", "DS"); err != nil {
		t.Fatal(err)
	}

	assertMatch := func(name string, req SearchRequest, want ...string) {
		t.Helper()
		resp, err := f.svc.Search(context.Background(), req)
		if err != nil {
			t.Fatalf("%s 检索失败: %v", name, err)
		}
		got := groupCoverIDs(resp.Groups)
		if len(got) != len(want) {
			t.Fatalf("%s 数量不符: got=%v want=%v", name, got, want)
		}
		for _, id := range want {
			if !tagHas(got, id) {
				t.Fatalf("%s 缺少期望条目 %s: got=%v", name, id, got)
			}
		}
	}

	assertMatch("AI 大头照三槽组合", SearchRequest{
		Scope:   "all",
		Tags:    []string{"大头照"},
		TagsAny: []string{"DeepSeek", "千问", "Claude", "OpenAI"},
		TagsNot: []string{"废稿"},
	}, a.ID)

	assertMatch("别名进入 ANY 槽", SearchRequest{
		Scope:   "all",
		Tags:    []string{"大头照"},
		TagsAny: []string{"DS"},
		TagsNot: []string{"废稿"},
	}, a.ID)

	assertMatch("仅 ANY 槽（无 Query / Tags）", SearchRequest{
		Scope:   "all",
		TagsAny: []string{"千问"},
	}, c.ID)

	assertMatch("仅 NOT 槽（排除废稿）", SearchRequest{
		Scope:   "all",
		TagsNot: []string{"废稿"},
	}, func() []string {
		resp, err := f.svc.Search(context.Background(), SearchRequest{Scope: "all"})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, id := range groupCoverIDs(resp.Groups) {
			if id != c.ID {
				out = append(out, id)
			}
		}
		return out
	}()...)
}
