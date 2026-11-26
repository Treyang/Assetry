package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// BackupKeepCount 每日首开备份保留份数。
const BackupKeepCount = 7

// BackupDatabaseOnOpen 在当天尚无备份时通过 tmp 目录原子复制生成当日备份；同一天绝不覆盖已有备份。
// 前置条件：主库刚通过 quick_check 校验。返回 (是否新建了备份, 备份路径, 错误)。
func BackupDatabaseOnOpen(loc LibraryLocation, now time.Time) (bool, string, error) {
	date := now.Format("20060102")
	backupPath := filepath.Join(loc.BackupsDirPath(), date+".db")
	if _, err := os.Stat(backupPath); err == nil {
		return false, backupPath, nil // 当天已有备份，绝不覆盖
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查当日备份失败: %w", err)
	}

	dbPath := loc.DatabasePath()
	if _, err := os.Stat(dbPath); err != nil {
		return false, backupPath, fmt.Errorf("主库文件不可读: %w", err)
	}

	tmpDir := loc.TmpDirPath()
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return false, backupPath, fmt.Errorf("创建备份临时目录失败: %w", err)
	}
	tmpBackup := filepath.Join(tmpDir, fmt.Sprintf("backup-%s.tmp", date))
	if err := copyFileAtomic(dbPath, tmpBackup, backupPath); err != nil {
		return false, backupPath, fmt.Errorf("复制主库到备份失败: %w", err)
	}
	// WAL 若存在且非空则一并复制为 <YYYYMMDD>.db-wal
	if wal, err := os.Stat(dbPath + "-wal"); err == nil && wal.Size() > 0 {
		tmpWal := filepath.Join(tmpDir, fmt.Sprintf("backup-%s.tmp-wal", date))
		if err := copyFileAtomic(dbPath+"-wal", tmpWal, backupPath+"-wal"); err != nil {
			return false, backupPath, fmt.Errorf("复制主库 WAL 到备份失败: %w", err)
		}
	}
	return true, backupPath, nil
}

// PruneBackups 按文件名日期保留最近 BackupKeepCount 份备份（连同对应 -wal 清理超出份数的旧备份）。
func PruneBackups(loc LibraryLocation) error {
	names, err := listBackupNames(loc)
	if err != nil {
		return fmt.Errorf("列出备份失败: %w", err)
	}
	if len(names) <= BackupKeepCount {
		return nil
	}
	stale := names[:len(names)-BackupKeepCount]
	for _, name := range stale {
		full := filepath.Join(loc.BackupsDirPath(), name)
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理旧备份 %s 失败: %w", name, err)
		}
		if err := os.Remove(full + "-wal"); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理旧备份 WAL %s 失败: %w", name, err)
		}
	}
	return nil
}

// RestoreFromBackup 把最近一份备份原子复制回主库位置；坏库先改名留存备查。
func RestoreFromBackup(loc LibraryLocation, corruptKeepTimestamp time.Time) error {
	backup := LatestBackup(loc)
	if backup == "" {
		return fmt.Errorf("没有可用的每日备份")
	}

	// 先验证备份自身完好，绝不把坏备份盖到主库
	if err := CheckDatabaseFile(backup); err != nil {
		return fmt.Errorf("最近备份不可用（%s）: %w", backup, err)
	}

	dbPath := loc.DatabasePath()
	if _, err := os.Stat(dbPath); err == nil {
		corruptKeep := dbPath + ".corrupt-" + corruptKeepTimestamp.Format("20060102-150405")
		if err := os.Rename(dbPath, corruptKeep); err != nil {
			return fmt.Errorf("保留损坏主库副本失败: %w", err)
		}
	}
	// 清理主库残留的 -wal / -shm（否则旧 WAL 会污染恢复后的库）
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	tmpDir := loc.TmpDirPath()
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return fmt.Errorf("创建恢复临时目录失败: %w", err)
	}
	tmpRestore := filepath.Join(tmpDir, "restore-main.tmp")
	if err := copyFileAtomic(backup, tmpRestore, dbPath); err != nil {
		return fmt.Errorf("从备份恢复主库失败: %w", err)
	}
	if _, err := os.Stat(backup + "-wal"); err == nil {
		if err := copyFileAtomic(backup+"-wal", filepath.Join(tmpDir, "restore-main.tmp-wal"), dbPath+"-wal"); err != nil {
			return fmt.Errorf("从备份恢复主库 WAL 失败: %w", err)
		}
	}
	return nil
}

// copyFileAtomic 通过 src -> tmp -> rename(dst) 实现原子文件复制（含 fsync）。
func copyFileAtomic(src, tmpPath, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("fsync 备份临时文件失败: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// listBackupDatesSortedDesc 供测试与展示使用：列出备份日期（降序）。
func listBackupDatesSortedDesc(loc LibraryLocation) ([]string, error) {
	names, err := listBackupNames(loc)
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, nil
}
