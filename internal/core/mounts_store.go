package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// DefaultMountScanMaxFiles 是单次挂载扫描触发大目录确认提示的默认文件数阈值。
const DefaultMountScanMaxFiles = 50000

// ErrMountScanLimitExceeded 表示目标目录文件数超过阈值，需要用户确认或追加排除规则。
var ErrMountScanLimitExceeded = errors.New("目标目录文件数超过安全上限，请确认或追加排除规则")

// AddMountOptions 描述登记一个新用户文件夹挂载时的配置项。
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

// Mounts 返回当前所有未移除的挂载点副本（按 sort_order ASC, id ASC）。
func (s *LibraryStore) Mounts() []model.Mount { return s.filterMounts(true) }

// VisibleMounts 返回侧栏「文件夹」区应展示的挂载点（隐藏内置收藏夹媒体目录）。
func (s *LibraryStore) VisibleMounts() []model.Mount { return s.filterMounts(false) }

// MountByUID 按挂载 ULID 查找挂载点（大小写不敏感）。
func (s *LibraryStore) MountByUID(uid string) (model.Mount, bool) {
	norm, ok := identity.ParseULID(uid)
	if !ok || s.mountsByUID == nil {
		return model.Mount{}, false
	}
	if m, exists := s.mountsByUID[norm]; exists && m != nil {
		return cloneMount(*m), true
	}
	return model.Mount{}, false
}

// MountByID 按数据库主键查找挂载点。
func (s *LibraryStore) MountByID(id int64) (model.Mount, bool) {
	if id <= 0 || s.mountsByID == nil {
		return model.Mount{}, false
	}
	if m, exists := s.mountsByID[id]; exists && m != nil {
		return cloneMount(*m), true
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
	s.mountsByID = make(map[int64]*model.Mount, len(s.mounts))
	s.mountsByUID = make(map[string]*model.Mount, len(s.mounts))
	for i := range s.mounts {
		m := &s.mounts[i]
		s.mountsByID[m.ID] = m
		s.mountsByUID[m.UID] = m
	}
}

func (s *LibraryStore) reloadMountsFromDB(ctx context.Context) error {
	if s.db == nil {
		s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		return nil
	}
	exists, err := hasMountsTable(ctx, s.db)
	if err != nil || !exists {
		if err == nil {
			s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil
		}
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT id, uid, kind, default_tier, template, capability, display_name, root_path,
COALESCE(volume_uuid, ''), COALESCE(root_dev, 0), COALESCE(root_inode, 0), COALESCE(legacy_library_uid, ''),
COALESCE(exclude_rules, ''), state, sort_order, created_at, updated_at, COALESCE(last_scan_at, 0)
FROM mounts WHERE state != 'removed' ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("读取挂载列表失败: %w", err)
	}
	out := make([]model.Mount, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 18 {
			continue
		}
		m := model.Mount{
			ID: asInt64(r[0]), UID: asString(r[1]),
			Kind:        model.MountKind(asString(r[2])),
			DefaultTier: model.MountDefaultTier(asString(r[3])),
			Template:    model.MountTemplate(asString(r[4])),
			Capability:  model.MountCapability(asString(r[5])),
			DisplayName: asString(r[6]), RootPath: asString(r[7]),
			VolumeUUID: asString(r[8]), RootDev: asInt64(r[9]), RootInode: asInt64(r[10]),
			LegacyLibraryUID: asString(r[11]), State: model.MountState(asString(r[13])),
			SortOrder: int(asInt64(r[14])),
			CreatedAt: time.UnixMilli(asInt64(r[15])), UpdatedAt: time.UnixMilli(asInt64(r[16])),
		}
		if lastScan := asInt64(r[17]); lastScan > 0 {
			m.LastScanAt = time.UnixMilli(lastScan)
		}
		if rawRules := strings.TrimSpace(asString(r[12])); rawRules != "" {
			if jsonErr := json.Unmarshal([]byte(rawRules), &m.ExcludeRules); jsonErr != nil {
				return fmt.Errorf("挂载「%s」的排除规则 JSON 已损坏（已拒绝降级放宽扫描范围）: %w", m.DisplayName, jsonErr)
			}
		}
		// 内置截屏挂载以 user 落盘（V4 CHECK 冻结），按根路径归一为系统截屏标识供上层识别与保护。
		m = s.normalizeScreenshotsMountKind(m)
		out = append(out, m)
	}
	s.mounts = out
	s.rebuildMountIndex()
	return nil
}

func hasMountsTable(ctx context.Context, db *sqlite.DB) (bool, error) {
	rows, err := db.Query(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'mounts' LIMIT 1`)
	if err != nil {
		return false, err
	}
	return len(rows.Values) > 0, nil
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

// AddMount 校验并登记一个新的用户自定义文件夹挂载点（绝不在用户目录内创建 .assetry）。
func (s *LibraryStore) AddMount(rawPath string, opts AddMountOptions) (model.Mount, error) {
	if s.db == nil {
		return model.Mount{}, fmt.Errorf("数据库尚未初始化，无法添加文件夹")
	}
	if s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前处于只读保护模式，无法添加文件夹")
	}
	val, err := libfs.ValidateMountCandidate(rawPath, s.HubDataDir(), s.activeMountRoots(0))
	if err != nil {
		return model.Mount{}, err
	}
	defaultTier := opts.DefaultTier
	if defaultTier == "" {
		defaultTier = model.MountDefaultTierAsset
	}
	if !defaultTier.Valid() {
		return model.Mount{}, fmt.Errorf("无效的文件夹默认归属: %q", defaultTier)
	}
	template := opts.Template
	if template == "" {
		template = model.MountTemplateGallery
	}
	if !template.Valid() {
		return model.Mount{}, fmt.Errorf("无效的工作台模板: %q", template)
	}
	capability := opts.Capability
	if capability == "" {
		capability = model.MountCapabilityReadWrite
	}
	if !capability.Valid() {
		return model.Mount{}, fmt.Errorf("无效的挂载权限: %q", capability)
	}
	displayName := firstNonEmpty(strings.TrimSpace(opts.DisplayName), val.DisplayName)
	rulesJSON := ""
	if len(opts.ExcludeRules) > 0 {
		if encoded, mErr := json.Marshal(opts.ExcludeRules); mErr == nil {
			rulesJSON = string(encoded)
		}
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.db.Transaction(ctx, []sqlite.Statement{{
		SQL: `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, exclude_rules, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
		Args: []any{
			identity.NewULID(now), string(model.MountKindUser), string(defaultTier), string(template), string(capability),
			displayName, val.RealRootPath, val.Dev, val.Inode, schema.NullableString(rulesJSON),
			len(s.mounts) + 1, nowMs, nowMs,
		},
	}})
	if err != nil {
		return model.Mount{}, fmt.Errorf("登记文件夹挂载失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return model.Mount{}, err
	}
	// 挂载表变化必须推进读修订：否则门面 bootstrap 缓存（按 ReadRevision 键）会继续返回旧挂载列表。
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET `+col+` = ?, updated_at = ? WHERE id = ?`, val, s.nowFn().UnixMilli(), m.ID); err != nil {
		return fmt.Errorf("%s失败: %w", errAction, err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	// 权限/模板/重命名都会改变 bootstrap 展示字段，推进读修订使门面缓存即时失效。
	s.invalidateSearchCache()
	return nil
}

// UpdateMountDefaultTier 修改文件夹默认归属，切为 asset/source 时同步更新未锁定条目。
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
	if m.State != model.MountStateOnline {
		return fmt.Errorf("文件夹「%s」当前离线或已移除，无法修改归属", m.DisplayName)
	}
	if !m.Capability.CanWrite() {
		return fmt.Errorf("文件夹「%s」已设为只读保护，无法修改归属", m.DisplayName)
	}
	nowMs := s.nowFn().UnixMilli()
	stmts := []sqlite.Statement{{SQL: `UPDATE mounts SET default_tier = ?, updated_at = ? WHERE id = ?`, Args: []any{string(tier), nowMs, m.ID}}}
	if tier == model.MountDefaultTierAsset || tier == model.MountDefaultTierSource {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET asset_tier = ?, updated_at = ? WHERE mount_id = ? AND deleted_at IS NULL AND COALESCE(space, 'mount') = 'mount' AND COALESCE(tier_locked, 0) = 0`,
			Args: []any{string(tier), nowMs, m.ID},
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新文件夹归属失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	return s.reloadItemsFromDB()
}

// UpdateMountCapability 修改文件夹权限（read_write / managed_trash / read_only）。
func (s *LibraryStore) UpdateMountCapability(mountUID string, cap model.MountCapability) error {
	if !cap.Valid() {
		return fmt.Errorf("无效的文件夹权限: %q", cap)
	}
	return s.updateMountField(mountUID, "capability", string(cap), "修改文件夹权限")
}

// UpdateMountTemplate 修改文件夹工作台模板（gallery / journal / docs）。
func (s *LibraryStore) UpdateMountTemplate(mountUID string, tmpl model.MountTemplate) error {
	if !tmpl.Valid() {
		return fmt.Errorf("无效的工作台模板: %q", tmpl)
	}
	return s.updateMountField(mountUID, "template", string(tmpl), "修改工作台模板")
}

// RenameMount 修改挂载文件夹在侧栏里的展示名（不改磁盘真实目录名）。
func (s *LibraryStore) RenameMount(mountUID, displayName string) error {
	name := strings.TrimSpace(displayName)
	if name == "" {
		return fmt.Errorf("文件夹显示名称不能为空")
	}
	if m, ok := s.MountByUID(mountUID); ok {
		if m.Kind == model.MountKindSystemInbox || m.Kind == model.MountKindSystemCollections || m.Kind == model.MountKindSystemScreenshots || s.isScreenshotsMount(m) {
			return fmt.Errorf("内置目录「%s」不可重命名", m.DisplayName)
		}
	}
	return s.updateMountField(mountUID, "display_name", name, "重命名文件夹")
}

// RemoveMount 安全移出挂载：只软标记并清理索引与 FTS，绝不改动用户磁盘原文件。
func (s *LibraryStore) RemoveMount(mountUID string) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法移除文件夹")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if m.Kind == model.MountKindSystemInbox || m.Kind == model.MountKindSystemCollections {
		return fmt.Errorf("内置目录「%s」不可移除", m.DisplayName)
	}
	if s.isScreenshotsMount(m) {
		return fmt.Errorf("内置截屏目录「%s」不可移除（系统截图接管的目标目录）", m.DisplayName)
	}
	s.rotateIngestRuntime()
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE mount_id = ? AND deleted_at IS NULL)`, Args: []any{m.ID}},
		{SQL: `UPDATE items SET deleted_at = ?, updated_at = ? WHERE mount_id = ? AND deleted_at IS NULL`, Args: []any{nowMs, nowMs, m.ID}},
		{SQL: `UPDATE mounts SET state = 'removed', updated_at = ? WHERE id = ?`, Args: []any{nowMs, m.ID}},
	}); err != nil {
		return fmt.Errorf("移除挂载文件夹失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	return s.reloadItemsFromDB()
}

// RefreshMountOnlineStates 检测所有用户挂载目录是否可达，自动切换 online/offline 状态。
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
		targetState := model.MountStateOffline
		if info, err := os.Stat(m.RootPath); err == nil && info.IsDir() {
			targetState = model.MountStateOnline
		}
		if m.State != targetState {
			m.State, m.UpdatedAt, changed = targetState, time.UnixMilli(nowMs), true
			if !s.IsLibraryReadOnly {
				if _, execErr := s.db.Execute(ctx, `UPDATE mounts SET state = ?, updated_at = ? WHERE id = ?`, string(targetState), nowMs, m.ID); execErr != nil {
					s.notifyMain(model.NoticeError, fmt.Sprintf("更新文件夹「%s」在线状态失败：%v", m.DisplayName, execErr))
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

// RelocateMount 为离线或搬家后的挂载重新指定目录路径，保留原挂载 UID 与全部条目元数据。
func (s *LibraryStore) RelocateMount(mountUID, newRawPath string) (model.Mount, error) {
	if s.db == nil || s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前不可写，无法重新指定位置")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return model.Mount{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if m.Kind == model.MountKindSystemInbox || m.Kind == model.MountKindSystemCollections {
		return model.Mount{}, fmt.Errorf("内置目录不支持单独重定位，请在设置中迁移数据目录")
	}
	if s.isScreenshotsMount(m) {
		return model.Mount{}, fmt.Errorf("内置截屏目录不支持单独重定位，请在设置中迁移数据目录")
	}
	val, err := libfs.ValidateMountCandidate(newRawPath, s.HubDataDir(), s.activeMountRoots(m.ID))
	if err != nil {
		return model.Mount{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.verifyRelocateMountTarget(ctx, m, val); err != nil {
		return model.Mount{}, err
	}
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
		val.RealRootPath, val.Dev, val.Inode, s.nowFn().UnixMilli(), m.ID); err != nil {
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
	rows, err := s.db.Query(ctx, `SELECT rel_path, size, COALESCE(sha256, '') FROM items
WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != ''
ORDER BY id ASC LIMIT 5`, m.ID)
	if err != nil {
		return fmt.Errorf("校验重定位目录样本失败: %w", err)
	}
	for _, r := range rows.Values {
		if len(r) < 3 {
			continue
		}
		rel, wantSize, wantSHA := asString(r[0]), asInt64(r[1]), strings.TrimSpace(asString(r[2]))
		candidate := filepath.Join(val.RealRootPath, filepath.FromSlash(rel))
		if within, wErr := libfs.RealPathWithin(val.RealRootPath, candidate); wErr != nil || !within {
			return fmt.Errorf("所选目录缺少原文件夹样本或路径越界（%s），已拒绝重新指定位置", rel)
		}
		fi, statErr := os.Stat(candidate)
		if statErr != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("所选目录中找不到原文件「%s」，与原文件夹内容不匹配，已拒绝重新指定位置", rel)
		}
		if wantSize > 0 && fi.Size() != wantSize {
			return fmt.Errorf("所选目录中「%s」大小与原记录不符，已拒绝重新指定位置", rel)
		}
		if wantSHA != "" {
			gotSHA, hErr := libfs.Sha256File(candidate)
			if hErr != nil {
				return fmt.Errorf("读取重定位目录样本「%s」失败: %w", rel, hErr)
			}
			if !strings.EqualFold(gotSHA, wantSHA) {
				return fmt.Errorf("所选目录中「%s」内容哈希与原记录不符，已拒绝重新指定位置", rel)
			}
		}
	}
	return nil
}

// SetItemAssetTier 在原地一键切换条目的资产/原始资料状态并加锁（tier_locked=1）。
func (s *LibraryStore) SetItemAssetTier(itemID string, tier model.AssetTier) error {
	return s.SetItemsAssetTier([]string{itemID}, tier)
}

// SetItemsAssetTier 在单事务中原子切换整组条目的资产/原始资料状态并加锁。
func (s *LibraryStore) SetItemsAssetTier(itemIDs []string, tier model.AssetTier) error {
	return s.SetItemsAssetTierWithLock(itemIDs, tier, true)
}

// SetItemsAssetTierWithLock 在单事务中原子切换整组条目的资产/原始资料状态，并显式写入 tier_locked（locked=false 供分诊撤回恢复未锁定态）。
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
	indices := make([]int, 0, len(itemIDs))
	dbIDs := make([]int64, 0, len(itemIDs))
	seen := make(map[string]bool, len(itemIDs))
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
		indices = append(indices, idx)
		dbIDs = append(dbIDs, dbID)
	}
	lockInt := 0
	if locked {
		lockInt = 1
	}
	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(dbIDs))
	for _, dbID := range dbIDs {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`,
			Args: []any{string(tier), lockInt, nowMs, dbID},
		})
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

// AddItemRelation 写入一条跨条目双向血缘记录（fromUID 衍生/提升/转存自 toUID），幂等去重。
func (s *LibraryStore) AddItemRelation(fromUID, toUID string, kind model.RelationKind) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法记录血缘关联")
	}
	normFrom, ok := identity.ParseULID(fromUID)
	if !ok {
		return fmt.Errorf("来源资产 uid 格式非法: %q", fromUID)
	}
	normTo, ok := identity.ParseULID(toUID)
	if !ok {
		return fmt.Errorf("目标资料 uid 格式非法: %q", toUID)
	}
	if normFrom == normTo {
		return fmt.Errorf("不能将条目与自身建立血缘关联")
	}
	if !kind.Valid() {
		return fmt.Errorf("无效的血缘关联类型: %q", kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	existRows, qErr := s.db.Query(ctx, `SELECT COUNT(DISTINCT uid) FROM items WHERE deleted_at IS NULL AND uid IN (?, ?)`, normFrom, normTo)
	if qErr != nil {
		return fmt.Errorf("校验血缘条目存在性失败: %w", qErr)
	}
	if len(existRows.Values) == 0 || asInt64(existRows.Values[0][0]) != 2 {
		return fmt.Errorf("来源或目标条目不存在（或已删除），已拒绝写入悬空血缘")
	}
	if _, err := s.db.Execute(ctx, `INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`,
		normFrom, normTo, string(kind), s.nowFn().UnixMilli()); err != nil {
		return fmt.Errorf("写入血缘关联失败: %w", err)
	}
	return nil
}

// RemoveItemRelation 移除一条指定的血缘关联记录。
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
	if _, err := s.db.Execute(ctx, `DELETE FROM item_relations WHERE from_uid = ? AND to_uid = ? AND kind = ?`, normFrom, normTo, string(kind)); err != nil {
		return fmt.Errorf("移除血缘关联失败: %w", err)
	}
	return nil
}

func (s *LibraryStore) queryRelationsBy(ctx context.Context, col, uid, errPrefix string) ([]model.ItemRelation, error) {
	rows, err := s.db.Query(ctx, `SELECT from_uid, to_uid, kind, created_at FROM item_relations WHERE `+col+` = ? ORDER BY created_at DESC`, uid)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", errPrefix, err)
	}
	var out []model.ItemRelation
	for _, r := range rows.Values {
		if len(r) >= 4 {
			out = append(out, model.ItemRelation{
				FromUID: asString(r[0]), ToUID: asString(r[1]),
				Kind: model.RelationKind(asString(r[2])), CreatedAt: time.UnixMilli(asInt64(r[3])),
			})
		}
	}
	return out, nil
}

// RelationsForUID 查询某条目的双向血缘（sources 与 derived）。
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
	if sources, err = s.queryRelationsBy(ctx, "from_uid", norm, "查询来源资料失败"); err != nil {
		return nil, nil, err
	}
	if derived, err = s.queryRelationsBy(ctx, "to_uid", norm, "查询衍生资产失败"); err != nil {
		return nil, nil, err
	}
	return sources, derived, nil
}

// MountScanSnapshot 是后台 goroutine 只读扫描单个挂载目录得到的磁盘快照（不触碰 SQLite）。
type MountScanSnapshot struct {
	MountID   int64
	MountUID  string
	RootPath  string
	RootDev   int64
	RootInode int64
	Offline   bool
	ScannedAt time.Time
	Files     map[string]diskFileStat
}

// ScanMountFilesAsync 在后台 goroutine 中以纯只读方式遍历单个挂载目录。
func ScanMountFilesAsync(ctx context.Context, mount model.Mount, maxFiles int) (MountScanSnapshot, error) {
	snap := MountScanSnapshot{
		MountID: mount.ID, MountUID: mount.UID, RootPath: mount.RootPath,
		ScannedAt: time.Now(), Files: make(map[string]diskFileStat),
	}
	if info, err := os.Stat(mount.RootPath); err != nil || !info.IsDir() {
		snap.Offline = true
		return snap, nil
	}
	dev, inode, statErr := libfs.StatDirIdentity(mount.RootPath)
	if statErr != nil {
		return snap, fmt.Errorf("读取挂载目录身份失败: %w", statErr)
	}
	snap.RootDev, snap.RootInode = dev, inode
	if maxFiles <= 0 {
		maxFiles = DefaultMountScanMaxFiles
	}
	walkErr := filepath.WalkDir(mount.RootPath, func(path string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || path == mount.RootPath {
			return err
		}
		name, isDir := d.Name(), d.IsDir()
		if d.Type()&os.ModeSymlink != 0 {
			within, wErr := libfs.RealPathWithin(mount.RootPath, path)
			if wErr != nil || !within {
				return nil
			}
			if st, stErr := os.Stat(path); stErr != nil || st.IsDir() {
				return nil
			}
		}
		if libfs.ShouldExcludeMountEntry(name, isDir, mount.ExcludeRules) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if isDir {
			return nil
		}
		fi, infoErr := d.Info()
		if infoErr != nil {
			if os.IsNotExist(infoErr) {
				return nil
			}
			return infoErr
		}
		if !fi.Mode().IsRegular() || fi.Size() <= 0 {
			return nil
		}
		rel, relErr := filepath.Rel(mount.RootPath, path)
		if relErr != nil {
			return relErr
		}
		if len(snap.Files) >= maxFiles {
			return fmt.Errorf("%w（>%d）", ErrMountScanLimitExceeded, maxFiles)
		}
		var fileInode uint64
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
			fileInode = st.Ino
		}
		relSlash := filepath.ToSlash(rel)
		snap.Files[relSlash] = diskFileStat{
			relPath: relSlash, absPath: path, size: fi.Size(), mtime: fi.ModTime().UnixMilli(), inode: fileInode,
		}
		return nil
	})
	return snap, walkErr
}

// ReconcileMount 对单个挂载目录执行一次扫描并落库。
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

// ApplyMountScanSnapshot 在主线程将后台扫描得到的 MountScanSnapshot 落入 SQLite。
func (s *LibraryStore) ApplyMountScanSnapshot(snap MountScanSnapshot) (ReconcileResult, error) {
	var result ReconcileResult
	if s.db == nil || s.IsLibraryReadOnly {
		return result, fmt.Errorf("数据库未打开或处于只读保护模式，跳过对账")
	}
	m, ok := s.MountByID(snap.MountID)
	if !ok || m.State == model.MountStateRemoved ||
		snap.MountUID == "" || !strings.EqualFold(m.UID, snap.MountUID) || m.RootPath != snap.RootPath {
		return result, nil
	}
	if !snap.Offline {
		curDev, curInode, statErr := libfs.StatDirIdentity(m.RootPath)
		if statErr != nil || m.RootInode <= 0 || snap.RootInode <= 0 || curInode <= 0 ||
			snap.RootDev != m.RootDev || snap.RootInode != m.RootInode || curDev != snap.RootDev || curInode != snap.RootInode {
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
	present := make(map[string]bool, len(snap.Files))
	var disappeared []reconcileRow
	changed := false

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
			result.Restored++
			changed = true
		case rowContentChanged(row, disk):
			if err := syncRow(row, disk); err != nil {
				return result, err
			}
			result.Updated++
			changed = true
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

	inodeToDisappeared := make(map[uint64]int, len(disappeared))
	for i, row := range disappeared {
		if row.inode != 0 {
			inodeToDisappeared[row.inode] = i
		}
	}
	matchedDisappeared := make(map[int]bool)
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
				result.Renamed++
				changed = true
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
		result.Added++
		changed = true
	}

	for i, row := range disappeared {
		if matchedDisappeared[i] {
			continue
		}
		if err := ds.reconcileMarkMissing(ctx, row.id, nowMs); err != nil {
			return result, err
		}
		result.Missing++
		changed = true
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
	kind := model.AssetKindFromFileExt(ext)
	title := firstNonEmpty(strings.TrimSuffix(fileName, ext), fileName)
	item := ingest.BuildFileItemForKind(disk.absPath, ext, kind, title, disk.size, now)
	item.Storage, item.RelativePath, item.MountID = "in_place", disk.relPath, mountID
	item.Space, item.AssetTier, item.TierLocked = model.ItemSpaceMount, tier, false
	body, err := ingest.ReadBodyForKind(kind, disk.absPath)
	if err != nil {
		return ingest.ItemRecord{}, err
	}
	return ingest.ItemRecord{
		Item: item, Storage: "in_place", RelPath: disk.relPath, Name: title, Ext: ext,
		Size: disk.size, Mtime: disk.mtime, SourcePath: disk.absPath, Body: body,
	}, nil
}

func (d *dbStore) reconcileRowsForMount(ctx context.Context, mountID int64) ([]reconcileRow, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, COALESCE(storage, ''), COALESCE(rel_path, ''), name, size, COALESCE(mtime, 0), COALESCE(inode, 0), missing
FROM items WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != ''`, mountID)
	if err != nil {
		return nil, fmt.Errorf("读取挂载对账记录失败: %w", err)
	}
	out := make([]reconcileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 9 {
			continue
		}
		out = append(out, reconcileRow{
			id: asInt64(r[0]), kind: model.AssetKind(asString(r[1])), storage: asString(r[2]),
			relPath: asString(r[3]), name: asString(r[4]), size: asInt64(r[5]),
			mtime: asInt64(r[6]), inode: uint64(asInt64(r[7])), missing: asInt64(r[8]) != 0,
		})
	}
	return out, nil
}

var mountViewModeTextExts = map[string]bool{".md": true, ".markdown": true, ".txt": true}

func isTextViewModeItem(item model.AssetItem) bool {
	return item.Kind == model.AssetKindText || mountViewModeTextExts[model.NormalizeExt(item.Ext)]
}

func isTextualMountEntry(item model.AssetItem) bool {
	return item.Kind == model.AssetKindCode || isTextViewModeItem(item)
}

// InferMountViewMode 按挂载下的真实内容推断目录视图模式，返回 "docs" 或 "gallery"。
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

// SmallTextMountMaxItems 是「小型文本目录」的条目数上限。
const SmallTextMountMaxItems = 200

// IsSmallTextMount 判断挂载是否值得按需开启 mygo.WatchFiles 递归监听。
func IsSmallTextMount(m model.Mount, items []model.AssetItem) bool {
	if m.State != model.MountStateOnline || m.IsSystemHidden() {
		return false
	}
	total, textCount := 0, 0
	for _, item := range items {
		if item.MountUID == m.UID {
			total++
			if isTextualMountEntry(item) {
				textCount++
			}
		}
	}
	return total > 0 && total <= SmallTextMountMaxItems && textCount*100 >= total*60
}

// ExtCount 表示扩展名在当前结果集中的出现次数，供搜索栏动态格式 chips 展示。
type ExtCount struct {
	Ext   string
	Label string
	Count int
}

// ExtCounts 统计一组条目中真实出现的扩展名频次，按频次降序、名称升序排列。
func ExtCounts(items []model.AssetItem) []ExtCount {
	counts := make(map[string]int)
	for _, item := range items {
		if ext := model.NormalizeExt(item.Ext); ext != "" {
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

// normalizeScreenshotsMountKind 把以 user 落盘的内置截屏挂载在内存中归一为系统截屏标识。
func (s *LibraryStore) normalizeScreenshotsMountKind(m model.Mount) model.Mount {
	if s == nil || s.CurrentLocation == nil || m.Kind != model.MountKindUser || strings.TrimSpace(m.RootPath) == "" {
		return m
	}
	if real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath()); err == nil && m.RootPath == real {
		m.Kind = model.MountKindSystemScreenshots
	}
	return m
}

// RegisterMountFiles 窄入库：把已位于挂载目录内的文件原地索引入库（零拷贝、不移动原文件）。
// relPaths 为挂载相对路径（斜杠分隔），extraTags 去重去 # 前缀后写入新建条目（已有条目补缺失标签）。
// 每个文件独立处理：已索引的直接返回存量条目补标签，其余错误汇总为多错误返回（已成功条目仍在结果中）。
// 必须在主线程调用（与全部 SQLite 写路径同纪律）；入库即经 insertItemRecord 推进修订并使搜索缓存失效，
// 图片条目由 BuildFileItemForKind 记录 pixel_w/pixel_h 且 OCR/缩略图状态为 pending，由上层泵队列消化。
func (s *LibraryStore) RegisterMountFiles(mountUID string, relPaths []string, extraTags []string) ([]model.AssetItem, error) {
	if s.db == nil {
		return nil, fmt.Errorf("数据库尚未初始化，无法登记挂载文件")
	}
	if err := s.requireDBWritable("登记挂载文件"); err != nil {
		return nil, err
	}
	mount, ok := s.MountByUID(strings.TrimSpace(mountUID))
	if !ok {
		return nil, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if mount.State != model.MountStateOnline {
		return nil, fmt.Errorf("文件夹「%s」当前离线，无法登记其中的文件", mount.DisplayName)
	}
	if !mount.Capability.CanWrite() {
		return nil, fmt.Errorf("文件夹「%s」已设为只读保护，无法登记其中的文件", mount.DisplayName)
	}
	tags := normalizeRegisterTags(extraTags)
	tier := mount.DefaultTier.DefaultTierForScannedFile()
	now := s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds := s.newDBStore()

	var results []model.AssetItem
	var errs []error
	seen := make(map[string]bool, len(relPaths))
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
		absPath, statErr := s.registerMountAbsPath(mount, rel)
		if statErr != nil {
			errs = append(errs, statErr)
			continue
		}
		// 已索引：复用 workbench.go 的内存索引助手核对（baseItems 由入库路径同步维护）。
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
		info, err := os.Stat(absPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("读取挂载内文件失败(%s): %w", rel, err))
			continue
		}
		fileName := filepath.Base(absPath)
		ext := filepath.Ext(fileName)
		kind := model.AssetKindFromFileExt(ext)
		title := firstNonEmpty(strings.TrimSuffix(fileName, ext), fileName)
		item := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
		item.Storage, item.RelativePath, item.MountID = "in_place", rel, mount.ID
		item.MountUID = mount.UID
		item.Space, item.AssetTier, item.TierLocked = model.ItemSpaceMount, tier, false
		if len(tags) > 0 {
			item.Tags = append([]string(nil), tags...)
		}
		body, err := ingest.ReadBodyForKind(kind, absPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("读取挂载内文件正文失败(%s): %w", rel, err))
			continue
		}
		rec := ingest.ItemRecord{
			Item: item, Storage: "in_place", RelPath: rel, Name: title, Ext: ext,
			Size: info.Size(), Mtime: info.ModTime().UnixMilli(), SourcePath: absPath, Body: body,
		}
		saved, err := s.insertItemRecordContext(ctx, rec)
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
		// inode 基线与扫描对账同一口径（软失败汇总不回滚已入库条目）。
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil && st.Ino != 0 {
			disk := diskFileStat{relPath: rel, absPath: absPath, size: info.Size(), mtime: info.ModTime().UnixMilli(), inode: uint64(st.Ino)}
			if err := ds.reconcileSetInodeBaseline(ctx, itemDBID(saved), disk); err != nil {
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

func normalizeRegisterTags(raw []string) []string {
	var out []string
	seen := make(map[string]bool, len(raw))
	for _, r := range raw {
		tag := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r), "#"))
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
	}
	return out
}

func cleanMountRelPath(raw string) string {
	rel := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if rel == "" || strings.HasPrefix(rel, "/") {
		return ""
	}
	clean := path.Clean("/" + rel)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "." || clean == "" {
		return ""
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return ""
		}
	}
	base := clean[strings.LastIndex(clean, "/")+1:]
	if strings.HasPrefix(base, ".") {
		return "" // 点开头临时文件不登记（截屏分块写缓存等）
	}
	return clean
}

func (s *LibraryStore) registerMountAbsPath(mount model.Mount, rel string) (string, error) {
	absPath := filepath.Join(mount.RootPath, filepath.FromSlash(rel))
	within, err := libfs.RealPathWithin(mount.RootPath, absPath)
	if err != nil || !within {
		return "", fmt.Errorf("挂载内路径越界已拒绝(%s)", rel)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("读取挂载内文件失败(%s): %w", rel, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("挂载内路径不是普通文件(%s)", rel)
	}
	if info.Size() <= 0 {
		return "", fmt.Errorf("挂载内空文件不登记(%s)", rel)
	}
	return absPath, nil
}
