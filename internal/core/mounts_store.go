package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// Mounts 返回当前所有未移除的挂载点副本（按 sort_order ASC, id ASC）。
func (s *LibraryStore) Mounts() []model.Mount {
	out := make([]model.Mount, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved {
			out = append(out, cloneMount(m))
		}
	}
	return out
}

// VisibleMounts 返回侧栏「文件夹」区应展示的挂载点（隐藏内置收藏夹媒体目录）。
func (s *LibraryStore) VisibleMounts() []model.Mount {
	out := make([]model.Mount, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved && !m.IsSystemHidden() {
			out = append(out, cloneMount(m))
		}
	}
	return out
}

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
		s.mounts = nil
		s.mountsByID = nil
		s.mountsByUID = nil
		return nil
	}
	exists, err := hasMountsTable(ctx, s.db)
	if err != nil {
		return err
	}
	if !exists {
		s.mounts = nil
		s.mountsByID = nil
		s.mountsByUID = nil
		return nil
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
			ID:               asInt64(r[0]),
			UID:              asString(r[1]),
			Kind:             model.MountKind(asString(r[2])),
			DefaultTier:      model.MountDefaultTier(asString(r[3])),
			Template:         model.MountTemplate(asString(r[4])),
			Capability:       model.MountCapability(asString(r[5])),
			DisplayName:      asString(r[6]),
			RootPath:         asString(r[7]),
			VolumeUUID:       asString(r[8]),
			RootDev:          asInt64(r[9]),
			RootInode:        asInt64(r[10]),
			LegacyLibraryUID: asString(r[11]),
			State:            model.MountState(asString(r[13])),
			SortOrder:        int(asInt64(r[14])),
			CreatedAt:        time.UnixMilli(asInt64(r[15])),
			UpdatedAt:        time.UnixMilli(asInt64(r[16])),
		}
		if lastScan := asInt64(r[17]); lastScan > 0 {
			m.LastScanAt = time.UnixMilli(lastScan)
		}
		if rawRules := strings.TrimSpace(asString(r[12])); rawRules != "" {
			var rules []string
			if jsonErr := json.Unmarshal([]byte(rawRules), &rules); jsonErr != nil {
				return fmt.Errorf("挂载「%s」的排除规则 JSON 已损坏（已拒绝降级放宽扫描范围）: %w", m.DisplayName, jsonErr)
			}
			m.ExcludeRules = rules
		}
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

// AddMount 校验并登记一个新的用户自定义文件夹挂载点（绝不在用户目录内创建 .assetry）。
// 默认权限为 read_write（遵循 014 拍板），默认归属为 asset，默认模板为 gallery。
func (s *LibraryStore) AddMount(rawPath string, opts AddMountOptions) (model.Mount, error) {
	if s.db == nil {
		return model.Mount{}, fmt.Errorf("数据库尚未初始化，无法添加文件夹")
	}
	if s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前处于只读保护模式，无法添加文件夹")
	}

	existingRoots := make([]string, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.State != model.MountStateRemoved {
			existingRoots = append(existingRoots, m.RootPath)
		}
	}
	val, err := libfs.ValidateMountCandidate(rawPath, s.HubDataDir(), existingRoots)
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
	displayName := strings.TrimSpace(opts.DisplayName)
	if displayName == "" {
		displayName = val.DisplayName
	}

	rulesJSON := ""
	if len(opts.ExcludeRules) > 0 {
		if encoded, mErr := json.Marshal(opts.ExcludeRules); mErr == nil {
			rulesJSON = string(encoded)
		}
	}

	now := s.nowFn()
	nowMs := now.UnixMilli()
	uid := identity.NewULID(now)
	sortOrder := len(s.mounts) + 1

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.db.Transaction(ctx, []sqlite.Statement{
		{
			SQL: `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, exclude_rules, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
			Args: []any{
				uid, string(model.MountKindUser), string(defaultTier), string(template), string(capability),
				displayName, val.RealRootPath, val.Dev, val.Inode, schema.NullableString(rulesJSON),
				sortOrder, nowMs, nowMs,
			},
		},
	})
	if err != nil {
		return model.Mount{}, fmt.Errorf("登记文件夹挂载失败: %w", err)
	}
	newID := res[0].LastInsertID
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return model.Mount{}, err
	}
	if val.InICloudDrive {
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("「%s」位于 iCloud Drive 下，云端同步中的文件编辑可能产生冲突副本", displayName))
	}
	m, _ := s.MountByID(newID)
	return m, nil
}

// UpdateMountDefaultTier 修改文件夹默认归属（asset / source / mixed）：
// 切为 asset 或 source 时同步更新该文件夹下所有未手动锁定（tier_locked=0）的条目，已锁定条目保持原态；
// 切为 mixed 时不批量改动存量条目。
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
	stmts := []sqlite.Statement{
		{SQL: `UPDATE mounts SET default_tier = ?, updated_at = ? WHERE id = ?`, Args: []any{string(tier), nowMs, m.ID}},
	}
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
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法修改文件夹权限")
	}
	if !cap.Valid() {
		return fmt.Errorf("无效的文件夹权限: %q", cap)
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET capability = ?, updated_at = ? WHERE id = ?`, string(cap), nowMs, m.ID); err != nil {
		return fmt.Errorf("更新文件夹权限失败: %w", err)
	}
	return s.reloadMountsFromDB(ctx)
}

// UpdateMountTemplate 修改文件夹工作台模板（gallery / journal / docs）。
func (s *LibraryStore) UpdateMountTemplate(mountUID string, tmpl model.MountTemplate) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法修改工作台模板")
	}
	if !tmpl.Valid() {
		return fmt.Errorf("无效的工作台模板: %q", tmpl)
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET template = ?, updated_at = ? WHERE id = ?`, string(tmpl), nowMs, m.ID); err != nil {
		return fmt.Errorf("更新工作台模板失败: %w", err)
	}
	return s.reloadMountsFromDB(ctx)
}

// RenameMount 修改挂载文件夹在侧栏里的展示名（不改磁盘真实目录名）。
func (s *LibraryStore) RenameMount(mountUID, displayName string) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法重命名文件夹")
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		return fmt.Errorf("文件夹显示名称不能为空")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET display_name = ?, updated_at = ? WHERE id = ?`, name, nowMs, m.ID); err != nil {
		return fmt.Errorf("重命名文件夹失败: %w", err)
	}
	return s.reloadMountsFromDB(ctx)
}

// RemoveMount 安全移出挂载：只把挂载标记 removed 并软删除其索引行与 FTS，绝不改动用户磁盘上的任何原文件。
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
	s.rotateIngestRuntime()
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stmts := []sqlite.Statement{
		{SQL: `DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE mount_id = ? AND deleted_at IS NULL)`, Args: []any{m.ID}},
		{SQL: `UPDATE items SET deleted_at = ?, updated_at = ? WHERE mount_id = ? AND deleted_at IS NULL`, Args: []any{nowMs, nowMs, m.ID}},
		{SQL: `UPDATE mounts SET state = 'removed', updated_at = ? WHERE id = ?`, Args: []any{nowMs, m.ID}},
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("移除挂载文件夹失败: %w", err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return err
	}
	return s.reloadItemsFromDB()
}

// RefreshMountOnlineStates 检测所有用户挂载目录是否可达，自动切换 online/offline 状态；
// 离线挂载的条目只读保留，绝不标缺失或清表。
func (s *LibraryStore) RefreshMountOnlineStates() bool {
	if s.db == nil || len(s.mounts) == 0 {
		return false
	}
	nowMs := s.nowFn().UnixMilli()
	changed := false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := range s.mounts {
		m := &s.mounts[i]
		if m.State == model.MountStateRemoved {
			continue
		}
		info, err := os.Stat(m.RootPath)
		targetState := model.MountStateOffline
		if err == nil && info.IsDir() {
			targetState = model.MountStateOnline
		}
		if m.State != targetState {
			m.State = targetState
			m.UpdatedAt = time.UnixMilli(nowMs)
			if !s.IsLibraryReadOnly {
				if _, execErr := s.db.Execute(ctx, `UPDATE mounts SET state = ?, updated_at = ? WHERE id = ?`, string(targetState), nowMs, m.ID); execErr != nil {
					s.notifyMain(model.NoticeError, fmt.Sprintf("更新文件夹「%s」在线状态失败：%v", m.DisplayName, execErr))
				}
			}
			changed = true
		}
	}
	if changed {
		s.rebuildMountIndex()
	}
	return changed
}

// RelocateMount 为离线或搬家后的挂载重新指定目录路径，保留原挂载 UID 与全部条目 UID/标签/备注/OCR。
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

	otherRoots := make([]string, 0, len(s.mounts))
	for _, other := range s.mounts {
		if other.ID == m.ID || other.State == model.MountStateRemoved {
			continue
		}
		otherRoots = append(otherRoots, other.RootPath)
	}
	val, err := libfs.ValidateMountCandidate(newRawPath, s.HubDataDir(), otherRoots)
	if err != nil {
		return model.Mount{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.verifyRelocateMountTarget(ctx, m, val); err != nil {
		return model.Mount{}, err
	}

	nowMs := s.nowFn().UnixMilli()
	if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
		val.RealRootPath, val.Dev, val.Inode, nowMs, m.ID); err != nil {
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

// verifyRelocateMountTarget 校验重定位目标目录确实对应原挂载，防止用户选错无关目录导致串绑：
//  1. 优先核对 root_dev + root_inode（同卷改名/搬家瞬间匹配）；
//  2. 若跨卷或复制迁移导致 dev/inode 变化，对已登记的最多 5 条活跃文件样本做确定性校验
//     （路径必须存在；有 sha256 时逐条比对流式 sha256，无 sha256 时比对文件字节大小），任一不符即拒绝。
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
	if len(rows.Values) == 0 {
		// 原挂载尚未索引过任何文件：允许重定位到任意合法目录
		return nil
	}
	for _, r := range rows.Values {
		if len(r) < 3 {
			continue
		}
		rel := asString(r[0])
		wantSize := asInt64(r[1])
		wantSHA := strings.TrimSpace(asString(r[2]))
		candidate := filepath.Join(val.RealRootPath, filepath.FromSlash(rel))
		within, wErr := libfs.RealPathWithin(val.RealRootPath, candidate)
		if wErr != nil || !within {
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

// SetItemAssetTier 在原地一键切换条目的资产/原始资料状态并加锁（tier_locked=1），
// 零文件复制、原路径不动，重扫或修改文件夹默认归属均不覆盖。
func (s *LibraryStore) SetItemAssetTier(itemID string, tier model.AssetTier) error {
	if s.db == nil || s.IsLibraryReadOnly {
		return fmt.Errorf("当前不可写，无法修改资产状态")
	}
	if tier != model.AssetTierAsset && tier != model.AssetTierSource {
		return fmt.Errorf("无效的内容阶段: %q", tier)
	}
	idx := -1
	for i := range s.baseItems {
		if s.baseItems[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", itemID)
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
		return fmt.Errorf("条目尚未落库: %s", itemID)
	}
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE items SET asset_tier = ?, tier_locked = 1, updated_at = ? WHERE id = ?`,
		string(tier), nowMs, dbID); err != nil {
		return fmt.Errorf("更新条目资产状态失败: %w", err)
	}
	s.baseItems[idx].AssetTier = tier
	s.baseItems[idx].TierLocked = true
	s.baseItems[idx].UpdatedAt = time.UnixMilli(nowMs)
	s.invalidateSearchCache()
	return nil
}

// SetItemsAssetTier 在单事务中原子切换整组条目的资产/原始资料状态并加锁，避免中途失败留下半截状态。
func (s *LibraryStore) SetItemsAssetTier(itemIDs []string, tier model.AssetTier) error {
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
		idx := -1
		for i := range s.baseItems {
			if s.baseItems[i].ID == id {
				idx = i
				break
			}
		}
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
	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(dbIDs))
	for _, dbID := range dbIDs {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET asset_tier = ?, tier_locked = 1, updated_at = ? WHERE id = ?`,
			Args: []any{string(tier), nowMs, dbID},
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("批量更新条目资产状态失败: %w", err)
	}
	now := time.UnixMilli(nowMs)
	for _, idx := range indices {
		s.baseItems[idx].AssetTier = tier
		s.baseItems[idx].TierLocked = true
		s.baseItems[idx].UpdatedAt = now
	}
	s.invalidateSearchCache()
	return nil
}

// AddItemRelation 写入一条跨条目双向血缘记录（fromUID 衍生/提升/转存自 toUID），支持 1 对多，幂等去重。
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
	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 校验两端 UID 均对应当前数据库中未软删除的活跃条目，拒绝写入悬空血缘关系
	existRows, qErr := s.db.Query(ctx, `SELECT COUNT(DISTINCT uid) FROM items WHERE deleted_at IS NULL AND uid IN (?, ?)`, normFrom, normTo)
	if qErr != nil {
		return fmt.Errorf("校验血缘条目存在性失败: %w", qErr)
	}
	if len(existRows.Values) == 0 || asInt64(existRows.Values[0][0]) != 2 {
		return fmt.Errorf("来源或目标条目不存在（或已删除），已拒绝写入悬空血缘")
	}
	if _, err := s.db.Execute(ctx, `INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`,
		normFrom, normTo, string(kind), nowMs); err != nil {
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
	if _, err := s.db.Execute(ctx, `DELETE FROM item_relations WHERE from_uid = ? AND to_uid = ? AND kind = ?`,
		normFrom, normTo, string(kind)); err != nil {
		return fmt.Errorf("移除血缘关联失败: %w", err)
	}
	return nil
}

// RelationsForUID 查询某条目的双向血缘：
//   - sources：本条目衍生/提升/转存自哪些原始资料或收藏（from_uid = uid）；
//   - derived：由本条目衍生/提升/转存出了哪些资产（to_uid = uid）。
func (s *LibraryStore) RelationsForUID(uid string) (sources []model.ItemRelation, derived []model.ItemRelation, err error) {
	if s.db == nil {
		return nil, nil, nil
	}
	norm, ok := identity.ParseULID(uid)
	if !ok {
		return nil, nil, fmt.Errorf("uid 格式非法: %q", uid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srcRows, err := s.db.Query(ctx, `SELECT from_uid, to_uid, kind, created_at FROM item_relations WHERE from_uid = ? ORDER BY created_at DESC`, norm)
	if err != nil {
		return nil, nil, fmt.Errorf("查询来源资料失败: %w", err)
	}
	for _, r := range srcRows.Values {
		if len(r) >= 4 {
			sources = append(sources, model.ItemRelation{
				FromUID:   asString(r[0]),
				ToUID:     asString(r[1]),
				Kind:      model.RelationKind(asString(r[2])),
				CreatedAt: time.UnixMilli(asInt64(r[3])),
			})
		}
	}
	drvRows, err := s.db.Query(ctx, `SELECT from_uid, to_uid, kind, created_at FROM item_relations WHERE to_uid = ? ORDER BY created_at DESC`, norm)
	if err != nil {
		return nil, nil, fmt.Errorf("查询衍生资产失败: %w", err)
	}
	for _, r := range drvRows.Values {
		if len(r) >= 4 {
			derived = append(derived, model.ItemRelation{
				FromUID:   asString(r[0]),
				ToUID:     asString(r[1]),
				Kind:      model.RelationKind(asString(r[2])),
				CreatedAt: time.UnixMilli(asInt64(r[3])),
			})
		}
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

// ScanMountFilesAsync 在后台 goroutine 中以纯只读方式遍历单个挂载目录：
// 严格应用内置排除规则与用户追加排除规则、跳过 0 字节文件、不跟随符号链接出挂载根；
// 目录不可达时返回 Offline=true 且 err=nil（绝不误报错误或标缺失）；超 maxFiles 返回 ErrMountScanLimitExceeded。
func ScanMountFilesAsync(ctx context.Context, mount model.Mount, maxFiles int) (MountScanSnapshot, error) {
	snap := MountScanSnapshot{
		MountID:   mount.ID,
		MountUID:  mount.UID,
		RootPath:  mount.RootPath,
		ScannedAt: time.Now(),
		Files:     make(map[string]diskFileStat),
	}
	info, err := os.Stat(mount.RootPath)
	if err != nil || !info.IsDir() {
		snap.Offline = true
		return snap, nil
	}
	dev, inode, statErr := libfs.StatDirIdentity(mount.RootPath)
	if statErr != nil {
		return snap, fmt.Errorf("读取挂载目录身份失败: %w", statErr)
	}
	snap.RootDev = dev
	snap.RootInode = inode
	if maxFiles <= 0 {
		maxFiles = DefaultMountScanMaxFiles
	}

	walkErr := filepath.WalkDir(mount.RootPath, func(path string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if path == mount.RootPath {
			return nil
		}
		name := d.Name()
		isDir := d.IsDir()
		if d.Type()&os.ModeSymlink != 0 {
			// 符号链接不跟随出挂载根，且不对符号链接目录递归（防止环路或越界逃逸）
			within, wErr := libfs.RealPathWithin(mount.RootPath, path)
			if wErr != nil || !within {
				return nil
			}
			st, stErr := os.Stat(path)
			if stErr != nil || st.IsDir() {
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
		fi, statErr := d.Info()
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil
			}
			return statErr
		}
		if !fi.Mode().IsRegular() || fi.Size() <= 0 {
			return nil
		}
		rel, relErr := filepath.Rel(mount.RootPath, path)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		if len(snap.Files) >= maxFiles {
			return fmt.Errorf("%w（>%d）", ErrMountScanLimitExceeded, maxFiles)
		}
		var inode uint64
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
			inode = st.Ino
		}
		snap.Files[relSlash] = diskFileStat{
			relPath: relSlash,
			absPath: path,
			size:    fi.Size(),
			mtime:   fi.ModTime().UnixMilli(),
			inode:   inode,
		}
		return nil
	})
	if walkErr != nil {
		return snap, walkErr
	}
	return snap, nil
}

// ReconcileMount 对单个挂载目录执行一次扫描并落库（主线程同步封装，单测与手动刷新共用）。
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

// ApplyMountScanSnapshot 在主线程将后台扫描得到的 MountScanSnapshot 落入 SQLite：
// 先严格复验 MountUID + RootPath + Dev/Inode，过期或目录身份变更的旧快照直接丢弃不改在线态；
// 离线挂载置 state=offline 且绝不标缺失；在线挂载按 (mount_id, rel_path) 与 inode 识别改名/缺失/恢复/新增；
// 新发现文件自动按挂载 DefaultTier.DefaultTierForScannedFile() 写入 asset_tier 且 tier_locked=0。
func (s *LibraryStore) ApplyMountScanSnapshot(snap MountScanSnapshot) (ReconcileResult, error) {
	var result ReconcileResult
	if s.db == nil || s.IsLibraryReadOnly {
		return result, fmt.Errorf("数据库未打开或处于只读保护模式，跳过对账")
	}
	m, ok := s.MountByID(snap.MountID)
	if !ok || m.State == model.MountStateRemoved {
		return result, nil
	}
	// 严格防陈旧快照错落：MountUID 与 RootPath 必须与当前登记的挂载完全一致
	if snap.MountUID == "" || !strings.EqualFold(m.UID, snap.MountUID) || m.RootPath != snap.RootPath {
		return result, nil
	}
	if !snap.Offline {
		// 严格目录身份校验（失败关闭）：若无法取得或任一方缺失目录 inode 身份，或 dev/inode 发生变更，
		// 立即丢弃整份快照，绝不把零值身份当合法放行，也不改在线状态。
		curDev, curInode, statErr := libfs.StatDirIdentity(m.RootPath)
		if statErr != nil {
			return result, nil
		}
		if m.RootInode <= 0 || snap.RootInode <= 0 || curInode <= 0 {
			return result, nil
		}
		if snap.RootDev != m.RootDev || snap.RootInode != m.RootInode || curDev != snap.RootDev || curInode != snap.RootInode {
			return result, nil
		}
	}

	nowMs := s.nowFn().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if snap.Offline {
		if m.State != model.MountStateOffline {
			if _, err := s.db.Execute(ctx, `UPDATE mounts SET state = 'offline', updated_at = ? WHERE id = ?`, nowMs, m.ID); err != nil {
				return result, fmt.Errorf("更新挂载离线状态失败: %w", err)
			}
			if err := s.reloadMountsFromDB(ctx); err != nil {
				return result, err
			}
		}
		return result, nil
	}
	if m.State != model.MountStateOnline {
		if _, err := s.db.Execute(ctx, `UPDATE mounts SET state = 'online', updated_at = ? WHERE id = ?`, nowMs, m.ID); err != nil {
			return result, fmt.Errorf("更新挂载在线状态失败: %w", err)
		}
		if err := s.reloadMountsFromDB(ctx); err != nil {
			return result, err
		}
	}

	ds := s.newDBStore()
	rows, err := ds.reconcileRowsForMount(ctx, m.ID)
	if err != nil {
		return result, err
	}

	present := make(map[string]bool, len(snap.Files))
	var disappeared []reconcileRow
	changed := false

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
			requeue := rowContentChanged(row, disk)
			if requeue {
				body, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath)
				if rErr != nil {
					return result, fmt.Errorf("读取变更正文失败(%s): %w", row.name, rErr)
				}
				if err := s.reconcileSyncStat(ctx, ds, row, disk, body, nowMs); err != nil {
					return result, err
				}
				result.Updated++
			} else {
				if err := ds.reconcileRestoreOnly(ctx, row.id, disk, nowMs); err != nil {
					return result, err
				}
			}
			result.Restored++
			changed = true
		case rowContentChanged(row, disk):
			body, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath)
			if rErr != nil {
				return result, fmt.Errorf("读取变更正文失败(%s): %w", row.name, rErr)
			}
			if err := s.reconcileSyncStat(ctx, ds, row, disk, body, nowMs); err != nil {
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

	// 新出现路径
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
		// 先判按 (mountID, relPath) 隔离的在途落位，绝不跨挂载误判，也不让在途文件误触发改名匹配
		if s.ingestRuntime != nil && s.ingestRuntime.IsMountPathInflight(m.ID, disk.relPath) {
			result.SkippedInFlight++
			continue
		}
		if disk.inode != 0 {
			if idx, ok := inodeToDisappeared[disk.inode]; ok && !matchedDisappeared[idx] {
				oldRow := disappeared[idx]
				matchedDisappeared[idx] = true
				if err := ds.reconcileRenameItem(ctx, oldRow, disk, nowMs); err != nil {
					return result, err
				}
				s.bumpItemRevision(dbItemID(oldRow.id))
				result.Renamed++
				changed = true
				continue
			}
		}

		// 新增原地文件：正文/元数据读取失败绝不静默跳过，必须中止本次快照防条目静默缺席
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

	// 未被改名消化的消失条目 -> 标记 missing=1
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
	// 对账收尾：检查本在线挂载下普通软删除文件是否已从废纸篓清空（外部书签/剪藏保留作墓碑）
	if purged, err := s.purgeGoneTrashedFiles(ctx, &m.ID); err == nil {
		result.Purged += purged
	}
	return result, nil
}

func buildMountScannedItemRecord(mountID int64, tier model.AssetTier, disk diskFileStat, now time.Time) (ingest.ItemRecord, error) {
	fileName := filepath.Base(disk.absPath)
	ext := filepath.Ext(fileName)
	kind := model.AssetKindFromFileExt(ext)
	title := strings.TrimSuffix(fileName, ext)
	if title == "" {
		title = fileName
	}
	item := ingest.BuildFileItemForKind(disk.absPath, ext, kind, title, disk.size, now)
	item.Storage = "in_place"
	item.RelativePath = disk.relPath
	item.MountID = mountID
	item.Space = model.ItemSpaceMount
	item.AssetTier = tier
	item.TierLocked = false
	body, err := ingest.ReadBodyForKind(kind, disk.absPath)
	if err != nil {
		return ingest.ItemRecord{}, err
	}
	return ingest.ItemRecord{
		Item:       item,
		Storage:    "in_place",
		RelPath:    disk.relPath,
		Name:       title,
		Ext:        ext,
		Size:       disk.size,
		Mtime:      disk.mtime,
		SourcePath: disk.absPath,
		Body:       body,
	}, nil
}

func (d *dbStore) reconcileRowsForMount(ctx context.Context, mountID int64) ([]reconcileRow, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, COALESCE(storage, ''), COALESCE(rel_path, ''), name, size, COALESCE(mtime, 0), COALESCE(inode, 0), missing
FROM items
WHERE mount_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL AND rel_path != ''`, mountID)
	if err != nil {
		return nil, fmt.Errorf("读取挂载对账记录失败: %w", err)
	}
	out := make([]reconcileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 9 {
			continue
		}
		out = append(out, reconcileRow{
			id:      asInt64(r[0]),
			kind:    model.AssetKind(asString(r[1])),
			storage: asString(r[2]),
			relPath: asString(r[3]),
			name:    asString(r[4]),
			size:    asInt64(r[5]),
			mtime:   asInt64(r[6]),
			inode:   uint64(asInt64(r[7])),
			missing: asInt64(r[8]) != 0,
		})
	}
	return out, nil
}

// mountViewModeTextExts 是目录视图推断视为「文本」的扩展名集合。
var mountViewModeTextExts = map[string]bool{
	".md":       true,
	".markdown": true,
	".txt":      true,
}

// isTextViewModeItem 判断条目是否属于文本/Markdown（列表视图的主要载体）。
func isTextViewModeItem(item model.AssetItem) bool {
	if item.Kind == model.AssetKindText {
		return true
	}
	return mountViewModeTextExts[model.NormalizeExt(item.Ext)]
}

// isTextualMountEntry 判断条目是否属于文本/代码/Markdown（小型规则库递归监听的判定口径）。
func isTextualMountEntry(item model.AssetItem) bool {
	if item.Kind == model.AssetKindText || item.Kind == model.AssetKindCode {
		return true
	}
	return mountViewModeTextExts[model.NormalizeExt(item.Ext)]
}

// InferMountViewMode 按挂载下的真实内容推断目录视图模式，返回 "docs" 或 "gallery"：
// 有活跃条目时，文本/Markdown 占比 ≥ 50% 出 docs 列表，否则出 gallery 画廊；
// 尚无条目时按挂载模板回退：文档/日记模板出 docs，其余出 gallery。
func InferMountViewMode(m model.Mount, items []model.AssetItem) string {
	total, textCount := 0, 0
	for _, item := range items {
		if item.MountUID != m.UID {
			continue
		}
		total++
		if isTextViewModeItem(item) {
			textCount++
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

// SmallTextMountMaxItems 是「小型文本目录」的条目数上限（超过后不再按需开启递归监听）。
const SmallTextMountMaxItems = 200

// IsSmallTextMount 判断挂载是否值得按需开启 mygo.WatchFiles 递归监听：
// 在线、非系统隐藏、活跃条目数在 1~200 之间，且文本/代码/Markdown 占比 ≥ 60%。
func IsSmallTextMount(m model.Mount, items []model.AssetItem) bool {
	if m.State != model.MountStateOnline || m.IsSystemHidden() {
		return false
	}
	total, textCount := 0, 0
	for _, item := range items {
		if item.MountUID != m.UID {
			continue
		}
		total++
		if isTextualMountEntry(item) {
			textCount++
		}
	}
	if total == 0 || total > SmallTextMountMaxItems {
		return false
	}
	return textCount*100 >= total*60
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
		ext := model.NormalizeExt(item.Ext)
		if ext == "" {
			continue
		}
		counts[ext]++
	}
	out := make([]ExtCount, 0, len(counts))
	for ext, cnt := range counts {
		out = append(out, ExtCount{
			Ext:   ext,
			Label: strings.ToUpper(strings.TrimPrefix(ext, ".")),
			Count: cnt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Ext < out[j].Ext
	})
	return out
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asInt64(v any) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return 0
}
