package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

// ScreenshotCleanupCutoffs 是「清理过期截屏」允许的预设阈值（几个月前），
// 判定一律按截屏条目的 created_at（本机日历月），不看文件 mtime。
var ScreenshotCleanupCutoffs = []int{3, 6, 12}

// metaKeyScreenshotsAutoTagCleaned 标记一次性清理截屏挂载内历史自动「截图」标签已完成。
const metaKeyScreenshotsAutoTagCleaned = "screenshots_auto_tag_cleaned_v1"

func validScreenshotCutoff(months int) bool {
	for _, m := range ScreenshotCleanupCutoffs {
		if m == months {
			return true
		}
	}
	return false
}

// ScreenshotCleanupPlan 描述某个阈值下将被清理的过期截屏，以及被安全跳过（已标记/被引用）的项数。
type ScreenshotCleanupPlan struct {
	MonthsAgo int
	Cutoff    time.Time
	Items     []model.AssetItem
	Skipped   int
	SizeBytes int64
}

// Count 返回本次待清理的截屏张数。
func (p ScreenshotCleanupPlan) Count() int { return len(p.Items) }

// ScreenshotCleanupResult 是真正执行清理后的结果，用于前端提示与 Cmd+Z 撤回。
type ScreenshotCleanupResult struct {
	Deleted   int
	Skipped   int
	SizeBytes int64
	CanUndo   bool
	Message   string
}

// PreviewExpiredScreenshots 按 created_at 精确区分 3/6/12 个月前的截屏，
// 并默认跳过打过标签、写了非空备注、在资产树精选在用、或存在 item_relations 血缘引用的截屏。
func (s *LibraryStore) PreviewExpiredScreenshots(months int) (plan ScreenshotCleanupPlan, err error) {
	defer catchErr(&err)
	guardf(!validScreenshotCutoff(months), "不支持的清理阈值: %d（只允许 3 / 6 / 12 个月前）", months)
	guardf(s.db == nil, "数据库未打开，无法统计过期截屏")
	cutoff := s.nowFn().AddDate(0, -months, 0)
	return s.PreviewExpiredScreenshotsBefore(cutoff, months)
}

// PreviewExpiredScreenshotsBefore 按任意 cutoff 时间点预览过期截屏，跳过已标记或被引用的截屏。
func (s *LibraryStore) PreviewExpiredScreenshotsBefore(cutoff time.Time, monthsHint int) (plan ScreenshotCleanupPlan, err error) {
	defer catchErr(&err)
	guardf(s.db == nil, "数据库未打开，无法统计过期截屏")
	mount, ok := s.ScreenshotsMount()
	guardf(!ok || mount.State == model.MountStateRemoved, "找不到截屏目录，无法统计过期截屏")
	plan = ScreenshotCleanupPlan{MonthsAgo: monthsHint, Cutoff: cutoff, Items: make([]model.AssetItem, 0, 16)}
	treePlaced, err := s.activeTreePlacedUIDs()
	check(err)
	related, err := s.relationLinkedUIDs()
	check(err)
	for _, item := range s.baseItems {
		if !s.IsScreenshotItem(item) || item.FileHealth.Missing {
			continue
		}
		if !item.CreatedAt.Before(cutoff) {
			continue
		}
		if len(item.Tags) > 0 || strings.TrimSpace(item.Note) != "" || treePlaced[item.UID] || related[item.UID] {
			plan.Skipped++
			continue
		}
		plan.Items = append(plan.Items, item)
		plan.SizeBytes += max(0, item.SizeBytes)
	}
	return plan, nil
}

// CleanupExpiredScreenshots 按预览结果把过期截屏经既有废纸篓路径移入系统废纸篓，
// 保留单步撤回（Cmd+Z 复用 DeleteItemGroups 的 undo 栈）。
func (s *LibraryStore) CleanupExpiredScreenshots(months int) (result ScreenshotCleanupResult, err error) {
	defer catchErr(&err)
	guardf(!validScreenshotCutoff(months), "不支持的清理阈值: %d（只允许 3 / 6 / 12 个月前）", months)
	return s.CleanupExpiredScreenshotsBefore(s.nowFn().AddDate(0, -months, 0), months)
}

// CleanupExpiredScreenshotsBefore 按任意 cutoff 时间点把过期截屏移入系统废纸篓，可 Cmd+Z 撤回。
func (s *LibraryStore) CleanupExpiredScreenshotsBefore(cutoff time.Time, monthsHint int) (result ScreenshotCleanupResult, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("清理过期截屏"))
	mount, ok := s.ScreenshotsMount()
	guardf(!ok, "找不到截屏目录，无法清理过期截屏")
	guardf(mount.State != model.MountStateOnline || !mount.Capability.CanTrash(), "截屏目录当前离线或只读保护，无法清理过期截屏")
	plan, err := s.PreviewExpiredScreenshotsBefore(cutoff, monthsHint)
	check(err)
	result.Skipped = plan.Skipped
	if len(plan.Items) == 0 {
		result.Message = pick(plan.Skipped > 0, fmt.Sprintf("没有需要清理的过期截屏（已跳过 %d 项已标记/被引用的截屏）", plan.Skipped), "没有需要清理的过期截屏")
		return result, nil
	}
	ids := make([]string, 0, len(plan.Items))
	for _, item := range plan.Items {
		ids = append(ids, item.ID)
	}
	outcome := s.DeleteItemGroups(ids)
	if outcome == DeleteNeedsInPlaceConfirm {
		// 弹窗里的预览与确认已经是用户的确认动作，这里直接完成库内原文件入废纸篓。
		outcome = s.ConfirmPendingInPlaceDelete()
	}
	if outcome != DeletePerformed {
		return result, fmt.Errorf("清理过期截屏未执行：截屏目录离线、只读或文件移动失败")
	}
	result.Deleted, result.SizeBytes, result.CanUndo = len(ids), plan.SizeBytes, s.HasUndoableDelete()
	result.Message = fmt.Sprintf("已清理 %d 张过期截屏并移入系统废纸篓（可撤回）", result.Deleted)
	return result, nil
}

// activeTreePlacedUIDs 返回资产树上仍在用（retired = 0）的条目 uid 集合。
func (s *LibraryStore) activeTreePlacedUIDs() (map[string]bool, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT item_uid FROM tree_placements WHERE retired = 0`)
	if err != nil {
		return nil, fmt.Errorf("读取资产树挂靠关系失败: %w", err)
	}
	out := make(map[string]bool, len(rows.Values))
	for _, r := range rows.Values {
		if uid := trim(asString(r[0])); uid != "" {
			out[uid] = true
		}
	}
	return out, nil
}

// relationLinkedUIDs 返回任意方向存在 item_relations 血缘引用的 uid 集合。
func (s *LibraryStore) relationLinkedUIDs() (map[string]bool, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT from_uid FROM item_relations UNION SELECT to_uid FROM item_relations`)
	if err != nil {
		return nil, fmt.Errorf("读取血缘引用失败: %w", err)
	}
	out := make(map[string]bool, len(rows.Values))
	for _, r := range rows.Values {
		if uid := trim(asString(r[0])); uid != "" {
			out[uid] = true
		}
	}
	return out, nil
}

// MoveScreenshotsToLibrary 把截屏正式移入「全部」（files/）：优先同卷 os.Rename 原子移动，
// 同名走 CollisionName 加 (2) 后缀绝不覆盖；跨卷回退复制 + SHA-256 校验 + 删除原文件。
// 同一 SQLite 事务只更新 mount_id / rel_path / storage / updated_at，保留 id、uid、标签、备注、
// OCR、缩略图与 item_relations 血缘；移入后脱离截屏区、进入「全部」，过期清理不再命中。
func (s *LibraryStore) MoveScreenshotsToLibrary(itemIDs []string) (moved int, err error) {
	defer catchErr(&err)
	guardf(s == nil || !s.hubMode || s.CurrentLocation == nil, "仅在统一数据目录模式下支持把截屏移入「全部」")
	check(s.requireDBWritable("把截屏移入「全部」"))
	shots, ok := s.ScreenshotsMount()
	guardf(!ok, "找不到截屏目录，无法把截屏移入「全部」")
	guardf(shots.State != model.MountStateOnline || !shots.Capability.CanTrash(), "截屏目录当前离线或只读保护，无法移入「全部」")
	target, ok := s.InboxMount()
	guardf(!ok || target.State != model.MountStateOnline || !target.Capability.CanWrite(), "「全部」目录当前离线或只读保护，无法承接截屏")
	ids := s.expandBatchItemIDs(itemIDs)
	if len(ids) == 0 {
		return 0, nil
	}
	type movePlan struct {
		index    int
		item     model.AssetItem
		srcAbs   string
		dstAbs   string
		dstRel   string
		size     int64
		sha256   string
		fileName string
	}
	plans, problems := make([]movePlan, 0, len(ids)), []string(nil)
	for _, id := range ids {
		idx := s.findItemIndex(id)
		if idx < 0 {
			continue
		}
		item := s.baseItems[idx]
		if !s.IsScreenshotItem(item) {
			problems = append(problems, fmt.Sprintf("「%s」不是截屏，已跳过", item.Title))
			continue
		}
		if item.RelativePath == "" || item.Kind == model.AssetKindLink || item.Kind == model.AssetKindNote {
			problems = append(problems, fmt.Sprintf("「%s」没有可移动的截屏文件，已跳过", item.Title))
			continue
		}
		srcAbs := filepath.Join(shots.RootPath, filepath.FromSlash(item.RelativePath))
		if within, wErr := libfs.RealPathWithin(shots.RootPath, srcAbs); wErr != nil || !within {
			problems = append(problems, fmt.Sprintf("「%s」源文件真实路径不在截屏目录内，已跳过", item.Title))
			continue
		}
		info, statErr := os.Stat(srcAbs)
		if statErr != nil || !info.Mode().IsRegular() {
			problems = append(problems, fmt.Sprintf("「%s」源文件已缺失，已跳过", item.Title))
			continue
		}
		sum, hErr := libfs.Sha256File(srcAbs)
		if hErr != nil {
			problems = append(problems, fmt.Sprintf("「%s」读取内容指纹失败（%v），已跳过", item.Title, hErr))
			continue
		}
		plans = append(plans, movePlan{index: idx, item: item, srcAbs: srcAbs, size: info.Size(), sha256: sum, fileName: filepath.Base(srcAbs)})
	}
	if len(plans) == 0 {
		return 0, joinBatchProblems("把截屏移入「全部」未执行", problems)
	}
	// 逐个分配目标名并移动：每次先占位再轮到下一个，保证同名冲突走后缀而不是互相覆盖。
	placed := make([]movePlan, 0, len(plans))
	rollback := func(cause error) (int, error) {
		errs := []error{cause}
		for i := len(placed) - 1; i >= 0; i-- {
			p := placed[i]
			if back, bErr := libfs.ResolveAvailablePath(filepath.Dir(p.srcAbs), p.fileName); bErr != nil {
				errs = append(errs, fmt.Errorf("回滚「%s」失败: %w", p.item.Title, bErr))
			} else if mErr := moveFileNoReplace(p.dstAbs, back); mErr != nil {
				errs = append(errs, fmt.Errorf("回滚「%s」失败: %w", p.item.Title, mErr))
			}
		}
		return 0, errors.Join(errs...)
	}
	for _, plan := range plans {
		dstAbs, aErr := libfs.ResolveAvailablePath(target.RootPath, plan.fileName)
		if aErr != nil {
			return rollback(fmt.Errorf("分配「%s」目标文件名失败: %w", plan.item.Title, aErr))
		}
		rel, rErr := filepath.Rel(target.RootPath, dstAbs)
		if rErr != nil {
			return rollback(fmt.Errorf("计算「%s」目标相对路径失败: %w", plan.item.Title, rErr))
		}
		if within, wErr := libfs.RealPathWithin(target.RootPath, dstAbs); wErr != nil || !within {
			return rollback(fmt.Errorf("「%s」目标路径越出「全部」目录，已拒绝移动", plan.item.Title))
		}
		if mErr := moveFileNoReplace(plan.srcAbs, dstAbs); mErr != nil {
			return rollback(fmt.Errorf("移动「%s」失败: %w", plan.item.Title, mErr))
		}
		if got, hErr := libfs.Sha256File(dstAbs); hErr != nil || got != plan.sha256 {
			_ = os.Remove(dstAbs)
			return rollback(fmt.Errorf("「%s」移动后内容校验不一致，已回滚", plan.item.Title))
		}
		plan.dstAbs, plan.dstRel = dstAbs, filepath.ToSlash(rel)
		placed = append(placed, plan)
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(placed))
	for i := range placed {
		dbID := itemDBID(placed[i].item)
		if dbID <= 0 {
			return rollback(fmt.Errorf("条目「%s」尚未落库，无法移动", placed[i].item.Title))
		}
		stmts = append(stmts, stmt(`UPDATE items SET mount_id = ?, rel_path = ?, storage = 'managed', updated_at = ? WHERE id = ?`, target.ID, schema.NullableString(placed[i].dstRel), nowMs, dbID))
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, txErr := s.db.Transaction(ctx, stmts); txErr != nil {
		return rollback(fmt.Errorf("写入截屏移动结果失败: %w", txErr))
	}
	for _, p := range placed {
		item := p.item
		item.MountID, item.MountUID, item.RelativePath, item.LocalFilePath = target.ID, target.UID, p.dstRel, p.dstAbs
		item.Storage, item.UpdatedAt, item.FileHealth, item.SizeBytes = "managed", now, model.FileHealth{}, p.size
		s.baseItems[p.index] = item
		s.bumpItemRevision(item.ID)
	}
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已把 %d 张截屏移入「全部」", len(placed)))
	return len(placed), joinBatchProblems("把截屏移入「全部」部分完成", problems)
}

// moveFileNoReplace 同卷优先排他硬链接落位（绝不覆盖目标），跨卷退回复制 + 删除原文件（调用方负责哈希校验）。
func moveFileNoReplace(src, dst string) error {
	if err := libfs.PlaceFileNoReplace(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if _, err := libfs.CloneOrCopyFile(src, dst); err != nil {
		return err
	}
	if err := os.Remove(src); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("复制完成但删除原文件失败: %w", err)
	}
	return nil
}

// cleanLegacyScreenshotAutoTagsOnce 一次性移除截屏挂载内条目上的历史自动「截图」标签，
// 保留非截屏挂载上的手动标签与其它标签，并同步重建受影响条目的 FTS 索引。
// 若无其他条目引用且不在 user_tags_v1 中，同时删除 tags 表中的孤立「截图」行。
func (s *LibraryStore) cleanLegacyScreenshotAutoTagsOnce() (cleaned int, err error) {
	defer catchErr(&err)
	if s == nil || s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return 0, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := &dbStore{db: s.db}
	if must(ds.queryStr(ctx, "读取截屏标签清理标记", `SELECT value FROM meta WHERE key = ?`, metaKeyScreenshotsAutoTagCleaned)) == "1" {
		return 0, nil
	}
	shotsMount, ok := s.ScreenshotsMount()
	if !ok {
		return 0, nil
	}
	tagRows, qErr := s.db.Query(ctx, `SELECT id FROM tags WHERE name = ? COLLATE NOCASE LIMIT 1`, "截图")
	checkf(qErr, "查询历史截图标签失败")
	stmts := make([]sqlite.Statement, 0, 8)
	var updatedIdxs []int
	if len(tagRows.Values) > 0 {
		tagID := rowInt(tagRows.Values[0], 0)
		stmts = append(stmts, stmt(`DELETE FROM item_tags WHERE tag_id = ? AND item_id IN (SELECT id FROM items WHERE mount_id = ?)`, tagID, shotsMount.ID))
		refRows, rErr := s.db.Query(ctx, `SELECT COUNT(*) FROM item_tags WHERE tag_id = ? AND item_id NOT IN (SELECT id FROM items WHERE mount_id = ?)`, tagID, shotsMount.ID)
		checkf(rErr, "检查其他挂载的截图标签引用失败")
		remainingRefs := 0
		if len(refRows.Values) > 0 {
			remainingRefs = int(rowInt(refRows.Values[0], 0))
		}
		userTags, _ := s.loadUserTags()
		inUserTags := slices.ContainsFunc(userTags, func(t string) bool { return strings.EqualFold(t, "截图") })
		if remainingRefs == 0 && !inUserTags {
			stmts = append(stmts, stmt(`DELETE FROM tags WHERE id = ?`, tagID))
		}
		nowMs := s.nowFn().UnixMilli()
		for idx := range s.baseItems {
			item := s.baseItems[idx]
			if item.MountID != shotsMount.ID || !slices.ContainsFunc(item.Tags, func(t string) bool { return strings.EqualFold(t, "截图") }) {
				continue
			}
			updated := cloneItem(item)
			updated.Tags = slices.DeleteFunc(slices.Clone(updated.Tags), func(t string) bool { return strings.EqualFold(t, "截图") })
			if dbID := itemDBID(updated); dbID > 0 {
				body, _ := ds.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, dbID)
				ftsItem := updated
				if ftsItem.OCR.Text == "" {
					if ocrTxt, oErr := ds.queryStr(ctx, "读取 OCR", `SELECT text FROM ocr_text WHERE item_id = ?`, dbID); oErr == nil {
						ftsItem.OCR.Text = ocrTxt
					}
				}
				stmts = append(stmts, stmt(`UPDATE items SET updated_at = ? WHERE id = ?`, nowMs, dbID))
				stmts = appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(ftsItem, body))
			}
			updatedIdxs = append(updatedIdxs, idx)
		}
	}
	stmts = append(stmts, stmt(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`, metaKeyScreenshotsAutoTagCleaned))
	_, txErr := s.db.Transaction(ctx, stmts)
	check(txErr)
	now := s.nowFn()
	for _, idx := range updatedIdxs {
		tags := slices.DeleteFunc(slices.Clone(s.baseItems[idx].Tags), func(t string) bool { return strings.EqualFold(t, "截图") })
		if len(tags) == 0 {
			tags = nil
		}
		s.baseItems[idx].Tags = tags
		s.baseItems[idx].UpdatedAt = now
		s.bumpItemRevision(s.baseItems[idx].ID)
		cleaned++
	}
	if cleaned > 0 {
		s.invalidateSearchCache()
	}
	return cleaned, nil
}
