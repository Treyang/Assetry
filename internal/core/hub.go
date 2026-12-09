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
	failDB := func(cause error) error { db.Close(); s.db = nil; return cause }
	s.db = db
	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			return failDB(schema.NewCorruptError(msg))
		}
		if _, _, err := libfs.BackupDatabaseFileOnOpen(loc, dbPath, s.nowFn()); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", err))
		} else if err := libfs.PruneBackups(loc); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", err))
		}
	}
	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		return failDB(err)
	}
	if err := schema.MigrateDatabase(ctx, db, s.prepareMigrateOptions(loc)); err != nil {
		return failDB(err)
	}
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)
	if err := libfs.CleanTmpDir(loc); err != nil {
		return failDB(err)
	}
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	if err := s.ResetInterruptedAISummary(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", err))
	}
	return nil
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
	specs := []struct {
		kind        model.MountKind
		displayName string
		rootPath    string
		sortOrder   int
	}{
		{model.MountKindSystemInbox, libfs.InboxDirName, inboxReal, -20},
		{model.MountKindSystemCollections, libfs.CollectionsDirName, collReal, -10},
	}
	for _, sp := range specs {
		rows, err := s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = ? AND state != 'removed' LIMIT 1`, string(sp.kind))
		if err != nil {
			return fmt.Errorf("查询内置挂载 %s 失败: %w", sp.kind, err)
		}
		dev, inode, _ := libfs.StatDirIdentity(sp.rootPath)
		if len(rows.Values) > 0 {
			id, _ := rows.Values[0][0].(int64)
			if oldPath, _ := rows.Values[0][1].(string); oldPath != sp.rootPath {
				if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
					sp.rootPath, dev, inode, nowMs, id); err != nil {
					return fmt.Errorf("更新内置挂载路径失败: %w", err)
				}
			}
			continue
		}
		if _, err := s.db.Execute(ctx, `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
			identity.NewULID(now), string(sp.kind), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite),
			sp.displayName, sp.rootPath, dev, inode, sp.sortOrder, nowMs, nowMs); err != nil {
			return fmt.Errorf("初始化内置挂载 %s 失败: %w", sp.displayName, err)
		}
	}
	// 017 M4：内置受管截屏挂载。V4 历史 CHECK 冻结，故 kind 以 "user" 落盘，
	// reloadMountsFromDB 按根路径归一为 MountKindSystemScreenshots（Go 层标识），绝不改表结构。
	// 数据目录迁移后旧行根路径仍指旧目录，须识别同为 Hub 内 screenshots/ 的陈旧行并改指新路径（防重复建行）。
	shotDev, shotInode, _ := libfs.StatDirIdentity(shotsReal)
	shotRows, err := s.db.Query(ctx, `SELECT id, root_path FROM mounts WHERE kind = 'user' AND display_name = '截屏' AND state != 'removed'`)
	if err != nil {
		return fmt.Errorf("查询内置截屏挂载失败: %w", err)
	}
	var shotID int64
	for _, row := range shotRows.Values {
		if len(row) < 2 {
			continue
		}
		candidateID, _ := row[0].(int64)
		candidatePath, _ := row[1].(string)
		if candidatePath == shotsReal {
			shotID = candidateID
			break
		}
		// 陈旧行特征：目录名 screenshots 且其父目录即旧 Hub 数据目录（含 .assetry 元目录）。
		parent := filepath.Dir(candidatePath)
		if filepath.Base(candidatePath) == libfs.ScreenshotsDirName {
			if info, serr := os.Stat(filepath.Join(parent, libfs.MetaDirName)); serr == nil && info.IsDir() {
				if _, uerr := s.db.Execute(ctx, `UPDATE mounts SET root_path = ?, root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
					shotsReal, shotDev, shotInode, nowMs, candidateID); uerr != nil {
					return fmt.Errorf("迁移内置截屏挂载路径失败: %w", uerr)
				}
				shotID = candidateID
				break
			}
		}
	}
	if shotID > 0 {
		if _, err := s.db.Execute(ctx, `UPDATE mounts SET root_dev = ?, root_inode = ?, state = 'online', updated_at = ? WHERE id = ?`,
			shotDev, shotInode, nowMs, shotID); err != nil {
			return fmt.Errorf("更新内置截屏挂载失败: %w", err)
		}
	} else if _, err := s.db.Execute(ctx, `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, state, sort_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
		identity.NewULID(now), string(model.MountKindUser), string(model.MountDefaultTierSource), string(model.MountTemplateGallery), string(model.MountCapabilityReadWrite),
		"截屏", shotsReal, shotDev, shotInode, -30, nowMs, nowMs); err != nil {
		return fmt.Errorf("初始化内置截屏挂载失败: %w", err)
	}
	return nil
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

// ScreenshotsMount 返回内置受管截屏挂载（数据目录下 screenshots/，default_tier=source）。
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

// isScreenshotsMount 判断挂载是否为内置截屏目录（归一 kind 或根路径命中数据目录 screenshots/）。
func (s *LibraryStore) isScreenshotsMount(m model.Mount) bool {
	if m.Kind == model.MountKindSystemScreenshots {
		return true
	}
	if s.CurrentLocation != nil && strings.TrimSpace(m.RootPath) != "" {
		if real, err := libfs.EvalRealPath(s.CurrentLocation.ScreenshotsDirPath()); err == nil && m.RootPath == real {
			return true
		}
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
	return &dbStore{db: s.db, mounts: s.mountsByIDSnapshot()}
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
	if s.CurrentLocation != nil && s.CurrentLocation.RootPath != "" {
		if overlap, err := libfs.PathsOverlapOrNested(realTarget, s.CurrentLocation.RootPath); err != nil {
			return "", fmt.Errorf("校验与当前数据目录嵌套关系失败: %w", err)
		} else if overlap {
			return "", fmt.Errorf("新数据目录不能与当前数据目录相同或互为父/子目录: %s", realTarget)
		}
	}
	for _, m := range s.mounts {
		if m.State == model.MountStateRemoved || strings.TrimSpace(m.RootPath) == "" {
			continue
		}
		if overlap, err := libfs.PathsOverlapOrNested(realTarget, m.RootPath); err != nil {
			return "", fmt.Errorf("校验与挂载文件夹「%s」嵌套关系失败: %w", m.DisplayName, err)
		} else if overlap {
			return "", fmt.Errorf("新数据目录不能与已挂载文件夹「%s」相同或互为父/子目录: %s", m.DisplayName, realTarget)
		}
	}
	info, statErr := os.Stat(realTarget)
	if statErr == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("目标路径已存在且不是文件夹: %s", realTarget)
		}
		if entries, err := os.ReadDir(realTarget); err != nil {
			return "", fmt.Errorf("读取目标文件夹失败: %w", err)
		} else if len(entries) > 0 {
			return "", fmt.Errorf("目标文件夹「%s」不是空目录，已拒绝迁移（绝不覆盖已有文件）", filepath.Base(realTarget))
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
			forbiddenExact = append(forbiddenExact, realHome)
			forbiddenTrees = append(forbiddenTrees, filepath.Join(realHome, "Library"))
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
		if pathWithinRoot(resolve(tree), clean) {
			return fmt.Errorf("不支持把数据目录放在系统受保护目录内: %s", realTarget)
		}
	}
	return nil
}

func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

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
			return os.MkdirAll(target, 0o755)
		case info.Mode().IsRegular():
			if _, err := libfs.CloneOrCopyFile(path, target); err != nil {
				return fmt.Errorf("复制文件 %s 失败: %w", rel, err)
			}
			if err := os.Chmod(target, info.Mode().Perm()); err != nil {
				return fmt.Errorf("设置文件权限 %s 失败: %w", rel, err)
			}
			return os.Chtimes(target, info.ModTime(), info.ModTime())
		default:
			return fmt.Errorf("数据目录内出现不支持的条目类型（%s），已中止迁移", rel)
		}
	})
}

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
			if got, ok := dstFiles[rel]; !ok {
				return fmt.Errorf("%s 中的 %s 未复制到新数据目录", name, rel)
			} else if got != want {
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

type fileFingerprint struct {
	size int64
	sha  string
}

func fingerprintDirTree(root string) (map[string]fileFingerprint, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("检查目录 %s 失败: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("路径不是目录: %s", root)
	}
	out := make(map[string]fileFingerprint)
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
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
		sha, err := libfs.Sha256File(path)
		if err != nil {
			return fmt.Errorf("计算 %s 的 sha256 失败: %w", rel, err)
		}
		out[rel] = fileFingerprint{size: fi.Size(), sha: sha}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("遍历目录 %s 失败: %w", root, err)
	}
	return out, nil
}
