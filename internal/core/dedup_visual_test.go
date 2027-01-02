package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 032 视觉相似图去重与 3D 建模弱提示（M2）单测：
// 全部用真实可控 float32 向量矩阵与真实库/文件，不伪造扫描结果或跳过真实链路。

func visualVecPair(slot int, cos float64) ([]float32, []float32) {
	a, b := make([]float32, 8), make([]float32, 8)
	a[slot*2] = 1
	b[slot*2] = float32(cos)
	b[slot*2+1] = float32(math.Sqrt(1 - cos*cos))
	return a, b
}

func seedVisualVec(t *testing.T, store *LibraryStore, itemID string, vec []float32) {
	t.Helper()
	if err := store.SetItemEmbedding(itemID, EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, vec, "visual-"+itemID); err != nil {
		t.Fatalf("写入视觉种子向量失败: %v", err)
	}
}

func setVisualDims(t *testing.T, store *LibraryStore, uid string, w, h int) {
	t.Helper()
	item, ok := store.ItemByUID(uid)
	if !ok {
		t.Fatalf("找不到要设置分辩率的条目: %s", uid)
	}
	if _, err := store.dbExec(`UPDATE items SET pixel_w = ?, pixel_h = ? WHERE id = ?`, w, h, itemDBID(item)); err != nil {
		t.Fatalf("更新像素尺寸失败: %v", err)
	}
	if idx := store.findItemIndex(item.ID); idx >= 0 {
		store.baseItems[idx].PixelWidth, store.baseItems[idx].PixelHeight = w, h
	}
}

func (f *dedupFixture) ingestPNG(name, content string) model.AssetItem {
	f.t.Helper()
	return f.ingest(name, content)
}

func visualGroupHas(group VisualDedupGroup, uid string) bool {
	for _, item := range group.Items {
		if item.Item.UID == uid {
			return true
		}
	}
	return false
}

func findVisualGroup(groups []VisualDedupGroup, uid string) (VisualDedupGroup, bool) {
	for _, group := range groups {
		if visualGroupHas(group, uid) {
			return group, true
		}
	}
	return VisualDedupGroup{}, false
}

// TestScanVisualDuplicatesThresholdLedges 用可控 float32 向量验证 0.95 / 0.92 / 0.88 三挡阈值与默认值。
func TestScanVisualDuplicatesThresholdLedges(t *testing.T) {
	f := newDedupFixture(t)
	cosList := []float64{0.97, 0.935, 0.905, 0.85}
	var pairs [][2]model.AssetItem
	for i, cos := range cosList {
		a := f.ingestPNG(fmt.Sprintf("vis-%d-a.png", i), fmt.Sprintf("visual-png-payload-%d-a", i))
		b := f.ingestPNG(fmt.Sprintf("vis-%d-b.png", i), fmt.Sprintf("visual-png-payload-%d-b", i))
		va, vb := visualVecPair(i, cos)
		seedVisualVec(t, f.store, a.ID, va)
		seedVisualVec(t, f.store, b.ID, vb)
		pairs = append(pairs, [2]model.AssetItem{a, b})
	}

	strip, err := f.store.ScanVisualDuplicates(0.95)
	if err != nil {
		t.Fatalf("严格阈值扫描失败: %v", err)
	}
	if len(strip.ImageGroups) != 1 || !visualGroupHas(strip.ImageGroups[0], pairs[0][0].UID) || !visualGroupHas(strip.ImageGroups[0], pairs[0][1].UID) {
		t.Fatalf("严格 0.95 应只检出 0.97 这对，实际 %+v", strip.ImageGroups)
	}
	standard, err := f.store.ScanVisualDuplicates(0)
	if err != nil {
		t.Fatalf("默认阈值扫描失败: %v", err)
	}
	if math.Abs(standard.Threshold-0.92) > 0.001 {
		t.Fatalf("默认阈值应为 0.92，实际 %v", standard.Threshold)
	}
	if len(standard.ImageGroups) != 2 {
		t.Fatalf("默认 0.92 应检出 0.97 与 0.935 两对，实际 %d 对", len(standard.ImageGroups))
	}
	loose, err := f.store.ScanVisualDuplicates(0.88)
	if err != nil {
		t.Fatalf("宽松阈值扫描失败: %v", err)
	}
	if len(loose.ImageGroups) != 3 {
		t.Fatalf("宽松 0.88 应检出 0.97 / 0.935 / 0.905 三对，实际 %d 对", len(loose.ImageGroups))
	}
	if _, ok := findVisualGroup(loose.ImageGroups, pairs[3][0].UID); ok {
		t.Fatal("0.85 相似对不得被任何挡位误收")
	}
	if loose.Indexed != 8 || loose.Total != 8 {
		t.Fatalf("视觉索引进度应为 8 / 8，实际 %d / %d", loose.Indexed, loose.Total)
	}
	if _, err := f.store.ScanVisualDuplicates(0.5); err == nil {
		t.Fatal("非法阈值应被拒绝，不得静默回退")
	}
}

// TestScanVisualDuplicatesCapsGiantGroup 验证单组上限 12 项防滚雪球误聚。
func TestScanVisualDuplicatesCapsGiantGroup(t *testing.T) {
	f := newDedupFixture(t)
	items := make([]model.AssetItem, 0, 13)
	for i := range 13 {
		item := f.ingestPNG(fmt.Sprintf("cap-%d.png", i), fmt.Sprintf("visual-cap-payload-%d", i))
		seedVisualVec(t, f.store, item.ID, []float32{1, 0, 0, 0})
		items = append(items, item)
	}
	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(scan.ImageGroups) != 1 {
		t.Fatalf("13 个全相似图应聚成 1 组加 1 个落单，实际 %d 组", len(scan.ImageGroups))
	}
	if len(scan.ImageGroups[0].Items) != visualDedupMaxGroupSize {
		t.Fatalf("单组上限应为 %d，实际 %d", visualDedupMaxGroupSize, len(scan.ImageGroups[0].Items))
	}
	for _, group := range scan.ImageGroups {
		if len(group.Items) > visualDedupMaxGroupSize {
			t.Fatalf("任何组都不得超过上限: %d", len(group.Items))
		}
	}
}

// TestScanVisualDuplicatesExcludesCollectionsScreenshotsAndExactDuplicates 验证收藏夹、截屏与 031 精确重复不混入。
func TestScanVisualDuplicatesExcludesCollectionsScreenshotsAndExactDuplicates(t *testing.T) {
	f := newDedupFixture(t)
	a := f.ingestPNG("iso-a.png", "isolated-payload-a")
	b := f.ingestPNG("iso-b.png", "isolated-payload-b")
	seedVisualVec(t, f.store, a.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, b.ID, []float32{0.99, 0.14, 0})

	// 精确重复同 sha256 对（同内容两个真实图片文件）：虽给相似向量也不得重列。
	exA := f.ingestPNG("exact-1.png", "same-exact-image-payload")
	exB := f.ingestPNG("exact-2.png", "same-exact-image-payload")
	seedVisualVec(t, f.store, exA.ID, []float32{0, 1, 0})
	seedVisualVec(t, f.store, exB.ID, []float32{0, 1, 0})

	// 收藏夹绑定项：同向量不得进入视觉相似组。
	collections, ok := f.store.CollectionsMount()
	if !ok {
		t.Fatal("缺少内置收藏夹挂载")
	}
	collectionItem, err := f.store.insertItemRecord(ingest.ItemRecord{
		Item: model.AssetItem{
			Title: "收藏相似图", Kind: model.AssetKindImage, Space: model.ItemSpaceCollection,
			MountID: collections.ID, MountUID: collections.UID, Storage: "managed", RelativePath: "media/收藏相似图.png",
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		},
		Storage: "managed", RelPath: "media/收藏相似图.png", Name: "收藏相似图", Ext: ".png",
		Size: int64(len("isolated-payload-c")), Mtime: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatalf("写入收藏条目失败: %v", err)
	}
	if !f.store.IsCollectionBoundItem(collectionItem) {
		t.Fatal("收藏条目必须被 IsCollectionBoundItem 识别")
	}
	seedVisualVec(t, f.store, collectionItem.ID, []float32{1, 0, 0})

	// 截屏条目：同向量不得进入视觉相似组。
	shots, ok := f.store.ScreenshotsMount()
	if !ok {
		t.Fatal("缺少内置截屏挂载")
	}
	mustWriteFile(t, filepath.Join(shots.RootPath, "shot-visual.png"), "screensot-payload")
	if _, err := f.store.ReconcileMount(shots.UID); err != nil {
		t.Fatalf("扫描截屏目录失败: %v", err)
	}
	var shotID string
	for _, item := range f.store.Items() {
		if f.store.IsScreenshotItem(item) {
			shotID = item.ID
			break
		}
	}
	if shotID == "" {
		t.Fatal("应找到截屏条目")
	}
	seedVisualVec(t, f.store, shotID, []float32{1, 0, 0})

	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(scan.ImageGroups) != 1 {
		t.Fatalf("应只有 a/b 这一组视觉相似，实际 %d 组", len(scan.ImageGroups))
	}
	group := scan.ImageGroups[0]
	if !visualGroupHas(group, a.UID) || !visualGroupHas(group, b.UID) {
		t.Fatalf("视觉组应只含 a/b: %+v", group.Items)
	}
	for _, item := range group.Items {
		if item.Item.UID == exA.UID || item.Item.UID == exB.UID {
			t.Fatal("已被 031 精确重复覆盖的同 sha256 对不得重复出现在视觉相似组")
		}
		if item.Item.UID == collectionItem.UID || item.Item.ID == shotID {
			t.Fatal("收藏夹或截屏条目绝不允许进入视觉相似组")
		}
	}
}

// TestVisualDuplicateIgnoredPairsPersistAndUnignore 验证忽略对持久化到 meta、重开库仍生效与撤销后恢复检出。
func TestVisualDuplicateIgnoredPairsPersistAndUnignore(t *testing.T) {
	f := newDedupFixture(t)
	a := f.ingestPNG("ign-a.png", "ignored-pair-payload-a")
	b := f.ingestPNG("ign-b.png", "ignored-pair-payload-b")
	seedVisualVec(t, f.store, a.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, b.ID, []float32{0.97, 0.24, 0})
	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil || len(scan.ImageGroups) != 1 {
		t.Fatalf("初始应检出 1 组: %+v err=%v", scan, err)
	}
	if err := f.store.IgnoreDuplicatePair(a.UID, b.UID); err != nil {
		t.Fatalf("忽略相似对失败: %v", err)
	}
	if again, err := f.store.ScanVisualDuplicates(0.92); err != nil || len(again.ImageGroups) != 0 {
		t.Fatalf("忽略后重新扫描不得再出现该对: %+v err=%v", again, err)
	}
	// 核实确实写入 meta JSON 且键已规范排序。
	raw := queryText(t, f.store, `SELECT value FROM meta WHERE key = ?`, DedupIgnoredPairsMetaKey)
	if !strings.Contains(raw, "|") || !strings.Contains(raw, a.UID) || !strings.Contains(raw, b.UID) {
		t.Fatalf("meta[%s] 应存规范键 JSON，实际 %q", DedupIgnoredPairsMetaKey, raw)
	}
	// 重开库后仍生效（不升 V8，全在库内 meta）。
	root := f.store.CurrentLocation.RootPath
	f.store.Close()
	reopened := newVisualReopenStore(t, root)
	again, err := reopened.ScanVisualDuplicates(0.92)
	if err != nil || len(again.ImageGroups) != 0 {
		t.Fatalf("重开库后已忽略相似对仍不应出现: %+v err=%v", again, err)
	}
	pairs, err := reopened.ListIgnoredDuplicatePairs()
	if err != nil || len(pairs) != 1 {
		t.Fatalf("已忽略管理应列出 1 对: %+v err=%v", pairs, err)
	}
	if pairs[0].ATitle == "" || pairs[0].BTitle == "" || pairs[0].AUID == pairs[0].BUID {
		t.Fatalf("已忽略管理应带标题且规范排序: %+v", pairs[0])
	}
	if err := reopened.UnignoreDuplicatePair(a.UID, b.UID); err != nil {
		t.Fatalf("撤销忽略失败: %v", err)
	}
	if nextScan, err := reopened.ScanVisualDuplicates(0.92); err != nil || len(nextScan.ImageGroups) != 1 {
		t.Fatalf("撤销忽略后应重新检出该组: %+v err=%v", nextScan, err)
	}
}

// TestLinkVisualPairAsRelatedKeepsBothFilesAndIgnores 验证「保留两份并关联」不删文件、写衍生关系并记忽略。
func TestLinkVisualPairAsRelatedKeepsBothFilesAndIgnores(t *testing.T) {
	f := newDedupFixture(t)
	a := f.register("link-a.png", "link-payload-a")
	b := f.register("link-b.png", "link-payload-b")
	seedVisualVec(t, f.store, a.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, b.ID, []float32{0.96, 0.28, 0})
	if scan, err := f.store.ScanVisualDuplicates(0.92); err != nil || len(scan.ImageGroups) != 1 {
		t.Fatalf("前置应检出 1 组: %+v err=%v", scan, err)
	}
	result, err := f.store.LinkVisualPairAsRelated(a.UID, b.UID)
	if err != nil || result.Status != "linked" || !result.Ignored {
		t.Fatalf("保留两份并关联失败: %+v err=%v", result, err)
	}
	if _, ok := f.store.ItemByID(a.ID); !ok {
		t.Fatal("保留两份并关联绝不能删除前者")
	}
	if _, ok := f.store.ItemByID(b.ID); !ok {
		t.Fatal("保留两份并关联绝不能删除后者")
	}
	for _, name := range []string{"link-a.png", "link-b.png"} {
		if _, stErr := os.Stat(filepath.Join(f.mount.RootPath, name)); stErr != nil {
			t.Fatalf("保留两份并关联绝不能移动/删除任何原文件: %s %v", name, stErr)
		}
	}
	// 关系方向：from_uid=后者, to_uid=前者, kind=derived_from。
	sources, derived, err := f.store.RelationsForUID(a.UID)
	if err != nil {
		t.Fatalf("读取血缘失败: %v", err)
	}
	found := false
	for _, rel := range append(append([]model.ItemRelation{}, sources...), derived...) {
		if rel.FromUID == b.UID && rel.ToUID == a.UID && string(rel.Kind) == string(model.RelationDerivedFrom) {
			found = true
		}
	}
	if !found {
		t.Fatalf("应写入 item_relations(from=后者, to=前者, kind='derived_from'): %+v %+v", sources, derived)
	}
	if scan, err := f.store.ScanVisualDuplicates(0.92); err != nil || len(scan.ImageGroups) != 0 {
		t.Fatalf("保留两份并关联后应加入忽略列表避免反复提醒: %+v err=%v", scan, err)
	}
}

// TestVisualDuplicateRecommendationOrderAndMergeReuse 验证推荐保留顺序、视觉合并复用 031 链路，
// 且精确去重 PreviewDuplicateMerge 自身的 sha256/size 硬拒绝守卫绝不放宽。
func TestVisualDuplicateRecommendationOrderAndMergeReuse(t *testing.T) {
	f := newDedupFixture(t)
	// 推荐保留顺序：高分辨率优先于无损格式；资产树精选优先于一切。
	hiRes := f.ingestPNG("rank-hires.jpg", "rank-payload-high-resolution")
	loRes := f.ingestPNG("rank-lores.png", "rank-payload-low-resolution-extra-long")
	setVisualDims(t, f.store, hiRes.UID, 1600, 1200)
	setVisualDims(t, f.store, loRes.UID, 800, 600)
	seedVisualVec(t, f.store, hiRes.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, loRes.ID, []float32{0.98, 0.2, 0})
	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil || len(scan.ImageGroups) != 1 {
		t.Fatalf("推荐顺序前置应检出 1 组: %+v err=%v", scan, err)
	}
	if got := scan.ImageGroups[0].RecommendedKeepUID; got != hiRes.UID {
		t.Fatalf("推荐保留应优先分辨率更高的 %s，实际 %s", hiRes.UID, got)
	}
	// 同分辨率时无损原格式优先于 .jpg。
	sameA := f.ingestPNG("rank-same.jpg", "rank-same-size-a")
	sameB := f.ingestPNG("rank-same.png", "rank-same-size-longer-b")
	setVisualDims(t, f.store, sameA.UID, 1000, 800)
	setVisualDims(t, f.store, sameB.UID, 1000, 800)
	if sameA.SizeBytes == sameB.SizeBytes {
		t.Fatalf("测试前置：同分辨率两项字节大小应不同以测体积兜底")
	}
	seedVisualVec(t, f.store, sameA.ID, []float32{0, 1, 0})
	seedVisualVec(t, f.store, sameB.ID, []float32{0, 0.985, 0.172})
	scan2, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil {
		t.Fatalf("同分辨率扫描失败: %v", err)
	}
	var sameGroup VisualDedupGroup
	for _, g := range scan2.ImageGroups {
		if visualGroupHas(g, sameA.UID) {
			sameGroup = g
		}
	}
	if sameGroup.Key == "" {
		t.Fatal("应找到同分辨率视觉组")
	}
	if got := sameGroup.RecommendedKeepUID; got != sameB.UID {
		t.Fatalf("同分辨率下应优先无损/原格式 .png：want %s got %s", sameB.UID, got)
	}

	// 视觉合并复用：字节与大小都不同的相似图，精确去重必须拒绝，视觉预览/合并可用。
	keep := f.register("vmerge-keep.png", "visual-merge-content-keep")
	other := f.register("vmerge-dup.jpg", "visual-merge-content-different-size-extra")
	seedVisualVec(t, f.store, keep.ID, []float32{0, 0, 1})
	seedVisualVec(t, f.store, other.ID, []float32{0, 0, 0.99})
	f.store.AddTag(keep.ID, "主色")
	f.store.AddTag(other.ID, "新标签")
	f.store.UpdateNote(keep.ID, "第一句。")
	f.store.UpdateNote(other.ID, "第一句。\n差异句。")

	if _, err := f.store.PreviewDuplicateMerge(keep.ID, []string{other.ID}); err == nil {
		t.Fatal("031 精确去重必须继续硬拒绝 sha256/大小不一致的条目，绝不放宽")
	}
	plan, err := f.store.PreviewVisualDuplicateMerge(keep.ID, []string{other.ID})
	if err != nil || !plan.CanMerge {
		t.Fatalf("视觉合并预览应可用: %+v err=%v", plan, err)
	}
	if strings.Join(plan.MergedTags, "|") != "主色|新标签" || !strings.Contains(plan.MergedNote, "差异句。") {
		t.Fatalf("视觉合并必须复用标签并集与备注增量合并: %+v", plan)
	}
	if !plan.RequiresInPlaceConfirm {
		t.Fatal("库内原文件视觉合并仍须二次确认")
	}
	if res, err := f.store.MergeVisualDuplicateGroup(DuplicateMergeRequest{KeepID: keep.ID, RemoveIDs: []string{other.ID}}); err != nil || res.Status != "needs_confirm" {
		t.Fatalf("未确认时应返回 neets_confirm: %+v err=%v", res, err)
	}
	res, err := f.store.MergeVisualDuplicateGroup(DuplicateMergeRequest{KeepID: keep.ID, RemoveIDs: []string{other.ID}, ConfirmInPlace: true})
	if err != nil || res.Status != "performed" || res.Removed != 1 || !res.CanUndo {
		t.Fatalf("视觉合并应复用废纸篓与撤回链路: %+v err=%v", res, err)
	}
	if _, ok := f.store.ItemByID(other.ID); ok {
		t.Fatal("视觉合并后副本应移出资产库")
	}
	if _, stErr := os.Stat(filepath.Join(f.trash.root, "vmerge-dup.jpg")); stErr != nil {
		t.Fatalf("视觉合并副本文件应真实落在系统废纸篓: %v", stErr)
	}
	kept, _ := f.store.ItemByID(keep.ID)
	if !strings.Contains(kept.Note, "差异句。") || strings.Join(kept.Tags, "|") != "主色|新标签" {
		t.Fatalf("视觉合并后保留项应带上并入元数据: %+v", kept)
	}
	if undone := f.store.UndoLastDelete(); undone == nil || undone.UID != other.UID {
		t.Fatal("视觉合并应可用既有 ⌘Z 撤回恢复副本")
	}
}

// TestScanVisualDuplicatesSeparatesModelGroups 验证 3D 模型进入独立 modelGroups，不混入 imageGroups。
func TestScanVisualDuplicatesSeparatesModelGroups(t *testing.T) {
	f := newDedupFixture(t)
	imgA := f.ingestPNG("sep-img-a.png", "sep-image-payload-a")
	imgB := f.ingestPNG("sep-img-b.png", "sep-image-payload-b")
	m1 := f.register("model-one.glb", "glb-payload-one")
	m2 := f.register("model-two.blend", "blend-payload-two")
	seedVisualVec(t, f.store, imgA.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, imgB.ID, []float32{0.99, 0.14, 0})
	seedVisualVec(t, f.store, m1.ID, []float32{0, 1, 0})
	seedVisualVec(t, f.store, m2.ID, []float32{0, 0.99, 0.14})

	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(scan.ImageGroups) != 1 || len(scan.ModelGroups) != 1 {
		t.Fatalf("应各得 1 组图片与 1 组模型，实际图片 %d / 模型 %d", len(scan.ImageGroups), len(scan.ModelGroups))
	}
	for _, item := range scan.ImageGroups[0].Items {
		if visualDedupExtIsModel(item.Item.Ext) {
			t.Fatalf("3D 模型绝不得混入 imageGroups: %s", item.Item.Ext)
		}
	}
	for _, item := range scan.ModelGroups[0].Items {
		if !visualDedupExtIsModel(item.Item.Ext) {
			t.Fatalf("modelGroups 只可包含 3D 模型文件: %s", item.Item.Ext)
		}
	}
	if !visualGroupHas(scan.ModelGroups[0], m1.UID) || !visualGroupHas(scan.ModelGroups[0], m2.UID) {
		t.Fatal("modelGroups 应包含两个外观相近模型")
	}
}

// TestVisualIndexProgressAndReadOnlyRefusesWritable 验证索引进度诚实统计与只读库拒绝写入。
func TestVisualIndexProgressAndReadOnlyRefusesWritable(t *testing.T) {
	f := newDedupFixture(t)
	a := f.ingestPNG("idx-a.png", "index-payload-a")
	f.ingestPNG("idx-b.png", "index-payload-b")
	seedVisualVec(t, f.store, a.ID, []float32{1, 0, 0})
	scan, err := f.store.ScanVisualDuplicates(0.92)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if scan.Indexed != 1 || scan.Total != 2 || !scan.CanIndex {
		t.Fatalf("索引进度应如实为 1 / 2 且可补充: %+v", scan)
	}
	pending, err := f.store.RequestVisualEmbeddingIndex()
	if err != nil || pending != 1 {
		t.Fatalf("补充视觉索引应报告待补 1 张: pending=%d err=%v", pending, err)
	}
	f.store.IsLibraryReadOnly = true
	if _, err := f.store.RequestVisualEmbeddingIndex(); err == nil {
		t.Fatal("只读库应拒绝补充视觉索引写入")
	}
	if err := f.store.IgnoreDuplicatePair(a.UID, a.UID); err == nil {
		t.Fatal("只读库应拒绝忽略写入")
	}
	f.store.IsLibraryReadOnly = false
}

func newVisualReopenStore(t *testing.T, root string) *LibraryStore {
	t.Helper()
	s := NewLibraryStore()
	s.SetTrashService(newTempTrashService(t))
	s.SetNotifier(newRecordNotifier())
	s.SetClock(func() time.Time { return time.Now() })
	if err := s.OpenHub(root); err != nil {
		t.Fatalf("重开库失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestVisualDuplicateGroupsNeverEnterBulkSafeMerge 验证视觉相似组绝不进入「一键去重（安全项）」。
func TestVisualDuplicateGroupsNeverEnterBulkSafeMerge(t *testing.T) {
	f := newDedupFixture(t)
	a := f.ingestPNG("bulk-a.png", "bulk-payload-a")
	b := f.ingestPNG("bulk-b.png", "bulk-payload-b")
	seedVisualVec(t, f.store, a.ID, []float32{1, 0, 0})
	seedVisualVec(t, f.store, b.ID, []float32{0.97, 0.24, 0})
	if scan, err := f.store.ScanVisualDuplicates(0.92); err != nil || len(scan.ImageGroups) != 1 {
		t.Fatalf("前置应检出 1 组视觉相似图: %+v err=%v", scan, err)
	}
	result, err := f.store.MergeSafeDuplicates()
	if err != nil {
		t.Fatalf("一键去重失败: %v", err)
	}
	if result.Groups != 0 || result.Removed != 0 {
		t.Fatalf("视觉相似组绝不能进入一键去重: %+v", result)
	}
	if _, ok := f.store.ItemByID(a.ID); !ok {
		t.Fatal("一键去重绝不可删除视觉相似图")
	}
	if _, ok := f.store.ItemByID(b.ID); !ok {
		t.Fatal("一键去重绝不可删除视觉相似图")
	}
}

func benchBuildVisualGroups(b *testing.B, n int) {
	const dim = 512
	rng := rand.New(rand.NewSource(7))
	rows := make(map[int64][]float32, n)
	cands := make([]visualDedupCandidate, n)
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		vec := make([]float32, dim)
		if i > 0 && i%25 == 0 {
			prev := rows[int64(i)]
			var norm float64
			for j := range vec {
				vec[j] = prev[j]*0.96 + (rng.Float32()*2-1)*0.02
				norm += float64(vec[j]) * float64(vec[j])
			}
			inv := float32(1.0 / math.Sqrt(norm))
			for j := range vec {
				vec[j] *= inv
			}
		} else {
			var norm float64
			for j := range vec {
				vec[j] = rng.Float32()*2 - 1
				norm += float64(vec[j]) * float64(vec[j])
			}
			inv := float32(1.0 / math.Sqrt(norm))
			for j := range vec {
				vec[j] *= inv
			}
		}
		dbID := int64(i + 1)
		rows[dbID] = vec
		cands[i] = visualDedupCandidate{
			item: model.AssetItem{
				ID:          fmt.Sprintf("a-%d", dbID),
				UID:         fmt.Sprintf("01JVIS%021d", dbID),
				Title:       fmt.Sprintf("img-%05d.png", i),
				Kind:        model.AssetKindImage,
				Ext:         ".png",
				Space:       model.ItemSpaceMount,
				SizeBytes:   int64(1024 + i),
				PixelWidth:  1920,
				PixelHeight: 1080,
				CreatedAt:   baseTime.Add(time.Duration(i) * time.Second),
			},
			dbID: dbID,
			vec:  vec,
		}
	}
	m := testMatrix(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, rows)
	snap := &EmbeddingIndexSnapshot{
		matrices: map[embeddingMatrixKey]*embeddingMatrix{{space: EmbeddingSpaceImage, modelKey: SwiftImageEmbeddingModelKey}: m},
		imageKey: SwiftImageEmbeddingModelKey,
		total:    n,
	}
	store := NewLibraryStore()
	usage := dedupUsage{}
	ignored := map[string]bool{}
	b.ResetTimer()
	var sink []VisualDedupGroup
	for b.Loop() {
		sink = store.buildVisualGroups(cands, visualDedupDefaultThreshold, ignored, usage, snap)
	}
	if len(sink) == 0 {
		b.Fatal("expected non-empty visual groups")
	}
}

func BenchmarkBuildVisualGroups1k(b *testing.B) { benchBuildVisualGroups(b, 1000) }
func BenchmarkBuildVisualGroups3k(b *testing.B) { benchBuildVisualGroups(b, 3000) }
