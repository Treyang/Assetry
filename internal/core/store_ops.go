package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *LibraryStore) RelinkMissingFile(id, newPath string) bool {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，无法重连文件")
		return false
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeError, "当前库路径已失联，无法重连文件；插回磁盘并点击「重新检测」后再试")
		return false
	}
	existing, found := s.ItemByID(id)
	if !found {
		s.notifyMain(model.NoticeError, "找不到要重连的条目")
		return false
	}
	dbID := itemDBID(existing)
	if dbID <= 0 {
		s.notifyMain(model.NoticeError, "条目尚未落库，无法重连文件")
		return false
	}
	info, err := os.Stat(newPath)
	if err != nil || info.IsDir() {
		s.notifyMain(model.NoticeError, "所选文件不存在或是一个文件夹，无法重连")
		return false
	}
	aspect, width, height := ingest.ReadImageDimensions(newPath)
	relPath := existing.RelativePath
	if root, ok := s.MountRootForItem(existing); ok {
		relPath = firstNonEmpty(libfs.RelPathFromRoot(libfs.NewLibraryLocation(root), newPath), relPath)
	} else if s.CurrentLocation != nil {
		relPath = firstNonEmpty(libfs.RelPathFromRoot(*s.CurrentLocation, newPath), relPath)
	}
	var inode int64
	if _, ino, inoErr := libfs.StatDirIdentity(newPath); inoErr == nil && ino != 0 {
		inode = int64(ino)
	}
	now := s.nowFn()
	if _, dbErr := s.dbExec(`UPDATE items SET rel_path = ?, size = ?, mtime = ?, inode = ?, missing = 0, pixel_w = ?, pixel_h = ?, updated_at = ? WHERE id = ?`, schema.NullableString(relPath), info.Size(), info.ModTime().UnixMilli(), inode, width, height, now.UnixMilli(), dbID); dbErr != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("持久化重连文件失败：%v", dbErr))
		return false
	}
	if idx := s.findItemIndex(id); idx >= 0 {
		item := &s.baseItems[idx]
		item.RelativePath, item.LocalFilePath, item.FileHealth, item.SizeBytes, item.UpdatedAt = relPath, newPath, model.FileHealth{}, info.Size(), now
		if aspect > 0 {
			item.AspectRatio = aspect
		}
		if width > 0 && height > 0 {
			item.PixelWidth, item.PixelHeight = width, height
		}
	}
	s.bumpItemRevision(id)
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, "已重新关联原文件："+filepath.Base(newPath))
	return true
}
func (s *LibraryStore) checkDeletePreconditions() bool {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）")
		return false
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return false
	}
	return true
}
func (s *LibraryStore) DeleteItem(id string) DeleteOutcome {
	idx := s.findItemIndex(id)
	if idx < 0 || !s.checkDeletePreconditions() {
		return DeleteFailed
	}
	item := s.baseItems[idx]
	if err := s.checkItemDeletable(item); err != nil {
		s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		return DeleteFailed
	}
	if s.requiresInPlaceDeleteConfirm(item) {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath}
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("「%s」是库内原文件：确认后会把该文件移入系统废纸篓（稍后可撤回）", item.Title))
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteItemNow(idx, false)
}
func (s *LibraryStore) deleteMembersWithConfirm(members []string, multiGroup bool) DeleteOutcome {
	if len(members) == 0 {
		return DeleteFailed
	}
	if len(members) == 1 {
		return s.DeleteItem(members[0])
	}
	if !s.checkDeletePreconditions() {
		return DeleteFailed
	}
	for _, id := range members {
		if item, ok := s.itemByID(id); ok {
			if err := s.checkItemDeletable(item); err != nil {
				s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
				return DeleteFailed
			}
		}
	}
	for _, id := range members {
		if item, ok := s.itemByID(id); ok && s.requiresInPlaceDeleteConfirm(item) {
			title, msg := item.Title, fmt.Sprintf("这组素材含库内原文件「%s」：确认后会把整组 %d 项移入系统废纸篓（稍后可撤回）", item.Title, len(members))
			if multiGroup {
				title = fmt.Sprintf("%s 等 %d 项", item.Title, len(members))
				msg = fmt.Sprintf("所选 %d 项中含库内原文件「%s」：确认后会把 %d 项一起移入系统废纸篓（稍后可一次撤回）", len(members), item.Title, len(members))
			}
			s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: title, RelPath: item.RelativePath, MemberIDs: members}
			s.notifyMain(model.NoticeInfoClearingUndo, msg)
			return DeleteNeedsInPlaceConfirm
		}
	}
	s.PendingInPlaceDelete = nil
	return s.deleteGroupNow(members, false, true)
}
func (s *LibraryStore) DeleteItemGroup(itemID string) DeleteOutcome {
	return s.deleteMembersWithConfirm(s.GroupMemberIDs(itemID), false)
}
func (s *LibraryStore) requiresInPlaceDeleteConfirm(item model.AssetItem) bool {
	if item.RelativePath == "" {
		return false
	}
	if item.Storage == "in_place" {
		return true
	}
	if s.hubMode {
		m, ok := s.MountForItem(item)
		return ok && (m.Kind == model.MountKindUser || m.Kind == model.MountKindLegacyLibrary)
	}
	return false
}
func (s *LibraryStore) ConfirmPendingInPlaceDelete() DeleteOutcome {
	pending := s.PendingInPlaceDelete
	if pending == nil {
		return DeleteFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return DeleteFailed
	}
	s.PendingInPlaceDelete = nil
	var outcome DeleteOutcome
	if len(pending.MemberIDs) > 1 {
		outcome = s.deleteGroupNow(pending.MemberIDs, false, !pending.fromNotch)
	} else if idx := s.findItemIndex(pending.ItemID); idx < 0 {
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("找不到待删除的条目「%s」，已取消", pending.Title))
		return DeleteFailed
	} else {
		outcome = s.deleteItemNow(idx, false, !pending.fromNotch)
	}
	if outcome == DeletePerformed && pending.fromNotch {
		s.notifyMain(model.NoticeClearUndoBinding, "")
	}
	return outcome
}
func (s *LibraryStore) CancelPendingInPlaceDelete() {
	if s.PendingInPlaceDelete != nil {
		s.PendingInPlaceDelete = nil
		s.notifyMain(model.NoticeInfoClearingUndo, "已取消删除，库内原文件未被改动")
	}
}

type deleteRequest struct{ fromNotch, recordUndo, quiet bool }
type deleteResult struct {
	snapshot *deletedSnapshot
	outcome  DeleteOutcome
	problem  string
}

func (s *LibraryStore) deleteItemNow(idx int, fromNotch bool, recordUndo ...bool) DeleteOutcome {
	return s.deleteItemAt(idx, deleteRequest{fromNotch, len(recordUndo) == 0 || recordUndo[0], false}).outcome
}
func (s *LibraryStore) deleteItemAt(idx int, req deleteRequest) deleteResult {
	fail := func(err error, preserved bool) deleteResult {
		problem := fmt.Sprintf("删除未完成：%v", err)
		if preserved {
			problem = fmt.Sprintf("删除未完成：%v（文件与条目均已保留）", err)
		}
		if !req.quiet {
			s.notifyDeleteFailureText(problem, req.fromNotch)
		}
		return deleteResult{outcome: DeleteFailed, problem: problem}
	}
	if s.IsLibraryDisconnected || s.db == nil {
		return fail(fmt.Errorf("当前库路径已失联"), true)
	}
	item := s.baseItems[idx]
	if err := s.checkItemDeletable(item); err != nil {
		return fail(err, true)
	}
	nowMs := s.nowFn().UnixMilli()
	var trashPath, trashedAbsPath, mountUID, mountRoot string
	var fileMoved, fileWasMissing bool
	if m, ok := s.MountForItem(item); ok {
		mountUID, mountRoot = m.UID, m.RootPath
	}
	if item.RelativePath != "" {
		targetRoot, ok := s.MountRootForItem(item)
		if !ok {
			return fail(fmt.Errorf("库位置未知，无法定位文件"), true)
		}
		mountRoot = targetRoot
		absPath := filepath.Join(targetRoot, filepath.FromSlash(item.RelativePath))
		within, wErr := libfs.RealPathWithin(targetRoot, absPath)
		if wErr != nil {
			return fail(fmt.Errorf("无法确认文件真实位置，已拒绝删除: %w", wErr), true)
		}
		if !within {
			return fail(fmt.Errorf("文件真实路径在库外（可能是符号链接），已拒绝删除: %s", absPath), true)
		}
		if _, statErr := os.Stat(absPath); statErr == nil {
			path, trashErr := s.trash.MoveToTrash(absPath)
			if trashErr != nil {
				if _, stillErr := os.Stat(absPath); stillErr == nil {
					return fail(fmt.Errorf("移入系统废纸篓失败: %w", trashErr), true)
				}
				return fail(fmt.Errorf("移入系统废纸篓失败且原文件状态不明（%v），已中止软删除，请到废纸篓确认", trashErr), false)
			}
			fileMoved = true
			if path == "" {
				s.notifyMain(model.NoticeInfo, "文件已移入废纸篓，但系统未返回废纸篓路径，撤回将只能恢复条目信息")
			} else {
				trashPath, trashedAbsPath = path, absPath
			}
		} else if os.IsNotExist(statErr) {
			fileWasMissing = true
		} else {
			return fail(fmt.Errorf("检查待删除文件失败: %w", statErr), true)
		}
	}
	if s.db != nil {
		ctx, cancel := dbCtx()
		err := (&dbStore{db: s.db}).softDeleteItem(ctx, item.ID, trashPath, nowMs)
		cancel()
		if err != nil {
			if trashPath != "" && trashedAbsPath != "" {
				if putErr := s.trash.PutBack(trashPath, trashedAbsPath); putErr != nil {
					return fail(fmt.Errorf("写入数据库失败: %w；文件回滚也失败: %v（仍在废纸篓: %s）", err, putErr, trashPath), false)
				}
				return fail(err, true)
			}
			if fileMoved {
				return fail(fmt.Errorf("写入数据库失败: %w；文件已移入废纸篓但未返回路径", err), false)
			}
			if fileWasMissing {
				return fail(fmt.Errorf("写入数据库失败: %w（文件删除前就已缺失）", err), false)
			}
			return fail(err, true)
		}
	}
	libRoot := ""
	if s.CurrentLocation != nil {
		libRoot = s.CurrentLocation.RootPath
	}
	snap := &deletedSnapshot{item, idx, item.RelativePath, trashPath, libRoot, mountUID, mountRoot}
	s.baseItems = slices.Delete(s.baseItems, idx, idx+1)
	if req.recordUndo {
		s.pushUndoEntry(snap)
	}
	s.invalidateSearchCache()
	if s.PendingInPlaceDelete != nil && s.PendingInPlaceDelete.ItemID == item.ID {
		s.PendingInPlaceDelete = nil
	}
	if !req.quiet {
		msg := fmt.Sprintf("已移除「%s」", item.Title)
		if trashPath != "" {
			msg = fmt.Sprintf("已移除「%s」，文件已进系统废纸篓", item.Title)
		} else if fileMoved {
			msg = fmt.Sprintf("已移除「%s」；文件已移入废纸篓但系统未返回路径，撤回只能恢复条目信息", item.Title)
		}
		if req.fromNotch {
			s.notifyNotch(model.NoticeInfo, msg)
		} else {
			s.notifyMain(model.NoticeDeleteSucceeded, msg)
		}
	}
	return deleteResult{snap, DeletePerformed, ""}
}
func (s *LibraryStore) deleteGroupNow(memberIDs []string, fromNotch, recordUndo bool) DeleteOutcome {
	order := dedupNonEmpty(memberIDs)
	snaps := make([]*deletedSnapshot, 0, len(order))
	var problems []string
	for _, id := range order {
		idx := s.findItemIndex(id)
		if idx < 0 {
			problems = append(problems, fmt.Sprintf("删除未完成：找不到条目「%s」", id))
			continue
		}
		res := s.deleteItemAt(idx, deleteRequest{fromNotch: fromNotch, quiet: true})
		if res.outcome != DeletePerformed {
			problems = append(problems, firstNonEmpty(res.problem, "删除未完成：原因不明"))
		} else if res.snapshot != nil {
			snaps = append(snaps, res.snapshot)
		}
	}
	if len(snaps) == 0 {
		s.notifyDeleteFailureText(strings.Join(problems, "；"), fromNotch)
		return DeleteFailed
	}
	if recordUndo {
		s.pushUndoEntry(snaps...)
	}
	msg := fmt.Sprintf("已移除 %d 项，可一次撤回", len(snaps))
	if len(problems) > 0 {
		msg = fmt.Sprintf("已移除 %d 项，%d 项未删除（%s）；已删项仍可撤回", len(snaps), len(problems), strings.Join(problems, "；"))
	}
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, msg)
	} else {
		s.notifyMain(model.NoticeDeleteSucceeded, msg)
	}
	return DeletePerformed
}
func (s *LibraryStore) notifyDeleteFailureText(text string, fromNotch bool) {
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, text)
	} else {
		s.notifyMain(model.NoticeErrorClearingUndo, text)
	}
}
func (s *LibraryStore) UndoLastDelete() *model.AssetItem {
	entry := s.lastUndoEntry()
	if entry == nil || len(entry.items) == 0 {
		return nil
	}
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，撤回操作已被拦截（可先从备份恢复或重新选择库）")
		return nil
	}
	if s.IsLibraryDisconnected || s.CurrentLocation == nil || s.db == nil {
		s.notifyMain(model.NoticeUndoFailed, "撤回未完成：当前库路径已失联或数据库不可用")
		return nil
	}
	batch := entry.items
	var primary *model.AssetItem
	var failures []string
	failed := make(map[*deletedSnapshot]bool, len(batch))
	for i := len(batch) - 1; i >= 0; i-- {
		if restored, problem := s.restoreDeletedSnapshot(batch[i]); problem != "" {
			failed[batch[i]], failures = true, append(failures, problem)
		} else {
			primary = restored
		}
	}
	remaining := make([]*deletedSnapshot, 0, len(failed))
	for _, snap := range batch {
		if failed[snap] {
			remaining = append(remaining, snap)
		}
	}
	if len(remaining) == 0 {
		s.deleteUndoStack = s.deleteUndoStack[:len(s.deleteUndoStack)-1]
	} else if len(remaining) < len(batch) {
		s.deleteUndoStack[len(s.deleteUndoStack)-1] = deleteUndoEntry{items: remaining}
	}
	if len(failures) > 0 {
		if len(batch) == 1 {
			s.notifyMain(model.NoticeUndoFailed, "撤回未完成："+failures[0])
			return nil
		}
		s.notifyMain(model.NoticeUndoFailed, fmt.Sprintf("撤回未完成：已恢复 %d 项、%d 项未恢复（%s），未恢复项仍可再撤回", len(batch)-len(failures), len(failures), failures[0]))
		return primary
	}
	if len(batch) == 1 && primary != nil {
		s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复「%s」", primary.Title))
	} else {
		s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复 %d 项", len(batch)))
	}
	return primary
}
func (s *LibraryStore) resolveUndoMount(snap *deletedSnapshot) (model.Mount, bool) {
	if snap.mountUID != "" {
		return s.MountByUID(snap.mountUID)
	}
	return s.MountForItem(snap.item)
}
func (s *LibraryStore) restoreDeletedSnapshot(snap *deletedSnapshot) (*model.AssetItem, string) {
	if snap.libraryRoot != s.CurrentLocation.RootPath {
		return nil, "删除记录不属于当前资产库，已中止文件恢复"
	}
	restored, restoredAtMs := cloneItem(snap.item), s.nowFn().UnixMilli()
	if snap.mountUID != "" || (s.hubMode && (snap.item.MountID > 0 || snap.item.MountUID != "")) {
		if m, ok := s.resolveUndoMount(snap); !ok || m.State == model.MountStateRemoved {
			return nil, "目标文件夹已被移除，无法撤回该条目"
		}
	}
	if snap.trashPath != "" && snap.relPath != "" {
		var targetRoot string
		if snap.mountUID != "" || s.hubMode {
			m, ok := s.resolveUndoMount(snap)
			if !ok || m.State != model.MountStateOnline {
				return nil, "目标文件夹已离线或已移除，无法放回文件"
			}
			if !m.Capability.CanTrash() {
				return nil, fmt.Sprintf("目标文件夹「%s」已设为只读保护，无法放回文件", m.DisplayName)
			}
			targetRoot = m.RootPath
		} else {
			targetRoot = firstNonEmpty(snap.mountRoot, s.CurrentLocation.RootPath)
		}
		targetLoc := libfs.NewLibraryLocation(targetRoot)
		finalPath, err := libfs.RestoreFileFromTrash(s.trash, targetLoc, snap.trashPath, filepath.Join(targetLoc.RootPath, filepath.FromSlash(snap.relPath)))
		if err != nil {
			return nil, fmt.Sprintf("无法把文件从废纸篓放回（%v），条目仍为已删除", err)
		}
		restored.LocalFilePath, restored.RelativePath, restored.FileHealth = finalPath, libfs.RelPathFromRoot(targetLoc, finalPath), model.FileHealth{}
	}
	restored.UpdatedAt = time.UnixMilli(restoredAtMs)
	if s.db != nil {
		ctx, cancel := dbCtx()
		ds := &dbStore{db: s.db}
		err := ds.restoreItem(ctx, restored, restored.RelativePath, restoredAtMs)
		cancel()
		if err != nil {
			return nil, fmt.Sprintf("%v%s", err, s.rollbackRestoredFile(ds, snap, restored))
		}
	}
	s.baseItems = slices.Insert(s.baseItems, min(snap.index, len(s.baseItems)), restored)
	s.invalidateSearchCache()
	cp := restored
	return &cp, ""
}
func (s *LibraryStore) rollbackRestoredFile(ds *dbStore, snap *deletedSnapshot, restored model.AssetItem) string {
	if restored.LocalFilePath == "" {
		return ""
	}
	newTrashPath, moveErr := s.trash.MoveToTrash(restored.LocalFilePath)
	if moveErr != nil {
		return fmt.Sprintf("；文件回滚也失败: %v（文件当前在: %s）", moveErr, restored.LocalFilePath)
	}
	snap.trashPath = newTrashPath
	ctx, cancel := dbCtx()
	dbErr := ds.updateTrashPath(ctx, snap.item.ID, newTrashPath)
	cancel()
	if newTrashPath == "" {
		if dbErr != nil {
			return fmt.Sprintf("；文件已回到废纸篓但未返回路径（数据库更新失败: %v）", dbErr)
		}
		return "；文件已回到废纸篓但系统未返回路径，再次撤回只能恢复条目信息"
	}
	if dbErr != nil {
		return fmt.Sprintf("；文件已回到废纸篓: %s，但路径未能写入数据库（%v）", newTrashPath, dbErr)
	}
	return fmt.Sprintf("；文件已回到废纸篓: %s", newTrashPath)
}

type JustCapturedUndoOutcome int

const (
	JustCapturedUndoIgnored JustCapturedUndoOutcome = iota
	JustCapturedUndoPerformed
	JustCapturedUndoNeedsConfirm
	JustCapturedUndoFailed
)

func (s *LibraryStore) UndoJustCapturedItem(id string) JustCapturedUndoOutcome {
	idx := s.findItemIndex(id)
	if idx < 0 {
		return JustCapturedUndoIgnored
	}
	item := s.baseItems[idx]
	if s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.db == nil {
		s.notifyNotch(model.NoticeInfo, "当前库不可写或已失联，撤回未执行")
		return JustCapturedUndoFailed
	}
	if err := s.checkItemDeletable(item); err != nil {
		s.notifyNotch(model.NoticeInfo, err.Error())
		return JustCapturedUndoFailed
	}
	if item.Storage == "in_place" && item.RelativePath != "" {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath, fromNotch: true}
		s.notifyNotch(model.NoticeInfo, fmt.Sprintf("「%s」是库内原文件，确认后才会移入系统废纸篓", item.Title))
		return JustCapturedUndoNeedsConfirm
	}
	if s.deleteItemNow(idx, true, false) != DeletePerformed {
		return JustCapturedUndoFailed
	}
	s.notifyMain(model.NoticeClearUndoBinding, "")
	s.notifyNotch(model.NoticeInfo, fmt.Sprintf("已撤回刚收容的「%s」", item.Title))
	return JustCapturedUndoPerformed
}
func (s *LibraryStore) notifyChannel(fromNotch bool, kind model.NoticeKind, msg string) {
	if fromNotch {
		s.notifyNotch(kind, msg)
	} else {
		s.notifyMain(kind, msg)
	}
}
func (s *LibraryStore) IngestFiles(paths []string, fromNotch bool) []model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	_, jobs, err := s.BeginFileIngest(paths, fromNotch)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	var created []model.AssetItem
	skipped := 0
	for _, job := range jobs {
		if item, ok, jErr := s.runIngestJobSync(job); jErr != nil {
			s.reportStoreError(jErr, fromNotch)
		} else if ok {
			created = append(created, item)
		} else {
			skipped++
		}
	}
	if len(created) == 0 {
		s.notifyChannel(fromNotch, model.NoticeInfoIfEmpty, "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片")
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
		return created
	}
	msg := fmt.Sprintf("已收容：%s", created[0].Title)
	if len(created) > 1 {
		msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
	}
	if skipped > 0 {
		msg = fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
	}
	s.notifyMain(model.NoticeInfo, msg)
	return created
}
func (s *LibraryStore) runIngestJobSync(job *ingest.IngestJob) (model.AssetItem, bool, error) {
	prepared, err := ingest.RunIngestJob(job)
	if err != nil {
		return model.AssetItem{}, false, err
	}
	if prepared == nil {
		return model.AssetItem{}, false, errors.New("收容准备结果为空")
	}
	if prepared.Skipped {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, nil
	}
	item, outcome, err := s.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != ingest.CommitInserted {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, err
	}
	return item, true, nil
}
func (s *LibraryStore) insertItemRecord(rec ingest.ItemRecord) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertItemRecordContext(ctx, rec)
}
func (s *LibraryStore) insertItemRecordContext(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	if s.db == nil {
		return model.AssetItem{}, fmt.Errorf("数据库连接未建立，无法入库")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if rec.Item.ExternalSource == "" {
		rec.Item.MediaIndex = -1
	}
	saved, err := (&dbStore{db: s.db}).insertItem(ctx, rec)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}
func (s *LibraryStore) buildFileItemForDB(path, base, ext string, kind model.AssetKind, title string, info os.FileInfo) (model.AssetItem, error) {
	return ingest.BuildFileItemForKind(path, ext, kind, title, info.Size(), s.nowFn()), nil
}
func (s *LibraryStore) decorateLoadedItem(item *model.AssetItem) {
	if item.AspectRatio <= 0 {
		item.AspectRatio = 1.24
	}
	if item.OCR.Kind == "" {
		item.OCR.Kind = model.OCRStatusNotApplicable
	}
	if item.Kind != model.AssetKindLink {
		return
	}
	if strings.TrimSpace(item.ExternalPosterURL) == "" {
		item.ThumbStatus, item.ThumbPath = model.OCRStatusNotApplicable, ""
		return
	}
	item.ThumbPath = thumbDisplayPath(s.CurrentLocation, *item, item.ThumbStatus)
}
func (s *LibraryStore) IngestTextOrURL(rawText string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		s.notifyChannel(fromNotch, model.NoticeInfo, "输入内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新内容（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	now := s.nowFn()
	var rec ingest.ItemRecord
	if parsed, ok := model.ParseHTTPURL(trimmed); ok {
		title := firstNonEmpty(parsed.Host, "网页链接")
		if tail := filepath.Base(parsed.Path); tail != "" && tail != "/" && tail != "." {
			title += " · " + tail
		}
		item := model.AssetItem{Title: model.TruncateRunes(title, 48), Kind: model.AssetKindLink, Note: trimmed, SourceURL: parsed.String(), OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		item := model.AssetItem{Title: collectionNoteTitleFromBody(trimmed), Kind: model.AssetKindNote, Note: trimmed, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18, BodyRuneCount: utf8.RuneCountInString(trimmed), BodyBytes: len(trimmed), CreatedAt: now, UpdatedAt: now}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", "", trimmed)
	}
	if s.hubMode {
		rec.Item.Space = model.ItemSpaceCollection
	}
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, "已收容："+saved.Title)
	}
	return &saved
}
func (s *LibraryStore) IngestClipboardContent(text string, filePaths []string, fromNotch bool) *model.AssetItem {
	return s.IngestClipboard(ClipboardPayload{Text: text, FilePaths: filePaths}, fromNotch)
}
func (s *LibraryStore) ensureLibraryReady(fromNotch bool) bool {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		if msg := "请先选定一个文件夹作为资产库，再开始收集内容"; fromNotch {
			s.notifyNotch(model.NoticeOnboardingRequired, msg)
		} else {
			s.OnboardingErrorMessage = msg
		}
		return false
	}
	if s.IsLibraryDisconnected {
		s.notifyChannel(fromNotch, model.NoticeInfo, "当前资产库路径已失联，请先重新定位目录或切换库")
		return false
	}
	return true
}
func (s *LibraryStore) reportStoreError(err error, fromNotch bool) {
	s.notifyChannel(fromNotch, model.NoticeError, fmt.Sprintf("写入数据库失败：%v（本地数据未保存成功）", err))
}
func (s *LibraryStore) UpdateTitle(id, title string) {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			item.Title = trimmed
			if model.IsCollectionItem(*item) || model.IsXPostItem(*item) {
				item.TitleLocked = true
			}
		})
	}
}
func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		if model.IsXPostItem(*item) && strings.TrimSpace(item.ExternalPostText) == "" && strings.TrimSpace(item.Note) != "" {
			legacy := model.ParseExternalPost(*item)
			item.ExternalPostText = firstNonEmpty(item.ExternalPostText, legacy.Text)
			item.ExternalAuthorName, item.ExternalAuthorHandle = firstNonEmpty(item.ExternalAuthorName, legacy.AuthorName), firstNonEmpty(item.ExternalAuthorHandle, legacy.AuthorHandle)
			item.ExternalQuotedAuthor, item.ExternalQuotedText, item.ExternalQuotedURL = firstNonEmpty(item.ExternalQuotedAuthor, legacy.QuotedAuthor), firstNonEmpty(item.ExternalQuotedText, legacy.QuotedText), firstNonEmpty(item.ExternalQuotedURL, legacy.QuotedURL)
		}
		item.Note = note
		if item.Kind == model.AssetKindNote && !model.IsXPostItem(*item) {
			item.BodyRuneCount, item.BodyBytes = utf8.RuneCountInString(note), len(note)
		}
	})
}
func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	trimmed := strings.TrimSpace(rawURL)
	s.mutateItem(id, func(item *model.AssetItem) { item.SourceURL = trimmed })
	if current, ok := s.itemByID(id); ok && strings.TrimSpace(current.SourceURL) == trimmed {
		s.bumpItemRevision(id)
	}
}
func (s *LibraryStore) itemByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return s.baseItems[idx], true
	}
	return model.AssetItem{}, false
}
func (s *LibraryStore) AddTag(id, rawTag string) {
	if clean := strings.TrimSpace(strings.TrimPrefix(rawTag, "#")); clean != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			if !hasTagFold(item.Tags, clean) {
				item.Tags = append(item.Tags, clean)
			}
		})
	}
}
func (s *LibraryStore) RemoveTag(id, tag string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		item.Tags = slices.DeleteFunc(item.Tags, func(v string) bool { return v == tag })
	})
}
func (s *LibraryStore) AddTagToGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.AddTag(id, tag)
	}
}
func (s *LibraryStore) RemoveTagFromGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.RemoveTag(id, tag)
	}
}
func (s *LibraryStore) UpdateGroupNote(itemID, note string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateNote(id, note)
	}
}
func (s *LibraryStore) UpdateGroupTitle(itemID, title string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateTitle(id, title)
	}
}
func (s *LibraryStore) SetItemOCR(id string, ocr model.OCRStatus) error {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 状态写入已被拦截")
		return fmt.Errorf("当前库处于只读保护模式，无法写入 OCR 状态")
	}
	idx := s.findItemIndex(id)
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，OCR 状态未持久化")
	}
	candidate := cloneItem(s.baseItems[idx])
	candidate.OCR, candidate.UpdatedAt = ocr, s.nowFn()
	ctx, cancel := dbCtx()
	defer cancel()
	if err := (&dbStore{db: s.db}).setItemOCR(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return nil
}

const (
	RediscoverDefaultLimit = 3
	RediscoverMaxLimit     = 10
)

type triageRowState struct{ snoozeUntil, rediscoveredAt int64 }

func (s *LibraryStore) triageNow() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}
func normalizeTriageLimit(limit, def, maxLimit int) int {
	if limit <= 0 {
		return def
	}
	return min(limit, maxLimit)
}
func (s *LibraryStore) triageTableReady(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_triage")
	return err == nil && cols["snooze_until"] && cols["rediscovered_at"] && cols["item_id"]
}
func (s *LibraryStore) readTriageAndDeleted(ctx context.Context) (map[int64]triageRowState, map[int64]bool) {
	states, deleted := make(map[int64]triageRowState), make(map[int64]bool)
	if s == nil || s.db == nil {
		return states, deleted
	}
	if s.triageTableReady(ctx) {
		if rows, err := s.db.Query(ctx, `SELECT item_id, COALESCE(snooze_until,0), COALESCE(rediscovered_at,0) FROM item_triage`); err != nil {
			log.Printf("assetry/triage: 读取分诊状态失败: %v", err)
		} else {
			for _, r := range rows.Values {
				if id := rowInt(r, 0); len(r) >= 3 && id > 0 {
					states[id] = triageRowState{rowInt(r, 1), rowInt(r, 2)}
				}
			}
		}
	}
	if rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at <> 0`); err == nil {
		for _, r := range rows.Values {
			if id := rowInt(r, 0); id > 0 {
				deleted[id] = true
			}
		}
	}
	return states, deleted
}
func (s *LibraryStore) writeTriageStates(dbIDs []int64, snoozeUntil, rediscoveredAt int64, preserveSnooze bool) error {
	nowMs, stmts := s.triageNow().UnixMilli(), make([]sqlite.Statement, len(dbIDs))
	for i, dbID := range dbIDs {
		if preserveSnooze {
			stmts[i] = stmt(`INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, 0, ?, ?) ON CONFLICT(item_id) DO UPDATE SET rediscovered_at=excluded.rediscovered_at, updated_at=excluded.updated_at`, dbID, rediscoveredAt, nowMs)
		} else {
			stmts[i] = stmt(`INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, ?, 0, ?) ON CONFLICT(item_id) DO UPDATE SET snooze_until=excluded.snooze_until, updated_at=excluded.updated_at`, dbID, snoozeUntil, nowMs)
		}
	}
	if _, err := s.dbTx(stmts); err != nil {
		return fmt.Errorf("写入分诊状态失败: %w", err)
	}
	for _, dbID := range dbIDs {
		s.bumpItemRevision(dbItemID(dbID))
	}
	if len(dbIDs) > 0 {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) requireTriageWritable(action string) error {
	if err := s.requireDBWritable(action); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.triageTableReady(ctx) {
		return fmt.Errorf("当前数据库尚未建立状态表（item_triage），无法%s；请先升级到 SQLite V6 指标库后重试", action)
	}
	return nil
}
func (s *LibraryStore) RediscoverItems(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	cutoff := now.AddDate(0, 0, -30)
	cutoffMs := cutoff.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	states, deleted := s.readTriageAndDeleted(ctx)
	cancel()
	type scored struct {
		item  model.AssetItem
		score [32]byte
	}
	var candidates []scored
	seed := now.Format("2006-01-02") + "|" + strings.TrimSpace(s.libraryUID)
	for _, item := range s.baseItems {
		if item.AssetTier != model.AssetTierAsset || item.FileHealth.Missing || item.CreatedAt.IsZero() || !item.CreatedAt.Before(cutoff) {
			continue
		}
		if dbID := itemDBID(item); deleted[dbID] || states[dbID].rediscoveredAt > cutoffMs {
			continue
		}
		candidates = append(candidates, scored{cloneItem(item), sha256.Sum256([]byte(seed + "|" + firstNonEmpty(strings.TrimSpace(item.UID), item.ID)))})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if c := bytes.Compare(candidates[i].score[:], candidates[j].score[:]); c != 0 {
			return c < 0
		}
		if candidates[i].item.UID != candidates[j].item.UID {
			return candidates[i].item.UID < candidates[j].item.UID
		}
		return candidates[i].item.ID < candidates[j].item.ID
	})
	candidates = candidates[:min(len(candidates), normalizeTriageLimit(limit, RediscoverDefaultLimit, RediscoverMaxLimit))]
	out := make([]model.AssetItem, len(candidates))
	for i, c := range candidates {
		out[i] = c.item
	}
	return out
}
func (s *LibraryStore) DismissRediscover(itemID string, now time.Time) error {
	key := strings.TrimSpace(itemID)
	if key == "" {
		return fmt.Errorf("关闭重温缺少条目标识")
	}
	item, ok := s.ItemByID(key)
	if !ok {
		item, ok = s.ItemByUID(key)
	}
	if !ok || item.ID == "" {
		return fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.requireTriageWritable("关闭重温"); err != nil {
		return err
	}
	if err := s.checkItemMetadataWritable(item); err != nil {
		return err
	}
	dbID := itemDBID(item)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法记录重温关闭: %s", item.ID)
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	return s.writeTriageStates([]int64{dbID}, 0, now.UnixMilli(), true)
}
func (s *LibraryStore) expandBatchItemIDs(itemIDs []string) []string {
	if s == nil || len(itemIDs) == 0 {
		return nil
	}
	s.ensureGroupIndex()
	out, seen := make([]string, 0, len(itemIDs)), make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if key, ok := s.groupKeyByID[id]; ok {
			for _, idx := range s.groupMembersIdx[key] {
				if idx >= 0 && idx < len(s.baseItems) {
					if m := s.baseItems[idx].ID; m != "" && !seen[m] {
						seen[m], out = true, append(out, m)
					}
				}
			}
		}
	}
	return out
}
func hasTagFold(tags []string, want string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, want) {
			return true
		}
	}
	return false
}
func (s *LibraryStore) AddTagToItems(itemIDs []string, rawTag string) (int, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawTag), "#"))
	if clean == "" {
		return 0, fmt.Errorf("标签不能为空")
	}
	if err := s.requireDBWritable("批量打标"); err != nil {
		s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		return 0, err
	}
	ids := s.expandBatchItemIDs(itemIDs)
	if len(ids) == 0 {
		return 0, nil
	}
	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	updated, problems := 0, []string(nil)
	for _, id := range ids {
		idx := s.findItemIndex(id)
		if idx < 0 || hasTagFold(s.baseItems[idx].Tags, clean) {
			continue
		}
		item := s.baseItems[idx]
		if err := s.checkItemMetadataWritable(item); err != nil {
			problems = append(problems, fmt.Sprintf("「%s」%v", item.Title, err))
			continue
		}
		candidate := cloneItem(item)
		candidate.Tags, candidate.UpdatedAt = append(candidate.Tags, clean), s.nowFn()
		if err := ds.updateItemMutable(ctx, candidate); err != nil {
			problems = append(problems, fmt.Sprintf("「%s」写入标签失败: %v", item.Title, err))
			continue
		}
		s.baseItems[idx], updated = candidate, updated+1
	}
	if updated > 0 {
		s.invalidateSearchCache()
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("已为 %d 项添加标签「%s」", updated, clean))
	}
	if len(problems) > 0 {
		text := fmt.Sprintf("批量打标未全部完成：%s", strings.Join(problems, "；"))
		s.notifyMain(model.NoticeErrorClearingUndo, text)
		return updated, errors.New(text)
	}
	if updated == 0 {
		s.notifyMain(model.NoticeInfoIfEmpty, fmt.Sprintf("所选条目已有标签「%s」", clean))
	}
	return updated, nil
}
func (s *LibraryStore) AddTagSingleItem(id, rawTag string) (int, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawTag), "#"))
	if clean == "" {
		return 0, fmt.Errorf("标签不能为空")
	}
	if err := s.requireDBWritable("写入标签"); err != nil {
		return 0, err
	}
	idx := s.findItemIndex(id)
	if idx < 0 {
		return 0, fmt.Errorf("找不到条目: %s", id)
	}
	item := s.baseItems[idx]
	if hasTagFold(item.Tags, clean) {
		return 0, nil
	}
	if err := s.checkItemMetadataWritable(item); err != nil {
		return 0, err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	candidate := cloneItem(item)
	candidate.Tags, candidate.UpdatedAt = append(candidate.Tags, clean), s.nowFn()
	if err := (&dbStore{db: s.db}).updateItemMutable(ctx, candidate); err != nil {
		return 0, fmt.Errorf("写入标签失败: %w", err)
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return 1, nil
}

type moveItemPlan struct {
	index                                                 int
	item                                                  model.AssetItem
	srcAbs, fileName, srcSha256, origBody, dstAbs, dstRel string
	srcSize, srcMtimeNs                                   int64
}

func sourceFileMatchesBaseline(srcAbs string, size, mtimeNs int64, sha string) bool {
	info, err := os.Stat(srcAbs)
	if err != nil || info.IsDir() || info.Size() != size || info.ModTime().UnixNano() != mtimeNs {
		return false
	}
	curHash, err := libfs.Sha256File(srcAbs)
	return err == nil && curHash == sha
}
func (s *LibraryStore) MoveItemsToMount(itemIDs []string, targetMountUID string) (int, error) {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return 0, fmt.Errorf("仅在统一数据目录（Hub）模式下支持批量移动文件夹")
	}
	if err := s.requireDBWritable("批量移动"); err != nil {
		s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		return 0, err
	}
	target, ok := s.MountByUID(targetMountUID)
	if !ok || target.State == model.MountStateRemoved {
		return 0, fmt.Errorf("目标文件夹不存在或已被移除")
	}
	if target.State != model.MountStateOnline || target.Capability != model.MountCapabilityReadWrite || target.IsSystemHidden() {
		return 0, fmt.Errorf("目标文件夹「%s」不可作为移动目标（离线/只读/内置收藏目录）", target.DisplayName)
	}
	ids := s.expandBatchItemIDs(itemIDs)
	if len(ids) == 0 {
		return 0, nil
	}
	plans, problems := make([]moveItemPlan, 0, len(ids)), []string(nil)
	for _, id := range ids {
		idx := s.findItemIndex(id)
		if idx < 0 {
			continue
		}
		item := s.baseItems[idx]
		if item.MountID == target.ID || (item.MountUID != "" && item.MountUID == target.UID) || item.RelativePath == "" || item.Kind == model.AssetKindLink || item.Kind == model.AssetKindNote {
			continue
		}
		if item.Space == model.ItemSpaceCollection {
			problems = append(problems, fmt.Sprintf("「%s」是收藏夹条目，请使用「转存为资产」移动到文件夹", item.Title))
			continue
		}
		srcMount, mounted := s.MountForItem(item)
		if !mounted || srcMount.State != model.MountStateOnline || !srcMount.Capability.CanTrash() {
			problems = append(problems, fmt.Sprintf("「%s」所属文件夹离线或只读保护，已跳过", item.Title))
			continue
		}
		srcAbs := filepath.Join(srcMount.RootPath, filepath.FromSlash(item.RelativePath))
		if within, err := libfs.RealPathWithin(srcMount.RootPath, srcAbs); err != nil || !within {
			problems = append(problems, fmt.Sprintf("「%s」源文件真实路径不在文件夹内（可能是符号链接），已跳过", item.Title))
			continue
		}
		info, err := os.Stat(srcAbs)
		if err != nil || info.IsDir() {
			problems = append(problems, fmt.Sprintf("「%s」源文件已缺失，已跳过", item.Title))
			continue
		}
		srcHash, err := libfs.Sha256File(srcAbs)
		if err != nil {
			problems = append(problems, fmt.Sprintf("「%s」读取源文件指纹失败（%v），已跳过", item.Title, err))
			continue
		}
		plans = append(plans, moveItemPlan{index: idx, item: item, srcAbs: srcAbs, fileName: filepath.Base(srcAbs), srcSize: info.Size(), srcMtimeNs: info.ModTime().UnixNano(), srcSha256: srcHash})
	}
	if len(plans) == 0 {
		return 0, joinBatchProblems("批量移动未执行", problems)
	}
	var placedPaths, inflightRels []string
	cleanupPlaced := func(cause error) (int, error) {
		var errs []error
		for _, rel := range inflightRels {
			s.unregisterCollectionPlacement(target.ID, rel)
		}
		for _, p := range placedPaths {
			if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
				errs = append(errs, fmt.Errorf("清理刚落位的文件失败（%s）: %w", p, rmErr))
			}
		}
		if len(errs) > 0 {
			return 0, errors.Join(append([]error{cause}, errs...)...)
		}
		return 0, cause
	}
	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	activePlans := make([]moveItemPlan, 0, len(plans))
	for _, plan := range plans {
		tmpPath := s.collectionTempPath("move")
		if err := libfs.StageFileToTemp(plan.srcAbs, tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return cleanupPlaced(fmt.Errorf("暂存「%s」失败: %w", plan.item.Title, err))
		}
		if !sourceFileMatchesBaseline(plan.srcAbs, plan.srcSize, plan.srcMtimeNs, plan.srcSha256) {
			_ = os.Remove(tmpPath)
			problems = append(problems, fmt.Sprintf("「%s」在移动复制期间被外部程序修改，已中止该项移动并保留源文件", plan.item.Title))
			continue
		}
		placedName, err := libfs.PlaceStagedFileIntoDir(target.RootPath, tmpPath, plan.fileName)
		if err != nil {
			return cleanupPlaced(fmt.Errorf("落位「%s」失败: %w", plan.item.Title, libfs.RemoveResidual(tmpPath, err)))
		}
		placedPath := filepath.Join(target.RootPath, placedName)
		relPath, err := filepath.Rel(target.RootPath, placedPath)
		if within, wErr := libfs.RealPathWithin(target.RootPath, placedPath); wErr != nil || !within || err != nil {
			_ = os.Remove(placedPath)
			return cleanupPlaced(fmt.Errorf("落位路径越出目标文件夹，已拒绝移动: %s", placedPath))
		}
		relSlash := filepath.ToSlash(relPath)
		placedPaths, inflightRels = append(placedPaths, placedPath), append(inflightRels, relSlash)
		plan.dstAbs, plan.dstRel = placedPath, relSlash
		s.registerCollectionPlacement(target.ID, relSlash)
		activePlans = append(activePlans, plan)
	}
	plans = activePlans
	if len(plans) == 0 {
		if err := joinBatchProblems("批量移动未执行", problems); err != nil {
			s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
			return 0, err
		}
		return 0, nil
	}
	storage, now := "in_place", s.nowFn()
	if target.Kind == model.MountKindSystemInbox {
		storage = "managed"
	}
	nowMs := now.UnixMilli()
	stmts, movedItems := make([]sqlite.Statement, 0, len(plans)*3), make([]model.AssetItem, 0, len(plans))
	for i := range plans {
		plan := &plans[i]
		dbID := itemDBID(plan.item)
		if dbID <= 0 {
			return cleanupPlaced(fmt.Errorf("条目「%s」尚未落库，无法移动", plan.item.Title))
		}
		existingBody, err := ds.queryItemBody(ctx, dbID)
		if err != nil {
			return cleanupPlaced(err)
		}
		plan.origBody = existingBody
		moved := cloneItem(plan.item)
		moved.MountID, moved.MountUID, moved.RelativePath, moved.LocalFilePath = target.ID, target.UID, plan.dstRel, plan.dstAbs
		moved.Storage, moved.Space, moved.UpdatedAt, moved.FileHealth = storage, model.ItemSpaceMount, now, model.FileHealth{}
		dstSize, dstMtime, dstInode := moved.SizeBytes, nowMs, int64(0)
		if info, err := os.Stat(plan.dstAbs); err == nil {
			dstSize, moved.SizeBytes, dstMtime = info.Size(), info.Size(), info.ModTime().UnixMilli()
		}
		if _, ino, err := libfs.StatDirIdentity(plan.dstAbs); err == nil && ino != 0 {
			dstInode = int64(ino)
		}
		movedItems = append(movedItems, moved)
		stmts = append(stmts, stmt(`UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`, target.ID, schema.NullableString(plan.dstRel), schema.NullableString(storage), string(model.ItemSpaceMount), dstSize, dstMtime, dstInode, nowMs, dbID), stmt(`DELETE FROM items_fts WHERE rowid = ?`, dbID), stmt(`INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, dbID, schema.BuildItemFTSBody(moved, existingBody)))
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return cleanupPlaced(fmt.Errorf("写入移动结果失败: %w", err))
	}
	for _, rel := range inflightRels {
		s.unregisterCollectionPlacement(target.ID, rel)
	}
	var deleteProblems []string
	movedCount := 0
	for i := range plans {
		plan, moved := &plans[i], movedItems[i]
		if s.moveBeforeRemoveHook != nil {
			s.moveBeforeRemoveHook(plan.srcAbs)
		}
		var randBuf [8]byte
		_, _ = rand.Read(randBuf[:])
		quarantinePath := filepath.Join(filepath.Dir(plan.srcAbs), ".assetry-move-rm-"+hex.EncodeToString(randBuf[:]))
		rollbackMovedItem := func(reason string) {
			dbID := itemDBID(plan.item)
			var origMountArg any
			if plan.item.MountID > 0 {
				origMountArg = plan.item.MountID
			}
			origSpace := firstNonEmpty(string(plan.item.Space), string(model.ItemSpaceMount))
			if _, rbErr := s.db.Transaction(ctx, []sqlite.Statement{stmt(`UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, updated_at = ? WHERE id = ?`, origMountArg, schema.NullableString(plan.item.RelativePath), schema.NullableString(plan.item.Storage), origSpace, plan.item.UpdatedAt.UnixMilli(), dbID), stmt(`DELETE FROM items_fts WHERE rowid = ?`, dbID), stmt(`INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, dbID, schema.BuildItemFTSBody(plan.item, plan.origBody))}); rbErr != nil {
				deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，但回滚索引失败（%v）", plan.item.Title, reason, rbErr))
				_ = s.reloadItemsFromDB()
				return
			}
			if curDstHash, hErr := libfs.Sha256File(plan.dstAbs); hErr == nil && curDstHash == plan.srcSha256 {
				if rmErr := os.Remove(plan.dstAbs); rmErr != nil && !os.IsNotExist(rmErr) {
					deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，但清理目标副本残留失败（%s: %v）", plan.item.Title, reason, plan.dstAbs, rmErr))
					return
				}
			} else if hErr != nil && !os.IsNotExist(hErr) {
				deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，目标副本未能校验清理（%s: %v）", plan.item.Title, reason, plan.dstAbs, hErr))
				return
			}
			deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s", plan.item.Title, reason))
		}
		if renErr := os.Rename(plan.srcAbs, quarantinePath); renErr != nil {
			if os.IsNotExist(renErr) {
				s.baseItems[plan.index], movedCount = moved, movedCount+1
				s.bumpItemRevision(moved.ID)
				continue
			}
			rollbackMovedItem(fmt.Sprintf("隔离旧文件失败（%v），已中止该项移动并保留原文件", renErr))
			continue
		}
		if s.moveAfterQuarantineHook != nil {
			s.moveAfterQuarantineHook(plan.srcAbs)
		}
		if !sourceFileMatchesBaseline(quarantinePath, plan.srcSize, plan.srcMtimeNs, plan.srcSha256) {
			if os.Link(quarantinePath, plan.srcAbs) == nil {
				_ = os.Remove(quarantinePath)
			} else {
				srcDir, srcBase, restored := filepath.Dir(plan.srcAbs), filepath.Base(plan.srcAbs), false
				for seq := 2; seq <= 1000; seq++ {
					if libfs.PlaceFileNoReplace(quarantinePath, filepath.Join(srcDir, libfs.CollisionName(srcBase, seq))) == nil {
						_ = os.Remove(quarantinePath)
						restored = true
						break
					}
				}
				if !restored {
					deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」冲突回退未能放回，文件保留在 %s", plan.item.Title, quarantinePath))
				}
			}
			rollbackMovedItem("在移动期间被外部程序修改，已保留新版本源文件并中止该项移动")
			continue
		}
		if rmErr := os.Remove(quarantinePath); rmErr != nil && !os.IsNotExist(rmErr) {
			deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」隔离旧文件未能删除（%s: %v）", moved.Title, quarantinePath, rmErr))
		}
		s.baseItems[plan.index], movedCount = moved, movedCount+1
		s.bumpItemRevision(moved.ID)
	}
	s.invalidateSearchCache()
	allProblems := append(problems, deleteProblems...)
	if len(allProblems) > 0 {
		s.notifyMain(model.NoticeErrorClearingUndo, fmt.Sprintf("已移动 %d 项，但%s", movedCount, strings.Join(allProblems, "；")))
	} else {
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("已移动 %d 项到「%s」", movedCount, target.DisplayName))
	}
	return movedCount, joinBatchProblems("批量移动部分完成", allProblems)
}
func joinBatchProblems(prefix string, problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s：%s", prefix, strings.Join(problems, "；"))
}
func (s *LibraryStore) DeleteItemGroups(itemIDs []string) DeleteOutcome {
	return s.deleteMembersWithConfirm(s.expandBatchItemIDs(itemIDs), true)
}
