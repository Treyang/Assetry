package libfs

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const BackupKeepCount = 7

func BackupDatabaseOnOpen(loc LibraryLocation, now time.Time) (bool, string, error) {
	return BackupDatabaseFileOnOpen(loc, loc.DatabasePath(), now)
}

func BackupDatabaseFileOnOpen(loc LibraryLocation, dbPath string, now time.Time) (bool, string, error) {
	date, backupDir := now.Format("20060102"), loc.BackupsDirPath()
	backupPath := filepath.Join(backupDir, date+".db")
	if info, err := os.Lstat(backupPath); err == nil {
		if info.IsDir() {
			return false, backupPath, fmt.Errorf("当日备份路径异常为目录: %s", backupPath)
		}
		return false, backupPath, nil
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查当日备份失败: %w", err)
	}
	if info, err := os.Stat(dbPath); err != nil {
		return false, backupPath, fmt.Errorf("主库文件不可读: %w", err)
	} else if info.IsDir() {
		return false, backupPath, fmt.Errorf("主库路径异常为目录: %s", dbPath)
	}
	hasWAL, err := hasNonEmptyFile(dbPath+"-wal", "主库 WAL")
	if err != nil {
		return false, backupPath, err
	}
	tmpDir := loc.TmpDirPath()
	for _, d := range []string{backupDir, tmpDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return false, backupPath, fmt.Errorf("创建备份目录失败: %w", err)
		}
	}
	nonce := time.Now().UnixNano()
	tmpBackup, tmpWal := filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp", date, nonce)), filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp-wal", date, nonce))
	defer func() { _ = os.Remove(tmpBackup); _ = os.Remove(tmpWal) }()
	if err := StageFileToTemp(dbPath, tmpBackup); err != nil {
		return false, backupPath, fmt.Errorf("准备主库备份临时文件失败: %w", err)
	}
	if hasWAL {
		if err := StageFileToTemp(dbPath+"-wal", tmpWal); err != nil {
			return false, backupPath, fmt.Errorf("准备主库 WAL 备份临时文件失败: %w", err)
		}
	}
	backupWal := backupPath + "-wal"
	if _, err := os.Lstat(backupWal); err == nil {
		if err := os.Remove(backupWal); err != nil {
			return false, backupPath, fmt.Errorf("清理残留备份 WAL 失败: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查备份 WAL 目标路径失败: %w", err)
	}
	if hasWAL {
		if err := os.Rename(tmpWal, backupWal); err != nil {
			return false, backupPath, fmt.Errorf("提交主库 WAL 备份失败: %w", err)
		}
	}
	if err := os.Rename(tmpBackup, backupPath); err != nil {
		if hasWAL {
			_ = os.Remove(backupWal)
		}
		return false, backupPath, fmt.Errorf("提交主库备份失败: %w", err)
	}
	SyncDirBestEffort(backupDir)
	return true, backupPath, nil
}

func hasNonEmptyFile(path, label string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查%s失败: %w", label, err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("%s路径异常为目录: %s", label, path)
	}
	return info.Size() > 0, nil
}

func PruneBackups(loc LibraryLocation) error {
	names, err := ListBackupNames(loc)
	if err != nil {
		return fmt.Errorf("列出备份失败: %w", err)
	}
	if len(names) <= BackupKeepCount {
		return nil
	}
	for _, name := range names[:len(names)-BackupKeepCount] {
		for _, sfx := range []string{"", "-wal"} {
			if err := os.Remove(filepath.Join(loc.BackupsDirPath(), name) + sfx); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("清理旧备份 %s%s 失败: %w", name, sfx, err)
			}
		}
	}
	return nil
}

func RestoreFromBackup(loc LibraryLocation, ts time.Time, verifyDB func(stagedDB string) error) error {
	return RestoreDatabaseFileFromBackup(loc, loc.DatabasePath(), ts, verifyDB)
}

func RestoreDatabaseFileFromBackup(loc LibraryLocation, dbPath string, ts time.Time, verifyDB func(stagedDB string) error) error {
	if strings.TrimSpace(dbPath) == "" {
		return fmt.Errorf("待恢复的数据库文件路径为空")
	}
	backup := LatestBackup(loc)
	if backup == "" {
		return fmt.Errorf("没有可用的每日备份")
	}
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建恢复临时目录失败: %w", err)
	}
	stageDir, err := os.MkdirTemp(loc.TmpDirPath(), "restore-stage-*")
	if err != nil {
		return fmt.Errorf("创建恢复隔离目录失败: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stagedDB := filepath.Join(stageDir, filepath.Base(dbPath))
	if err := StageFileToTemp(backup, stagedDB); err != nil {
		return fmt.Errorf("读取最近备份失败（%s）: %w", backup, err)
	}
	if hasWAL, err := hasNonEmptyFile(backup+"-wal", "备份 WAL"); err != nil {
		return err
	} else if hasWAL {
		if err := StageFileToTemp(backup+"-wal", stagedDB+"-wal"); err != nil {
			return fmt.Errorf("读取最近备份 WAL 失败: %w", err)
		}
	}
	if verifyDB != nil {
		if err := verifyDB(stagedDB); err != nil {
			return fmt.Errorf("最近备份校验未通过（%s）: %w", backup, err)
		}
	}
	corruptBase := uniqueCorruptKeepBase(dbPath, ts)
	var moved [][2]string
	rollback := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.Rename(moved[i][1], moved[i][0])
		}
	}
	for _, sfx := range []string{"", "-wal", "-shm"} {
		orig, keep := dbPath+sfx, corruptBase+sfx
		info, err := os.Lstat(orig)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			rollback()
			return fmt.Errorf("检查主库文件 %s 失败: %w", filepath.Base(orig), err)
		}
		if info.IsDir() {
			rollback()
			return fmt.Errorf("主库路径 %s 异常为目录，已中止恢复以防误伤", filepath.Base(orig))
		}
		if err := os.Rename(orig, keep); err != nil {
			rollback()
			return fmt.Errorf("移走旧文件 %s 失败: %w", filepath.Base(orig), err)
		}
		moved = append(moved, [2]string{orig, keep})
	}
	if err := os.Rename(stagedDB, dbPath); err != nil {
		rollback()
		return fmt.Errorf("切换恢复后的主库失败: %w", err)
	}
	_ = os.Remove(corruptBase + "-shm")
	SyncDirBestEffort(filepath.Dir(dbPath))
	return nil
}

func uniqueCorruptKeepBase(dbPath string, ts time.Time) string {
	base := dbPath + ".corrupt-" + ts.Format("20060102-150405")
	for i := 1; ; i++ {
		cand := base
		if i > 1 {
			cand = fmt.Sprintf("%s-%d", base, i)
		}
		busy := false
		for _, sfx := range []string{"", "-wal", "-shm"} {
			if _, err := os.Lstat(cand + sfx); err == nil {
				busy = true
				break
			}
		}
		if !busy {
			return cand
		}
	}
}

func StageFileToTemp(src, tmpPath string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return stageReaderToTemp(in, tmpPath)
}

func copyIntoStagedFile(in io.Reader, out *os.File, tmpPath string) error {
	if _, err := out.ReadFrom(in); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return RemoveResidual(tmpPath, err)
	}
	return nil
}

func CopyFileAtomic(src, tmpPath, dst string) error {
	if err := StageFileToTemp(src, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return RemoveResidual(tmpPath, err)
	}
	return nil
}

func SyncDirBestEffort(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func ListBackupDatesSortedDesc(loc LibraryLocation) ([]string, error) {
	names, err := ListBackupNames(loc)
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, nil
}
