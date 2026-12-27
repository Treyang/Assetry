package facade

import (
	"context"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/ocrhelper"
)

// fakeHybridEmbedder 是查询向量计算的替身：embed(mode=text) 时按注入返回固定向量（或失败）。
type fakeHybridEmbedder struct {
	vec  []float32
	fail bool
}

func (c *fakeHybridEmbedder) Run(_ context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	if req.Op != ocrhelper.OCROpEmbed || req.Mode != ocrhelper.EmbedModeText {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeUnsupported, Error: "fakeHybridEmbedder 只处理 embed/text"}, nil
	}
	if c.fail {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeIO, Error: "fake 查询嵌入失败"}, nil
	}
	return ocrhelper.OCRHelperResult{
		Status: "ready", Vector: c.vec, Dim: len(c.vec), ModelKey: core.SwiftTextEmbeddingModelKey,
	}, nil
}

// seedHybridNotes 在夹具库内建 3 条收藏笔记并以手工向量种子（dim=3，文本端侧模型键）。
func seedHybridNotes(t *testing.T, f *fixture) (a, b, c string) {
	t.Helper()
	mk := func(title, body string) string {
		item, err := f.store.CreateCollectionNote(title, body, "", nil)
		if err != nil {
			t.Fatalf("建种子笔记失败: %v", err)
		}
		return item.ID
	}
	a = mk("花园里的猫", "橘猫在花园晒太阳，斑马图案的靠垫")
	b = mk("河边的狗", "金毛在河边散步，苹果园里有果香")
	c = mk("窗台的鸟", "麻雀停在窗台，兰花开得正盛")
	seed := func(id string, vec []float32) {
		if err := f.store.SetItemEmbedding(id, core.EmbeddingSpaceText, core.SwiftTextEmbeddingModelKey, vec, "seed-"+id); err != nil {
			t.Fatalf("写入种子向量失败: %v", err)
		}
	}
	seed(a, []float32{1, 0, 0})
	seed(b, []float32{0.9, 0.1, 0})
	seed(c, []float32{0, 0, 1})
	return a, b, c
}

func groupCoverIDs(groups []ItemGroupDTO) []string {
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.Cover.ID)
	}
	return out
}

func assertIDOrder(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s 应为 %v，实际 %v", what, want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s 应为 %v，实际 %v", what, want, got)
		}
	}
}

func TestHybridSearchSemanticReordersAndRecalls(t *testing.T) {
	f := newFixture(t)
	a, b, c := seedHybridNotes(t, f)
	f.store.SetOCRClient(&fakeHybridEmbedder{vec: []float32{1, 0, 0}})
	ctx := context.Background()

	// 纯关键词：只命中正文含「斑马」的 A。
	kw, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Query: "斑马", SearchMode: "keyword"})
	if err != nil {
		t.Fatalf("keyword Search 失败: %v", err)
	}
	assertIDOrder(t, "keyword 命中", groupCoverIDs(kw.Groups), []string{a})

	// 同一查询 hybrid：语义候选补齐 B、C，RRF(k=60) 后 A（关键词+向量双路第一）居首，B 次之、C 末位。
	hy, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Query: "斑马", SearchMode: "hybrid"})
	if err != nil {
		t.Fatalf("hybrid Search 失败: %v", err)
	}
	assertIDOrder(t, "hybrid 融合顺序", groupCoverIDs(hy.Groups), []string{a, b, c})
	if hy.Total != 3 {
		t.Fatalf("hybrid Total 应为 3，实际 %d", hy.Total)
	}

	// 关键词零命中时 hybrid 纯语义召回（查询词不在任何正文中）。
	none, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Query: "量子波动速写", SearchMode: "keyword"})
	if err != nil {
		t.Fatalf("keyword 零命中 Search 失败: %v", err)
	}
	if none.Total != 0 {
		t.Fatalf("keyword 零命中 Total 应为 0，实际 %d", none.Total)
	}
	sem, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Query: "量子波动速写", SearchMode: "hybrid"})
	if err != nil {
		t.Fatalf("hybrid 语义召回失败: %v", err)
	}
	assertIDOrder(t, "hybrid 纯语义召回顺序", groupCoverIDs(sem.Groups), []string{a, b, c})

	// hybrid 空查询走原关键词路径（全部条目），不计算查询向量也不报错。
	all, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Query: "", SearchMode: "hybrid"})
	if err != nil {
		t.Fatalf("hybrid 空查询失败: %v", err)
	}
	if all.Total == 0 {
		t.Fatal("hybrid 空查询应回落关键词全量路径，Total 不应为 0")
	}
}

func TestHybridSearchFallbackWhenEmbedUnavailable(t *testing.T) {
	f := newFixture(t)
	a, _, _ := seedHybridNotes(t, f)
	// 查询嵌入替身恒失败（模拟端侧模型不可用/离线）：hybrid 必须无缝回落关键词且不报错。
	f.store.SetOCRClient(&fakeHybridEmbedder{fail: true})
	resp, err := f.svc.Search(context.Background(), SearchRequest{Scope: "collections", ScopePinned: true, Query: "斑马", SearchMode: "hybrid"})
	if err != nil {
		t.Fatalf("hybrid 回落不应报错: %v", err)
	}
	assertIDOrder(t, "hybrid 回落关键词命中", groupCoverIDs(resp.Groups), []string{a})
}

func TestHybridSearchPaginationFollowsFusedOrder(t *testing.T) {
	f := newFixture(t)
	a, b, _ := seedHybridNotes(t, f)
	f.store.SetOCRClient(&fakeHybridEmbedder{vec: []float32{1, 0, 0}})
	page1, err := f.svc.Search(context.Background(), SearchRequest{Scope: "collections", ScopePinned: true, Query: "量子波动速写", SearchMode: "hybrid", Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("hybrid 第一页失败: %v", err)
	}
	assertIDOrder(t, "hybrid 第一页", groupCoverIDs(page1.Groups), []string{a, b})
	if page1.Total != 3 || page1.NextOffset != 2 {
		t.Fatalf("第一页 Total/NextOffset 应为 3/2，实际 %d/%d", page1.Total, page1.NextOffset)
	}
	page2, err := f.svc.Search(context.Background(), SearchRequest{Scope: "collections", ScopePinned: true, Query: "量子波动速写", SearchMode: "hybrid", Limit: 2, Offset: 2})
	if err != nil {
		t.Fatalf("hybrid 第二页失败: %v", err)
	}
	if len(page2.Groups) != 1 || page2.NextOffset != -1 {
		t.Fatalf("第二页应为 1 组且 NextOffset=-1，实际 %+v", page2)
	}
}

func TestGetSimilarItemsAndEmbeddingStatusFacade(t *testing.T) {
	f := newFixture(t)
	a, b, c := seedHybridNotes(t, f)
	ctx := context.Background()

	status, err := f.svc.GetEmbeddingStatus(ctx)
	if err != nil {
		t.Fatalf("GetEmbeddingStatus 失败: %v", err)
	}
	if status.Indexed != 3 || status.TextModel != core.SwiftTextEmbeddingModelKey || status.ImageModel != core.SwiftImageEmbeddingModelKey || status.Running {
		t.Fatalf("嵌入状态异常: %+v", status)
	}
	if status.Total != len(f.store.Items()) {
		t.Fatalf("Total 应等于库条目总数 %d，实际 %d", len(f.store.Items()), status.Total)
	}

	groups, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: a, Space: "text", Limit: 10})
	if err != nil {
		t.Fatalf("GetSimilarItems 失败: %v", err)
	}
	assertIDOrder(t, "相似素材（排除自身，B 最相似）", groupCoverIDs(groups), []string{b, c})

	// auto 对非图片条目走 text 空间，结果与显式 text 一致。
	auto, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: a, Space: "auto", Limit: 10})
	if err != nil {
		t.Fatalf("GetSimilarItems(auto) 失败: %v", err)
	}
	assertIDOrder(t, "auto 相似素材", groupCoverIDs(auto), []string{b, c})

	if _, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: a, Space: "bogus"}); err == nil {
		t.Fatal("非法 space 应报错")
	}
	if _, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: "a-999999", Space: "text"}); err == nil {
		t.Fatal("不存在的条目应报错")
	}
	if _, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{Space: "text"}); err == nil {
		t.Fatal("缺少 itemId 应报错")
	}
}

func TestRebuildEmbeddingsFacadeTriggersPump(t *testing.T) {
	f := newFixture(t)
	seedHybridNotes(t, f)
	triggers := 0
	svc := NewService(Options{
		Store:     f.store,
		RunOnMain: f.runner.runOnMain,
		Background: BackgroundHooks{
			TriggerEmbeddings: func() { triggers++ },
		},
		System: SystemHooks{
			OpenHandler:     func(string, string) error { return nil },
			ClipboardWriter: func(string) error { return nil },
		},
	})
	if err := svc.RebuildEmbeddings(context.Background()); err != nil {
		t.Fatalf("RebuildEmbeddings 失败: %v", err)
	}
	if triggers != 1 {
		t.Fatalf("重建后应触发嵌入泵 1 次，实际 %d", triggers)
	}
	status, err := svc.GetEmbeddingStatus(context.Background())
	if err != nil {
		t.Fatalf("重建后 GetEmbeddingStatus 失败: %v", err)
	}
	if status.Indexed != 0 {
		t.Fatalf("重建后 Indexed 应为 0，实际 %d", status.Indexed)
	}
}
