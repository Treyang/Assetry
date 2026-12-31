package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

// dedupFixture 是一套真实的 Hub 库：一个可写挂载、一个只读挂载与测试专属废纸篓。
type dedupFixture struct {
	t        *testing.T
	store    *LibraryStore
	mount    model.Mount
	readonly model.Mount
	trash    *tempTrashService
}

func newDedupFixture(t *testing.T) *dedupFixture {
	t.Helper()
	base := t.TempDir()
	store := NewLibraryStore()
	trash := newTempTrashService(t)
	store.SetTrashService(trash)
	store.SetNotifier(newRecordNotifier())
	store.SetClock(func() time.Time { return time.Now() })
	if err := store.OpenHub(filepath.Join(base, "hub")); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	mountDir, readonlyDir := filepath.Join(base, "素材库"), filepath.Join(base, "只读参考")
	for _, dir := range []string{mountDir, readonlyDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建挂载目录失败: %v", err)
		}
	}
	mount, err := store.AddMount(mountDir, AddMountOptions{DisplayName: "素材库", Capability: model.MountCapabilityReadWrite})
	if err != nil {
		t.Fatalf("挂载素材库失败: %v", err)
	}
	readonly, err := store.AddMount(readonlyDir, AddMountOptions{DisplayName: "只读参考", Capability: model.MountCapabilityReadOnly})
	if err != nil {
		t.Fatalf("挂载只读参考失败: %v", err)
	}
	return &dedupFixture{t: t, store: store, mount: mount, readonly: readonly, trash: trash}
}

func mustWriteFile(t *testing.T, abs, content string) string {
	t.Helper()
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatalf("写入 %s 失败: %v", abs, err)
	}
	return abs
}

// register 在可写挂载里写入真实文件并按挂载登记（in_place、sha256 留空，交给扫描补算）。
func (f *dedupFixture) register(name, content string) model.AssetItem {
	f.t.Helper()
	mustWriteFile(f.t, filepath.Join(f.mount.RootPath, name), content)
	items, err := f.store.RegisterMountFiles(f.mount.UID, []string{name}, nil)
	if err != nil {
		f.t.Fatalf("登记挂载文件 %s 失败: %v", name, err)
	}
	if len(items) != 1 {
		f.t.Fatalf("登记 %s 应返回 1 条，实际 %d", name, len(items))
	}
	return items[0]
}

// registerReadOnly 在只读挂载里写入文件并对账登记（只读挂载不允许写入类登记）。
func (f *dedupFixture) registerReadOnly(name, content string) model.AssetItem {
	f.t.Helper()
	mustWriteFile(f.t, filepath.Join(f.readonly.RootPath, name), content)
	if _, err := f.store.ReconcileMount(f.readonly.UID); err != nil {
		f.t.Fatalf("对账只读挂载失败: %v", err)
	}
	for _, item := range f.store.Items() {
		if item.MountUID == f.readonly.UID && item.RelativePath == name {
			return item
		}
	}
	f.t.Fatalf("对账后找不到只读条目 %s", name)
	return model.AssetItem{}
}

func (f *dedupFixture) ingest(name, content string) model.AssetItem {
	f.t.Helper()
	src := mustWriteFile(f.t, filepath.Join(f.t.TempDir(), name), content)
	created := f.store.IngestFiles([]string{src}, false)
	if len(created) != 1 {
		f.t.Fatalf("收容 %s 应成功 1 项，实际 %d", name, len(created))
	}
	return created[0]
}

func (f *dedupFixture) dbSha(id string) string {
	f.t.Helper()
	item, ok := f.store.ItemByID(id)
	if !ok {
		f.t.Fatalf("找不到条目 %s", id)
	}
	rows, err := f.store.dbQuery(`SELECT COALESCE(sha256, '') FROM items WHERE id = ?`, itemDBID(item))
	if err != nil || len(rows.Values) == 0 {
		f.t.Fatalf("读取条目 sha256 失败: %v", err)
	}
	return rowStr(rows.Values[0], 0)
}

func findDedupGroup(t *testing.T, scan DedupScanResult, uid string) DedupGroup {
	t.Helper()
	for _, group := range scan.Groups {
		for _, item := range group.Items {
			if item.Item.UID == uid {
				return group
			}
		}
	}
	t.Fatalf("扫描结果里找不到条目 %s 所在的重复组", uid)
	return DedupGroup{}
}

func groupUIDs(group DedupGroup) []string {
	out := make([]string, 0, len(group.Items))
	for _, item := range group.Items {
		out = append(out, item.Item.UID)
	}
	return out
}

// TestScanExactDuplicatesHashesMissingShaAndIgnoresSameSizeDifferentContent 验证两阶段扫描：
// 空 sha256 的 in_place 文件被补算并回填，同 size 不同内容不误判为重复。
func TestScanExactDuplicatesHashesMissingShaAndIgnoresSameSizeDifferentContent(t *testing.T) {
	f := newDedupFixture(t)
	a := f.register("a.txt", "相同的内容")
	b := f.register("b.txt", "相同的内容")
	c := f.register("c.txt", "不同的内容")
	for _, item := range []model.AssetItem{a, b, c} {
		if item.Sha256 != "" || f.dbSha(item.ID) != "" {
			t.Fatalf("挂载扫描进来的 in_place 条目初始不应有 sha256: %s", item.RelativePath)
		}
	}
	if groups := f.store.CountKnownDuplicateGroups(); groups != 0 {
		t.Fatalf("sha256 未补算前已知重复组应为 0，实际 %d", groups)
	}

	scan, err := f.store.ScanExactDuplicates()
	if err != nil {
		t.Fatalf("扫描精确重复失败: %v", err)
	}
	if len(scan.Groups) != 1 {
		t.Fatalf("同 size 不同内容不得误判，应只有 1 组重复，实际 %d 组: %+v (scanned=%d hashed=%d skipped=%d)", len(scan.Groups), scan.Groups, scan.Scanned, scan.Hashed, scan.Skipped)
	}
	group := scan.Groups[0]
	if len(group.Items) != 2 {
		t.Fatalf("重复组应恰好 2 项，实际 %d", len(group.Items))
	}
	uids := groupUIDs(group)
	if !slicesContains(uids, a.UID) || !slicesContains(uids, b.UID) || slicesContains(uids, c.UID) {
		t.Fatalf("重复组必须只含 a/b 两条，实际 %v", uids)
	}
	if scan.Hashed != 3 || scan.Skipped != 0 {
		t.Fatalf("应补算 3 个文件、跳过 0 个，实际 hashed=%d skipped=%d", scan.Hashed, scan.Skipped)
	}
	shaA, shaB, shaC := f.dbSha(a.ID), f.dbSha(b.ID), f.dbSha(c.ID)
	if shaA == "" || shaA != shaB || shaC == "" || shaC == shaA {
		t.Fatalf("sha256 回填不正确: a=%q b=%q c=%q", shaA, shaB, shaC)
	}
	if groups := f.store.CountKnownDuplicateGroups(); groups != 1 {
		t.Fatalf("补算后已知重复组应为 1，实际 %d", groups)
	}
}

// TestScanExactDuplicatesExcludesCollectionsAndScreenshots 验证收藏夹与截屏挂载都进不了去重范围。
func TestScanExactDuplicatesExcludesCollectionsAndScreenshots(t *testing.T) {
	f := newDedupFixture(t)
	a := f.register("x.txt", "重复字节")
	f.register("y.txt", "重复字节")
	sha := strings.TrimSpace(f.dbSha(a.ID))
	if sha == "" {
		// 扫描前先补算一次，拿到真实 sha256 供收藏条目复用。
		if _, err := f.store.ScanExactDuplicates(); err != nil {
			t.Fatalf("预扫描失败: %v", err)
		}
		sha = f.dbSha(a.ID)
	}

	shots, ok := f.store.ScreenshotsMount()
	if !ok {
		t.Fatal("缺少内置截屏挂载")
	}
	mustWriteFile(t, filepath.Join(shots.RootPath, "shot-1.png"), "重复字节")
	mustWriteFile(t, filepath.Join(shots.RootPath, "shot-2.png"), "重复字节")
	if _, err := f.store.ReconcileMount(shots.UID); err != nil {
		t.Fatalf("扫描截屏目录失败: %v", err)
	}
	var shotIDs []string
	for _, item := range f.store.Items() {
		if f.store.IsScreenshotItem(item) {
			shotIDs = append(shotIDs, item.ID)
		}
	}
	if len(shotIDs) != 2 {
		t.Fatalf("截屏目录应有 2 条截屏条目，实际 %d", len(shotIDs))
	}

	collections, ok := f.store.CollectionsMount()
	if !ok {
		t.Fatal("缺少内置收藏夹挂载")
	}
	collectionItem, err := f.store.insertItemRecord(ingest.ItemRecord{
		Item: model.AssetItem{
			Title: "收藏图片", Kind: model.AssetKindImage, Space: model.ItemSpaceCollection,
			MountID: collections.ID, MountUID: collections.UID, Storage: "managed", RelativePath: "media/收藏图片.png",
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		},
		Storage: "managed", RelPath: "media/收藏图片.png", Name: "收藏图片", Ext: ".png",
		Size: int64(len("重复字节")), Sha256: sha, Mtime: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatalf("写入收藏图片失败: %v", err)
	}
	if !f.store.IsCollectionBoundItem(collectionItem) {
		t.Fatal("收藏夹条目必须被 IsCollectionBoundItem 识别")
	}

	scan, err := f.store.ScanExactDuplicates()
	if err != nil {
		t.Fatalf("扫描精确重复失败: %v", err)
	}
	group := findDedupGroup(t, scan, a.UID)
	if len(scan.Groups) != 1 || len(group.Items) != 2 {
		t.Fatalf("去重组只应包含资产库里的 a/b 两条，实际 %d 组 / %d 项", len(scan.Groups), len(group.Items))
	}
	for _, item := range group.Items {
		if item.Item.UID == collectionItem.UID || slicesContains(shotIDs, item.Item.ID) {
			t.Fatalf("收藏夹或截屏条目绝不允许进入去重组: %s", item.Item.Title)
		}
	}
}

// TestMergeNotesIncrementalSkipsDuplicatesAndContainedSentences 验证零 AI 备注增量合并的归一去重规则。
func TestMergeNotesIncrementalSkipsDuplicatesAndContainedSentences(t *testing.T) {
	keep := "主色暖灰。\n导出 2x。"
	extra := "导出 2x。\n留白 24pt。\n主色暖灰"
	got := MergeNotesIncremental(keep, extra)
	want := "主色暖灰。\n导出 2x。\n留白 24pt。"
	if got != want {
		t.Fatalf("增量合并结果不符:\n got=%q\nwant=%q", got, want)
	}
	if strings.Count(got, "导出 2x") != 1 || strings.Count(got, "主色暖灰") != 1 {
		t.Fatalf("完全一致或被包含的句子不得重复收录: %q", got)
	}
	if MergeNotesIncremental("", extra) != extra || MergeNotesIncremental(keep, "") != keep || MergeNotesIncremental(keep, keep) != keep {
		t.Fatal("单边为空或完全相同时应直接保留非空方原文")
	}
	if got := MergeNotesIncremental("第一句", "第一句。\n第二句"); got != "第一句\n第二句" {
		t.Fatalf("末尾标点差异不应造成重复收录: %q", got)
	}
}

// TestPreviewAndMergeDuplicateGroupMergesMetadataAndRemapsRelations 覆盖合并全链路：
// 标签忽略大小写并集、备注离线增量合并、来源出处追加、血缘双向改挂无自环、副本进废纸篓且可 ⌘Z 撤回。
func TestPreviewAndMergeDuplicateGroupMergesMetadataAndRemapsRelations(t *testing.T) {
	f := newDedupFixture(t)
	a := f.register("keep.txt", "同一份设计稿")
	b := f.register("dup.txt", "同一份设计稿")
	c := f.register("other.txt", "另一份资料")
	f.store.AddTag(a.ID, "Design")
	f.store.AddTag(a.ID, "共享")
	f.store.AddTag(b.ID, "design")
	f.store.AddTag(b.ID, "新标签")
	f.store.UpdateNote(a.ID, "主色暖灰。\n导出 2x。")
	f.store.UpdateNote(b.ID, "导出 2x。\n留白 24pt。")
	f.store.UpdateSourceURL(b.ID, "https://example.com/original")
	if err := f.store.AddItemRelation(b.UID, c.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入 b→c 血缘失败: %v", err)
	}
	if err := f.store.AddItemRelation(c.UID, b.UID, model.RelationSavedFrom); err != nil {
		t.Fatalf("写入 c→b 血缘失败: %v", err)
	}
	if err := f.store.AddItemRelation(a.UID, b.UID, model.RelationPromotedFrom); err != nil {
		t.Fatalf("写入 a→b 血缘失败: %v", err)
	}

	plan, err := f.store.PreviewDuplicateMerge(a.ID, []string{b.ID})
	if err != nil {
		t.Fatalf("预览合并失败: %v", err)
	}
	if !plan.CanMerge || plan.RequiresInPlaceConfirm != true {
		t.Fatalf("in_place 副本应需二次确认，但预览仍可合并: %+v", plan)
	}
	if got, want := strings.Join(plan.MergedTags, "|"), "Design|共享|新标签"; got != want {
		t.Fatalf("标签并集应忽略大小写并保留首次大小写: got=%q want=%q", got, want)
	}
	if got, want := strings.Join(plan.AddedTags, "|"), "新标签"; got != want {
		t.Fatalf("真正新增的标签应为「新标签」: %q", got)
	}
	if strings.Count(plan.MergedNote, "导出 2x") != 1 {
		t.Fatalf("备注不得重复收录完全一致的句子: %q", plan.MergedNote)
	}
	if !strings.Contains(plan.MergedNote, "留白 24pt。") || !strings.Contains(plan.MergedNote, "补充出处（去重合并）：") || !strings.Contains(plan.MergedNote, "https://example.com/original") {
		t.Fatalf("备注应并入差异句与补充出处: %q", plan.MergedNote)
	}
	if len(plan.AppendedSources) == 0 || plan.Relations != 2 {
		t.Fatalf("应追加 1 条来源并可改挂 2 条血缘，实际 sources=%v relations=%d", plan.AppendedSources, plan.Relations)
	}

	if result, err := f.store.MergeDuplicateGroup(DuplicateMergeRequest{KeepID: a.ID, RemoveIDs: []string{b.ID}}); err != nil {
		t.Fatalf("未确认时合并应返回 needs_confirm 而不是报错: %v / %+v", err, result)
	} else if result.Status != "needs_confirm" || result.Removed != 0 {
		t.Fatalf("含库内原文件必须先二次确认: %+v", result)
	}
	if _, ok := f.store.ItemByID(b.ID); !ok {
		t.Fatal("未确认前副本必须仍在库里")
	}

	result, err := f.store.MergeDuplicateGroup(DuplicateMergeRequest{KeepID: a.ID, RemoveIDs: []string{b.ID}, ConfirmInPlace: true})
	if err != nil || result.Status != "performed" || result.Removed != 1 || !result.CanUndo {
		t.Fatalf("合并未按预期完成: %+v err=%v", result, err)
	}
	if _, ok := f.store.ItemByID(b.ID); ok {
		t.Fatal("副本应已移出资产库")
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "dup.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("副本原文件应已移入系统废纸篓: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(f.trash.root, "dup.txt")); statErr != nil {
		t.Fatalf("副本文件应真实落在废纸篓里: %v", statErr)
	}

	kept, ok := f.store.ItemByID(a.ID)
	if !ok {
		t.Fatal("保留项应仍存在")
	}
	if strings.Join(kept.Tags, "|") != "Design|共享|新标签" {
		t.Fatalf("合并后标签应为并集: %v", kept.Tags)
	}
	if !strings.Contains(kept.Note, "留白 24pt。") || strings.Contains(kept.Note, "补充出处") == false {
		t.Fatalf("合并后备注应包含差异句与补充出处: %q", kept.Note)
	}
	if kept.SourceURL != "" {
		t.Fatalf("绝不能把被移除副本的 source_url 覆写为保留项主来源: %q", kept.SourceURL)
	}

	// 血缘：双向改挂到保留项 a，且 a↔b 那条自环被丢弃，b 不再被任何血缘引用。
	sources, derived, err := f.store.RelationsForUID(a.UID)
	if err != nil {
		t.Fatalf("读取保留项血缘失败: %v", err)
	}
	seen := make(map[string]bool, len(sources)+len(derived))
	for _, rel := range append(append([]model.ItemRelation{}, sources...), derived...) {
		if rel.FromUID == rel.ToUID {
			t.Fatalf("合并后不得出现自环血缘: %+v", rel)
		}
		if rel.FromUID == b.UID || rel.ToUID == b.UID {
			t.Fatalf("被移除副本不应再被血缘引用: %+v", rel)
		}
		seen[rel.FromUID+"->"+rel.ToUID+":"+string(rel.Kind)] = true
	}
	for _, want := range []string{
		a.UID + "->" + c.UID + ":" + string(model.RelationDerivedFrom),
		c.UID + "->" + a.UID + ":" + string(model.RelationSavedFrom),
	} {
		if !seen[want] {
			t.Fatalf("缺少改挂后的血缘 %s，实际 %v", want, seen)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("self-loop 血缘应被丢弃，只保留 2 条改挂关系，实际 %v", seen)
	}

	// Cmd+Z 单步撤回：副本条目与文件一起恢复，已并入保留项的元数据不被破坏。
	restored := f.store.UndoLastDelete()
	if restored == nil || restored.UID != b.UID {
		t.Fatalf("撤回应恢复被移除的副本: %+v", restored)
	}
	if _, ok := f.store.ItemByID(b.ID); !ok {
		t.Fatal("撤回后副本条目必须回到库里")
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "dup.txt")); statErr != nil {
		t.Fatalf("撤回后副本文件应回到原位置: %v", statErr)
	}
	if again, _ := f.store.ItemByID(a.ID); !strings.Contains(again.Note, "留白 24pt。") || len(again.Tags) != 3 {
		t.Fatalf("撤回删除不应破坏已合并的标签/备注: %+v", again)
	}
}

// TestMergeDuplicateGroupRejectsTreePinnedAndReadOnlyItems 验证资产树精选在用与只读挂载条目硬拒绝移除。
func TestMergeDuplicateGroupRejectsTreePinnedAndReadOnlyItems(t *testing.T) {
	f := newDedupFixture(t)
	a := f.register("pin-1.txt", "受保护的重复")
	b := f.register("pin-2.txt", "受保护的重复")
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := f.store.db.Execute(ctx, `INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, '', 0, '', NULL, 0, ?)`, a.UID, time.Now().UnixMilli()); err != nil {
		t.Fatalf("写入资产树挂靠失败: %v", err)
	}
	plan, err := f.store.PreviewDuplicateMerge(b.ID, []string{a.ID})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if plan.CanMerge || !strings.Contains(plan.Problem, "资产树精选在用") {
		t.Fatalf("资产树精选在用条目必须硬拒绝移除: %+v", plan)
	}
	if result, mergeErr := f.store.MergeDuplicateGroup(DuplicateMergeRequest{KeepID: b.ID, RemoveIDs: []string{a.ID}, ConfirmInPlace: true}); mergeErr != nil {
		t.Fatalf("硬拒绝应返回失败状态而不是报错: %v", mergeErr)
	} else if result.Status != "failed" || !strings.Contains(result.Message, "资产树精选在用") {
		t.Fatalf("硬拒绝的原因必须如实回报: %+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "pin-1.txt")); statErr != nil {
		t.Fatalf("被拒绝后受保护文件必须原样保留: %v", statErr)
	}

	roA := f.registerReadOnly("ro-1.txt", "只读重复")
	roB := f.registerReadOnly("ro-2.txt", "只读重复")
	scan, err := f.store.ScanExactDuplicates()
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	group := findDedupGroup(t, scan, roA.UID)
	if !group.ProtectedOnly || group.RemovableCount != 0 || !group.Items[0].Protected {
		t.Fatalf("只读挂载的重复组应整组受保护、仅展示: %+v", group)
	}
	roPlan, err := f.store.PreviewDuplicateMerge(roA.ID, []string{roB.ID})
	if err != nil {
		t.Fatalf("只读组预览失败: %v", err)
	}
	if roPlan.CanMerge || !strings.Contains(roPlan.Problem, "只读挂载") {
		t.Fatalf("只读挂载条目必须硬拒绝移除: %+v", roPlan)
	}
}

// TestMergeSafeDuplicatesSkipsProtectedAndInPlaceGroups 验证一键去重只处理安全组。
func TestMergeSafeDuplicatesSkipsProtectedAndInPlaceGroups(t *testing.T) {
	f := newDedupFixture(t)
	inPlaceA := f.register("inplace-1.txt", "需要确认的重复")
	inPlaceB := f.register("inplace-2.txt", "需要确认的重复")
	managedA := f.ingest("managed-a.txt", "可以一键清理的重复")
	managedB := f.ingest("managed-b.txt", "可以一键清理的重复")
	if managedA.Storage != "managed" || managedB.Storage != "managed" || managedA.Sha256 == "" {
		t.Fatalf("收容进来的文件应为 managed 且已有 sha256: %+v %+v", managedA, managedB)
	}

	result, err := f.store.MergeSafeDuplicates()
	if err != nil {
		t.Fatalf("一键去重失败: %v", err)
	}
	if result.Groups != 1 || result.Removed != 1 || result.Bytes <= 0 || !result.CanUndo {
		t.Fatalf("一键去重应只清理 1 组安全重复: %+v", result)
	}
	if result.Skipped < 1 {
		t.Fatalf("含库内原文件的组必须被跳过并计数: %+v", result)
	}
	for _, item := range []model.AssetItem{inPlaceA, inPlaceB} {
		if _, ok := f.store.ItemByID(item.ID); !ok {
			t.Fatalf("含库内原文件的重复组必须留给用户逐组确认: %s", item.RelativePath)
		}
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "inplace-1.txt")); statErr != nil {
		t.Fatalf("一键去重不得删除库内原文件: %v", statErr)
	}
	remaining := 0
	for _, id := range []string{managedA.ID, managedB.ID} {
		if _, ok := f.store.ItemByID(id); ok {
			remaining++
		}
	}
	if remaining != 1 {
		t.Fatalf("安全组清理后应只剩 1 个副本，实际 %d", remaining)
	}
}

// TestCountIngestDuplicatesDetectsSameBytes 验证入库后的非阻塞查重提醒计数。
func TestCountIngestDuplicatesDetectsSameBytes(t *testing.T) {
	f := newDedupFixture(t)
	first := f.ingest("first.txt", "完全相同的字节")
	if got := f.store.CountIngestDuplicates([]string{first.ID}); got != 0 {
		t.Fatalf("库内没有同 sha256 副本时不应提醒，实际 %d", got)
	}
	second := f.ingest("second.txt", "完全相同的字节")
	if got := f.store.CountIngestDuplicates([]string{second.ID}); got != 1 {
		t.Fatalf("入库同内容文件后应提醒 1 项，实际 %d", got)
	}
	if got := f.store.FindExistingBySHA256(second.ID); len(got) != 1 || got[0].UID != first.UID {
		t.Fatalf("应能按 sha256 找到库内已有同内容条目: %+v", got)
	}
}

func slicesContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
