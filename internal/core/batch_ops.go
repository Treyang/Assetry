package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
		stmts = append(stmts,
			sqlite.Statement{SQL: `UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`, Args: []any{target.ID, schema.NullableString(plan.dstRel), schema.NullableString(storage), string(model.ItemSpaceMount), dstSize, dstMtime, dstInode, nowMs, dbID}},
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
			sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(moved, existingBody)}},
		)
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
			if _, rbErr := s.db.Transaction(ctx, []sqlite.Statement{
				{SQL: `UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, updated_at = ? WHERE id = ?`, Args: []any{origMountArg, schema.NullableString(plan.item.RelativePath), schema.NullableString(plan.item.Storage), origSpace, plan.item.UpdatedAt.UnixMilli(), dbID}},
				{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
				{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(plan.item, plan.origBody)}},
			}); rbErr != nil {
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
