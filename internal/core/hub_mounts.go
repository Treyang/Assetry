package core

import (
	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	DefaultMountScanMaxFiles = 50000
	SmallTextMountMaxItems   = 200
)

var ErrMountScanLimitExceeded = errors.New("目标目录文件数超过安全上限，请确认或追加排除规则")

type AddMountOptions struct {
	DisplayName  string
	DefaultTier  model.MountDefaultTier
	Template     model.MountTemplate
	Capability   model.MountCapability
	ExcludeRules []string
}

func (s *LibraryStore) filterMounts(includeHidden bool) []model.Mount {
	out := make([]model.Mount, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved && (includeHidden || !m.IsSystemHidden()) {
			out = append(out, cloneMount(m))
		}
	}
	return out
}
func (s *LibraryStore) Mounts() []model.Mount        { return s.filterMounts(true) }
func (s *LibraryStore) VisibleMounts() []model.Mount { return s.filterMounts(false) }
func (s *LibraryStore) MountByUID(uid string) (model.Mount, bool) {
	if norm, ok := identity.ParseULID(uid); ok && s.mountsByUID != nil {
		if m := s.mountsByUID[norm]; m != nil {
			return cloneMount(*m), true
		}
	}
	return model.Mount{}, false
}
func (s *LibraryStore) MountByID(id int64) (model.Mount, bool) {
	if id > 0 && s.mountsByID != nil {
		if m := s.mountsByID[id]; m != nil {
			return cloneMount(*m), true
		}
	}
	return model.Mount{}, false
}
func cloneMount(m model.Mount) model.Mount {
	m.ExcludeRules = slices.Clone(m.ExcludeRules)
	return m
}
func (s *LibraryStore) rebuildMountIndex() {
	s.mountsByID, s.mountsByUID = make(map[int64]*model.Mount, len(s.mounts)), make(map[string]*model.Mount, len(s.mounts))
	for i := range s.mounts {
		m := &s.mounts[i]
		s.mountsByID[m.ID], s.mountsByUID[m.UID] = m, m
	}
}
func (s *LibraryStore) mustWritableMount(mountUID, action string) model.Mount {
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法%s", action)
	m, ok := s.MountByUID(mountUID)
	guardf(!ok, "找不到挂载文件夹: %s", mountUID)
	return m
}
func (s *LibraryStore) reloadMountsFromDB(ctx context.Context) (err error) {
	defer catchErr(&err)
	if s.db == nil {
		s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		return nil
	}
	if !must(hasMountsTable(ctx, s.db)) {
		s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		return nil
	}
	rows := mustWrap(s.db.Query(ctx, `SELECT id, uid, kind, default_tier, template, capability, display_name, root_path,
COALESCE(volume_uuid,''), COALESCE(root_dev,0), COALESCE(root_inode,0), COALESCE(legacy_library_uid,''),
COALESCE(exclude_rules,''), state, sort_order, created_at, updated_at, COALESCE(last_scan_at,0)
FROM mounts WHERE state != 'removed' ORDER BY sort_order ASC, id ASC`))("读取挂载列表失败: %w")
	out := make([]model.Mount, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 18 {
			continue
		}
		m := model.Mount{ID: asInt64(r[0]), UID: asString(r[1]), Kind: model.MountKind(asString(r[2])), DefaultTier: model.MountDefaultTier(asString(r[3])), Template: model.MountTemplate(asString(r[4])), Capability: model.MountCapability(asString(r[5])), DisplayName: asString(r[6]), RootPath: asString(r[7]), VolumeUUID: asString(r[8]), RootDev: asInt64(r[9]), RootInode: asInt64(r[10]), LegacyLibraryUID: asString(r[11]), State: model.MountState(asString(r[13])), SortOrder: int(asInt64(r[14])), CreatedAt: time.UnixMilli(asInt64(r[15])), UpdatedAt: time.UnixMilli(asInt64(r[16]))}
		if lastScan := asInt64(r[17]); lastScan > 0 {
			m.LastScanAt = time.UnixMilli(lastScan)
		}
		if rawRules := trim(asString(r[12])); rawRules != "" {
			checkf(json.Unmarshal([]byte(rawRules), &m.ExcludeRules), "挂载「%s」的排除规则 JSON 已损坏（已拒绝降级放宽扫描范围）: %w", m.DisplayName)
		}
		out = append(out, s.normalizeScreenshotsMountKind(m))
	}
	s.mounts = out
	s.rebuildMountIndex()
	return nil
}
func hasMountsTable(ctx context.Context, db *sqlite.DB) (bool, error) {
	return dbTableExists(ctx, db, "mounts")
}
func (s *LibraryStore) activeMountRoots(excludeID int64) []string {
	roots := make([]string, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.ID != excludeID && m.State != model.MountStateRemoved {
			roots = append(roots, m.RootPath)
		}
	}
	return roots
}
func (s *LibraryStore) AddMount(rawPath string, opts AddMountOptions) (out model.Mount, err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法添加文件夹")
	val := must(libfs.ValidateMountCandidate(rawPath, s.HubDataDir(), s.activeMountRoots(0)))
	tier := pick(opts.DefaultTier != "", opts.DefaultTier, model.MountDefaultTierAsset)
	tmpl := pick(opts.Template != "", opts.Template, model.MountTemplateGallery)
	cap := pick(opts.Capability != "", opts.Capability, model.MountCapabilityReadWrite)
	guardf(!tier.Valid(), "无效的文件夹默认归属: %q", tier)
	guardf(!tmpl.Valid(), "无效的工作台模板: %q", tmpl)
	guardf(!cap.Valid(), "无效的挂载权限: %q", cap)
	displayName, rulesJSON := firstNonEmpty(trim(opts.DisplayName), val.DisplayName), ""
	if len(opts.ExcludeRules) > 0 {
		if b, mErr := json.Marshal(opts.ExcludeRules); mErr == nil {
			rulesJSON = string(b)
		}
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	ctx, cancel := dbCtx()
	defer cancel()
	res := mustWrap(s.db.Transaction(ctx, []sqlite.Statement{stmt(
		`INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, exclude_rules, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
		identity.NewULID(now), string(model.MountKindUser), string(tier), string(tmpl), string(cap), displayName, val.RealRootPath, val.Dev, val.Inode, schema.NullableString(rulesJSON), len(s.mounts)+1, nowMs, nowMs,
	)}))("登记文件夹挂载失败: %w")
	check(s.reloadMountsFromDB(ctx))
	s.invalidateSearchCache()
	if val.InICloudDrive {
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("「%s」位于 iCloud Drive 下，云端同步中的文件编辑可能产生冲突副本", displayName))
	}
	out, _ = s.MountByID(res[0].LastInsertID)
	return out, nil
}
func (s *LibraryStore) updateMountField(mountUID, col, val, errAction string) (err error) {
	defer catchErr(&err)
	m := s.mustWritableMount(mountUID, errAction)
	ctx, cancel := dbCtx()
	defer cancel()
	mustWrap(s.db.Execute(ctx, `UPDATE mounts SET `+col+` = ?, updated_at = ? WHERE id = ?`, val, s.nowFn().UnixMilli(), m.ID))("%s失败: %w", errAction)
	check(s.reloadMountsFromDB(ctx))
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) UpdateMountDefaultTier(mountUID string, tier model.MountDefaultTier) (err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法修改文件夹归属")
	guardf(!tier.Valid(), "无效的文件夹默认归属: %q", tier)
	m := s.mustWritableMount(mountUID, "修改文件夹归属")
	guardf(m.State != model.MountStateOnline || !m.Capability.CanWrite(), "文件夹「%s」当前离线或只读保护，无法修改归属", m.DisplayName)
	ctx, cancel := dbCtx()
	defer cancel()
	mustWrap(s.db.Transaction(ctx, []sqlite.Statement{stmt(`UPDATE mounts SET default_tier = ?, updated_at = ? WHERE id = ?`, string(tier), s.nowFn().UnixMilli(), m.ID)}))("更新文件夹归属失败: %w")
	check(s.reloadMountsFromDB(ctx))
	return s.reloadItemsFromDB()
}
func (s *LibraryStore) UpdateMountCapability(mountUID string, cap model.MountCapability) error {
	if !cap.Valid() {
		return fmt.Errorf("无效的文件夹权限: %q", cap)
	}
	return s.updateMountField(mountUID, "capability", string(cap), "修改文件夹权限")
}
func (s *LibraryStore) UpdateMountTemplate(mountUID string, tmpl model.MountTemplate) error {
	if !tmpl.Valid() {
		return fmt.Errorf("无效的工作台模板: %q", tmpl)
	}
	return s.updateMountField(mountUID, "template", string(tmpl), "修改工作台模板")
}

// IsBuiltinMountKind 仅保护内置「全部」、收藏夹与截屏目录；legacy_library 等迁移目录按普通用户文件夹允许增删与重命名。
func IsBuiltinMountKind(kind model.MountKind) bool {
	return kind == model.MountKindSystemInbox || kind == model.MountKindSystemCollections || kind == model.MountKindSystemScreenshots
}
func (s *LibraryStore) isBuiltinMount(m model.Mount) bool {
	return IsBuiltinMountKind(m.Kind) || s.isScreenshotsMount(m)
}
func (s *LibraryStore) RenameMount(mountUID, displayName string) error {
	name := trim(displayName)
	if name == "" {
		return fmt.Errorf("文件夹显示名称不能为空")
	}
	if m, ok := s.MountByUID(mountUID); ok && s.isBuiltinMount(m) {
		return fmt.Errorf("内置目录「%s」不可重命名", m.DisplayName)
	}
	return s.updateMountField(mountUID, "display_name", name, "重命名文件夹")
}
func (s *LibraryStore) RemoveMount(mountUID string) (err error) {
	defer catchErr(&err)
	m := s.mustWritableMount(mountUID, "移除文件夹")
	guardf(s.isBuiltinMount(m), "内置目录「%s」不可移除", m.DisplayName)
	s.rotateIngestRuntime()
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := dbCtx()
	defer cancel()
	mustWrap(s.db.Transaction(ctx, []sqlite.Statement{
		stmt(`DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE mount_id = ? AND deleted_at IS NULL)`, m.ID),
		stmt(`UPDATE items SET deleted_at = ?, updated_at = ? WHERE mount_id = ? AND deleted_at IS NULL`, nowMs, nowMs, m.ID),
		stmt(`UPDATE mounts SET state = 'removed', updated_at = ? WHERE id = ?`, nowMs, m.ID),
	}))("移除挂载文件夹失败: %w")
	check(s.reloadMountsFromDB(ctx))
	return s.reloadItemsFromDB()
}

// DissolveMount 解散文件夹分组：removeItems 为 true 时同 RemoveMount 移除组内条目记录（不动磁盘原文件）；
// 为 false 时先把组内条目保留并迁移到「全部」（files/），确保继续出现在「全部」中且原文件安全可访问。
func (s *LibraryStore) DissolveMount(mountUID string, removeItems bool) (moved int, err error) {
	defer catchErr(&err)
	if removeItems {
		check(s.RemoveMount(mountUID))
		return 0, nil
	}
	m := s.mustWritableMount(mountUID, "解散分组")
	guardf(s.isBuiltinMount(m), "内置目录「%s」不可解散", m.DisplayName)
	guardf(m.State != model.MountStateOnline || !m.Capability.CanWrite(), "文件夹「%s」当前离线或只读保护，请先恢复在线并设为可写，再解散并保留内容", m.DisplayName)
	inbox, ok := s.systemMount(model.MountKindSystemInbox)
	guardf(!ok || inbox.State != model.MountStateOnline || !inbox.Capability.CanWrite(), "「全部」当前离线或只读，无法承接保留的内容")
	var fileIDs []string
	var metaIDs []int64
	for _, it := range s.baseItems {
		if it.MountID != m.ID || it.Space == model.ItemSpaceCollection {
			continue
		}
		if it.RelativePath != "" && it.Kind != model.AssetKindLink && it.Kind != model.AssetKindNote {
			fileIDs = append(fileIDs, it.ID)
		} else if dbID := parseDBID(it.ID); dbID > 0 {
			metaIDs = append(metaIDs, dbID)
		}
	}
	if len(fileIDs) > 0 {
		n, mErr := s.MoveItemsToMount(fileIDs, inbox.UID)
		moved += n
		if mErr != nil {
			return moved, fmt.Errorf("解散分组已中止，部分内容未能迁入「全部」：%w", mErr)
		}
	}
	s.rotateIngestRuntime()
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := dbCtx()
	defer cancel()
	stmts := make([]sqlite.Statement, 0, len(metaIDs)+1)
	for _, id := range metaIDs {
		stmts = append(stmts, stmt(`UPDATE items SET mount_id = ?, storage = 'managed', updated_at = ? WHERE id = ? AND mount_id = ? AND deleted_at IS NULL`, inbox.ID, nowMs, id, m.ID))
	}
	stmts = append(stmts, stmt(`UPDATE mounts SET state = 'removed', updated_at = ? WHERE id = ?`, nowMs, m.ID))
	mustWrap(s.db.Transaction(ctx, stmts))("解散分组失败: %w")
	moved += len(metaIDs)
	check(s.reloadMountsFromDB(ctx))
	check(s.reloadItemsFromDB())
	return moved, nil
}
func (s *LibraryStore) systemMount(kind model.MountKind) (model.Mount, bool) {
	for _, m := range s.mounts {
		if m.Kind == kind && m.State != model.MountStateRemoved {
			return cloneMount(m), true
		}
	}
	return model.Mount{}, false
}
func (s *LibraryStore) RefreshMountOnlineStates() bool {
	if s.db == nil || len(s.mounts) == 0 {
		return false
	}
	nowMs, changed := s.nowFn().UnixMilli(), false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := range s.mounts {
		m := &s.mounts[i]
		if m.State == model.MountStateRemoved {
			continue
		}
		info, err := os.Stat(m.RootPath)
		target := pick(err == nil && info.IsDir(), model.MountStateOnline, model.MountStateOffline)
		if m.State != target {
			m.State, m.UpdatedAt, changed = target, time.UnixMilli(nowMs), true
			if !s.IsLibraryReadOnly {
				if _, err := s.db.Execute(ctx, `UPDATE mounts SET state = ?, updated_at = ? WHERE id = ?`, string(target), nowMs, m.ID); err != nil {
					s.notifyMain(model.NoticeError, fmt.Sprintf("更新文件夹「%s」在线状态失败：%v", m.DisplayName, err))
				}
			}
		}
	}
	if changed {
		s.rebuildMountIndex()
		s.invalidateSearchCache()
	}
	return changed
}
func (s *LibraryStore) RelocateMount(mountUID, newRawPath string) (out model.Mount, err error) {
	defer catchErr(&err)
	m := s.mustWritableMount(mountUID, "重新指定位置")
	guardf(s.isBuiltinMount(m), "内置目录不支持单独重定位，请在设置中迁移数据目录")
	val := must(libfs.ValidateMountCandidate(newRawPath, s.HubDataDir(), s.activeMountRoots(m.ID)))
	ctx, cancel := dbCtx()
	defer cancel()
	check(s.verifyRelocateMountTarget(ctx, m, val))
	mustWrap(s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, val.RealRootPath, val.Dev, val.Inode, s.nowFn().UnixMilli(), m.ID))("更新挂载路径失败: %w")
	check(s.reloadMountsFromDB(ctx))
	check(s.reloadItemsFromDB())
	out, _ = s.MountByID(m.ID)
	return out, nil
}
func (s *LibraryStore) verifyRelocateMountTarget(ctx context.Context, m model.Mount, val libfs.MountValidationResult) (err error) {
	defer catchErr(&err)
	if m.RootDev > 0 && m.RootInode > 0 && val.Dev == m.RootDev && val.Inode == m.RootInode {
		return nil
	}
	rows := mustWrap(s.db.Query(ctx, `SELECT rel_path, size, COALESCE(sha256,'') FROM items WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != '' ORDER BY id ASC LIMIT 5`, m.ID))("校验重定位目录样本失败: %w")
	for _, r := range rows.Values {
		if len(r) < 3 {
			continue
		}
		rel, wantSize, wantSHA := asString(r[0]), asInt64(r[1]), trim(asString(r[2]))
		cand := filepath.Join(val.RealRootPath, filepath.FromSlash(rel))
		within, wErr := libfs.RealPathWithin(val.RealRootPath, cand)
		guardf(wErr != nil || !within, "所选目录缺少原文件夹样本或路径越界（%s），已拒绝重新指定位置", rel)
		fi, sErr := os.Stat(cand)
		guardf(sErr != nil || !fi.Mode().IsRegular() || (wantSize > 0 && fi.Size() != wantSize), "所选目录中「%s」缺失或大小不符，已拒绝重新指定位置", rel)
		if wantSHA != "" {
			gotSHA, hErr := libfs.Sha256File(cand)
			guardf(hErr != nil || !strings.EqualFold(gotSHA, wantSHA), "所选目录中「%s」内容哈希与原记录不符，已拒绝重新指定位置", rel)
		}
	}
	return nil
}
func (s *LibraryStore) SetItemAssetTier(itemID string, tier model.AssetTier) error {
	return s.SetItemsAssetTierWithLock([]string{itemID}, tier, true)
}
func (s *LibraryStore) SetItemsAssetTier(itemIDs []string, tier model.AssetTier) error {
	return s.SetItemsAssetTierWithLock(itemIDs, tier, true)
}
func (s *LibraryStore) SetItemsAssetTierWithLock(itemIDs []string, tier model.AssetTier, locked bool) (err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法修改资产状态")
	guardf(tier != model.AssetTierAsset && tier != model.AssetTierSource, "无效的内容阶段: %q", tier)
	if len(itemIDs) == 0 {
		return nil
	}
	indices, dbIDs, seen := make([]int, 0, len(itemIDs)), make([]int64, 0, len(itemIDs)), make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		idx := s.findItemIndex(id)
		guardf(idx < 0, "找不到条目: %s", id)
		item := s.baseItems[idx]
		guardf(tier == model.AssetTierAsset && s.IsScreenshotItem(item), "请先将截屏移到普通文件夹再精选")
		guardf(item.Space == model.ItemSpaceCollection, "收藏夹条目不属于资产或原始资料，请使用「转存为资产」")
		check(s.checkItemMetadataWritable(item))
		dbID := itemDBID(item)
		guardf(dbID <= 0, "条目尚未落库: %s", id)
		indices, dbIDs = append(indices, idx), append(dbIDs, dbID)
	}
	lockInt, nowMs := pick(locked, 1, 0), s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, len(dbIDs))
	for i, dbID := range dbIDs {
		stmts[i] = stmt(`UPDATE items SET asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`, string(tier), lockInt, nowMs, dbID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mustWrap(s.db.Transaction(ctx, stmts))("批量更新条目资产状态失败: %w")
	now := time.UnixMilli(nowMs)
	for _, idx := range indices {
		s.baseItems[idx].AssetTier, s.baseItems[idx].TierLocked, s.baseItems[idx].UpdatedAt = tier, locked, now
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) AddItemRelation(fromUID, toUID string, kind model.RelationKind) (err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法记录血缘关联")
	normFrom, ok1 := identity.ParseULID(fromUID)
	normTo, ok2 := identity.ParseULID(toUID)
	guardf(!ok1 || !ok2, "血缘关联 uid 格式非法")
	guardf(normFrom == normTo, "不能将条目与自身建立血缘关联")
	guardf(!kind.Valid(), "无效的血缘关联类型: %q", kind)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows := mustWrap(s.db.Query(ctx, `SELECT COUNT(DISTINCT uid) FROM items WHERE deleted_at IS NULL AND uid IN (?, ?)`, normFrom, normTo))("校验血缘条目存在性失败: %w")
	guardf(len(rows.Values) == 0 || asInt64(rows.Values[0][0]) != 2, "来源或目标条目不存在（或已删除），已拒绝写入悬空血缘")
	mustWrap(s.db.Execute(ctx, `INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`, normFrom, normTo, string(kind), s.nowFn().UnixMilli()))("写入血缘关联失败: %w")
	return nil
}
func (s *LibraryStore) RemoveItemRelation(fromUID, toUID string, kind model.RelationKind) (err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "当前不可写，无法移除血缘关联")
	normFrom, ok1 := identity.ParseULID(fromUID)
	normTo, ok2 := identity.ParseULID(toUID)
	guardf(!ok1 || !ok2, "血缘关联 uid 格式非法")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = s.db.Execute(ctx, `DELETE FROM item_relations WHERE from_uid = ? AND to_uid = ? AND kind = ?`, normFrom, normTo, string(kind))
	return err
}
func (s *LibraryStore) queryRelationsBy(ctx context.Context, col, uid, errPrefix string) ([]model.ItemRelation, error) {
	rows, err := s.db.Query(ctx, `SELECT from_uid, to_uid, kind, created_at FROM item_relations WHERE `+col+` = ? ORDER BY created_at DESC`, uid)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", errPrefix, err)
	}
	out := make([]model.ItemRelation, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) >= 4 {
			out = append(out, model.ItemRelation{FromUID: asString(r[0]), ToUID: asString(r[1]), Kind: model.RelationKind(asString(r[2])), CreatedAt: time.UnixMilli(asInt64(r[3]))})
		}
	}
	return out, nil
}
func (s *LibraryStore) RelationsForUID(uid string) (sources, derived []model.ItemRelation, err error) {
	if s.db == nil {
		return nil, nil, nil
	}
	norm, ok := identity.ParseULID(uid)
	if !ok {
		return nil, nil, fmt.Errorf("uid 格式非法: %q", uid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if sources, err = s.queryRelationsBy(ctx, "from_uid", norm, "查询来源资料失败"); err == nil {
		derived, err = s.queryRelationsBy(ctx, "to_uid", norm, "查询衍生资产失败")
	}
	return sources, derived, err
}

type MountScanSnapshot struct {
	MountID, RootDev, RootInode int64
	MountUID, RootPath          string
	Offline                     bool
	ScannedAt                   time.Time
	Files                       map[string]diskFileStat
}

// 旧库程序自动生成的时间戳备份，不排除普通目录的同名 JSON 或备份中的实际素材。
func legacyBackupConfig(kind model.MountKind, rel string) bool {
	if kind != model.MountKindLegacyLibrary || !strings.HasPrefix(rel, "backup/") {
		return false
	}
	switch path.Base(rel) {
	case "settings.json", "metadata.json", "rules.json", "organization.json":
		stamp, _, ok := strings.Cut(rel[len("backup/"):], "/")
		if !ok || len(stamp) != 24 {
			return false
		}
		_, err := time.Parse("2006-01-02T15-04-05.000Z", stamp[:19]+"."+stamp[20:])
		return err == nil && stamp[19] == '-'
	}
	return false
}
func ScanMountFilesAsync(ctx context.Context, mount model.Mount, maxFiles int) (MountScanSnapshot, error) {
	snap := MountScanSnapshot{MountID: mount.ID, MountUID: mount.UID, RootPath: mount.RootPath, ScannedAt: time.Now(), Files: make(map[string]diskFileStat)}
	if info, err := os.Stat(mount.RootPath); err != nil || !info.IsDir() {
		snap.Offline = true
		return snap, nil
	}
	var err error
	if snap.RootDev, snap.RootInode, err = libfs.StatDirIdentity(mount.RootPath); err != nil {
		return snap, fmt.Errorf("读取挂载目录身份失败: %w", err)
	}
	maxFiles = pick(maxFiles > 0, maxFiles, DefaultMountScanMaxFiles)
	return snap, filepath.WalkDir(mount.RootPath, func(p string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || p == mount.RootPath {
			return err
		}
		isDir := d.IsDir()
		if d.Type()&os.ModeSymlink != 0 {
			if within, wErr := libfs.RealPathWithin(mount.RootPath, p); wErr != nil || !within {
				return nil
			}
			if st, sErr := os.Stat(p); sErr != nil || st.IsDir() {
				return nil
			}
		}
		if libfs.ShouldExcludeMountEntry(d.Name(), isDir, mount.ExcludeRules) {
			return pick[error](isDir, filepath.SkipDir, nil)
		}
		if isDir {
			return nil
		}
		fi, iErr := d.Info()
		if iErr != nil {
			return pick[error](os.IsNotExist(iErr), nil, iErr)
		}
		if !fi.Mode().IsRegular() || fi.Size() <= 0 {
			return nil
		}
		rel, rErr := filepath.Rel(mount.RootPath, p)
		if rErr != nil {
			return rErr
		}
		if legacyBackupConfig(mount.Kind, filepath.ToSlash(rel)) {
			return nil
		}
		if len(snap.Files) >= maxFiles {
			return fmt.Errorf("%w（>%d）", ErrMountScanLimitExceeded, maxFiles)
		}
		var ino uint64
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
			ino = st.Ino
		}
		relSlash := filepath.ToSlash(rel)
		snap.Files[relSlash] = diskFileStat{relPath: relSlash, absPath: p, size: fi.Size(), mtime: fi.ModTime().UnixMilli(), inode: ino}
		return nil
	})
}
func (s *LibraryStore) ReconcileMount(mountUID string) (ReconcileResult, error) {
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return ReconcileResult{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	snap, err := ScanMountFilesAsync(context.Background(), m, DefaultMountScanMaxFiles)
	if err != nil {
		return ReconcileResult{}, err
	}
	return s.ApplyMountScanSnapshot(snap)
}
func (s *LibraryStore) ApplyMountScanSnapshot(snap MountScanSnapshot) (result ReconcileResult, err error) {
	defer catchErr(&err)
	guardf(s.db == nil || s.IsLibraryReadOnly, "数据库未打开或处于只读保护模式，跳过对账")
	m, ok := s.MountByID(snap.MountID)
	if !ok || m.State == model.MountStateRemoved || snap.MountUID == "" || !strings.EqualFold(m.UID, snap.MountUID) || m.RootPath != snap.RootPath {
		return result, nil
	}
	if !snap.Offline {
		if curDev, curIno, sErr := libfs.StatDirIdentity(m.RootPath); sErr != nil || m.RootInode <= 0 || snap.RootInode <= 0 || curIno <= 0 || snap.RootDev != m.RootDev || snap.RootInode != m.RootInode || curDev != snap.RootDev || curIno != snap.RootInode {
			return result, nil
		}
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	targetState := pick(snap.Offline, model.MountStateOffline, model.MountStateOnline)
	if m.State != targetState {
		mustWrap(s.db.Execute(ctx, `UPDATE mounts SET state = ?, updated_at = ? WHERE id = ?`, string(targetState), nowMs, m.ID))("更新挂载在线状态失败: %w")
		check(s.reloadMountsFromDB(ctx))
	}
	if snap.Offline {
		return result, nil
	}
	ds := s.newDBStore()
	rows := must(ds.reconcileRowsForMount(ctx, m.ID))
	present, changed := make(map[string]bool, len(snap.Files)), false
	var disappeared []reconcileRow
	syncRow := func(row reconcileRow, disk diskFileStat) {
		body := mustWrap(ingest.ReadBodyForKind(row.kind, disk.absPath))("读取变更正文失败(%s): %w", row.name)
		check(s.reconcileSyncStat(ctx, ds, row, disk, body, nowMs))
	}
	for _, row := range rows {
		if legacyBackupConfig(m.Kind, row.relPath) {
			continue
		}
		disk, exists := snap.Files[row.relPath]
		if !exists {
			if !row.missing {
				disappeared = append(disappeared, row)
			}
			continue
		}
		present[row.relPath] = true
		switch {
		case row.missing:
			if rowContentChanged(row, disk) {
				syncRow(row, disk)
				result.Updated++
			} else {
				check(ds.reconcileRestoreOnly(ctx, row.id, disk, nowMs))
			}
			result.Restored, changed = result.Restored+1, true
		case rowContentChanged(row, disk):
			syncRow(row, disk)
			result.Updated, changed = result.Updated+1, true
		case row.inode == 0 && disk.inode != 0:
			check(ds.reconcileSetInodeBaseline(ctx, row.id, disk))
		}
	}
	var newPaths []string
	for rel := range snap.Files {
		if !present[rel] {
			newPaths = append(newPaths, rel)
		}
	}
	sort.Strings(newPaths)
	inodeToDisappeared, matchedDisappeared := make(map[uint64]int, len(disappeared)), make(map[int]bool)
	for i, row := range disappeared {
		if row.inode != 0 {
			inodeToDisappeared[row.inode] = i
		}
	}
	defaultTier := m.DefaultTier.DefaultTierForScannedFile()
	for _, rel := range newPaths {
		disk := snap.Files[rel]
		if s.ingestRuntime != nil && s.ingestRuntime.IsMountPathInflight(m.ID, disk.relPath) {
			result.SkippedInFlight++
			continue
		}
		if disk.inode != 0 {
			if idx, ok := inodeToDisappeared[disk.inode]; ok && !matchedDisappeared[idx] {
				matchedDisappeared[idx] = true
				check(ds.reconcileRenameItem(ctx, disappeared[idx], disk, nowMs))
				s.bumpItemRevision(dbItemID(disappeared[idx].id))
				result.Renamed, changed = result.Renamed+1, true
				continue
			}
		}
		rec := mustWrap(buildMountScannedItemRecord(m.ID, defaultTier, disk, time.UnixMilli(nowMs)))("准备新增扫描条目失败(%s): %w", disk.relPath)
		inserted, insErr := ds.insertItem(ctx, rec)
		if insErr != nil {
			if schema.IsSQLiteRelPathUniqueConstraint(insErr) {
				result.SkippedInFlight++
				continue
			}
			check(insErr)
		}
		if disk.inode != 0 {
			check(ds.reconcileSetInodeBaseline(ctx, itemDBID(inserted), disk))
		}
		result.Added, changed = result.Added+1, true
	}
	for i, row := range disappeared {
		if !matchedDisappeared[i] {
			check(ds.reconcileMarkMissing(ctx, row.id, nowMs))
			result.Missing, changed = result.Missing+1, true
		}
	}
	mustWrap(s.db.Execute(ctx, `UPDATE mounts SET last_scan_at = ?, updated_at = ? WHERE id = ?`, nowMs, nowMs, m.ID))("更新挂载最后扫描时间失败: %w")
	check(s.reloadMountsFromDB(ctx))
	if changed {
		check(s.reloadItemsFromDB())
	}
	if purged, pErr := s.purgeGoneTrashedFiles(ctx, &m.ID); pErr == nil {
		result.Purged += purged
	}
	return result, nil
}
func buildMountScannedItemRecord(mountID int64, tier model.AssetTier, disk diskFileStat, now time.Time) (ingest.ItemRecord, error) {
	fileName := filepath.Base(disk.absPath)
	ext := filepath.Ext(fileName)
	kind, title := model.AssetKindFromFileExt(ext), firstNonEmpty(strings.TrimSuffix(fileName, ext), fileName)
	item := ingest.BuildFileItemForKind(disk.absPath, ext, kind, title, disk.size, now)
	item.Storage, item.RelativePath, item.MountID, item.Space, item.AssetTier, item.TierLocked = "in_place", disk.relPath, mountID, model.ItemSpaceMount, tier, false
	body, err := ingest.ReadBodyForKind(kind, disk.absPath)
	if err != nil {
		return ingest.ItemRecord{}, err
	}
	return ingest.ItemRecord{Item: item, Storage: "in_place", RelPath: disk.relPath, Name: title, Ext: ext, Size: disk.size, Mtime: disk.mtime, SourcePath: disk.absPath, Body: body}, nil
}
func (d *dbStore) reconcileRowsForMount(ctx context.Context, mountID int64) ([]reconcileRow, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, COALESCE(storage,''), COALESCE(rel_path,''), name, size, COALESCE(mtime,0), COALESCE(inode,0), missing FROM items WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != ''`, mountID)
	if err != nil {
		return nil, fmt.Errorf("读取挂载对账记录失败: %w", err)
	}
	out := make([]reconcileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) >= 9 {
			out = append(out, reconcileRow{id: asInt64(r[0]), kind: model.AssetKind(asString(r[1])), storage: asString(r[2]), relPath: asString(r[3]), name: asString(r[4]), size: asInt64(r[5]), mtime: asInt64(r[6]), inode: uint64(asInt64(r[7])), missing: asInt64(r[8]) != 0})
		}
	}
	return out, nil
}

var mountViewModeTextExts = map[string]bool{".md": true, ".markdown": true, ".txt": true}

func isTextViewModeItem(item model.AssetItem) bool {
	return item.Kind == model.AssetKindText || mountViewModeTextExts[model.NormalizeExt(item.Ext)]
}
func mountTextRatio(uid string, items []model.AssetItem, includeCode bool) (total, textCount int) {
	for _, item := range items {
		if item.MountUID == uid {
			total++
			if isTextViewModeItem(item) || (includeCode && item.Kind == model.AssetKindCode) {
				textCount++
			}
		}
	}
	return total, textCount
}

// InferMountViewMode 严格以用户手动选择的模板为准（画廊 / 文档），不再按文件占比强制覆写视图。
func InferMountViewMode(m model.Mount, _ []model.AssetItem) string {
	return pick(m.Template == model.MountTemplateDocs || m.Template == model.MountTemplateJournal, "docs", "gallery")
}
func IsSmallTextMount(m model.Mount, items []model.AssetItem) bool {
	if m.State != model.MountStateOnline || m.IsSystemHidden() {
		return false
	}
	total, textCount := mountTextRatio(m.UID, items, true)
	return total > 0 && total <= SmallTextMountMaxItems && textCount*100 >= total*60
}

type ExtCount struct {
	Ext, Label string
	Count      int
}

func ExtCounts(items []model.AssetItem) []ExtCount {
	counts := make(map[string]int, 16)
	for i := range items {
		if ext := model.NormalizeExt(items[i].Ext); ext != "" {
			counts[ext]++
		}
	}
	out := make([]ExtCount, 0, len(counts))
	for ext, cnt := range counts {
		out = append(out, ExtCount{Ext: ext, Label: strings.ToUpper(strings.TrimPrefix(ext, ".")), Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Ext < out[j].Ext
	})
	return out
}
func asString(v any) string { s, _ := v.(string); return s }
func asInt64(v any) int64   { n, _ := v.(int64); return n }
func (s *LibraryStore) normalizeScreenshotsMountKind(m model.Mount) model.Mount {
	if s == nil || s.CurrentLocation == nil || m.Kind != model.MountKindUser || trim(m.RootPath) == "" {
		return m
	}
	if real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath()); err == nil && m.RootPath == real {
		m.Kind = model.MountKindSystemScreenshots
	}
	return m
}
func (s *LibraryStore) RegisterMountFiles(mountUID string, relPaths, extraTags []string) (results []model.AssetItem, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("登记挂载文件"))
	mount, ok := s.MountByUID(trim(mountUID))
	guardf(!ok, "找不到挂载文件夹: %s", mountUID)
	guardf(mount.State != model.MountStateOnline || !mount.Capability.CanWrite(), "文件夹「%s」当前离线或只读保护，无法登记其中的文件", mount.DisplayName)
	tags, tier, now := normalizeCollectionTags(extraTags), mount.DefaultTier.DefaultTierForScannedFile(), s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds, seen := s.newDBStore(), make(map[string]bool, len(relPaths))
	var errs []error
	for _, rawRel := range relPaths {
		rel := cleanMountRelPath(rawRel)
		if rel == "" {
			errs = append(errs, fmt.Errorf("挂载内相对路径无效: %q", rawRel))
			continue
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		absPath, info, pErr := s.registerMountAbsPath(mount, rel)
		if pErr != nil {
			errs = append(errs, pErr)
			continue
		}
		if existing, found := s.itemByMountRelPath(mount.ID, rel); found {
			for _, tag := range tags {
				if _, tagErr := s.AddTagToItems([]string{existing.ID}, tag); tagErr != nil {
					errs = append(errs, fmt.Errorf("为已登记文件补标签失败(%s): %w", rel, tagErr))
				}
			}
			stored, ok2 := s.ItemByID(existing.ID)
			results = append(results, pick(ok2, stored, existing))
			continue
		}
		fileName := filepath.Base(absPath)
		ext := filepath.Ext(fileName)
		kind, title := model.AssetKindFromFileExt(ext), firstNonEmpty(strings.TrimSuffix(fileName, ext), fileName)
		item := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
		item.Storage, item.RelativePath, item.MountID, item.MountUID, item.Space, item.AssetTier, item.TierLocked = "in_place", rel, mount.ID, mount.UID, model.ItemSpaceMount, tier, false
		item.Tags = slices.Clone(tags)
		body, rErr := ingest.ReadBodyForKind(kind, absPath)
		if rErr != nil {
			errs = append(errs, fmt.Errorf("读取挂载内文件正文失败(%s): %w", rel, rErr))
			continue
		}
		saved, iErr := s.insertItemRecordContext(ctx, ingest.ItemRecord{Item: item, Storage: "in_place", RelPath: rel, Name: title, Ext: ext, Size: info.Size(), Mtime: info.ModTime().UnixMilli(), SourcePath: absPath, Body: body})
		if iErr != nil {
			if schema.IsSQLiteRelPathUniqueConstraint(iErr) {
				if existing, found := s.itemByMountRelPath(mount.ID, rel); found {
					results = append(results, existing)
					continue
				}
			}
			errs = append(errs, fmt.Errorf("登记挂载文件失败(%s): %w", rel, iErr))
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil && st.Ino != 0 {
			if bErr := ds.reconcileSetInodeBaseline(ctx, itemDBID(saved), diskFileStat{relPath: rel, absPath: absPath, size: info.Size(), mtime: info.ModTime().UnixMilli(), inode: uint64(st.Ino)}); bErr != nil {
				errs = append(errs, fmt.Errorf("写入文件身份基线失败(%s): %w", rel, bErr))
			}
		}
		results = append(results, saved)
	}
	return results, errors.Join(errs...)
}
func cleanMountRelPath(raw string) string {
	rel := trim(strings.ReplaceAll(raw, "\\", "/"))
	if rel == "" || strings.HasPrefix(rel, "/") {
		return ""
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "." || clean == "" || strings.HasPrefix(clean[strings.LastIndex(clean, "/")+1:], ".") || slices.Contains(strings.Split(clean, "/"), "..") {
		return ""
	}
	return clean
}
func (s *LibraryStore) registerMountAbsPath(mount model.Mount, rel string) (absPath string, info os.FileInfo, err error) {
	defer catchErr(&err)
	absPath = filepath.Join(mount.RootPath, filepath.FromSlash(rel))
	within, wErr := libfs.RealPathWithin(mount.RootPath, absPath)
	guardf(wErr != nil || !within, "挂载内路径越界已拒绝(%s)", rel)
	info = mustWrap(os.Stat(absPath))("读取挂载内文件失败(%s): %w", rel)
	guardf(!info.Mode().IsRegular() || info.Size() <= 0, "挂载内路径不是非空普通文件(%s)", rel)
	return absPath, info, nil
}
func (s *LibraryStore) SetHubPointerPath(path string) { s.hubPointerPath = trim(path) }
func (s *LibraryStore) IsHubMode() bool               { return s.hubMode }
func (s *LibraryStore) HubDataDir() string {
	if s.CurrentLocation == nil {
		return ""
	}
	return s.CurrentLocation.RootPath
}
func (s *LibraryStore) OpenHub(customDataDir string) (err error) {
	defer catchErr(&err)
	targetDir := trim(customDataDir)
	if targetDir == "" && s.hubPointerPath != "" {
		if ptr, ok, pErr := appconfig.LoadHubPointer(s.hubPointerPath); pErr != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("读取数据目录配置失败（将使用默认数据目录）：%v", pErr))
		} else if ok {
			targetDir = ptr
		}
	}
	if targetDir == "" {
		targetDir = must(libfs.DefaultHubDataDir())
	}
	loc := libfs.NewLibraryLocation(targetDir)
	check(libfs.PrepareHubStructure(loc))
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()
	s.CurrentLocation, s.hubMode = &loc, true
	s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = false, false, ""
	s.CorruptState, s.PendingInPlaceDelete, s.deleteUndoStack = DatabaseCorruptState{}, nil, nil
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	if oErr := s.openHubDatabase(loc); oErr != nil {
		var corruptErr *schema.CorruptError
		if errors.As(oErr, &corruptErr) {
			s.CorruptState = DatabaseCorruptState{IsActive: true, ErrorText: corruptErr.Error(), LatestBackupPath: libfs.LatestBackup(loc)}
		}
		return oErr
	}
	ctx, cancel := dbCtx()
	defer cancel()
	keepLegacyInbox := s.migrateLegacyInboxDir(ctx, loc)
	check(s.ensureSystemMounts(ctx, loc, keepLegacyInbox))
	check(s.reloadMountsFromDB(ctx))
	s.RefreshMountOnlineStates()
	check(s.reloadItemsFromDB())
	s.maintainOnWritableOpen()
	s.ShowOnboardingWindow = false
	return nil
}
func (s *LibraryStore) openHubDatabase(loc libfs.LibraryLocation) error {
	return s.openSQLiteFile(loc, loc.HubDatabasePath(), "打开全局索引数据库失败")
}

// migrateLegacyInboxDir 把旧版「收件箱/」安全并入「全部」兜底目录 files/，绝不丢文件：
// 先备份 hub.sqlite → 逐文件挪进 files/（同名用 CollisionName 加 (2) 后缀）并按 SHA-256 校验 →
// 同一事务更新 mounts.root_path / display_name 与受影响的 items.rel_path →
// 逐层只删确认为空的旧目录。返回 keepLegacy=true 表示旧目录仍被保留（只读、失败或有未识别残留），
// 此时内置挂载继续指向旧目录以便兼容读取，下次启动会再尝试迁移。
func (s *LibraryStore) migrateLegacyInboxDir(ctx context.Context, loc libfs.LibraryLocation) (keepLegacy bool) {
	fail := func(format string, args ...any) bool {
		s.notifyMain(model.NoticeError, fmt.Sprintf(format, args...))
		return true
	}
	if s.db == nil {
		return false
	}
	legacy := loc.InboxDirPath()
	info, statErr := os.Lstat(legacy)
	if os.IsNotExist(statErr) {
		return false
	}
	if statErr != nil {
		return fail("检查旧「收件箱」目录失败，已保留原样：%v", statErr)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fail("旧「收件箱」路径不是普通文件夹，已保留原样：%s", legacy)
	}
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeInfo, "当前为只读保护模式：旧「收件箱」目录保持原样，未执行迁移")
		return true
	}
	legacyReal, realErr := libfs.EvalRealPath(legacy)
	if realErr != nil {
		return fail("解析旧「收件箱」目录失败，已保留原样：%v", realErr)
	}
	filesReal, filesErr := libfs.EvalRealPath(loc.FilesDirPath())
	if filesErr != nil {
		return fail("解析「全部」目录失败，已跳过迁移：%v", filesErr)
	}
	if legacyReal == filesReal {
		return false
	}
	rows, qErr := s.db.Query(ctx, `SELECT id FROM mounts WHERE kind = ? AND state != 'removed' ORDER BY id ASC LIMIT 1`, string(model.MountKindSystemInbox))
	if qErr != nil {
		return fail("读取「全部」挂载失败，已跳过迁移：%v", qErr)
	}
	var inboxID int64
	if len(rows.Values) > 0 {
		inboxID = rowInt(rows.Values[0], 0)
	}
	entries, readErr := os.ReadDir(legacyReal)
	if readErr != nil {
		return fail("读取旧「收件箱」目录失败，已保留原样：%v", readErr)
	}
	if len(entries) > 0 {
		created, backupPath, bErr := libfs.BackupDatabaseFileOnOpen(loc, loc.HubDatabasePath(), s.nowFn())
		if bErr != nil {
			return fail("迁移旧「收件箱」前备份 hub.sqlite 失败，已跳过迁移：%v", bErr)
		}
		merge, mErr := libfs.MergeLegacyDirInto(legacyReal, filesReal)
		if mErr != nil {
			return fail("旧「收件箱」内容未能全部并入「全部」，已保留旧目录：%v", mErr)
		}
		nowMs := s.nowFn().UnixMilli()
		stmts := make([]sqlite.Statement, 0, len(merge.Renames)+1)
		if inboxID > 0 {
			dev, inode, _ := libfs.StatDirIdentity(filesReal)
			stmts = append(stmts, stmt(`UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, display_name = ?, state = 'online', updated_at = ? WHERE id = ?`, filesReal, dev, inode, "全部", nowMs, inboxID))
			for oldRel, newRel := range merge.Renames {
				if oldRel != newRel {
					stmts = append(stmts, stmt(`UPDATE items SET rel_path = ?, updated_at = ? WHERE mount_id = ? AND rel_path = ? AND deleted_at IS NULL`, newRel, nowMs, inboxID, oldRel))
				}
			}
		}
		if len(stmts) > 0 {
			if _, txErr := s.db.Transaction(ctx, stmts); txErr != nil {
				if rbErr := merge.Rollback(); rbErr != nil {
					return fail("写入旧「收件箱」迁移结果失败：%v；文件回滚也失败：%v（文件保留在 %s）", txErr, rbErr, filesReal)
				}
				return fail("写入旧「收件箱」迁移结果失败，文件已回滚：%v", txErr)
			}
		}
		backupNote := pick(created, "", fmt.Sprintf("（当日备份已在 %s）", backupPath))
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("旧「收件箱」已并入「全部」，共迁移 %d 个文件（冲突改名 %d 个）%s", merge.Moved, merge.Collided, backupNote))
	}
	// 逐层只删确认为空的目录；还有未识别残留就保留并告警，绝不递归删除内容。
	left, pruneErr := libfs.RemoveEmptyDirTree(legacyReal)
	if pruneErr != nil {
		return fail("清理旧「收件箱」空目录失败，已保留原样：%v", pruneErr)
	}
	if left > 0 {
		return fail("旧「收件箱」仍有 %d 项未识别残留，已保留该目录：%s", left, legacyReal)
	}
	return false
}
func (s *LibraryStore) ensureSystemMounts(ctx context.Context, loc libfs.LibraryLocation, keepLegacyInbox bool) (err error) {
	defer catchErr(&err)
	guardf(s.db == nil, "数据库未打开")
	// 「全部」唯一兜底目录是 files/：旧库的 收件箱/ 已在 migrateLegacyInboxDir 并入。
	inboxReal := mustWrap(libfs.EvalRealPath(loc.FilesDirPath()))("解析「全部」目录路径失败: %w")
	collReal := mustWrap(libfs.EvalRealPath(loc.CollectionsMediaDirPath()))("解析内置收藏夹媒体路径失败: %w")
	shotsReal := mustWrap(libfs.EvalRealPath(loc.ScreenshotsDirPath()))("解析内置截屏目录路径失败: %w")
	now := s.nowFn()
	nowMs := now.UnixMilli()
	const insertMountSQL = `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`
	for _, sp := range []struct {
		kind                  model.MountKind
		displayName, rootPath string
		sortOrder             int
	}{
		{model.MountKindSystemInbox, "全部", inboxReal, -20},
		{model.MountKindSystemCollections, libfs.CollectionsDirName, collReal, -10},
	} {
		rows := mustWrap(s.db.Query(ctx, `SELECT id, root_path, COALESCE(display_name,'') FROM mounts WHERE kind = ? AND state != 'removed' LIMIT 1`, string(sp.kind)))("查询内置挂载 %s 失败: %w", sp.kind)
		dev, inode, _ := libfs.StatDirIdentity(sp.rootPath)
		if len(rows.Values) > 0 && sp.kind == model.MountKindSystemInbox && keepLegacyInbox {
			// 旧「收件箱」仍有内容且迁移未完成：保留原根路径，避免把已有条目指丢。
			continue
		}
		if len(rows.Values) > 0 {
			mountID, curPath, curName := rowInt(rows.Values[0], 0), rowStr(rows.Values[0], 1), rowStr(rows.Values[0], 2)
			if curPath != sp.rootPath || curName != sp.displayName {
				// 只读保护模式下只兼容读取，不回写旧路径与旧显示名。
				if !s.IsLibraryReadOnly {
					mustWrap(s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, display_name = ?, state = 'online', updated_at = ? WHERE id = ?`, sp.rootPath, dev, inode, sp.displayName, nowMs, mountID))("更新内置挂载失败: %w")
				}
			}
			continue
		}
		mustWrap(s.db.Execute(ctx, insertMountSQL, identity.NewULID(now), string(sp.kind), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite), sp.displayName, sp.rootPath, dev, inode, sp.sortOrder, nowMs, nowMs))("初始化内置挂载 %s 失败: %w", sp.displayName)
	}
	shotDev, shotInode, _ := libfs.StatDirIdentity(shotsReal)
	shotRows := mustWrap(s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = 'user' AND state != 'removed'`))("查询内置截屏挂载失败: %w")
	var shotID int64
	for _, r := range shotRows.Values {
		candID, candPath := rowInt(r, 0), rowStr(r, 1)
		if candPath == shotsReal {
			shotID = candID
			break
		}
		if filepath.Base(candPath) == libfs.ScreenshotsDirName {
			if info, serr := os.Stat(filepath.Join(filepath.Dir(candPath), libfs.MetaDirName)); serr == nil && info.IsDir() {
				mustWrap(s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, shotsReal, shotDev, shotInode, nowMs, candID))("迁移内置截屏挂载路径失败: %w")
				shotID = candID
				break
			}
		}
	}
	if shotID > 0 {
		_, err = s.db.Execute(ctx, `UPDATE mounts SET root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, shotDev, shotInode, nowMs, shotID)
	} else {
		_, err = s.db.Execute(ctx, insertMountSQL, identity.NewULID(now), string(model.MountKindUser), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite), "截屏", shotsReal, shotDev, shotInode, -30, nowMs, nowMs)
	}
	return err
}
func (s *LibraryStore) MountForItem(item model.AssetItem) (model.Mount, bool) {
	if item.MountID > 0 && s.mountsByID != nil {
		if m := s.mountsByID[item.MountID]; m != nil {
			return *m, true
		}
	}
	if item.MountUID != "" && s.mountsByUID != nil {
		if m := s.mountsByUID[item.MountUID]; m != nil {
			return *m, true
		}
	}
	return model.Mount{}, false
}
func (s *LibraryStore) MountRootForItem(item model.AssetItem) (string, bool) {
	if m, ok := s.MountForItem(item); ok && m.State != model.MountStateRemoved && m.RootPath != "" {
		return m.RootPath, true
	}
	if !s.hubMode && s.CurrentLocation != nil && s.CurrentLocation.RootPath != "" {
		return s.CurrentLocation.RootPath, true
	}
	return "", false
}
func (s *LibraryStore) isItemMountOffline(item model.AssetItem) bool {
	if m, ok := s.MountForItem(item); ok {
		return m.State != model.MountStateOnline
	}
	return s.hubMode && (item.MountID > 0 || item.MountUID != "" || item.RelativePath != "")
}
func (s *LibraryStore) checkItemMountPerm(item model.AssetItem, trash bool) error {
	action := pick(trash, "删除", "编辑")
	if m, ok := s.MountForItem(item); ok {
		if m.State != model.MountStateOnline {
			return fmt.Errorf("文件夹「%s」当前离线或已移除，%s操作已拦截", m.DisplayName, action)
		}
		if (trash && !m.Capability.CanTrash()) || (!trash && !m.Capability.CanWrite()) {
			return fmt.Errorf("文件夹「%s」已设为只读保护，%s操作已拦截", m.DisplayName, action)
		}
		return nil
	}
	if s.hubMode && (item.RelativePath != "" || item.MountID > 0 || item.MountUID != "") {
		return fmt.Errorf("条目缺少有效的归属文件夹，%s操作已拦截", action)
	}
	return nil
}
func (s *LibraryStore) checkItemDeletable(item model.AssetItem) error {
	return s.checkItemMountPerm(item, true)
}
func (s *LibraryStore) checkItemMetadataWritable(item model.AssetItem) error {
	return s.checkItemMountPerm(item, false)
}
func (s *LibraryStore) ItemAbsPath(item model.AssetItem) string {
	if item.RelativePath != "" {
		if root, ok := s.MountRootForItem(item); ok {
			return filepath.Join(root, filepath.FromSlash(item.RelativePath))
		}
	}
	return ""
}
func (s *LibraryStore) ItemByURI(rawURI string) (model.AssetItem, bool) {
	libUID, itemUID, err := identity.ParseAssetURI(rawURI)
	if err != nil {
		return model.AssetItem{}, false
	}
	matched := s.libraryUID != "" && strings.EqualFold(libUID, s.libraryUID)
	for _, m := range s.mounts {
		if !matched && m.LegacyLibraryUID != "" && strings.EqualFold(libUID, m.LegacyLibraryUID) {
			matched = true
		}
	}
	if !matched {
		return model.AssetItem{}, false
	}
	return s.ItemByUID(itemUID)
}
func (s *LibraryStore) systemMountByKind(kind model.MountKind) (model.Mount, bool) {
	for _, m := range s.mounts {
		if m.Kind == kind && m.State != model.MountStateRemoved {
			return m, true
		}
	}
	return model.Mount{}, false
}
func (s *LibraryStore) InboxMount() (model.Mount, bool) {
	return s.systemMountByKind(model.MountKindSystemInbox)
}
func (s *LibraryStore) CollectionsMount() (model.Mount, bool) {
	return s.systemMountByKind(model.MountKindSystemCollections)
}

// IsScreenshotItem 按加载时已归一化的挂载归属判断，不查磁盘，也不依赖名称或标签。
func (s *LibraryStore) IsScreenshotItem(item model.AssetItem) bool {
	m := s.mountsByID[item.MountID]
	return m != nil && m.Kind == model.MountKindSystemScreenshots
}

func (s *LibraryStore) ScreenshotsMount() (model.Mount, bool) {
	if m, ok := s.systemMountByKind(model.MountKindSystemScreenshots); ok {
		return m, true
	}
	if s.CurrentLocation != nil {
		if real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath()); err == nil {
			for _, m := range s.mounts {
				if m.State != model.MountStateRemoved && m.RootPath == real {
					return m, true
				}
			}
		}
	}
	return model.Mount{}, false
}
func (s *LibraryStore) isScreenshotsMount(m model.Mount) bool {
	if m.Kind == model.MountKindSystemScreenshots {
		return true
	}
	if s.CurrentLocation != nil && trim(m.RootPath) != "" {
		real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath())
		return err == nil && m.RootPath == real
	}
	return false
}
func (s *LibraryStore) reloadItemsFromDB() error {
	items, err := s.loadItems()
	if err != nil {
		return err
	}
	s.baseItems = items
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) newDBStore() *dbStore {
	var mounts map[int64]model.Mount
	if len(s.mountsByID) > 0 {
		mounts = make(map[int64]model.Mount, len(s.mountsByID))
		for id, m := range s.mountsByID {
			if m != nil {
				mounts[id] = *m
			}
		}
	}
	return &dbStore{db: s.db, mounts: mounts}
}

var hubDataDirEntryNames = []string{libfs.MetaDirName, libfs.InboxDirName, libfs.FilesDirName, libfs.CollectionsDirName, libfs.ScreenshotsDirName}

func (s *LibraryStore) MigrateHubDataDir(newRawDir string) (err error) {
	defer catchErr(&err)
	guardf(s == nil || !s.hubMode || s.CurrentLocation == nil, "仅在统一数据目录模式（Hub）下支持迁移数据目录")
	check(s.requireDBWritable("迁移数据目录"))
	target := must(s.validateHubDataDirTarget(newRawDir))
	oldRoot := s.CurrentLocation.RootPath
	guardf(oldRoot == target, "新数据目录与当前数据目录相同，无需迁移")
	if s.InFlightIngestCount() > 0 {
		s.CancelAllIngest()
	}
	if rem := s.WaitIngestCleanup(2 * time.Second); rem > 0 || s.InFlightIngestCount() > 0 {
		failf("当前仍有 %d 项后台文件写入或清理尚未结束，请等待完成后再移动数据目录", max(rem, s.InFlightIngestCount()))
	}
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()
	rollback := func(cause error) error {
		errs := []error{cause}
		if s.hubPointerPath != "" {
			if ptrErr := appconfig.SaveHubPointer(s.hubPointerPath, oldRoot, s.nowFn()); ptrErr != nil {
				errs = append(errs, fmt.Errorf("回写数据目录指针失败: %w", ptrErr))
			}
		}
		if reopenErr := s.OpenHub(oldRoot); reopenErr != nil {
			errs = append(errs, fmt.Errorf("重新打开旧数据目录失败: %w", reopenErr))
		}
		return pick(len(errs) > 1, errors.Join(errs...), cause)
	}
	if cErr := copyHubDataDir(oldRoot, target); cErr != nil {
		return rollback(fmt.Errorf("复制数据目录失败：%w", cErr))
	}
	if vErr := verifyHubDataDirCopy(oldRoot, target); vErr != nil {
		return rollback(fmt.Errorf("校验数据目录复制结果失败：%w", vErr))
	}
	if s.hubPointerPath != "" {
		if pErr := appconfig.SaveHubPointer(s.hubPointerPath, target, s.nowFn()); pErr != nil {
			return rollback(fmt.Errorf("写入数据目录指针失败：%w", pErr))
		}
	}
	if oErr := s.OpenHub(target); oErr != nil {
		return rollback(fmt.Errorf("打开新数据目录失败：%w", oErr))
	}
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("数据目录已迁移至：%s（旧目录未删除，确认无遗漏后可自行清理）", target))
	return nil
}
func (s *LibraryStore) validateHubDataDirTarget(rawDir string) (realTarget string, err error) {
	defer catchErr(&err)
	trimmed := trim(rawDir)
	guardf(trimmed == "", "目标数据目录路径为空")
	realTarget = mustWrap(libfs.EvalRealPath(trimmed))("解析目标数据目录真实路径失败: %w")
	guardf(libfs.IsPathUnderICloudDrive(realTarget), "数据目录不能位于 iCloud Drive 下（云端同步会导致 SQLite 索引损坏）: %s", realTarget)
	check(checkForbiddenHubDataDir(realTarget))
	checkOverlap := func(label, other string) {
		if other == "" {
			return
		}
		overlap := mustWrap(libfs.PathsOverlapOrNested(realTarget, other))("校验与%s嵌套关系失败: %w", label)
		guardf(overlap, "新数据目录不能与%s相同或互为父/子目录: %s", label, realTarget)
	}
	if s.CurrentLocation != nil {
		checkOverlap("当前数据目录", s.CurrentLocation.RootPath)
	}
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved {
			checkOverlap(fmt.Sprintf("挂载文件夹「%s」", m.DisplayName), trim(m.RootPath))
		}
	}
	if info, statErr := os.Stat(realTarget); statErr == nil {
		guardf(!info.IsDir(), "目标路径已存在且不是文件夹: %s", realTarget)
		entries, rErr := os.ReadDir(realTarget)
		guardf(rErr != nil || len(entries) > 0, "目标文件夹「%s」不可读或非空，已拒绝迁移（绝不覆盖已有文件）", filepath.Base(realTarget))
	} else if !os.IsNotExist(statErr) {
		checkf(statErr, "检查目标文件夹失败")
	}
	return realTarget, nil
}
func checkForbiddenHubDataDir(realTarget string) error {
	clean := filepath.Clean(realTarget)
	forbiddenExact := []string{string(filepath.Separator)}
	forbiddenTrees := []string{"/System", "/Applications", "/Library", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/dev"}
	if home, err := os.UserHomeDir(); err == nil && trim(home) != "" {
		if realHome, err := libfs.EvalRealPath(home); err == nil {
			forbiddenExact, forbiddenTrees = append(forbiddenExact, realHome), append(forbiddenTrees, filepath.Join(realHome, "Library"))
		}
	}
	resolve := func(p string) string {
		if r, err := libfs.EvalRealPath(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	for _, exact := range forbiddenExact {
		if clean == resolve(exact) {
			return fmt.Errorf("不支持把数据目录放在系统目录或家目录根下: %s", realTarget)
		}
	}
	for _, tree := range forbiddenTrees {
		if rel, err := filepath.Rel(filepath.Clean(resolve(tree)), clean); err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
			return fmt.Errorf("不支持把数据目录放在系统受保护目录内: %s", realTarget)
		}
	}
	return nil
}
func copyHubDataDir(srcRoot, dstRoot string) (err error) {
	defer catchErr(&err)
	checkf(os.MkdirAll(dstRoot, 0o755), "创建新数据目录失败: %w")
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		info, lErr := os.Lstat(src)
		if lErr != nil {
			if os.IsNotExist(lErr) && name != libfs.MetaDirName {
				continue
			}
			checkf(lErr, "检查 %s 失败", name)
		}
		guardf(!info.IsDir(), "数据目录内的 %s 不是普通目录，已中止迁移", name)
		dst := filepath.Join(dstRoot, name)
		check(filepath.WalkDir(src, func(p string, d os.DirEntry, wErr error) (err error) {
			defer catchErr(&err)
			check(wErr)
			rel, fi := must(filepath.Rel(src, p)), must(d.Info())
			target := filepath.Join(dst, rel)
			if d.IsDir() {
				return os.MkdirAll(target, 0o755)
			}
			guardf(!fi.Mode().IsRegular(), "数据目录内出现不支持的条目类型（%s），已中止迁移", rel)
			mustWrap(libfs.CloneOrCopyFile(p, target))("复制文件 %s 失败: %w", rel)
			check(os.Chmod(target, fi.Mode().Perm()))
			return os.Chtimes(target, fi.ModTime(), fi.ModTime())
		}))
	}
	return nil
}
func verifyHubDataDirCopy(srcRoot, dstRoot string) (err error) {
	defer catchErr(&err)
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		if _, sErr := os.Lstat(src); os.IsNotExist(sErr) {
			continue
		} else {
			check(sErr)
		}
		srcFiles, dstFiles := must(fingerprintDirTree(src)), must(fingerprintDirTree(filepath.Join(dstRoot, name)))
		for rel, want := range srcFiles {
			got, ok := dstFiles[rel]
			guardf(!ok || got != want, "%s 中的 %s 复制结果缺失或校验不符", name, rel)
		}
		for rel := range dstFiles {
			_, ok := srcFiles[rel]
			guardf(!ok, "新数据目录出现旧目录不存在的文件 %s/%s", name, rel)
		}
	}
	return nil
}

type fileFingerprint struct {
	size int64
	sha  string
}

func fingerprintDirTree(root string) (map[string]fileFingerprint, error) {
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("目录 %s 不可用", root)
	}
	out := make(map[string]fileFingerprint)
	return out, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) (wErr error) {
		defer catchErr(&wErr)
		if err != nil || d.IsDir() {
			return err
		}
		rel, fi := must(filepath.Rel(root, p)), must(d.Info())
		guardf(!fi.Mode().IsRegular(), "目录 %s 内出现不支持的条目类型: %s", root, rel)
		out[rel] = fileFingerprint{fi.Size(), must(libfs.Sha256File(p))}
		return nil
	})
}
