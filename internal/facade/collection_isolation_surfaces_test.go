package facade

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

// ageItemsAsRediscoverCandidates 在隔离临时库中把指定条目改为 60 天前创建且层级为 asset，
// 使其满足重发现候选条件（关闭库 → 改临时库文件 → 重新打开以重载内存视图）。
func ageItemsAsRediscoverCandidates(t *testing.T, f *fixture, uids ...string) {
	t.Helper()
	f.store.Close()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(f.hubDir, ".assetry", "hub.sqlite"), sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("打开临时测试库失败: %v", err)
	}
	old := time.Now().AddDate(0, 0, -60).UnixMilli()
	for _, uid := range uids {
		if _, err := db.Execute(ctx, "UPDATE items SET created_at = ?, asset_tier = 'asset' WHERE uid = ?", old, uid); err != nil {
			_ = db.Close()
			t.Fatalf("回拨创建时间失败: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关闭临时测试库失败: %v", err)
	}
	if err := f.store.OpenHub(f.hubDir); err != nil {
		t.Fatalf("重新打开临时测试库失败: %v", err)
	}
}

// TestCollectionsIsolatedFromSidebarCountsAndRecommendations 守卫收藏夹与资产库隔离的其余入口：
// 侧栏「无标签」计数、挂载计数、重发现与相似推荐均不得混入收藏帖及其绑定媒体。
func TestCollectionsIsolatedFromSidebarCountsAndRecommendations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	before, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("读取初始 Bootstrap 失败: %v", err)
	}
	mountCountBefore := map[string]int{}
	for _, m := range before.Mounts {
		mountCountBefore[m.UID] = m.ItemCount
	}

	post := seedCollectionPost(t, f, "777000222", "https://x.com/u/status/777000222", nil) // 无标签的收藏帖子图片
	note, err := f.svc.CreateNote(ctx, CreateNoteRequest{Title: "无标签收藏笔记", Body: "橘猫在花园晒太阳"})
	if err != nil {
		t.Fatalf("新建收藏笔记失败: %v", err)
	}

	after, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("读取 Bootstrap 失败: %v", err)
	}
	if after.Counts.Untagged != before.Counts.Untagged {
		t.Fatalf("侧栏「无标签」计数不应包含收藏夹内容: before=%d after=%d", before.Counts.Untagged, after.Counts.Untagged)
	}
	if after.Counts.Assets != before.Counts.Assets {
		t.Fatalf("侧栏精选计数不应包含收藏夹内容: before=%d after=%d", before.Counts.Assets, after.Counts.Assets)
	}
	for _, m := range after.Mounts {
		if m.ItemCount != mountCountBefore[m.UID] {
			t.Fatalf("挂载 %s 计数不应包含收藏夹内容: before=%d after=%d", m.Name, mountCountBefore[m.UID], m.ItemCount)
		}
	}

	// 相似推荐：资产库条目不得推荐收藏夹内容，收藏夹条目也不得推荐资产库内容
	asset := f.itemByRel(f.shelfUID, "note.md")
	seed := func(id string, vec []float32) {
		if err := f.store.SetItemEmbedding(id, core.EmbeddingSpaceText, core.SwiftTextEmbeddingModelKey, vec, "seed-"+id); err != nil {
			t.Fatalf("写入种子向量失败: %v", err)
		}
	}
	seed(asset.ID, []float32{1, 0, 0})
	seed(note.ID, []float32{0.99, 0.01, 0})
	seed(post.ID, []float32{0.98, 0.02, 0})

	fromAsset, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: asset.ID, Space: "text", Limit: 20})
	if err != nil {
		t.Fatalf("资产条目相似推荐失败: %v", err)
	}
	if groupContainsID(fromAsset, note.ID) || groupContainsID(fromAsset, post.ID) || len(collectionMediaLeaks(t, fromAsset)) > 0 {
		t.Fatalf("资产库条目的相似推荐不应包含收藏夹内容: %+v", groupCoverIDs(fromAsset))
	}
	fromCollection, err := f.svc.GetSimilarItems(ctx, SimilarItemsRequest{ItemID: note.ID, Space: "text", Limit: 20})
	if err != nil {
		t.Fatalf("收藏条目相似推荐失败: %v", err)
	}
	for _, g := range fromCollection {
		if g.Cover.Space != string(model.ItemSpaceCollection) {
			t.Fatalf("收藏夹条目的相似推荐不应包含资产库内容: %s space=%s", g.Cover.Title, g.Cover.Space)
		}
	}
	if !groupContainsID(fromCollection, post.ID) {
		t.Fatalf("收藏夹内部相似推荐应仍可命中同属收藏夹的相近条目: %+v", groupCoverIDs(fromCollection))
	}

	// 重发现：把收藏条目与一条资产都改成满足重发现条件，资产应出现、收藏夹内容不得出现
	ageItemsAsRediscoverCandidates(t, f, note.UID, post.UID, asset.UID)
	rediscovered, err := f.svc.GetRediscover(ctx, 50)
	if err != nil {
		t.Fatalf("读取重发现失败: %v", err)
	}
	if !groupContainsID(rediscovered, asset.ID) {
		t.Fatalf("测试前提：满足条件的资产应出现在重发现列表: %+v", groupCoverIDs(rediscovered))
	}
	if groupContainsID(rediscovered, post.ID) || groupContainsID(rediscovered, note.ID) || len(collectionMediaLeaks(t, rediscovered)) > 0 {
		t.Fatalf("重发现列表不应包含收藏夹内容: %+v", groupCoverIDs(rediscovered))
	}
}
