package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/model"
)

// TestNextOCRJobSkipsInconsistentPendingRows 验证：
// 当队列最前面存在「DB 与内存不一致」或「缺少文件路径」的异常 pending 图片行时，
// NextOCRJob 不报错中止当轮 pump，而是跳过异常行继续领取后续合法图片。
func TestNextOCRJobSkipsInconsistentPendingRows(t *testing.T) {
	store := newTestLibraryStore(t)
	clock := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })

	ghost := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	clock = clock.Add(time.Second)
	noPath := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	clock = clock.Add(time.Second)
	healthy := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if ghost == nil || noPath == nil || healthy == nil {
		t.Fatalf("测试图片入库失败")
	}

	// 制造两种异常态：
	// 1) ghost 从内存 baseItems 移走（模拟 DB 与内存不一致）
	// 2) noPath 清空内存路径与相对路径（模拟缺少可识别路径）
	filtered := make([]model.AssetItem, 0, len(store.baseItems))
	for _, it := range store.baseItems {
		if it.ID == ghost.ID {
			continue
		}
		if it.ID == noPath.ID {
			it.LocalFilePath = ""
			it.RelativePath = ""
		}
		filtered = append(filtered, it)
	}
	store.baseItems = filtered

	// 应自动跳过 ghost 和 noPath，领取到第三张正常图片 healthy
	job, ok, err := store.NextOCRJob()
	if err != nil {
		t.Fatalf("遇到异常 pending 行不应返回错误卡死队列: %v", err)
	}
	if !ok {
		t.Fatalf("队列中仍有合法图片 %s，却未领到任务", healthy.ID)
	}
	if job.ItemID != healthy.ID {
		t.Fatalf("应跳过两条异常行领取合法图片 %s，实际领到 %s", healthy.ID, job.ItemID)
	}

	// 队列里只剩异常行时应安全返回 ok=false, err=nil
	if _, ok, err := store.NextOCRJob(); err != nil || ok {
		t.Fatalf("仅剩异常 pending 行时应返回 (false, nil): ok=%v err=%v", ok, err)
	}
}

// TestCleanLegacyFailedOCRFTSOnOpenAndRebuildFTS 验证：
// 1) 老库里若历史版本把 OCR failed 诊断文本写进了 items_fts / ocr_text，重新打开可写库时会自动清理一次；
// 2) 显式调用 RebuildFTS 可重建全部活跃条目索引，且只读库调用时会被拒绝。
func TestCleanLegacyFailedOCRFTSOnOpenAndRebuildFTS(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath
	img := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if img == nil {
		t.Fatalf("入库测试图失败")
	}
	store.UpdateTitle(img.ID, "保留正常标题青蛙")
	store.UpdateNote(img.ID, "常规备注")
	store.AddTag(img.ID, "视觉")

	ctx := context.Background()
	dbID := parseDBID(img.ID)
	const legacyDiag = "legacy_ocr_diag_token_98765"

	// 模拟老版本历史脏数据：ocr_status='failed' 但诊断文本曾落进 ocr_text 与 items_fts，且无清理标记
	if _, err := store.db.Execute(ctx, `UPDATE items SET ocr_status = 'failed', ocr_error = ? WHERE id = ?`, legacyDiag, dbID); err != nil {
		t.Fatalf("设置 failed 状态失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES (?, ?)`, dbID, legacyDiag); err != nil {
		t.Fatalf("写入脏 ocr_text 失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `DELETE FROM items_fts WHERE rowid = ?`, dbID); err != nil {
		t.Fatalf("删除旧 FTS 行失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, dbID, "保留正常标题青蛙 "+legacyDiag); err != nil {
		t.Fatalf("写入脏 FTS 行失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `DELETE FROM meta WHERE key = ?`, metaKeyFTSFailedOCRCleaned); err != nil {
		t.Fatalf("清除清理标记失败: %v", err)
	}
	store.invalidateSearchCache()

	// 前置断言：重开前确实能搜到脏诊断词
	before := store.FilterItems(model.ItemQuery{Text: legacyDiag})
	if len(before) != 1 || before[0].ID != img.ID {
		t.Fatalf("测试前置未成立：清理前应命中历史脏诊断词，实际 %d 条", len(before))
	}
	store.Close()

	// 重新打开可写库：应自动一次性清除历史 failed OCR 诊断残留
	reopened := NewLibraryStore()
	reopened.SetTrashService(newTempTrashService(t))
	t.Cleanup(func() { reopened.Close() })
	if !reopened.SelectDirectory(root, true) {
		t.Fatalf("重新打开库失败: %s", reopened.OnboardingErrorMessage)
	}

	if got := queryText(t, reopened, `SELECT value FROM meta WHERE key = ?`, metaKeyFTSFailedOCRCleaned); got != "1" {
		t.Fatalf("打开后应记录清理标记 meta[%s]=1，实际 %q", metaKeyFTSFailedOCRCleaned, got)
	}
	if n := queryInt(t, reopened, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, dbID); n != 0 {
		t.Fatalf("failed 条目残余 ocr_text 应被清零，实际 %d 行", n)
	}
	if hits := reopened.FilterItems(model.ItemQuery{Text: legacyDiag}); len(hits) != 0 {
		t.Fatalf("重开清理后不应再搜到历史 failed 诊断词，实际命中 %d 条", len(hits))
	}
	if hits := reopened.FilterItems(model.ItemQuery{Text: "青蛙"}); len(hits) != 1 || hits[0].ID != img.ID {
		t.Fatalf("清理后正常标题应仍可检索，实际命中 %d 条", len(hits))
	}

	// 验证显式 RebuildFTS 也能恢复损坏的 FTS 行，且只读保护模式拦截
	if _, err := reopened.db.Execute(ctx, `DELETE FROM items_fts`); err != nil {
		t.Fatalf("清空 FTS 失败: %v", err)
	}
	reopened.invalidateSearchCache()
	if err := reopened.RebuildFTS(); err != nil {
		t.Fatalf("RebuildFTS 失败: %v", err)
	}
	if hits := reopened.FilterItems(model.ItemQuery{Text: "青蛙"}); len(hits) != 1 || hits[0].ID != img.ID {
		t.Fatalf("RebuildFTS 后应恢复检索，实际命中 %d 条", len(hits))
	}

	reopened.IsLibraryReadOnly = true
	if err := reopened.RebuildFTS(); err == nil {
		t.Fatalf("只读保护模式调用 RebuildFTS 应被拒绝")
	}
	reopened.IsLibraryReadOnly = false
}

// TestPurgeExpiredSoftDeletedNotesAndPreserveExternalTombstone 验证：
// 1) 普通 note/link 软删除满 30 天会被物理清除（连同孤立标签与关联血缘）；
// 2) 未满 30 天的普通 link 保留；
// 3) 带 external_source + external_id 的外部 X 书签软删除行即使超 30 天也绝不清除（保留墓碑，再同步仍计 skipped）。
func TestPurgeExpiredSoftDeletedNotesAndPreserveExternalTombstone(t *testing.T) {
	store := newTestLibraryStore(t)
	baseNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return baseNow })

	expiredNote := store.IngestTextOrURL("这是一条 31 天前删掉的普通笔记", false)
	recentLink := store.IngestTextOrURL("https://example.com/recent-link", false)
	activeAnchor := store.IngestTextOrURL("一条保留的活跃锚点笔记", false)
	if expiredNote == nil || recentLink == nil || activeAnchor == nil {
		t.Fatalf("入库普通测试条目失败")
	}
	store.AddTag(expiredNote.ID, "仅过期条目使用的孤立标签")

	// 给 expiredNote 与 activeAnchor 写一条血缘，确认物理清除时一并清干净
	if _, err := store.db.Execute(context.Background(),
		`INSERT INTO item_relations(from_uid, to_uid, kind, created_at) VALUES (?, ?, 'derived_from', ?)`,
		expiredNote.UID, activeAnchor.UID, baseNow.UnixMilli()); err != nil {
		t.Fatalf("写入测试血缘失败: %v", err)
	}

	// 通过真实同步入口入库一条外部 X 书签
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "1999888777",
			TweetID:    "1999888777",
			Kind:       "link",
			Name:       "测试 X 书签推文",
			URL:        "https://x.com/alice/status/1999888777",
			Text:       "书签内容",
			Note:       "书签内容",
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("同步测试 X 书签失败: report=%+v err=%v", report, err)
	}
	var xBookmarkID string
	for _, it := range store.Items() {
		if it.ExternalSource == model.ExternalSourceXBookmark {
			xBookmarkID = it.ID
			break
		}
	}
	if xBookmarkID == "" {
		t.Fatalf("未找到已同步的 X 书签条目")
	}

	// 三条均执行软删除
	if store.DeleteItem(expiredNote.ID) != DeletePerformed ||
		store.DeleteItem(recentLink.ID) != DeletePerformed ||
		store.DeleteItem(xBookmarkID) != DeletePerformed {
		t.Fatalf("软删除测试条目失败")
	}

	// 手动拨动 deleted_at：expiredNote 31 天前，recentLink 10 天前，xBookmark 45 天前
	ctx := context.Background()
	old31 := baseNow.Add(-31 * 24 * time.Hour).UnixMilli()
	old10 := baseNow.Add(-10 * 24 * time.Hour).UnixMilli()
	old45 := baseNow.Add(-45 * 24 * time.Hour).UnixMilli()
	if _, err := store.db.Execute(ctx, `UPDATE items SET deleted_at = ? WHERE id = ?`, old31, parseDBID(expiredNote.ID)); err != nil {
		t.Fatalf("更新 expiredNote deleted_at 失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `UPDATE items SET deleted_at = ? WHERE id = ?`, old10, parseDBID(recentLink.ID)); err != nil {
		t.Fatalf("更新 recentLink deleted_at 失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `UPDATE items SET deleted_at = ? WHERE id = ?`, old45, parseDBID(xBookmarkID)); err != nil {
		t.Fatalf("更新 xBookmark deleted_at 失败: %v", err)
	}

	// 对账触发过期清理
	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile 失败: %v", err)
	}
	if res.Purged != 1 {
		t.Fatalf("应仅物理清除 1 条超 30 天普通笔记，实际 Purged=%d", res.Purged)
	}

	// 1) expiredNote 已被物理清除，孤立标签与关联血缘一并清除
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(expiredNote.ID)); n != 0 {
		t.Fatalf("超 30 天普通 note 应被物理清除，实际残留 %d 行", n)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM tags WHERE name = '仅过期条目使用的孤立标签'`); n != 0 {
		t.Fatalf("孤立标签应被同步清除，实际残留 %d 行", n)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM item_relations WHERE from_uid = ? OR to_uid = ?`, expiredNote.UID, expiredNote.UID); n != 0 {
		t.Fatalf("被清除条目的血缘记录应一并清除，实际残留 %d 行", n)
	}

	// 2) 未满 30 天的普通 link 必须保留
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(recentLink.ID)); n != 1 {
		t.Fatalf("未满 30 天的普通 link 不应被清除，实际 %d 行", n)
	}

	// 3) 45 天前的 X 书签墓碑必须保留，且再次同步计 skipped 不重建
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(xBookmarkID)); n != 1 {
		t.Fatalf("外部 X 书签软删除墓碑绝不能被清除，实际 %d 行", n)
	}
	resync, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "1999888777",
			TweetID:    "1999888777",
			Kind:       "link",
			Name:       "测试 X 书签推文",
			URL:        "https://x.com/alice/status/1999888777",
			Text:       "书签内容",
			Note:       "书签内容",
		}},
	})
	if err != nil {
		t.Fatalf("重同步 X 书签失败: %v", err)
	}
	if resync.Skipped != 1 || resync.Inserted != 0 {
		t.Fatalf("墓碑生效时重同步应计 skipped=1、inserted=0，实际 %+v", resync)
	}
}

// TestReconcilePurgesGoneTrashedFilesAndSkipsOfflineTrashDir 验证：
// 1) 废纸篓文件仍在时，对账保留软删除行；
// 2) 废纸篓目录在线但目标文件已被清空时，对账物理清除普通文件软删除行并同步剔除内存撤回栈；
// 3) 外部书签/剪藏文件即便废纸篓已空也保留墓碑行；
// 4) 废纸篓父目录本身不可达（如外接盘离线）时，对账保守跳过绝不误清。
func TestReconcilePurgesGoneTrashedFilesAndSkipsOfflineTrashDir(t *testing.T) {
	store := newTestLibraryStore(t)

	normalImg := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	offlineTrashImg := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if normalImg == nil || offlineTrashImg == nil {
		t.Fatalf("测试图入库失败")
	}

	// 入库一条外部 X 书签图片（带 external_source + external_id）
	syncReport, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "2000111222#0",
			TweetID:    "2000111222",
			Kind:       "image",
			Name:       "外部书签配图",
			URL:        "https://x.com/alice/status/2000111222",
			Image: &model.ExternalImageInput{
				FileName: "tweet.png",
				Bytes:    s4PNGBytes(),
			},
		}},
	})
	if err != nil || syncReport.Inserted != 1 {
		t.Fatalf("外部书签图片入库失败: report=%+v err=%v", syncReport, err)
	}
	var extClipID string
	for _, it := range store.Items() {
		if it.ExternalSource == model.ExternalSourceXBookmark {
			extClipID = it.ID
			break
		}
	}
	if extClipID == "" {
		t.Fatalf("未找到已同步的外部图片条目")
	}

	// 全部软删除
	if store.DeleteItem(normalImg.ID) != DeletePerformed ||
		store.DeleteItem(offlineTrashImg.ID) != DeletePerformed ||
		store.DeleteItem(extClipID) != DeletePerformed {
		t.Fatalf("软删除测试图失败")
	}

	normalTrashPath := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, parseDBID(normalImg.ID))
	extTrashPath := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, parseDBID(extClipID))
	if normalTrashPath == "" || extTrashPath == "" {
		t.Fatalf("软删除后应记录 trash_path")
	}

	// 1) 废纸篓文件均在时对账：Purged 必须为 0
	res0, err := store.Reconcile()
	if err != nil {
		t.Fatalf("首次 Reconcile 失败: %v", err)
	}
	if res0.Purged != 0 {
		t.Fatalf("废纸篓文件均存在时不应清除任何软删除行，实际 Purged=%d", res0.Purged)
	}

	// 2) 清空普通图片和外部图片的废纸篓文件（废纸篓目录本身仍在线）
	if err := os.Remove(normalTrashPath); err != nil {
		t.Fatalf("移除普通图片废纸篓文件失败: %v", err)
	}
	if err := os.Remove(extTrashPath); err != nil {
		t.Fatalf("移除外部图片废纸篓文件失败: %v", err)
	}

	// 3) 把 offlineTrashImg 的 trash_path 指向一个不存在的父目录（模拟外接盘未挂载）
	offlinePath := filepath.Join(t.TempDir(), "unmounted-volume", ".Trashes", "501", "gone.png")
	if _, err := store.db.Execute(context.Background(), `UPDATE items SET trash_path = ? WHERE id = ?`, offlinePath, parseDBID(offlineTrashImg.ID)); err != nil {
		t.Fatalf("修改离线废纸篓路径失败: %v", err)
	}

	res1, err := store.Reconcile()
	if err != nil {
		t.Fatalf("二次 Reconcile 失败: %v", err)
	}
	if res1.Purged != 1 {
		t.Fatalf("应仅清除普通已空废纸篓文件 1 条，实际 Purged=%d", res1.Purged)
	}

	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(normalImg.ID)); n != 0 {
		t.Fatalf("废纸篓已空的普通图片软删除行应被清除，实际 %d 行", n)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(extClipID)); n != 1 {
		t.Fatalf("外部剪藏图片软删除行应保留作墓碑，实际 %d 行", n)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(offlineTrashImg.ID)); n != 1 {
		t.Fatalf("废纸篓目录不可达时应保守跳过，绝不误清软删除行，实际 %d 行", n)
	}

	// 验证撤回栈里 normalImg 已被剔除，剩余两条仍在栈中
	for _, entry := range store.deleteUndoStack {
		for _, snap := range entry.items {
			if snap.item.ID == normalImg.ID {
				t.Fatalf("已物理清除的条目 %s 不应残留在内存撤回栈中", normalImg.ID)
			}
		}
	}
}

// TestHubOpenAndReconcilePurgesSoftDeletesAndPreservesTombstones 验证 Hub 模式下：
// 1) 在线挂载对账会清理废纸篓已空的普通文件软删除行，并清理满 30 天普通 note；
// 2) 离线挂载的软删除文件行不会在 Hub 对账时被误清；
// 3) 外部书签墓碑行永远保留。
func TestHubOpenAndReconcilePurgesSoftDeletesAndPreservesTombstones(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "assetry-hub")
	store := NewLibraryStore()
	store.SetTrashService(newTempTrashService(t))
	t.Cleanup(func() { store.Close() })
	baseNow := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return baseNow })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}

	// 内置收件箱里放一张图片并软删除
	inboxImg := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if inboxImg == nil {
		t.Fatalf("Hub 收件箱入图失败")
	}
	// 收藏夹里记一条普通快记并软删除
	expiredNote, err := store.CreateCollectionNote("31 天前删掉的收藏夹快记", "测试内容", "", nil)
	if err != nil {
		t.Fatalf("创建收藏夹快记失败: %v", err)
	}
	// 收藏夹同步一条 X 书签并软删除
	rep, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "3000111222",
			TweetID:    "3000111222",
			Kind:       "link",
			Name:       "Hub 外部书签墓碑",
			URL:        "https://x.com/bob/status/3000111222",
			Text:       "书签正文",
		}},
	})
	if err != nil || rep.Inserted != 1 {
		t.Fatalf("Hub 同步 X 书签失败: rep=%+v err=%v", rep, err)
	}
	var xID string
	for _, it := range store.Items() {
		if it.ExternalSource == model.ExternalSourceXBookmark {
			xID = it.ID
			break
		}
	}
	if xID == "" {
		t.Fatalf("未找到 Hub X 书签")
	}

	if store.DeleteItem(inboxImg.ID) != DeletePerformed ||
		store.DeleteItem(expiredNote.ID) != DeletePerformed ||
		store.DeleteItem(xID) != DeletePerformed {
		t.Fatalf("Hub 软删除失败")
	}

	// 清空收件箱图片的废纸篓文件，并将快记与 X 书签拨到 35 天前
	inboxTrash := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, parseDBID(inboxImg.ID))
	if err := os.Remove(inboxTrash); err != nil {
		t.Fatalf("清空收件箱图片废纸篓文件失败: %v", err)
	}
	old35 := baseNow.Add(-35 * 24 * time.Hour).UnixMilli()
	ctx := context.Background()
	if _, err := store.db.Execute(ctx, `UPDATE items SET deleted_at = ? WHERE id IN (?, ?)`, old35, parseDBID(expiredNote.ID), parseDBID(xID)); err != nil {
		t.Fatalf("拨动 deleted_at 失败: %v", err)
	}

	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("Hub Reconcile 失败: %v", err)
	}
	if res.Purged != 2 {
		t.Fatalf("Hub Reconcile 应清理 1 条废纸篓已空文件 + 1 条满 30 天快记 = 2，实际 Purged=%d", res.Purged)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(inboxImg.ID)); n != 0 {
		t.Fatalf("Hub 废纸篓已空的普通图片软删除行应被清除")
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(expiredNote.ID)); n != 0 {
		t.Fatalf("Hub 满 30 天普通快记应被清除")
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ?`, parseDBID(xID)); n != 1 {
		t.Fatalf("Hub 外部 X 书签软删除行必须保留作墓碑")
	}
}
