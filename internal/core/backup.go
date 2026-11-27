package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

// BackupKeepCount 每日首开备份保留份数。
const BackupKeepCount = 7

// BackupDatabaseOnOpen 在当天尚无备份时通过 tmp 目录双阶段原子生成当日备份；同一天绝不覆盖已有备份。
// 若存在非空 -wal，先在 tmp 同时准备好主库与 WAL，并先提交 -wal 再提交 .db（提交标记）；
// 任一步失败均回滚清理，绝不留下缺 WAL 的残缺当日备份阻断后续重试。
func BackupDatabaseOnOpen(loc LibraryLocation, now time.Time) (bool, string, error) {
	date := now.Format("20060102")
	backupDir := loc.BackupsDirPath()
	backupPath := filepath.Join(backupDir, date+".db")
	if info, err := os.Lstat(backupPath); err == nil {
		if info.IsDir() {
			return false, backupPath, fmt.Errorf("当日备份路径异常为目录: %s", backupPath)
		}
		return false, backupPath, nil // 当天已有完整备份，绝不覆盖
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查当日备份失败: %w", err)
	}

	dbPath := loc.DatabasePath()
	if info, err := os.Stat(dbPath); err != nil {
		return false, backupPath, fmt.Errorf("主库文件不可读: %w", err)
	} else if info.IsDir() {
		return false, backupPath, fmt.Errorf("主库路径异常为目录: %s", dbPath)
	}

	hasWAL := false
	if walInfo, err := os.Stat(dbPath + "-wal"); err == nil {
		if walInfo.IsDir() {
			return false, backupPath, fmt.Errorf("主库 WAL 路径异常为目录: %s", dbPath+"-wal")
		}
		hasWAL = walInfo.Size() > 0
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查主库 WAL 失败: %w", err)
	}

	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return false, backupPath, fmt.Errorf("创建备份目录失败: %w", err)
	}
	tmpDir := loc.TmpDirPath()
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return false, backupPath, fmt.Errorf("创建备份临时目录失败: %w", err)
	}

	nonce := time.Now().UnixNano()
	tmpBackup := filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp", date, nonce))
	tmpWal := filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp-wal", date, nonce))
	defer func() {
		_ = os.Remove(tmpBackup)
		_ = os.Remove(tmpWal)
	}()

	// 第一阶段：在 tmp 目录完整写入并 fsync 主库（以及存在的非空 WAL）
	if err := stageFileToTemp(dbPath, tmpBackup); err != nil {
		return false, backupPath, fmt.Errorf("准备主库备份临时文件失败: %w", err)
	}
	if hasWAL {
		if err := stageFileToTemp(dbPath+"-wal", tmpWal); err != nil {
			return false, backupPath, fmt.Errorf("准备主库 WAL 备份临时文件失败: %w", err)
		}
	}

	// 若目标不存在 .db 但遗留了孤儿 .db-wal，先清理干净；清理失败则中止，绝不生成残缺备份
	backupWalPath := backupPath + "-wal"
	if _, err := os.Lstat(backupWalPath); err == nil {
		if rmErr := os.Remove(backupWalPath); rmErr != nil {
			return false, backupPath, fmt.Errorf("清理残留备份 WAL 失败: %w", rmErr)
		}
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查备份 WAL 目标路径失败: %w", err)
	}

	// 第二阶段：先原子落位 -wal，再原子落位 .db 作为最终完成标记；若 .db 改名失败则回滚已落位的 -wal
	if hasWAL {
		if err := os.Rename(tmpWal, backupWalPath); err != nil {
			return false, backupPath, fmt.Errorf("提交主库 WAL 备份失败: %w", err)
		}
	}
	if err := os.Rename(tmpBackup, backupPath); err != nil {
		if hasWAL {
			_ = os.Remove(backupWalPath)
		}
		return false, backupPath, fmt.Errorf("提交主库备份失败: %w", err)
	}
	syncDirBestEffort(backupDir)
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

// RestoreFromBackup 先在隔离临时目录完整复制、重放 WAL 并校验备份，通过后再可逆切换主库：
// 1) 备份或临时校验失败时，原主库及 -wal/-shm 完全不碰；
// 2) 切换前将旧主库、旧 -wal、旧 -shm 全部显式移走（任一移走失败立即回滚并报错，绝不忽略旧 WAL 残留污染新库）；
// 3) 若新主库改名落位失败，自动把刚移走的旧主库与附属文件回滚归位。
func RestoreFromBackup(loc LibraryLocation, corruptKeepTimestamp time.Time) error {
	backup := LatestBackup(loc)
	if backup == "" {
		return fmt.Errorf("没有可用的每日备份")
	}

	tmpRoot := loc.TmpDirPath()
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		return fmt.Errorf("创建恢复临时目录失败: %w", err)
	}
	stageDir, err := os.MkdirTemp(tmpRoot, "restore-stage-*")
	if err != nil {
		return fmt.Errorf("创建恢复隔离目录失败: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	stagedDB := filepath.Join(stageDir, "assetry.sqlite")
	if err := stageFileToTemp(backup, stagedDB); err != nil {
		return fmt.Errorf("读取最近备份失败（%s）: %w", backup, err)
	}
	if walInfo, err := os.Stat(backup + "-wal"); err == nil {
		if walInfo.IsDir() {
			return fmt.Errorf("备份 WAL 路径异常为目录: %s", backup+"-wal")
		}
		if walInfo.Size() > 0 {
			if err := stageFileToTemp(backup+"-wal", stagedDB+"-wal"); err != nil {
				return fmt.Errorf("读取最近备份 WAL 失败: %w", err)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查最近备份 WAL 失败: %w", err)
	}

	// 在隔离目录打开备份副本，重放 WAL、执行 quick_check 并 checkpoint 成单文件干净库
	if err := verifyAndCheckpointStagedDB(stagedDB); err != nil {
		return fmt.Errorf("最近备份校验未通过（%s）: %w", backup, err)
	}

	dbPath := loc.DatabasePath()
	corruptBase := uniqueCorruptKeepBase(dbPath, corruptKeepTimestamp)

	type movedEntry struct {
		orig   string
		backup string
	}
	var moved []movedEntry
	rollbackMoved := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.Rename(moved[i].backup, moved[i].orig)
		}
	}

	moveAsideStrict := func(origPath, keepPath string) error {
		info, err := os.Lstat(origPath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("检查主库文件 %s 失败: %w", filepath.Base(origPath), err)
		}
		if info.IsDir() {
			return fmt.Errorf("主库路径 %s 异常为目录，已中止恢复以防误伤", filepath.Base(origPath))
		}
		if err := os.Rename(origPath, keepPath); err != nil {
			return fmt.Errorf("移走旧文件 %s 失败: %w", filepath.Base(origPath), err)
		}
		moved = append(moved, movedEntry{orig: origPath, backup: keepPath})
		return nil
	}

	if err := moveAsideStrict(dbPath, corruptBase); err != nil {
		rollbackMoved()
		return err
	}
	if err := moveAsideStrict(dbPath+"-wal", corruptBase+"-wal"); err != nil {
		rollbackMoved()
		return err
	}
	if err := moveAsideStrict(dbPath+"-shm", corruptBase+"-shm"); err != nil {
		rollbackMoved()
		return err
	}

	if err := os.Rename(stagedDB, dbPath); err != nil {
		rollbackMoved()
		return fmt.Errorf("切换恢复后的主库失败: %w", err)
	}

	// 恢复成功后无需保留旧 -shm 共享内存索引文件，仅保留 .corrupt-* 与其 -wal 供排障
	_ = os.Remove(corruptBase + "-shm")
	syncDirBestEffort(filepath.Dir(dbPath))
	return nil
}

func verifyAndCheckpointStagedDB(stagedDB string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, stagedDB, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("打开备份副本失败: %w", err)
	}
	ok, msg := quickCheck(ctx, db)
	if !ok {
		_ = db.Close()
		return fmt.Errorf("完整性检查未通过: %s", msg)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = db.Close()
		return fmt.Errorf("归并备份 WAL 失败: %w", err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("关闭备份验证连接失败: %w", err)
	}
	_ = os.Remove(stagedDB + "-wal")
	_ = os.Remove(stagedDB + "-shm")

	f, err := os.OpenFile(stagedDB, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开归并后备份文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("fsync 恢复文件失败: %w", err)
	}
	return f.Close()
}

func uniqueCorruptKeepBase(dbPath string, ts time.Time) string {
	base := dbPath + ".corrupt-" + ts.Format("20060102-150405")
	if !corruptKeepExists(base) {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !corruptKeepExists(candidate) {
			return candidate
		}
	}
}

func corruptKeepExists(base string) bool {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Lstat(base + suffix); err == nil {
			return true
		}
	}
	return false
}

// stageFileToTemp 将源文件完整写入临时文件并执行 fsync，不改名到正式位置。
// 暂存文件以 O_EXCL 创建：同名文件已存在时直接失败，绝不截断覆盖已有文件。
func stageFileToTemp(src, tmpPath string) error {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("暂存文件已存在，已拒绝覆盖: %s", tmpPath)
		}
		return err
	}
	return copyIntoStagedFile(in, out, tmpPath)
}

// copyIntoStagedFile 把已打开源文件的内容写入已创建的暂存文件并 fsync，失败时清理残留。
// 调用方保证暂存文件是自己独占创建的（O_EXCL 或 os.CreateTemp），不会覆盖别人的内容。
func copyIntoStagedFile(in io.Reader, out *os.File, tmpPath string) error {
	if _, err := out.ReadFrom(in); err != nil {
		_ = out.Close()
		return removeResidual(tmpPath, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return removeResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return removeResidual(tmpPath, err)
	}
	return nil
}

// copyFileAtomic 通过 src -> tmp -> fsync -> rename(dst) 实现单文件原子复制。
func copyFileAtomic(src, tmpPath, dst string) error {
	if err := stageFileToTemp(src, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return removeResidual(tmpPath, err)
	}
	return nil
}

func syncDirBestEffort(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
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
