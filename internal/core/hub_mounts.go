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
	if len(m.ExcludeRules) > 0 {
		m.ExcludeRules = append([]string(nil), m.ExcludeRules...)
	}
	return m
}
func (s *LibraryStore) rebuildMountIndex() {
	s.mountsByID, s.mountsByUID = make(map[int64]*model.Mount, len(s.mounts)), make(map[string]*model.Mount, len(s.mounts))
	for i := range s.mounts {
		m := &s.mounts[i]
		s.mountsByID[m.ID], s.mountsByUID[m.UID] = m, m
	}
}
func (s *LibraryStore) reloadMountsFromDB(ctx context.Context) error {
	if s.db == nil {
		s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		return nil
	}
	if exists, err := hasMountsTable(ctx, s.db); err != nil || !exists {
		if err == nil {
			s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		}
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT id, uid, kind, default_tier, template, capability, display_name, root_path,
COALESCE(volume_uuid,''), COALESCE(root_dev,0), COALESCE(root_inode,0), COALESCE(legacy_library_uid,''),
COALESCE(exclude_rules,''), state, sort_order, created_at, updated_at, COALESCE(last_scan_at,0)
FROM mounts WHERE state != 'removed' ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("读取挂载列表失败: %w", err)
	}
	out := make([]model.Mount, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 18 {
			continue
		}
		m := model.Mount{ID: asInt64(r[0]), UID: asString(r[1]), Kind: model.MountKind(asString(r[2])), DefaultTier: model.MountDefaultTier(asString(r[3])), Template: model.MountTemplate(asString(r[4])), Capability: model.MountCapability(asString(r[5])), DisplayName: asString(r[6]), RootPath: asString(r[7]), VolumeUUID: asString(r[8]), RootDev: asInt64(r[9]), RootInode: asInt64(r[10]), LegacyLibraryUID: asString(r[11]), State: model.MountState(asString(r[13])), SortOrder: int(asInt64(r[14])), CreatedAt: time.UnixMilli(asInt64(r[15])), UpdatedAt: time.UnixMilli(asInt64(r[16]))}
		if lastScan := asInt64(r[17]); lastScan > 0 {
			m.LastScanAt = time.UnixMilli(lastScan)
		}
		if rawRules := strings.TrimSpace(asString(r[12])); rawRules != "" {
			if jsonErr := json.Unmarshal([]byte(rawRules), &m.ExcludeRules); jsonErr != nil {
				return fmt.Errorf("挂载「%s」的排除规则 JSON 已损坏（已拒绝降级放宽扫描范围）: %w", m.DisplayName, jsonErr)
			}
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
func (s *LibraryStore) AddMount(rawPath string, opts AddMountOptions) (model.Mount, error) {
	if s.db == nil || s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前不可写，无法添加文件夹")
	}
	val, err := libfs.ValidateMountCandidate(rawPath, s.HubDataDir(), s.activeMountRoots(0))
	if err != nil {
		return model.Mount{}, err
	}
	tier, tmpl, cap := opts.DefaultTier, opts.Template, opts.Capability
	if tier == "" {
		tier = model.MountDefaultTierAsset
	}
	if tmpl == "" {
		tmpl = model.MountTemplateGallery
	}
	if cap == "" {
		cap = model.MountCapabilityReadWrite
	}
	if !tier.Valid() {
		return model.Mount{}, fmt.Errorf("无效的文件夹默认归属: %q", tier)
	}
	if !tmpl.Valid() {
		return model.Mount{}, fmt.Errorf("无效的工作台模板: %q", tmpl)
	}
	if !cap.Valid() {
		return model.Mount{}, fmt.Errorf("无效的挂载权限: %q", cap)
	}
	displayName, rulesJSON := firstNonEmpty(strings.TrimSpace(opts.DisplayName), val.DisplayName), ""
	if len(opts.ExcludeRules) > 0 {
		if b, mErr := json.Marshal(opts.ExcludeRules); mErr == nil {
			rulesJSON = string(b)
		}
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	ctx, cancel := dbCtx()
	defer cancel()
	res, err := s.db.Transaction(ctx, []sqlite.Statement{{
		SQL: `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, exclude_rules, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
		Args: []any{identity.NewULID(now), string(model.MountKindUser), string(tier), string(tmpl), string(cap), displayName, val.RealRootPath, val.Dev, val.Inode, schema.NullableString(rulesJSON), len(s.mounts) + 1, nowMs, nowMs},
	}})
	if err != nil {
		return model.Mount{}, fmt.Errorf("登记文件夹挂载失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return model.Mount{}, err
	}
	s.invalidateSearchCache()
	if val.InICloudDrive {
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("「%s」位于 iCloud Drive 下，云端同步中的文件编辑可能产生冲突副本", displayName))
	}
	m, _ := s.MountByID(res[0].LastInsertID)
	return m, nil
}
func (s *LibraryStore) updateMountField(mountUID, col, val, errAction string) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法%s", errAction)
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET `+col+` = ?, updated_at = ? WHERE id = ?`, val, s.nowFn().UnixMilli(), m.ID); err != nil {
		return fmt.Errorf("%s失败: %w", errAction, err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) UpdateMountDefaultTier(mountUID string, tier model.MountDefaultTier) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法修改文件夹归属")
	}
	if !tier.Valid() {
		return fmt.Errorf("无效的文件夹默认归属: %q", tier)
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if m.State != model.MountStateOnline || !m.Capability.CanWrite() {
		return fmt.Errorf("文件夹「%s」当前离线或只读保护，无法修改归属", m.DisplayName)
	}
	nowMs := s.nowFn().UnixMilli()
	stmts := []sqlite.Statement{stmt(`UPDATE mounts SET default_tier = ?, updated_at = ? WHERE id = ?`, string(tier), nowMs, m.ID)}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新文件夹归属失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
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
func (s *LibraryStore) isBuiltinMount(m model.Mount) bool {
	return m.Kind == model.MountKindSystemInbox || m.Kind == model.MountKindSystemCollections || m.Kind == model.MountKindSystemScreenshots || s.isScreenshotsMount(m)
}
func (s *LibraryStore) RenameMount(mountUID, displayName string) error {
	name := strings.TrimSpace(displayName)
	if name == "" {
		return fmt.Errorf("文件夹显示名称不能为空")
	}
	if m, ok := s.MountByUID(mountUID); ok && s.isBuiltinMount(m) {
		return fmt.Errorf("内置目录「%s」不可重命名", m.DisplayName)
	}
	return s.updateMountField(mountUID, "display_name", name, "重命名文件夹")
}
func (s *LibraryStore) RemoveMount(mountUID string) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法移除文件夹")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if s.isBuiltinMount(m) {
		return fmt.Errorf("内置目录「%s」不可移除", m.DisplayName)
	}
	s.rotateIngestRuntime()
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := s.db.Transaction(ctx, []sqlite.Statement{stmt(`DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE mount_id = ? AND deleted_at IS NULL)`, m.ID), stmt(`UPDATE items SET deleted_at = ?, updated_at = ? WHERE mount_id = ? AND deleted_at IS NULL`, nowMs, nowMs, m.ID), stmt(`UPDATE mounts SET state = 'removed', updated_at = ? WHERE id = ?`, nowMs, m.ID)}); err != nil {
		return fmt.Errorf("移除挂载文件夹失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	return s.reloadItemsFromDB()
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
		target := model.MountStateOffline
		if info, err := os.Stat(m.RootPath); err == nil && info.IsDir() {
			target = model.MountStateOnline
		}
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
func (s *LibraryStore) RelocateMount(mountUID, newRawPath string) (model.Mount, error) {
	if s.db == nil || s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前不可写，无法重新指定位置")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return model.Mount{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if s.isBuiltinMount(m) {
		return model.Mount{}, fmt.Errorf("内置目录不支持单独重定位，请在设置中迁移数据目录")
	}
	val, err := libfs.ValidateMountCandidate(newRawPath, s.HubDataDir(), s.activeMountRoots(m.ID))
	if err != nil {
		return model.Mount{}, err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if err := s.verifyRelocateMountTarget(ctx, m, val); err != nil {
		return model.Mount{}, err
	}
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, val.RealRootPath, val.Dev, val.Inode, s.nowFn().UnixMilli(), m.ID); err != nil {
		return model.Mount{}, fmt.Errorf("更新挂载路径失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return model.Mount{}, err
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return model.Mount{}, err
	}
	updated, _ := s.MountByID(m.ID)
	return updated, nil
}
func (s *LibraryStore) verifyRelocateMountTarget(ctx context.Context, m model.Mount, val libfs.MountValidationResult) error {
	if m.RootDev > 0 && m.RootInode > 0 && val.Dev == m.RootDev && val.Inode == m.RootInode {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT rel_path, size, COALESCE(sha256,'') FROM items WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != '' ORDER BY id ASC LIMIT 5`, m.ID)
	if err != nil {
		return fmt.Errorf("校验重定位目录样本失败: %w", err)
	}
	for _, r := range rows.Values {
		if len(r) < 3 {
			continue
		}
		rel, wantSize, wantSHA := asString(r[0]), asInt64(r[1]), strings.TrimSpace(asString(r[2]))
		cand := filepath.Join(val.RealRootPath, filepath.FromSlash(rel))
		if within, err := libfs.RealPathWithin(val.RealRootPath, cand); err != nil || !within {
			return fmt.Errorf("所选目录缺少原文件夹样本或路径越界（%s），已拒绝重新指定位置", rel)
		}
		if fi, err := os.Stat(cand); err != nil || !fi.Mode().IsRegular() || (wantSize > 0 && fi.Size() != wantSize) {
			return fmt.Errorf("所选目录中「%s」缺失或大小不符，已拒绝重新指定位置", rel)
		}
		if wantSHA != "" {
			if gotSHA, hErr := libfs.Sha256File(cand); hErr != nil || !strings.EqualFold(gotSHA, wantSHA) {
				return fmt.Errorf("所选目录中「%s」内容哈希与原记录不符，已拒绝重新指定位置", rel)
			}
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
func (s *LibraryStore) SetItemsAssetTierWithLock(itemIDs []string, tier model.AssetTier, locked bool) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法修改资产状态")
	}
	if tier != model.AssetTierAsset && tier != model.AssetTierSource {
		return fmt.Errorf("无效的内容阶段: %q", tier)
	}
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
		if idx < 0 {
			return fmt.Errorf("找不到条目: %s", id)
		}
		item := s.baseItems[idx]
		if item.Space == model.ItemSpaceCollection {
			return fmt.Errorf("收藏夹条目不属于资产或原始资料，请使用「转存为资产」")
		}
		if err := s.checkItemMetadataWritable(item); err != nil {
			return err
		}
		dbID := itemDBID(item)
		if dbID <= 0 {
			return fmt.Errorf("条目尚未落库: %s", id)
		}
		indices, dbIDs = append(indices, idx), append(dbIDs, dbID)
	}
	lockInt, nowMs := 0, s.nowFn().UnixMilli()
	if locked {
		lockInt = 1
	}
	stmts := make([]sqlite.Statement, len(dbIDs))
	for i, dbID := range dbIDs {
		stmts[i] = stmt(`UPDATE items SET asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`, string(tier), lockInt, nowMs, dbID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("批量更新条目资产状态失败: %w", err)
	}
	now := time.UnixMilli(nowMs)
	for _, idx := range indices {
		s.baseItems[idx].AssetTier, s.baseItems[idx].TierLocked, s.baseItems[idx].UpdatedAt = tier, locked, now
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) AddItemRelation(fromUID, toUID string, kind model.RelationKind) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法记录血缘关联")
	}
	normFrom, ok1 := identity.ParseULID(fromUID)
	normTo, ok2 := identity.ParseULID(toUID)
	if !ok1 || !ok2 {
		return fmt.Errorf("血缘关联 uid 格式非法")
	}
	if normFrom == normTo {
		return fmt.Errorf("不能将条目与自身建立血缘关联")
	}
	if !kind.Valid() {
		return fmt.Errorf("无效的血缘关联类型: %q", kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COUNT(DISTINCT uid) FROM items WHERE deleted_at IS NULL AND uid IN (?, ?)`, normFrom, normTo)
	if err != nil {
		return fmt.Errorf("校验血缘条目存在性失败: %w", err)
	}
	if len(rows.Values) == 0 || asInt64(rows.Values[0][0]) != 2 {
		return fmt.Errorf("来源或目标条目不存在（或已删除），已拒绝写入悬空血缘")
	}
	if _, err := s.db.Execute(ctx, `INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`, normFrom, normTo, string(kind), s.nowFn().UnixMilli()); err != nil {
		return fmt.Errorf("写入血缘关联失败: %w", err)
	}
	return nil
}
func (s *LibraryStore) RemoveItemRelation(fromUID, toUID string, kind model.RelationKind) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法移除血缘关联")
	}
	normFrom, ok1 := identity.ParseULID(fromUID)
	normTo, ok2 := identity.ParseULID(toUID)
	if !ok1 || !ok2 {
		return fmt.Errorf("血缘关联 uid 格式非法")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.db.Execute(ctx, `DELETE FROM item_relations WHERE from_uid = ? AND to_uid = ? AND kind = ?`, normFrom, normTo, string(kind))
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
	if maxFiles <= 0 {
		maxFiles = DefaultMountScanMaxFiles
	}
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
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if isDir {
			return nil
		}
		fi, iErr := d.Info()
		if iErr != nil {
			if os.IsNotExist(iErr) {
				return nil
			}
			return iErr
		}
		if !fi.Mode().IsRegular() || fi.Size() <= 0 {
			return nil
		}
		rel, rErr := filepath.Rel(mount.RootPath, p)
		if rErr != nil {
			return rErr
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
func (s *LibraryStore) ApplyMountScanSnapshot(snap MountScanSnapshot) (ReconcileResult, error) {
	var result ReconcileResult
	if s.db == nil || s.IsLibraryReadOnly {
		return result, fmt.Errorf("数据库未打开或处于只读保护模式，跳过对账")
	}
	m, ok := s.MountByID(snap.MountID)
	if !ok || m.State == model.MountStateRemoved || snap.MountUID == "" || !strings.EqualFold(m.UID, snap.MountUID) || m.RootPath != snap.RootPath {
		return result, nil
	}
	if !snap.Offline {
		if curDev, curIno, err := libfs.StatDirIdentity(m.RootPath); err != nil || m.RootInode <= 0 || snap.RootInode <= 0 || curIno <= 0 || snap.RootDev != m.RootDev || snap.RootInode != m.RootInode || curDev != snap.RootDev || curIno != snap.RootInode {
			return result, nil
		}
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	targetState := model.MountStateOnline
	if snap.Offline {
		targetState = model.MountStateOffline
	}
	if m.State != targetState {
		if _, err := s.db.Execute(ctx, `UPDATE mounts SET state = ?, updated_at = ? WHERE id = ?`, string(targetState), nowMs, m.ID); err != nil {
			return result, fmt.Errorf("更新挂载在线状态失败: %w", err)
		}
		if err := s.reloadMountsFromDB(ctx); err != nil {
			return result, err
		}
	}
	if snap.Offline {
		return result, nil
	}
	ds := s.newDBStore()
	rows, err := ds.reconcileRowsForMount(ctx, m.ID)
	if err != nil {
		return result, err
	}
	present, changed := make(map[string]bool, len(snap.Files)), false
	var disappeared []reconcileRow
	syncRow := func(row reconcileRow, disk diskFileStat) error {
		body, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath)
		if rErr != nil {
			return fmt.Errorf("读取变更正文失败(%s): %w", row.name, rErr)
		}
		return s.reconcileSyncStat(ctx, ds, row, disk, body, nowMs)
	}
	for _, row := range rows {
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
				if err := syncRow(row, disk); err != nil {
					return result, err
				}
				result.Updated++
			} else if err := ds.reconcileRestoreOnly(ctx, row.id, disk, nowMs); err != nil {
				return result, err
			}
			result.Restored, changed = result.Restored+1, true
		case rowContentChanged(row, disk):
			if err := syncRow(row, disk); err != nil {
				return result, err
			}
			result.Updated, changed = result.Updated+1, true
		case row.inode == 0 && disk.inode != 0:
			if err := ds.reconcileSetInodeBaseline(ctx, row.id, disk); err != nil {
				return result, err
			}
		}
	}
	newPaths := make([]string, 0)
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
				if err := ds.reconcileRenameItem(ctx, disappeared[idx], disk, nowMs); err != nil {
					return result, err
				}
				s.bumpItemRevision(dbItemID(disappeared[idx].id))
				result.Renamed, changed = result.Renamed+1, true
				continue
			}
		}
		rec, bErr := buildMountScannedItemRecord(m.ID, defaultTier, disk, time.UnixMilli(nowMs))
		if bErr != nil {
			return result, fmt.Errorf("准备新增扫描条目失败(%s): %w", disk.relPath, bErr)
		}
		inserted, insErr := ds.insertItem(ctx, rec)
		if insErr != nil {
			if schema.IsSQLiteRelPathUniqueConstraint(insErr) {
				result.SkippedInFlight++
				continue
			}
			return result, insErr
		}
		if disk.inode != 0 {
			if err := ds.reconcileSetInodeBaseline(ctx, itemDBID(inserted), disk); err != nil {
				return result, err
			}
		}
		result.Added, changed = result.Added+1, true
	}
	for i, row := range disappeared {
		if matchedDisappeared[i] {
			continue
		}
		if err := ds.reconcileMarkMissing(ctx, row.id, nowMs); err != nil {
			return result, err
		}
		result.Missing, changed = result.Missing+1, true
	}
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET last_scan_at = ?, updated_at = ? WHERE id = ?`, nowMs, nowMs, m.ID); err != nil {
		return result, fmt.Errorf("更新挂载最后扫描时间失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return result, err
	}
	if changed {
		if err := s.reloadItemsFromDB(); err != nil {
			return result, err
		}
	}
	if purged, err := s.purgeGoneTrashedFiles(ctx, &m.ID); err == nil {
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
func InferMountViewMode(m model.Mount, items []model.AssetItem) string {
	total, textCount := 0, 0
	for _, item := range items {
		if item.MountUID == m.UID {
			total++
			if isTextViewModeItem(item) {
				textCount++
			}
		}
	}
	if total > 0 {
		if textCount > 0 && textCount*2 >= total {
			return "docs"
		}
		return "gallery"
	}
	if m.Template == model.MountTemplateDocs || m.Template == model.MountTemplateJournal {
		return "docs"
	}
	return "gallery"
}
func IsSmallTextMount(m model.Mount, items []model.AssetItem) bool {
	if m.State != model.MountStateOnline || m.IsSystemHidden() {
		return false
	}
	total, textCount := 0, 0
	for _, item := range items {
		if item.MountUID == m.UID {
			total++
			if item.Kind == model.AssetKindCode || isTextViewModeItem(item) {
				textCount++
			}
		}
	}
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
	if s == nil || s.CurrentLocation == nil || m.Kind != model.MountKindUser || strings.TrimSpace(m.RootPath) == "" {
		return m
	}
	if real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath()); err == nil && m.RootPath == real {
		m.Kind = model.MountKindSystemScreenshots
	}
	return m
}
func (s *LibraryStore) RegisterMountFiles(mountUID string, relPaths, extraTags []string) ([]model.AssetItem, error) {
	if err := s.requireDBWritable("登记挂载文件"); err != nil {
		return nil, err
	}
	mount, ok := s.MountByUID(strings.TrimSpace(mountUID))
	if !ok {
		return nil, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if mount.State != model.MountStateOnline || !mount.Capability.CanWrite() {
		return nil, fmt.Errorf("文件夹「%s」当前离线或只读保护，无法登记其中的文件", mount.DisplayName)
	}
	tags, tier, now := normalizeCollectionTags(extraTags), mount.DefaultTier.DefaultTierForScannedFile(), s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds, seen := s.newDBStore(), make(map[string]bool, len(relPaths))
	var results []model.AssetItem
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
		absPath, info, err := s.registerMountAbsPath(mount, rel)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if existing, found := s.itemByMountRelPath(mount.ID, rel); found {
			for _, tag := range tags {
				if _, tagErr := s.AddTagToItems([]string{existing.ID}, tag); tagErr != nil {
					errs = append(errs, fmt.Errorf("为已登记文件补标签失败(%s): %w", rel, tagErr))
				}
			}
			if stored, ok2 := s.ItemByID(existing.ID); ok2 {
				results = append(results, stored)
			} else {
				results = append(results, existing)
			}
			continue
		}
		fileName := filepath.Base(absPath)
		ext := filepath.Ext(fileName)
		kind, title := model.AssetKindFromFileExt(ext), firstNonEmpty(strings.TrimSuffix(fileName, ext), fileName)
		item := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
		item.Storage, item.RelativePath, item.MountID, item.MountUID, item.Space, item.AssetTier, item.TierLocked = "in_place", rel, mount.ID, mount.UID, model.ItemSpaceMount, tier, false
		if len(tags) > 0 {
			item.Tags = append([]string(nil), tags...)
		}
		body, err := ingest.ReadBodyForKind(kind, absPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("读取挂载内文件正文失败(%s): %w", rel, err))
			continue
		}
		saved, err := s.insertItemRecordContext(ctx, ingest.ItemRecord{Item: item, Storage: "in_place", RelPath: rel, Name: title, Ext: ext, Size: info.Size(), Mtime: info.ModTime().UnixMilli(), SourcePath: absPath, Body: body})
		if err != nil {
			if schema.IsSQLiteRelPathUniqueConstraint(err) {
				if existing, found := s.itemByMountRelPath(mount.ID, rel); found {
					results = append(results, existing)
					continue
				}
			}
			errs = append(errs, fmt.Errorf("登记挂载文件失败(%s): %w", rel, err))
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil && st.Ino != 0 {
			if err := ds.reconcileSetInodeBaseline(ctx, itemDBID(saved), diskFileStat{relPath: rel, absPath: absPath, size: info.Size(), mtime: info.ModTime().UnixMilli(), inode: uint64(st.Ino)}); err != nil {
				errs = append(errs, fmt.Errorf("写入文件身份基线失败(%s): %w", rel, err))
			}
		}
		results = append(results, saved)
	}
	if len(errs) > 0 {
		return results, errors.Join(errs...)
	}
	return results, nil
}
func cleanMountRelPath(raw string) string {
	rel := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if rel == "" || strings.HasPrefix(rel, "/") {
		return ""
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "." || clean == "" || strings.HasPrefix(clean[strings.LastIndex(clean, "/")+1:], ".") {
		return ""
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return ""
		}
	}
	return clean
}
func (s *LibraryStore) registerMountAbsPath(mount model.Mount, rel string) (string, os.FileInfo, error) {
	absPath := filepath.Join(mount.RootPath, filepath.FromSlash(rel))
	if within, err := libfs.RealPathWithin(mount.RootPath, absPath); err != nil || !within {
		return "", nil, fmt.Errorf("挂载内路径越界已拒绝(%s)", rel)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", nil, fmt.Errorf("读取挂载内文件失败(%s): %w", rel, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", nil, fmt.Errorf("挂载内路径不是非空普通文件(%s)", rel)
	}
	return absPath, info, nil
}
func (s *LibraryStore) SetHubPointerPath(path string) { s.hubPointerPath = strings.TrimSpace(path) }
func (s *LibraryStore) IsHubMode() bool               { return s.hubMode }
func (s *LibraryStore) HubDataDir() string {
	if s.CurrentLocation == nil {
		return ""
	}
	return s.CurrentLocation.RootPath
}
func (s *LibraryStore) OpenHub(customDataDir string) error {
	targetDir := strings.TrimSpace(customDataDir)
	if targetDir == "" && s.hubPointerPath != "" {
		if ptr, ok, err := appconfig.LoadHubPointer(s.hubPointerPath); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("读取数据目录配置失败（将使用默认数据目录）：%v", err))
		} else if ok {
			targetDir = ptr
		}
	}
	if targetDir == "" {
		var err error
		if targetDir, err = libfs.DefaultHubDataDir(); err != nil {
			return err
		}
	}
	loc := libfs.NewLibraryLocation(targetDir)
	if err := libfs.PrepareHubStructure(loc); err != nil {
		return err
	}
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()
	s.CurrentLocation, s.hubMode = &loc, true
	s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = false, false, ""
	s.CorruptState, s.PendingInPlaceDelete, s.deleteUndoStack = DatabaseCorruptState{}, nil, nil
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	if err := s.openHubDatabase(loc); err != nil {
		var corruptErr *schema.CorruptError
		if errors.As(err, &corruptErr) {
			s.CorruptState = DatabaseCorruptState{IsActive: true, ErrorText: corruptErr.Error(), LatestBackupPath: libfs.LatestBackup(loc)}
		}
		return err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if err := s.ensureSystemMounts(ctx, loc); err != nil {
		return err
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	s.RefreshMountOnlineStates()
	if err := s.reloadItemsFromDB(); err != nil {
		return err
	}
	s.maintainOnWritableOpen()
	s.ShowOnboardingWindow = false
	return nil
}
func (s *LibraryStore) openHubDatabase(loc libfs.LibraryLocation) error {
	return s.openSQLiteFile(loc, loc.HubDatabasePath(), "打开全局索引数据库失败")
}
func (s *LibraryStore) ensureSystemMounts(ctx context.Context, loc libfs.LibraryLocation) error {
	if s.db == nil {
		return fmt.Errorf("数据库未打开")
	}
	inboxReal, err := libfs.EvalRealPath(loc.InboxDirPath())
	if err != nil {
		return fmt.Errorf("解析内置收件箱路径失败: %w", err)
	}
	collReal, err := libfs.EvalRealPath(loc.CollectionsMediaDirPath())
	if err != nil {
		return fmt.Errorf("解析内置收藏夹媒体路径失败: %w", err)
	}
	shotsReal, err := libfs.EvalRealPath(loc.ScreenshotsDirPath())
	if err != nil {
		return fmt.Errorf("解析内置截屏目录路径失败: %w", err)
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	for _, sp := range []struct {
		kind                  model.MountKind
		displayName, rootPath string
		sortOrder             int
	}{
		{model.MountKindSystemInbox, libfs.InboxDirName, inboxReal, -20},
		{model.MountKindSystemCollections, libfs.CollectionsDirName, collReal, -10},
	} {
		rows, err := s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = ? AND state != 'removed' LIMIT 1`, string(sp.kind))
		if err != nil {
			return fmt.Errorf("查询内置挂载 %s 失败: %w", sp.kind, err)
		}
		dev, inode, _ := libfs.StatDirIdentity(sp.rootPath)
		if len(rows.Values) > 0 {
			if rowStr(rows.Values[0], 1) != sp.rootPath {
				if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, sp.rootPath, dev, inode, nowMs, rowInt(rows.Values[0], 0)); err != nil {
					return fmt.Errorf("更新内置挂载路径失败: %w", err)
				}
			}
			continue
		}
		if _, err := s.db.Execute(ctx, `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`, identity.NewULID(now), string(sp.kind), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite), sp.displayName, sp.rootPath, dev, inode, sp.sortOrder, nowMs, nowMs); err != nil {
			return fmt.Errorf("初始化内置挂载 %s 失败: %w", sp.displayName, err)
		}
	}
	shotDev, shotInode, _ := libfs.StatDirIdentity(shotsReal)
	shotRows, err := s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = 'user' AND state != 'removed'`)
	if err != nil {
		return fmt.Errorf("查询内置截屏挂载失败: %w", err)
	}
	var shotID int64
	for _, r := range shotRows.Values {
		candID, candPath := rowInt(r, 0), rowStr(r, 1)
		if candPath == shotsReal {
			shotID = candID
			break
		}
		if filepath.Base(candPath) == libfs.ScreenshotsDirName {
			if info, serr := os.Stat(filepath.Join(filepath.Dir(candPath), libfs.MetaDirName)); serr == nil && info.IsDir() {
				if _, uerr := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, shotsReal, shotDev, shotInode, nowMs, candID); uerr != nil {
					return fmt.Errorf("迁移内置截屏挂载路径失败: %w", uerr)
				}
				shotID = candID
				break
			}
		}
	}
	if shotID > 0 {
		_, err = s.db.Execute(ctx, `UPDATE mounts SET root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`, shotDev, shotInode, nowMs, shotID)
	} else {
		_, err = s.db.Execute(ctx, `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`, identity.NewULID(now), string(model.MountKindUser), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite), "截屏", shotsReal, shotDev, shotInode, -30, nowMs, nowMs)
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
	action := "编辑"
	if trash {
		action = "删除"
	}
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
	if s.CurrentLocation != nil && strings.TrimSpace(m.RootPath) != "" {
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

var hubDataDirEntryNames = []string{libfs.MetaDirName, libfs.InboxDirName, libfs.CollectionsDirName, libfs.ScreenshotsDirName}

func (s *LibraryStore) MigrateHubDataDir(newRawDir string) error {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return fmt.Errorf("仅在统一数据目录模式（Hub）下支持迁移数据目录")
	}
	if err := s.requireDBWritable("迁移数据目录"); err != nil {
		return err
	}
	target, err := s.validateHubDataDirTarget(newRawDir)
	if err != nil {
		return err
	}
	oldRoot := s.CurrentLocation.RootPath
	if oldRoot == target {
		return fmt.Errorf("新数据目录与当前数据目录相同，无需迁移")
	}
	if s.InFlightIngestCount() > 0 {
		s.CancelAllIngest()
	}
	if rem := s.WaitIngestCleanup(2 * time.Second); rem > 0 || s.InFlightIngestCount() > 0 {
		return fmt.Errorf("当前仍有 %d 项后台文件写入或清理尚未结束，请等待完成后再移动数据目录", max(rem, s.InFlightIngestCount()))
	}
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()
	rollback := func(cause error) error {
		var errs []error
		if s.hubPointerPath != "" {
			if ptrErr := appconfig.SaveHubPointer(s.hubPointerPath, oldRoot, s.nowFn()); ptrErr != nil {
				errs = append(errs, fmt.Errorf("回写数据目录指针失败: %w", ptrErr))
			}
		}
		if reopenErr := s.OpenHub(oldRoot); reopenErr != nil {
			errs = append(errs, fmt.Errorf("重新打开旧数据目录失败: %w", reopenErr))
		}
		if len(errs) > 0 {
			return errors.Join(append([]error{cause}, errs...)...)
		}
		return cause
	}
	if err := copyHubDataDir(oldRoot, target); err != nil {
		return rollback(fmt.Errorf("复制数据目录失败：%w", err))
	}
	if err := verifyHubDataDirCopy(oldRoot, target); err != nil {
		return rollback(fmt.Errorf("校验数据目录复制结果失败：%w", err))
	}
	if s.hubPointerPath != "" {
		if err := appconfig.SaveHubPointer(s.hubPointerPath, target, s.nowFn()); err != nil {
			return rollback(fmt.Errorf("写入数据目录指针失败：%w", err))
		}
	}
	if err := s.OpenHub(target); err != nil {
		return rollback(fmt.Errorf("打开新数据目录失败：%w", err))
	}
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("数据目录已迁移至：%s（旧目录未删除，确认无遗漏后可自行清理）", target))
	return nil
}
func (s *LibraryStore) validateHubDataDirTarget(rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" {
		return "", fmt.Errorf("目标数据目录路径为空")
	}
	realTarget, err := libfs.EvalRealPath(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析目标数据目录真实路径失败: %w", err)
	}
	if libfs.IsPathUnderICloudDrive(realTarget) {
		return "", fmt.Errorf("数据目录不能位于 iCloud Drive 下（云端同步会导致 SQLite 索引损坏）: %s", realTarget)
	}
	if err := checkForbiddenHubDataDir(realTarget); err != nil {
		return "", err
	}
	checkOverlap := func(label, other string) error {
		if other == "" {
			return nil
		}
		if overlap, err := libfs.PathsOverlapOrNested(realTarget, other); err != nil {
			return fmt.Errorf("校验与%s嵌套关系失败: %w", label, err)
		} else if overlap {
			return fmt.Errorf("新数据目录不能与%s相同或互为父/子目录: %s", label, realTarget)
		}
		return nil
	}
	if s.CurrentLocation != nil {
		if err := checkOverlap("当前数据目录", s.CurrentLocation.RootPath); err != nil {
			return "", err
		}
	}
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved {
			if err := checkOverlap(fmt.Sprintf("挂载文件夹「%s」", m.DisplayName), strings.TrimSpace(m.RootPath)); err != nil {
				return "", err
			}
		}
	}
	if info, statErr := os.Stat(realTarget); statErr == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("目标路径已存在且不是文件夹: %s", realTarget)
		}
		if entries, err := os.ReadDir(realTarget); err != nil || len(entries) > 0 {
			return "", fmt.Errorf("目标文件夹「%s」不可读或非空，已拒绝迁移（绝不覆盖已有文件）", filepath.Base(realTarget))
		}
	} else if !os.IsNotExist(statErr) {
		return "", fmt.Errorf("检查目标文件夹失败: %w", statErr)
	}
	return realTarget, nil
}
func checkForbiddenHubDataDir(realTarget string) error {
	clean := filepath.Clean(realTarget)
	forbiddenExact := []string{string(filepath.Separator)}
	forbiddenTrees := []string{"/System", "/Applications", "/Library", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/dev"}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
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
func copyHubDataDir(srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return fmt.Errorf("创建新数据目录失败: %w", err)
	}
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) && name != libfs.MetaDirName {
				continue
			}
			return fmt.Errorf("检查 %s 失败: %w", name, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("数据目录内的 %s 不是普通目录，已中止迁移", name)
		}
		dst := filepath.Join(dstRoot, name)
		if err := filepath.WalkDir(src, func(p string, d os.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			target, fi := filepath.Join(dst, rel), os.FileInfo(nil)
			if fi, err = d.Info(); err != nil {
				return err
			}
			if d.IsDir() {
				return os.MkdirAll(target, 0o755)
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("数据目录内出现不支持的条目类型（%s），已中止迁移", rel)
			}
			if _, err := libfs.CloneOrCopyFile(p, target); err != nil {
				return fmt.Errorf("复制文件 %s 失败: %w", rel, err)
			}
			if err := os.Chmod(target, fi.Mode().Perm()); err != nil {
				return err
			}
			return os.Chtimes(target, fi.ModTime(), fi.ModTime())
		}); err != nil {
			return err
		}
	}
	return nil
}
func verifyHubDataDirCopy(srcRoot, dstRoot string) error {
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		srcFiles, err := fingerprintDirTree(src)
		if err != nil {
			return err
		}
		dstFiles, err := fingerprintDirTree(filepath.Join(dstRoot, name))
		if err != nil {
			return err
		}
		for rel, want := range srcFiles {
			if got, ok := dstFiles[rel]; !ok || got != want {
				return fmt.Errorf("%s 中的 %s 复制结果缺失或校验不符", name, rel)
			}
		}
		for rel := range dstFiles {
			if _, ok := srcFiles[rel]; !ok {
				return fmt.Errorf("新数据目录出现旧目录不存在的文件 %s/%s", name, rel)
			}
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
	return out, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("目录 %s 内出现不支持的条目类型: %s", root, rel)
		}
		sha, err := libfs.Sha256File(p)
		if err != nil {
			return err
		}
		out[rel] = fileFingerprint{fi.Size(), sha}
		return nil
	})
}
