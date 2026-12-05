package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// SetHubPointerPath 注入自定义数据目录指针文件路径（hub-dir.json）；单测默认留空避免污染用户 HOME。
func (s *LibraryStore) SetHubPointerPath(path string) {
	s.hubPointerPath = strings.TrimSpace(path)
}

// IsHubMode 返回当前 store 是否运行在 014 多文件夹挂载 Hub 模式下。
func (s *LibraryStore) IsHubMode() bool {
	return s.hubMode
}

// HubDataDir 返回当前数据目录根路径（未打开时返回空串）。
func (s *LibraryStore) HubDataDir() string {
	if s.CurrentLocation == nil {
		return ""
	}
	return s.CurrentLocation.RootPath
}

// OpenHub 初始化并打开统一可见数据目录（默认 ~/assetry 或 hub-dir.json 指定的迁移路径）：
// 静默建目录、校验/备份/迁移 hub.sqlite 到 V4、确保内置「收件箱」与「收藏夹」挂载就位，
// 加载全部挂载点与活跃条目。绝不向任何用户文件夹写入 .assetry。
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
		defDir, err := libfs.DefaultHubDataDir()
		if err != nil {
			return err
		}
		targetDir = defDir
	}

	loc := libfs.NewLibraryLocation(targetDir)
	if err := libfs.PrepareHubStructure(loc); err != nil {
		return err
	}

	// 关闭旧连接并作废旧库在途收容
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()

	s.CurrentLocation = &loc
	s.hubMode = true
	s.IsLibraryReadOnly = false
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""
	s.CorruptState = DatabaseCorruptState{}
	s.PendingInPlaceDelete = nil
	s.deleteUndoStack = nil
	s.baseItems = nil
	s.mounts = nil
	s.mountsByID = nil
	s.mountsByUID = nil

	if err := s.openHubDatabase(loc); err != nil {
		var corruptErr *schema.CorruptError
		if errors.As(err, &corruptErr) {
			s.CorruptState = DatabaseCorruptState{
				IsActive:         true,
				ErrorText:        corruptErr.Error(),
				LatestBackupPath: libfs.LatestBackup(loc),
			}
		}
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	s.ShowOnboardingWindow = false
	return nil
}

// openHubDatabase 打开或创建 <数据目录>/.assetry/hub.sqlite，完成预检、每日备份、V1→V4 迁移与队列恢复。
func (s *LibraryStore) openHubDatabase(loc libfs.LibraryLocation) error {
	dbPath := loc.HubDatabasePath()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, statErr := os.Stat(dbPath)
	isNew := statErr != nil && os.IsNotExist(statErr)
	if !isNew {
		if err := schema.PreflightExistingSQLiteHeader(dbPath); err != nil {
			s.db = nil
			return err
		}
	}

	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		s.db = nil
		return fmt.Errorf("打开全局索引数据库失败: %w", err)
	}
	s.db = db

	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			db.Close()
			s.db = nil
			return schema.NewCorruptError(msg)
		}
		if _, _, err := libfs.BackupDatabaseFileOnOpen(loc, dbPath, s.nowFn()); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", err))
		} else if err := libfs.PruneBackups(loc); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", err))
		}
	}

	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	if err := schema.MigrateDatabase(ctx, db, s.prepareMigrateOptions(loc)); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)

	if err := libfs.CleanTmpDir(loc); err != nil {
		db.Close()
		s.db = nil
		return err
	}

	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	if err := s.ResetInterruptedAISummary(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", err))
	}
	return nil
}

// ensureSystemMounts 确保数据目录内置的「收件箱」与「收藏夹媒体」两个系统挂载已登记在 mounts 表中。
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
	now := s.nowFn()
	nowMs := now.UnixMilli()

	specs := []struct {
		kind        model.MountKind
		displayName string
		defaultTier model.MountDefaultTier
		rootPath    string
		sortOrder   int
	}{
		{model.MountKindSystemInbox, libfs.InboxDirName, model.MountDefaultTierSource, inboxReal, -20},
		{model.MountKindSystemCollections, libfs.CollectionsDirName, model.MountDefaultTierSource, collReal, -10},
	}

	for _, sp := range specs {
		rows, qErr := s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = ? AND state != 'removed' LIMIT 1`, string(sp.kind))
		if qErr != nil {
			return fmt.Errorf("查询内置挂载 %s 失败: %w", sp.kind, qErr)
		}
		dev, inode, _ := libfs.StatDirIdentity(sp.rootPath)
		if len(rows.Values) > 0 {
			id, _ := rows.Values[0][0].(int64)
			oldPath, _ := rows.Values[0][1].(string)
			if oldPath != sp.rootPath {
				if _, uErr := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
					sp.rootPath, dev, inode, nowMs, id); uErr != nil {
					return fmt.Errorf("更新内置挂载路径失败: %w", uErr)
				}
			}
			continue
		}
		uid := identity.NewULID(now)
		if _, iErr := s.db.Execute(ctx, `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
			uid, string(sp.kind), string(sp.defaultTier), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite),
			sp.displayName, sp.rootPath, dev, inode, sp.sortOrder, nowMs, nowMs); iErr != nil {
			return fmt.Errorf("初始化内置挂载 %s 失败: %w", sp.displayName, iErr)
		}
	}
	return nil
}

// MountForItem 返回条目归属的挂载点（若存在）。
func (s *LibraryStore) MountForItem(item model.AssetItem) (model.Mount, bool) {
	if item.MountID > 0 && s.mountsByID != nil {
		if m, ok := s.mountsByID[item.MountID]; ok && m != nil {
			return *m, true
		}
	}
	if item.MountUID != "" && s.mountsByUID != nil {
		if m, ok := s.mountsByUID[item.MountUID]; ok && m != nil {
			return *m, true
		}
	}
	return model.Mount{}, false
}

// MountRootForItem 返回条目所在文件夹根目录：
//   - Hub 模式下失败关闭：必须命中未移除的有效挂载，绝不回退到 Hub 根（防止孤儿/陈旧条目误删 Hub 内文件）；
//   - 历史单库模式下优先命中挂载，无挂载时回退至 CurrentLocation.RootPath。
func (s *LibraryStore) MountRootForItem(item model.AssetItem) (string, bool) {
	if m, ok := s.MountForItem(item); ok && m.State != model.MountStateRemoved && m.RootPath != "" {
		return m.RootPath, true
	}
	if s.hubMode {
		return "", false
	}
	if s.CurrentLocation != nil && s.CurrentLocation.RootPath != "" {
		return s.CurrentLocation.RootPath, true
	}
	return "", false
}

// isItemMountOffline 判断条目所属挂载是否处于离线、已移除或在 Hub 模式下缺失有效归属。
func (s *LibraryStore) isItemMountOffline(item model.AssetItem) bool {
	if m, ok := s.MountForItem(item); ok {
		return m.State != model.MountStateOnline
	}
	if s.hubMode && (item.MountID > 0 || item.MountUID != "" || item.RelativePath != "") {
		return true
	}
	return false
}

// checkItemDeletable 在删除或撤回刚收容前统一校验条目挂载归属、在线状态与删除权限（Hub 模式失败关闭）。
func (s *LibraryStore) checkItemDeletable(item model.AssetItem) error {
	if m, ok := s.MountForItem(item); ok {
		if m.State != model.MountStateOnline {
			return fmt.Errorf("文件夹「%s」当前离线或已移除，删除操作已拦截", m.DisplayName)
		}
		if !m.Capability.CanTrash() {
			return fmt.Errorf("文件夹「%s」已设为只读保护，删除操作已拦截", m.DisplayName)
		}
		return nil
	}
	if s.hubMode && (item.RelativePath != "" || item.MountID > 0 || item.MountUID != "") {
		return fmt.Errorf("条目缺少有效的归属文件夹，删除操作已拦截")
	}
	return nil
}

// checkItemMetadataWritable 在修改条目元数据（标题/备注/标签/资产阶段）前校验归属挂载在线与可写状态。
func (s *LibraryStore) checkItemMetadataWritable(item model.AssetItem) error {
	if m, ok := s.MountForItem(item); ok {
		if m.State != model.MountStateOnline {
			return fmt.Errorf("文件夹「%s」当前离线或已移除，条目处于只读保留态", m.DisplayName)
		}
		if !m.Capability.CanWrite() {
			return fmt.Errorf("文件夹「%s」已设为只读保护，编辑操作已拦截", m.DisplayName)
		}
		return nil
	}
	if s.hubMode && (item.RelativePath != "" || item.MountID > 0 || item.MountUID != "") {
		return fmt.Errorf("条目缺少有效的归属文件夹，编辑操作已拦截")
	}
	return nil
}

// ItemAbsPath 按条目所属挂载根与 RelativePath 统一解析绝对文件路径；无文件条目或无法解析时返回空串。
func (s *LibraryStore) ItemAbsPath(item model.AssetItem) string {
	if item.RelativePath == "" {
		return ""
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return ""
	}
	return filepath.Join(root, filepath.FromSlash(item.RelativePath))
}

// ItemByURI 解析 assetry://<library_uid>/<uid> 资产 URI 并查找条目；
// 除匹配当前库 library_uid 外，自动兼容已导入旧 V3 库的 mounts.legacy_library_uid 别名。
func (s *LibraryStore) ItemByURI(rawURI string) (model.AssetItem, bool) {
	libUID, itemUID, err := identity.ParseAssetURI(rawURI)
	if err != nil {
		return model.AssetItem{}, false
	}
	matchedLib := s.libraryUID != "" && strings.EqualFold(libUID, s.libraryUID)
	if !matchedLib {
		for _, m := range s.mounts {
			if m.LegacyLibraryUID != "" && strings.EqualFold(libUID, m.LegacyLibraryUID) {
				matchedLib = true
				break
			}
		}
	}
	if !matchedLib {
		return model.AssetItem{}, false
	}
	return s.ItemByUID(itemUID)
}

// InboxMount 返回数据目录内置「收件箱」挂载点。
func (s *LibraryStore) InboxMount() (model.Mount, bool) {
	for _, m := range s.mounts {
		if m.Kind == model.MountKindSystemInbox && m.State != model.MountStateRemoved {
			return m, true
		}
	}
	return model.Mount{}, false
}

// CollectionsMount 返回数据目录内置「收藏夹媒体」挂载点。
func (s *LibraryStore) CollectionsMount() (model.Mount, bool) {
	for _, m := range s.mounts {
		if m.Kind == model.MountKindSystemCollections && m.State != model.MountStateRemoved {
			return m, true
		}
	}
	return model.Mount{}, false
}

// reloadItemsFromDB 重载全部活跃条目并刷新搜索缓存。
func (s *LibraryStore) reloadItemsFromDB() error {
	items, err := s.loadItems()
	if err != nil {
		return err
	}
	s.baseItems = items
	return nil
}

// newDBStore 构造带当前挂载映射的 dbStore，确保加载与搜索结果均能按挂载根解析真实文件路径。
func (s *LibraryStore) newDBStore() *dbStore {
	return &dbStore{
		db:     s.db,
		mounts: s.mountsByIDSnapshot(),
	}
}

func (s *LibraryStore) mountsByIDSnapshot() map[int64]model.Mount {
	if len(s.mountsByID) == 0 {
		return nil
	}
	out := make(map[int64]model.Mount, len(s.mountsByID))
	for id, m := range s.mountsByID {
		if m != nil {
			out[id] = *m
		}
	}
	return out
}
