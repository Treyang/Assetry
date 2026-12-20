package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, dbErr := s.db.Execute(ctx, `UPDATE items SET rel_path = ?, size = ?, mtime = ?, inode = ?, missing = 0, pixel_w = ?, pixel_h = ?, updated_at = ? WHERE id = ?`,
		schema.NullableString(relPath), info.Size(), info.ModTime().UnixMilli(), inode, width, height, now.UnixMilli(), dbID); dbErr != nil {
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
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
