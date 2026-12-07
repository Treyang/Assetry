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
	s.maintainOnWritableOpen()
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

// reloadItemsFromDB 重载全部活跃条目并刷新搜索缓存与媒体快照。
func (s *LibraryStore) reloadItemsFromDB() error {
	items, err := s.loadItems()
	if err != nil {
		return err
	}
	s.baseItems = items
	s.invalidateSearchCache()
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

// hubDataDirEntryNames 是迁移数据目录时必须完整复制的内部结构（用户文件不搬移、不删除）。
var hubDataDirEntryNames = []string{libfs.MetaDirName, libfs.InboxDirName, libfs.CollectionsDirName}

// MigrateHubDataDir 把统一可见数据目录迁移到用户指定的新位置：
//  1. 先只读校验目标（拒绝 iCloud、系统目录、与当前数据目录或已有挂载重叠/嵌套，已存在时必须为空目录）；
//  2. 取消在途收容并关闭当前数据库（含 WAL checkpoint）；
//  3. 完整复制 .assetry/、收件箱/、收藏夹/ 到新目录，逐文件校验复制结果；
//  4. 校验通过后写入 hub-dir.json 指针并 OpenHub 新目录试打开；任一步失败自动回滚重新打开旧目录，
//     旧数据目录原样保留（不删除、不覆盖），绝不丢用户数据。
func (s *LibraryStore) MigrateHubDataDir(newRawDir string) error {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return fmt.Errorf("仅在统一数据目录模式（Hub）下支持迁移数据目录")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前处于只读保护模式，无法迁移数据目录")
	}
	if s.IsLibraryDisconnected {
		return fmt.Errorf("当前数据目录已失联，请先恢复可用状态再迁移")
	}
	target, err := s.validateHubDataDirTarget(newRawDir)
	if err != nil {
		return err
	}
	oldRoot := s.CurrentLocation.RootPath
	if oldRoot == target {
		return fmt.Errorf("新数据目录与当前数据目录相同，无需迁移")
	}

	// 迁移前必须确保全部在途与清理中的写盘收容已彻底清零（防止慢盘或卡死清理中的协程继续向旧目录落位）：
	// 无论 InFlightIngestCount 是否归零，每次迁移都必须经过 WaitIngestCleanup 门禁覆盖 cleaning 计数；
	// 仍有未结束任务则立即拒绝迁移并保持原目录完好可用。
	if s.InFlightIngestCount() > 0 {
		s.CancelAllIngest()
	}
	if rem := s.WaitIngestCleanup(2 * time.Second); rem > 0 || s.InFlightIngestCount() > 0 {
		return fmt.Errorf("当前仍有 %d 项后台文件写入或清理尚未结束，请等待完成后再移动数据目录", max(rem, s.InFlightIngestCount()))
	}
	// 轮换收容运行时并关闭当前数据库（含 WAL checkpoint），保证复制到的是单文件干净索引。
	s.rotateIngestRuntime()
	s.closeDatabaseQuietly()

	// rollback 在迁移失败时把指针改回旧目录并重新打开旧数据目录；旧目录内容从头到尾原样保留。
	rollback := func(cause error) error {
		var rollbackErrs []error
		if s.hubPointerPath != "" {
			if ptrErr := appconfig.SaveHubPointer(s.hubPointerPath, oldRoot, s.nowFn()); ptrErr != nil {
				rollbackErrs = append(rollbackErrs, fmt.Errorf("回写数据目录指针失败: %w", ptrErr))
			}
		}
		if reopenErr := s.OpenHub(oldRoot); reopenErr != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("重新打开旧数据目录失败: %w", reopenErr))
		}
		if len(rollbackErrs) > 0 {
			return errors.Join(append([]error{cause}, rollbackErrs...)...)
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

// validateHubDataDirTarget 只读校验迁移目标目录，任何一项不通过都不会创建或修改目标目录内容。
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

	currentRoot := ""
	if s.CurrentLocation != nil {
		currentRoot = s.CurrentLocation.RootPath
	}
	if currentRoot != "" {
		overlap, oErr := libfs.PathsOverlapOrNested(realTarget, currentRoot)
		if oErr != nil {
			return "", fmt.Errorf("校验与当前数据目录嵌套关系失败: %w", oErr)
		}
		if overlap {
			return "", fmt.Errorf("新数据目录不能与当前数据目录相同或互为父/子目录: %s", realTarget)
		}
	}
	for _, m := range s.mounts {
		if m.State == model.MountStateRemoved || strings.TrimSpace(m.RootPath) == "" {
			continue
		}
		overlap, oErr := libfs.PathsOverlapOrNested(realTarget, m.RootPath)
		if oErr != nil {
			return "", fmt.Errorf("校验与挂载文件夹「%s」嵌套关系失败: %w", m.DisplayName, oErr)
		}
		if overlap {
			return "", fmt.Errorf("新数据目录不能与已挂载文件夹「%s」相同或互为父/子目录: %s", m.DisplayName, realTarget)
		}
	}

	info, statErr := os.Stat(realTarget)
	switch {
	case statErr == nil:
		if !info.IsDir() {
			return "", fmt.Errorf("目标路径已存在且不是文件夹: %s", realTarget)
		}
		entries, readErr := os.ReadDir(realTarget)
		if readErr != nil {
			return "", fmt.Errorf("读取目标文件夹失败: %w", readErr)
		}
		if len(entries) > 0 {
			return "", fmt.Errorf("目标文件夹「%s」不是空目录，已拒绝迁移（绝不覆盖已有文件）", filepath.Base(realTarget))
		}
	case os.IsNotExist(statErr):
		// 目标尚不存在：允许迁移流程创建
	default:
		return "", fmt.Errorf("检查目标文件夹失败: %w", statErr)
	}
	return realTarget, nil
}

// checkForbiddenHubDataDir 拒绝把数据目录放在系统目录、家目录根或 ~/Library 内。
// 与挂载校验的区别：数据目录必须独占一个可写目录，绝不允许与系统资源目录混用。
func checkForbiddenHubDataDir(realTarget string) error {
	clean := filepath.Clean(realTarget)
	forbiddenExact := []string{string(filepath.Separator)}
	forbiddenTrees := []string{"/System", "/Applications", "/Library", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/dev"}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if realHome, hErr := libfs.EvalRealPath(home); hErr == nil {
			forbiddenExact = append(forbiddenExact, realHome)
			forbiddenTrees = append(forbiddenTrees, filepath.Join(realHome, "Library"))
		}
	}
	for _, exact := range forbiddenExact {
		realExact, err := libfs.EvalRealPath(exact)
		if err != nil {
			realExact = filepath.Clean(exact)
		}
		if clean == realExact {
			return fmt.Errorf("不支持把数据目录放在系统目录或家目录根下: %s", realTarget)
		}
	}
	for _, tree := range forbiddenTrees {
		realTree, err := libfs.EvalRealPath(tree)
		if err != nil {
			realTree = filepath.Clean(tree)
		}
		if pathWithinRoot(realTree, clean) {
			return fmt.Errorf("不支持把数据目录放在系统受保护目录内: %s", realTarget)
		}
	}
	return nil
}

// pathWithinRoot 判断 target 是否等于 root 或位于 root 之内（纯规范路径比较，不做磁盘访问）。
func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// copyHubDataDir 只复制数据目录的内部结构（.assetry / 收件箱 / 收藏夹），不搬移用户挂载目录。
func copyHubDataDir(srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return fmt.Errorf("创建新数据目录失败: %w", err)
	}
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				if name == libfs.MetaDirName {
					return fmt.Errorf("当前数据目录缺少 %s 索引目录，已中止迁移", name)
				}
				continue
			}
			return fmt.Errorf("检查 %s 失败: %w", name, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("数据目录内的 %s 不是普通目录，已中止迁移", name)
		}
		if err := copyDirTree(src, filepath.Join(dstRoot, name)); err != nil {
			return err
		}
	}
	return nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("遍历 %s 失败: %w", path, walkErr)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("计算相对路径失败 (%s): %w", path, err)
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("读取 %s 信息失败: %w", path, err)
		}
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("创建目录 %s 失败: %w", rel, err)
			}
			return nil
		case info.Mode().IsRegular():
			if _, err := libfs.CloneOrCopyFile(path, target); err != nil {
				return fmt.Errorf("复制文件 %s 失败: %w", rel, err)
			}
			if err := os.Chmod(target, info.Mode().Perm()); err != nil {
				return fmt.Errorf("设置文件权限 %s 失败: %w", rel, err)
			}
			if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
				return fmt.Errorf("保留文件修改时间 %s 失败: %w", rel, err)
			}
			return nil
		default:
			return fmt.Errorf("数据目录内出现不支持的条目类型（%s），已中止迁移", rel)
		}
	})
}

// verifyHubDataDirCopy 逐文件核对新目录与旧目录的条目集合、大小与 sha256，确保复制完整。
func verifyHubDataDirCopy(srcRoot, dstRoot string) error {
	for _, name := range hubDataDirEntryNames {
		src := filepath.Join(srcRoot, name)
		if _, err := os.Lstat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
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
			got, ok := dstFiles[rel]
			if !ok {
				return fmt.Errorf("%s 中的 %s 未复制到新数据目录", name, rel)
			}
			if got != want {
				return fmt.Errorf("%s 中的 %s 复制结果不一致（大小或 sha256 不符）", name, rel)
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

// fileFingerprint 是数据目录复制校验用的文件指纹（大小 + sha256）。
type fileFingerprint struct {
	size int64
	sha  string
}

func fingerprintDirTree(root string) (map[string]fileFingerprint, error) {
	out := make(map[string]fileFingerprint)
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("检查目录 %s 失败: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("路径不是目录: %s", root)
	}
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		entryInfo, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if !entryInfo.Mode().IsRegular() {
			return fmt.Errorf("目录 %s 内出现不支持的条目类型: %s", root, rel)
		}
		sha, shaErr := libfs.Sha256File(path)
		if shaErr != nil {
			return fmt.Errorf("计算 %s 的 sha256 失败: %w", rel, shaErr)
		}
		out[rel] = fileFingerprint{size: entryInfo.Size(), sha: sha}
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("遍历目录 %s 失败: %w", root, walkErr)
	}
	return out, nil
}
