package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

func (s *LibraryStore) rememberCurrentLibrary() {
	if s == nil || s.libraryPointerPath == "" || s.CurrentLocation == nil {
		return
	}
	if err := appconfig.SaveLibraryPointer(s.libraryPointerPath, s.CurrentLocation.RootPath, s.nowFn()); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("记录上次资产库失败：%v（下次启动将回到引导窗）", err))
	}
}

// RestoreLastLibrary 在启动时按指针恢复上次资产库，绝不静默建新库。
func (s *LibraryStore) RestoreLastLibrary() LaunchRestoreOutcome {
	if s == nil || s.libraryPointerPath == "" {
		return RestoreNone
	}
	root, ok, err := appconfig.LoadLibraryPointer(s.libraryPointerPath)
	if err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("读取上次资产库记录失败：%v（可重新选择文件夹）", err)
		s.ShowOnboardingWindow = true
		return RestoreNone
	}
	if !ok {
		return RestoreNone
	}
	res := libfs.ValidateDirectory(root)
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		if s.mountLocation(res.Location) {
			return RestoreMounted
		}
		return RestoreFailed
	case libfs.DirectoryMissing:
		s.enterDisconnectedState(res.Location)
		return RestoreOffline
	case libfs.DirectoryEmpty, libfs.DirectoryNonEmptyNonLibrary:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」中未找到 assetry 索引，请重新选择", res.Location.DisplayName())
		s.ShowOnboardingWindow = true
		return RestoreNotLibrary
	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」当前不可读写，请检查权限或重新选择文件夹", res.Location.DisplayName())
	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库路径「%s」已不是文件夹，请重新选择", res.Location.RootPath)
	default:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」无法识别，请重新选择文件夹", res.Location.DisplayName())
	}
	s.ShowOnboardingWindow = true
	return RestoreFailed
}

func (s *LibraryStore) enterDisconnectedState(loc libfs.LibraryLocation) {
	s.clearDeleteUndoState()
	s.closeDatabaseQuietly()
	s.invalidateAISummaryGeneration()
	s.baseItems = nil
	s.invalidateSearchCache()
	s.CorruptState = DatabaseCorruptState{}
	s.IsLibraryReadOnly, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = false, "", 0, ""
	cp := loc
	s.CurrentLocation = &cp
	s.IsLibraryDisconnected, s.DisconnectedPathText, s.ShowOnboardingWindow = true, loc.RootPath, false
}

// SelectDirectory 校验并绑定指定本地文件夹。
func (s *LibraryStore) SelectDirectory(rawPath string, allowNonEmptyDirectly bool) bool {
	res := libfs.ValidateDirectory(rawPath)
	s.OnboardingErrorMessage = ""
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		return s.mountLocation(res.Location)
	case libfs.DirectoryEmpty:
		if err := libfs.PrepareLibraryStructure(res.Location); err != nil {
			s.OnboardingErrorMessage = fmt.Sprintf("创建目录结构失败：%v", err)
			return false
		}
		return s.mountLocation(res.Location)
	case libfs.DirectoryNonEmptyNonLibrary:
		if allowNonEmptyDirectly {
			if err := libfs.PrepareLibraryStructure(res.Location); err != nil {
				s.OnboardingErrorMessage = fmt.Sprintf("初始化库目录失败：%v", err)
				return false
			}
			return s.mountLocation(res.Location)
		}
		s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount = res.Location.RootPath, res.ItemCount
	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("目录「%s」为只读或无写入权限，无法读写 assetry.sqlite，请重新选择或授予可写权限。", filepath.Base(res.RawPath))
	case libfs.DirectoryMissing:
		s.OnboardingErrorMessage = fmt.Sprintf("找不到目录「%s」，请确认硬盘已连接或重新选择文件夹。", res.RawPath)
	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("「%s」是单个文件而不是文件夹，请选择文件夹。", filepath.Base(res.RawPath))
	}
	return false
}

func (s *LibraryStore) mountLocation(loc libfs.LibraryLocation) bool {
	s.clearDeleteUndoState()
	s.IsLibraryDisconnected, s.DisconnectedPathText = false, ""
	s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = "", 0, ""
	s.CorruptState = DatabaseCorruptState{}
	s.closeDatabaseQuietly()

	cp := loc
	s.CurrentLocation, s.IsLibraryReadOnly, s.ShowOnboardingWindow = &cp, false, false

	filtered := append([]libfs.LibraryLocation{loc}, slices.DeleteFunc(slices.Clone(s.RecentLocations), func(e libfs.LibraryLocation) bool {
		return e.RootPath == loc.RootPath
	})...)
	if len(filtered) > 5 {
		filtered = filtered[:5]
	}
	s.RecentLocations = filtered

	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库内条目失败：%v", err))
	} else {
		s.baseItems = items
		s.maintainOnWritableOpen()
	}
	s.rememberCurrentLibrary()
	s.notifyMain(model.NoticeInfoIfEmpty, fmt.Sprintf("已挂载资产库：%s", loc.DisplayName()))
	if s.db != nil && len(s.baseItems) > 0 {
		_, _ = s.Reconcile()
	}
	return true
}

func (s *LibraryStore) openDatabase() error {
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		return err
	}
	dbPath := loc.DatabasePath()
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
		return fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}
	closeErr := func(e error) error { db.Close(); s.db = nil; return e }
	s.db = db

	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			return closeErr(schema.NewCorruptError(msg))
		}
		if _, _, err := libfs.BackupDatabaseOnOpen(loc, s.nowFn()); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", err))
		} else if err := libfs.PruneBackups(loc); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", err))
		}
	}
	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		return closeErr(err)
	}
	if err := schema.MigrateDatabase(ctx, db, s.prepareMigrateOptions(loc)); err != nil {
		return closeErr(err)
	}
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)
	if err := libfs.CleanTmpDir(loc); err != nil {
		return closeErr(err)
	}
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	_, _ = s.RepairMissingThumbs() // 019：幽灵 ready（旧库导入未搬 thumbs 文件）自愈回退 pending
	if err := s.ResetInterruptedAISummary(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", err))
	}
	return nil
}

func (s *LibraryStore) prepareMigrateOptions(loc libfs.LibraryLocation) schema.MigrateOptions {
	if _, err := os.Stat(loc.LibraryIDPath()); err == nil {
		return schema.MigrateOptions{}
	}
	return schema.MigrateOptions{LibraryUID: identity.NewULID(s.nowFn())}
}

func (s *LibraryStore) reconcileLibraryUIDOnOpen(ctx context.Context, db *sqlite.DB, loc libfs.LibraryLocation, readOnly bool) {
	metaUID, err := schema.ReadLibraryUID(ctx, db)
	if err != nil {
		s.libraryUID = ""
		s.notifyMain(model.NoticeError, err.Error())
		return
	}
	s.libraryUID = metaUID
	if metaUID == "" {
		return
	}
	data, readErr := os.ReadFile(loc.LibraryIDPath())
	if readErr == nil {
		if fileUID, ok := identity.ParseULID(strings.TrimSpace(string(data))); !ok || fileUID != metaUID {
			s.notifyMain(model.NoticeError, fmt.Sprintf("检测到库身份标识副本与数据库不一致（以数据库 %s 为准，%s 未覆写）", metaUID, libfs.LibraryIDFileName))
		}
		return
	}
	if !os.IsNotExist(readErr) {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库身份标识副本失败（以数据库为准）：%v", readErr))
		return
	}
	if !readOnly {
		if err := writeLibraryIDAtomically(loc, metaUID); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("写入库身份标识副本失败：%v", err))
		}
	}
}

func writeLibraryIDAtomically(loc libfs.LibraryLocation, libraryUID string) error {
	metaDir := loc.MetaDirPath()
	tmpFile, err := os.CreateTemp(metaDir, "library-id-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, cleanup := tmpFile.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.WriteString(libraryUID + "\n"); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, loc.LibraryIDPath()); err != nil {
		return err
	}
	cleanup = false
	libfs.SyncDirBestEffort(metaDir)
	return nil
}

func (s *LibraryStore) handleDatabaseOpenFailure(loc libfs.LibraryLocation, err error) {
	s.CorruptState = DatabaseCorruptState{
		IsActive: true, ErrorText: err.Error(), LatestBackupPath: libfs.LatestBackup(loc),
	}
	s.baseItems = nil
	s.resetEmbeddingState()
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeClear, "")
	s.ShowOnboardingWindow = true
}

// RestoreFromLatestBackup 从最近备份恢复主库，随后重新挂载校验。
func (s *LibraryStore) RestoreFromLatestBackup() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	dbPath := loc.DatabasePath()
	if s.hubMode {
		dbPath = loc.HubDatabasePath()
	}
	s.closeDatabaseQuietly()
	if err := libfs.RestoreDatabaseFileFromBackup(loc, dbPath, s.nowFn(), schema.VerifyAndCheckpointStagedDB); err != nil {
		s.CorruptState.ErrorText = fmt.Sprintf("从备份恢复失败：%v", err)
		return false
	}
	s.CorruptState = DatabaseCorruptState{}
	s.invalidateSearchCache()
	if s.hubMode {
		return s.reopenHubAfterRecovery(loc)
	}
	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("恢复后读取条目失败：%v", err))
	} else {
		s.baseItems = items
		s.maintainOnWritableOpen()
	}
	s.ShowOnboardingWindow = false
	s.rememberCurrentLibrary()
	s.notifyMain(model.NoticeInfo, "已从最近每日备份恢复资产库")
	return true
}

func (s *LibraryStore) reopenHubAfterRecovery(loc libfs.LibraryLocation) bool {
	s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = false, false, ""
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	fail := func(err error) bool { s.handleDatabaseOpenFailure(loc, err); return false }
	if err := s.openHubDatabase(loc); err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.ensureSystemMounts(ctx, loc); err != nil {
		return fail(err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		return fail(err)
	}
	s.RefreshMountOnlineStates()
	if err := s.reloadItemsFromDB(); err != nil {
		return fail(fmt.Errorf("恢复后读取条目失败：%w", err))
	}
	s.maintainOnWritableOpen()
	s.ShowOnboardingWindow = false
	s.notifyMain(model.NoticeInfo, "已从最近每日备份恢复数据目录索引")
	return true
}

// OpenInReadOnlyProtection 以只读保护模式尽力打开损坏库。
func (s *LibraryStore) OpenInReadOnlyProtection() bool {
	if s.CurrentLocation == nil {
		return false
	}
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	s.invalidateSearchCache()
	s.invalidateAISummaryGeneration()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dbPath := loc.DatabasePath()
	if s.hubMode {
		dbPath = loc.HubDatabasePath()
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second})
	if err == nil {
		if ok, chkMsg := schema.QuickCheck(ctx, db); ok {
			s.db, s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = db, true, false, ""
			s.CorruptState = DatabaseCorruptState{}
			s.reconcileLibraryUIDOnOpen(ctx, db, loc, true)
			if s.hubMode {
				if mErr := s.reloadMountsFromDB(ctx); mErr != nil {
					s.baseItems, s.mounts, s.mountsByID, s.mountsByUID, s.ShowOnboardingWindow = nil, nil, nil, nil, false
					s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取挂载列表失败：%v", mErr))
					return true
				}
				s.RefreshMountOnlineStates()
			}
			items, lErr := s.loadItems()
			s.ShowOnboardingWindow = false
			if !s.hubMode {
				s.rememberCurrentLibrary()
			}
			if lErr != nil {
				s.baseItems = nil
				s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取条目失败：%v", lErr))
				return true
			}
			s.baseItems = items
			s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据只可查看，全部写入暂被拦截")
			return true
		} else {
			s.CorruptState.ErrorText = fmt.Sprintf("只读校验仍未通过：%s", chkMsg)
			db.Close()
		}
	} else {
		s.CorruptState.ErrorText = fmt.Sprintf("只读打开失败：%v", err)
	}
	s.db, s.libraryUID, s.IsLibraryReadOnly, s.CorruptState.IsActive, s.ShowOnboardingWindow = nil, "", true, false, false
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据库暂不可读，仅可查看空列表")
	return true
}

func (s *LibraryStore) Close() {
	s.clearDeleteUndoState()
	s.invalidateAISummaryGeneration()
	s.closeDatabaseQuietly()
}

func (s *LibraryStore) closeDatabaseQuietly() {
	s.rotateIngestRuntime()
	s.invalidateAISummaryGeneration()
	s.resetEmbeddingState()
	if s.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.IsLibraryReadOnly {
		if _, err := s.db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("关闭前 WAL checkpoint 未完成：%v", err))
		}
	}
	if err := s.db.Close(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("关闭数据库连接失败：%v", err))
	}
	s.db, s.libraryUID, s.IsLibraryReadOnly = nil, "", false
	clear(s.itemRevisions)
	clear(s.thumbInflight)
	clear(s.visualInflight)
	s.invalidateSearchCache()
}

func (s *LibraryStore) CancelPendingNonEmptyConfirmation() {
	s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount = "", 0
}

func (s *LibraryStore) CreateRecommendedSubfolderAndBind(parentPath string) bool {
	sub := libfs.RecommendedSubfolderPath(parentPath)
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(sub)); err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("无法在「%s」下创建 %s：%v", filepath.Base(parentPath), libfs.RecommendedSubfolderName, err)
		return false
	}
	return s.SelectDirectory(sub, true)
}

func (s *LibraryStore) ResetToOnboarding() {
	s.OnboardingErrorMessage, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.ShowOnboardingWindow = "", "", 0, true
}

func (s *LibraryStore) loadItems() ([]model.AssetItem, error) {
	if s.db == nil {
		return nil, fmt.Errorf("数据库连接未建立")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	items, err := ds.loadAllItems(ctx, *s.CurrentLocation)
	if err != nil {
		return nil, err
	}
	if err := ds.attachExternalFacts(ctx, items); err != nil {
		return nil, err
	}
	s.invalidateSearchCache()
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	// 018 M5：开库载入向量行表并发布只读快照（无表安全跳过）。
	s.loadEmbeddingRows()
	return items, nil
}
