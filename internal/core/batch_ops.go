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

// expandBatchItemIDs 把多选条目展开成「含整组成员」的去重 ID 列表，保持用户原始选择顺序。
// 条目不存在时静默跳过；空串与重复 ID 不会重复处理。
func (s *LibraryStore) expandBatchItemIDs(itemIDs []string) []string {
	if s == nil || len(itemIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(itemIDs))
	seen := make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		for _, member := range s.GroupMemberIDs(id) {
			if member == "" || seen[member] {
				continue
			}
			seen[member] = true
			out = append(out, member)
		}
	}
	return out
}

// AddTagToItems 为多选条目（自动展开整组成员后去重）批量追加同一个标签，
// 逐条复用既有的标签落库与 FTS 重建逻辑，只处理当前可写条目并返回成功更新条数。
// 已有该标签（大小写不敏感）的条目跳过不计；读取只读/离线挂载的条目如实汇总进错误，绝不静默吞掉。
func (s *LibraryStore) AddTagToItems(itemIDs []string, rawTag string) (int, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawTag), "#"))
	if clean == "" {
		return 0, fmt.Errorf("标签不能为空")
	}
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("数据库连接未建立，标签未写入")
	}
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，批量打标已被拦截（可先从备份恢复或重新选择库）")
		return 0, fmt.Errorf("当前库处于只读保护模式，无法批量打标")
	}
	if s.IsLibraryDisconnected {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，批量打标未写入；插回磁盘并点击「重新检测」后再试")
		return 0, fmt.Errorf("当前库路径已失联，无法批量打标")
	}

	ids := s.expandBatchItemIDs(itemIDs)
	if len(ids) == 0 {
		return 0, nil
	}

	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	updated := 0
	problems := make([]string, 0, len(ids))
	for _, id := range ids {
		idx := -1
		for i := range s.baseItems {
			if s.baseItems[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		item := s.baseItems[idx]
		already := false
		for _, existing := range item.Tags {
			if strings.EqualFold(existing, clean) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		if err := s.checkItemMetadataWritable(item); err != nil {
			problems = append(problems, fmt.Sprintf("「%s」%v", item.Title, err))
			continue
		}
		candidate := cloneItem(item)
		candidate.Tags = append(candidate.Tags, clean)
		candidate.UpdatedAt = s.nowFn()
		if err := ds.updateItemMutable(ctx, candidate); err != nil {
			problems = append(problems, fmt.Sprintf("「%s」写入标签失败: %v", item.Title, err))
			continue
		}
		s.baseItems[idx] = candidate
		updated++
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

// AddTagSingleItem 只为指定单条条目追加标签，绝不跨挂载或跨收藏夹展开同组成员（供受限插件作用域使用）。
func (s *LibraryStore) AddTagSingleItem(id, rawTag string) (int, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawTag), "#"))
	if clean == "" {
		return 0, fmt.Errorf("标签不能为空")
	}
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("数据库连接未建立，标签未写入")
	}
	if s.IsLibraryReadOnly {
		return 0, fmt.Errorf("当前库处于只读保护模式，无法写入标签")
	}
	if s.IsLibraryDisconnected {
		return 0, fmt.Errorf("当前库路径已失联，无法写入标签")
	}
	idx := -1
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("找不到条目: %s", id)
	}
	item := s.baseItems[idx]
	for _, existing := range item.Tags {
		if strings.EqualFold(existing, clean) {
			return 0, nil
		}
	}
	if err := s.checkItemMetadataWritable(item); err != nil {
		return 0, err
	}
	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	candidate := cloneItem(item)
	candidate.Tags = append(candidate.Tags, clean)
	candidate.UpdatedAt = s.nowFn()
	if err := ds.updateItemMutable(ctx, candidate); err != nil {
		return 0, fmt.Errorf("写入标签失败: %w", err)
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return 1, nil
}

// moveItemPlan 描述一条待移动条目的源文件、内容基线、目标落点与新相对路径。
type moveItemPlan struct {
	index      int
	item       model.AssetItem
	srcAbs     string
	fileName   string
	srcSize    int64
	srcMtimeNs int64
	srcSha256  string
	origBody   string
	dstAbs     string
	dstRel     string
}

func sourceFileMatchesBaseline(srcAbs string, size, mtimeNs int64, sha string) bool {
	info, err := os.Stat(srcAbs)
	if err != nil || info.IsDir() {
		return false
	}
	if info.Size() != size || info.ModTime().UnixNano() != mtimeNs {
		return false
	}
	curHash, err := libfs.Sha256File(srcAbs)
	if err != nil {
		return false
	}
	return curHash == sha
}

// MoveItemsToMount 把多选条目（自动展开整组成员后去重）移动到 Hub 内的另一个可写文件夹：
//   - 仅 Hub 模式可用；目标必须在线、可写、且不是内置收藏夹目录；
//   - 跳过已在目标文件夹的条目与无本地文件的 link / note 条目；
//   - 先记录源文件 (Size, MtimeNs, Sha256) 基线并独占落位到目标文件夹根目录（同卷克隆/跨卷拷贝），
//     提交前与删除旧文件前双重复验源文件基线：若复制或提交期间被外部程序/Agent 修改，
//     立即中止该项移动、保留新版本源文件并回滚目标副本与数据库行，绝不覆盖或误删用户新改动。
func (s *LibraryStore) MoveItemsToMount(itemIDs []string, targetMountUID string) (int, error) {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return 0, fmt.Errorf("仅在统一数据目录（Hub）模式下支持批量移动文件夹")
	}
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，批量移动已被拦截（可先从备份恢复或重新选择库）")
		return 0, fmt.Errorf("当前库处于只读保护模式，无法批量移动")
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，批量移动未执行；插回磁盘并点击「重新检测」后再试")
		return 0, fmt.Errorf("当前库路径已失联，无法批量移动")
	}

	target, ok := s.MountByUID(targetMountUID)
	if !ok || target.State == model.MountStateRemoved {
		return 0, fmt.Errorf("目标文件夹不存在或已被移除")
	}
	if target.State != model.MountStateOnline {
		return 0, fmt.Errorf("目标文件夹「%s」当前离线，无法移入", target.DisplayName)
	}
	if target.Capability != model.MountCapabilityReadWrite {
		return 0, fmt.Errorf("目标文件夹「%s」已设为只读保护，无法移入", target.DisplayName)
	}
	if target.IsSystemHidden() {
		return 0, fmt.Errorf("目标文件夹「%s」是内置收藏夹目录，不能作为移动目标", target.DisplayName)
	}

	ids := s.expandBatchItemIDs(itemIDs)
	if len(ids) == 0 {
		return 0, nil
	}

	plans := make([]moveItemPlan, 0, len(ids))
	problems := make([]string, 0)
	for _, id := range ids {
		idx := -1
		for i := range s.baseItems {
			if s.baseItems[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		item := s.baseItems[idx]
		if item.MountID == target.ID || (item.MountUID != "" && item.MountUID == target.UID) {
			continue // 已在目标文件夹：无需移动
		}
		if item.RelativePath == "" || item.Kind == model.AssetKindLink || item.Kind == model.AssetKindNote {
			continue // 无本地文件的条目没有可移动的实体
		}
		if item.Space == model.ItemSpaceCollection {
			problems = append(problems, fmt.Sprintf("「%s」是收藏夹条目，请使用「转存为资产」移动到文件夹", item.Title))
			continue
		}
		srcMount, mounted := s.MountForItem(item)
		if !mounted || srcMount.State != model.MountStateOnline {
			problems = append(problems, fmt.Sprintf("「%s」所属文件夹当前离线或已移除，已跳过", item.Title))
			continue
		}
		if !srcMount.Capability.CanTrash() {
			problems = append(problems, fmt.Sprintf("「%s」所属文件夹「%s」已设为只读保护，已跳过", item.Title, srcMount.DisplayName))
			continue
		}
		srcAbs := filepath.Join(srcMount.RootPath, filepath.FromSlash(item.RelativePath))
		within, withinErr := libfs.RealPathWithin(srcMount.RootPath, srcAbs)
		if withinErr != nil || !within {
			problems = append(problems, fmt.Sprintf("「%s」源文件真实路径不在文件夹内（可能是符号链接），已跳过", item.Title))
			continue
		}
		info, statErr := os.Stat(srcAbs)
		if statErr != nil || info.IsDir() {
			problems = append(problems, fmt.Sprintf("「%s」源文件已缺失，已跳过", item.Title))
			continue
		}
		srcHash, hashErr := libfs.Sha256File(srcAbs)
		if hashErr != nil {
			problems = append(problems, fmt.Sprintf("「%s」读取源文件指纹失败（%v），已跳过", item.Title, hashErr))
			continue
		}
		plans = append(plans, moveItemPlan{
			index:      idx,
			item:       item,
			srcAbs:     srcAbs,
			fileName:   filepath.Base(srcAbs),
			srcSize:    info.Size(),
			srcMtimeNs: info.ModTime().UnixNano(),
			srcSha256:  srcHash,
		})
	}
	if len(plans) == 0 {
		return 0, joinBatchProblems("批量移动未执行", problems)
	}

	// 阶段一：逐个独占落位到目标文件夹根目录，并登记在途落位防对账误判为新文件。
	placedPaths := make([]string, 0, len(plans))
	inflightRels := make([]string, 0, len(plans))
	cleanupPlaced := func(cause error) (int, error) {
		var cleanupErrs []error
		for _, rel := range inflightRels {
			s.unregisterCollectionPlacement(target.ID, rel)
		}
		for _, p := range placedPaths {
			if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("清理刚落位的文件失败（%s）: %w", p, rmErr))
			}
		}
		if len(cleanupErrs) > 0 {
			return 0, errors.Join(append([]error{cause}, cleanupErrs...)...)
		}
		return 0, cause
	}

	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	activePlans := make([]moveItemPlan, 0, len(plans))
	for i := range plans {
		plan := plans[i]
		tmpPath := s.collectionTempPath("move")
		if stageErr := libfs.StageFileToTemp(plan.srcAbs, tmpPath); stageErr != nil {
			_ = os.Remove(tmpPath)
			return cleanupPlaced(fmt.Errorf("暂存「%s」失败: %w", plan.item.Title, stageErr))
		}
		// 复制完成后立刻核对源文件基线：若复制期间被外部程序替换，丢弃暂存并保留源文件
		if !sourceFileMatchesBaseline(plan.srcAbs, plan.srcSize, plan.srcMtimeNs, plan.srcSha256) {
			_ = os.Remove(tmpPath)
			problems = append(problems, fmt.Sprintf("「%s」在移动复制期间被外部程序修改，已中止该项移动并保留源文件", plan.item.Title))
			continue
		}
		placedName, placeErr := libfs.PlaceStagedFileIntoDir(target.RootPath, tmpPath, plan.fileName)
		if placeErr != nil {
			if rmErr := libfs.RemoveResidual(tmpPath, placeErr); rmErr != nil {
				return cleanupPlaced(fmt.Errorf("落位「%s」失败: %w", plan.item.Title, rmErr))
			}
			return cleanupPlaced(fmt.Errorf("落位「%s」失败: %w", plan.item.Title, placeErr))
		}
		placedPath := filepath.Join(target.RootPath, placedName)
		within, withinErr := libfs.RealPathWithin(target.RootPath, placedPath)
		if withinErr != nil || !within {
			_ = os.Remove(placedPath)
			return cleanupPlaced(fmt.Errorf("落位后的真实路径越出目标文件夹，已拒绝移动: %s", placedPath))
		}
		relPath, relErr := filepath.Rel(target.RootPath, placedPath)
		if relErr != nil {
			_ = os.Remove(placedPath)
			return cleanupPlaced(fmt.Errorf("计算落位相对路径失败: %w", relErr))
		}
		relSlash := filepath.ToSlash(relPath)
		placedPaths = append(placedPaths, placedPath)
		inflightRels = append(inflightRels, relSlash)
		plan.dstAbs = placedPath
		plan.dstRel = relSlash
		s.registerCollectionPlacement(target.ID, relSlash)
		activePlans = append(activePlans, plan)
	}
	plans = activePlans
	if len(plans) == 0 {
		err := joinBatchProblems("批量移动未执行", problems)
		if err != nil {
			s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		}
		return 0, err
	}

	// 阶段二：单事务更新归属、相对路径、存储语义与 FTS 行。
	storage := "in_place"
	if target.Kind == model.MountKindSystemInbox {
		storage = "managed"
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(plans)*3+1)
	movedItems := make([]model.AssetItem, 0, len(plans))
	for i := range plans {
		plan := &plans[i]
		dbID := itemDBID(plan.item)
		if dbID <= 0 {
			return cleanupPlaced(fmt.Errorf("条目「%s」尚未落库，无法移动", plan.item.Title))
		}
		existingBody, bodyErr := ds.queryItemBody(ctx, dbID)
		if bodyErr != nil {
			return cleanupPlaced(bodyErr)
		}
		plan.origBody = existingBody
		moved := cloneItem(plan.item)
		moved.MountID = target.ID
		moved.MountUID = target.UID
		moved.RelativePath = plan.dstRel
		moved.LocalFilePath = plan.dstAbs
		moved.Storage = storage
		moved.Space = model.ItemSpaceMount
		moved.UpdatedAt = now
		moved.FileHealth = model.FileHealth{}
		dstSize := moved.SizeBytes
		dstMtime := nowMs
		var dstInode int64
		if dstInfo, stErr := os.Stat(plan.dstAbs); stErr == nil {
			dstSize = dstInfo.Size()
			moved.SizeBytes = dstSize
			dstMtime = dstInfo.ModTime().UnixMilli()
		}
		if _, ino, inoErr := libfs.StatDirIdentity(plan.dstAbs); inoErr == nil && ino != 0 {
			dstInode = int64(ino)
		}
		movedItems = append(movedItems, moved)
		stmts = append(stmts,
			sqlite.Statement{
				SQL: `UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`,
				Args: []any{target.ID, schema.NullableString(plan.dstRel), schema.NullableString(storage),
					string(model.ItemSpaceMount), dstSize, dstMtime, dstInode, nowMs, dbID},
			},
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
			sqlite.Statement{
				SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
				Args: []any{dbID, schema.BuildItemFTSBody(moved, existingBody)},
			},
		)
	}
	if len(stmts) > 0 {
		if _, txErr := s.db.Transaction(ctx, stmts); txErr != nil {
			return cleanupPlaced(fmt.Errorf("写入移动结果失败: %w", txErr))
		}
	}
	for _, rel := range inflightRels {
		s.unregisterCollectionPlacement(target.ID, rel)
	}

	// 阶段三：对源文件执行「同目录原子 rename 隔离 → 复验隔离文件基线 → 仅删已验旧字节」闭环，
	// 彻底消除校验与 os.Remove 之间的 TOCTOU 窗口：
	//   - 若外部程序在 rename 前替换了源文件，隔离文件基线必不匹配，立即无覆写放回原路径并回滚 DB 与目标副本；
	//   - 若外部程序在 rename 后向原路径写入了新文件，我们仅删隔离文件，新版本原路径纹丝不动。
	deleteProblems := make([]string, 0)
	movedCount := 0
	for i := range plans {
		plan := &plans[i]
		moved := movedItems[i]
		if s.moveBeforeRemoveHook != nil {
			s.moveBeforeRemoveHook(plan.srcAbs)
		}

		var randBuf [8]byte
		_, _ = rand.Read(randBuf[:])
		quarantinePath := filepath.Join(filepath.Dir(plan.srcAbs), ".assetry-move-rm-"+hex.EncodeToString(randBuf[:]))

		rollbackMovedItem := func(reason string) {
			dbID := itemDBID(plan.item)
			origMountArg := any(nil)
			if plan.item.MountID > 0 {
				origMountArg = plan.item.MountID
			}
			origSpace := string(plan.item.Space)
			if origSpace == "" {
				origSpace = string(model.ItemSpaceMount)
			}
			rollbackStmts := []sqlite.Statement{
				{
					SQL: `UPDATE items SET mount_id = ?, rel_path = ?, storage = ?, space = ?, updated_at = ? WHERE id = ?`,
					Args: []any{origMountArg, schema.NullableString(plan.item.RelativePath), schema.NullableString(plan.item.Storage),
						origSpace, plan.item.UpdatedAt.UnixMilli(), dbID},
				},
				{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
				{
					SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
					Args: []any{dbID, schema.BuildItemFTSBody(plan.item, plan.origBody)},
				},
			}
			if _, rbErr := s.db.Transaction(ctx, rollbackStmts); rbErr != nil {
				deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，但回滚索引失败（%v）", plan.item.Title, reason, rbErr))
				_ = s.reloadItemsFromDB()
				return
			}
			// 回滚清理目标副本前先核对内容哈希，防止误删被外部程序刚替换的目标文件；清理失败如实披露残留路径
			if curDstHash, hErr := libfs.Sha256File(plan.dstAbs); hErr == nil && curDstHash == plan.srcSha256 {
				if rmDstErr := os.Remove(plan.dstAbs); rmDstErr != nil && !os.IsNotExist(rmDstErr) {
					deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，但清理目标副本残留失败（%s: %v）", plan.item.Title, reason, plan.dstAbs, rmDstErr))
					return
				}
			} else if hErr != nil && !os.IsNotExist(hErr) {
				deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s，目标副本未能校验清理（%s: %v）", plan.item.Title, reason, plan.dstAbs, hErr))
				return
			}
			deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」%s", plan.item.Title, reason))
		}

		// 第一步：同目录原子隔离源文件
		if renErr := os.Rename(plan.srcAbs, quarantinePath); renErr != nil {
			if os.IsNotExist(renErr) {
				// 原路径已被外部移除，仍视为移动成功（目标副本已安全落位并提交 DB）
				s.baseItems[plan.index] = moved
				s.bumpItemRevision(moved.ID)
				movedCount++
				continue
			}
			rollbackMovedItem(fmt.Sprintf("隔离旧文件失败（%v），已中止该项移动并保留原文件", renErr))
			continue
		}
		if s.moveAfterQuarantineHook != nil {
			s.moveAfterQuarantineHook(plan.srcAbs)
		}

		// 第二步：复验隔离文件的 (Size, MtimeNs, Sha256) 是否仍是复制前的精确旧版本
		if !sourceFileMatchesBaseline(quarantinePath, plan.srcSize, plan.srcMtimeNs, plan.srcSha256) {
			// 隔离出来的是外部程序刚替换的新版本：优先无覆写硬链接放回原路径，再移除隔离名
			if linkErr := os.Link(quarantinePath, plan.srcAbs); linkErr == nil {
				_ = os.Remove(quarantinePath)
			} else {
				// 若原路径此时又被外部写入了更新版本，绝不覆写，从序号 2 起以独占方式放回同目录保留双份
				srcDir := filepath.Dir(plan.srcAbs)
				srcBase := filepath.Base(plan.srcAbs)
				restored := false
				for seq := 2; seq <= 1000; seq++ {
					conflictName := libfs.CollisionName(srcBase, seq)
					conflictPath := filepath.Join(srcDir, conflictName)
					if err := libfs.PlaceFileNoReplace(quarantinePath, conflictPath); err == nil {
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

		// 第三步：隔离文件经核验确为旧版本，直接删除隔离路径（即使原路径此时已有外部新文件也绝不受伤）
		if rmErr := os.Remove(quarantinePath); rmErr != nil && !os.IsNotExist(rmErr) {
			deleteProblems = append(deleteProblems, fmt.Sprintf("「%s」隔离旧文件未能删除（%s: %v）", moved.Title, quarantinePath, rmErr))
		}
		s.baseItems[plan.index] = moved
		s.bumpItemRevision(moved.ID)
		movedCount++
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

// joinBatchProblems 把逐条跳过/失败原因组装成可直接展示的错误；没有问题时返回 nil。
func joinBatchProblems(prefix string, problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s：%s", prefix, strings.Join(problems, "；"))
}

// DeleteItemGroups 批量删除多选条目（自动展开整组成员后去重）：
//   - 只选到 1 条时与既有单条删除行为、文案、撤回完全一致；
//   - 含需要二次确认的库内原文件时，挂起同一个 PendingInPlaceDelete（ItemIDs 为整批成员，
//     标题注明条数），用户确认后整批一起删除；
//   - 无需确认时直接整批软删除并移入系统废纸篓，所有快照打包成同一条撤回记录，
//     一次 UndoLastDelete 即可完整恢复整批被删条目。
func (s *LibraryStore) DeleteItemGroups(itemIDs []string) DeleteOutcome {
	members := s.expandBatchItemIDs(itemIDs)
	if len(members) == 0 {
		return DeleteFailed
	}
	if len(members) == 1 {
		return s.DeleteItem(members[0])
	}

	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）")
		return DeleteFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return DeleteFailed
	}

	// 逐条前置校验挂载归属、在线态与删除权限（Hub 模式失败关闭）
	for _, id := range members {
		item, ok := s.ItemByID(id)
		if !ok {
			continue
		}
		if err := s.checkItemDeletable(item); err != nil {
			s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
			return DeleteFailed
		}
	}

	// 含库内原文件时整批一起等用户确认，绝不静默删除用户自己的文件
	for _, id := range members {
		item, ok := s.ItemByID(id)
		if !ok || !s.requiresInPlaceDeleteConfirm(item) {
			continue
		}
		s.PendingInPlaceDelete = &PendingInPlaceDelete{
			ItemID:    item.ID,
			Title:     fmt.Sprintf("%s 等 %d 项", item.Title, len(members)),
			RelPath:   item.RelativePath,
			MemberIDs: members,
		}
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("所选 %d 项中含库内原文件「%s」：确认后会把 %d 项一起移入系统废纸篓（稍后可一次撤回）", len(members), item.Title, len(members)))
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteGroupNow(members, false, true)
}
