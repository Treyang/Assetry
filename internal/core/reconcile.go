package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// errLibraryOffline 标记对账时库根目录不可达（如外接盘拔出）。
var errLibraryOffline = errors.New("库根目录不可达，已进入库离线只读态")

// errReconcileAlreadyIndexed 表示扫描到的新文件其实已由正常收容入库（唯一索引冲突），
// 对账按「已存在」跳过而不中止整轮。
var errReconcileAlreadyIndexed = errors.New("文件已由正常收容入库")

// ReconcileResult 汇总一次对账的变更计数，供 UI 横幅/日志展示。
type ReconcileResult struct {
	Added           int // 新发现的 in_place 文件
	Missing         int // 本次新标记为缺失的条目
	Restored        int // 本次从缺失恢复为存在的条目
	Renamed         int // 识别为改名（同 inode，旧路径消失新路径出现）的条目
	Updated         int // size/mtime 变化需要重排 OCR/缩略图的条目
	SkippedInFlight int // 命中在途落位（或与正常收容撞唯一索引）而跳过的文件
	Purged          int // 本次物理清除的过期普通软删除行（废纸篓已空或超 30 天 note/link，不含外部墓碑）
}

// diskFileStat 是一次对账扫描得到的磁盘文件快照（只含 stat 信息，不含哈希与正文）。
type diskFileStat struct {
	relPath string
	absPath string
	size    int64
	mtime   int64
	inode   uint64
}

// reconcileRow 是对账需要的一条数据库记录快照。
type reconcileRow struct {
	id      int64
	kind    model.AssetKind
	storage string
	relPath string
	name    string
	size    int64
	mtime   int64
	inode   uint64
	missing bool
}

// Reconcile 对库根目录做一次基于 stat 的对账：不算哈希。
// 触发：库打开时后台执行一次 + UI「重新扫描」手动触发。
// 库根不可达时设置 s.IsLibraryDisconnected=true、保留现有记录不清表，并返回 errLibraryOffline；
// 根恢复可达时清除该标志。只在主线程调用（结果写库前的文件系统扫描可在后台 goroutine 做，
// 但落库复用既有 win.Update → 主线程写入模式，禁止跨线程直接改 baseItems）。
func (s *LibraryStore) Reconcile() (ReconcileResult, error) {
	var result ReconcileResult
	if s.hubMode {
		// Hub 模式下严禁把数据目录根当单库全量扫描（会误将其他挂载条目全部标 missing）：
		// 统一改为先刷新各挂载在线态，再对每个在线用户/内置非隐藏挂载执行独立快照对账。
		if s.db == nil {
			return result, fmt.Errorf("数据库连接未建立，无法对账")
		}
		if s.IsLibraryReadOnly {
			return result, fmt.Errorf("当前库处于只读保护模式，对账已跳过")
		}
		s.RefreshMountOnlineStates()
		for _, m := range s.Mounts() {
			if m.IsSystemHidden() || m.State != model.MountStateOnline {
				continue
			}
			sub, err := s.ReconcileMount(m.UID)
			if err != nil {
				return result, err
			}
			result.Added += sub.Added
			result.Missing += sub.Missing
			result.Restored += sub.Restored
			result.Renamed += sub.Renamed
			result.Updated += sub.Updated
			result.SkippedInFlight += sub.SkippedInFlight
			result.Purged += sub.Purged
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if purged, err := s.purgeExpiredSoftDeletes(ctx); err == nil {
			result.Purged += purged
		}
		return result, nil
	}
	if s.CurrentLocation == nil {
		return result, fmt.Errorf("尚未挂载资产库，无法对账")
	}
	loc := *s.CurrentLocation

	// 1. 先确认库根可达：不可达时只读态，绝不标记缺失、不清表、不新建库
	rootInfo, statErr := os.Stat(loc.RootPath)
	if statErr != nil || !rootInfo.IsDir() {
		// 库失联：在途收容已无法落位或提交，推进代号并取消旧库任务
		s.rotateIngestRuntime()
		s.IsLibraryDisconnected = true
		s.DisconnectedPathText = loc.RootPath
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("库目录「%s」不可达，已进入库离线只读态（记录原样保留，不标记缺失）", loc.DisplayName()))
		return ReconcileResult{}, errLibraryOffline
	}
	// 关键守卫：数据库连接未建立时不得提前清除离线标志（否则启动失联后在库根短暂可达、
	// 但数据库仍未打开的窗口里，界面会误判为在线，点「重新检测」也挂不上库）。
	if s.db == nil {
		return result, fmt.Errorf("数据库连接未建立，无法对账")
	}
	wasDisconnected := s.IsLibraryDisconnected
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""

	if s.IsLibraryReadOnly {
		return result, fmt.Errorf("当前库处于只读保护模式，对账已跳过")
	}

	// 扫描必须是完整快照：任何无法归类的 stat/读取错误都让整次对账中止，
	// 绝不用不完整快照去对比（否则会把只是没扫到的条目误标缺失、文件恢复后又重复新增）。
	disks, err := scanLibraryFiles(loc)
	if err != nil {
		msg := fmt.Errorf("库扫描未完成，本次对账已中止（库内记录未做任何改动）: %w", err)
		s.notifyMain(model.NoticeError, msg.Error())
		return result, msg
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	rows, err := ds.reconcileRows(ctx)
	if err != nil {
		return result, err
	}

	nowMs := s.nowFn().UnixMilli()
	present := make(map[string]bool, len(disks))
	var disappeared []reconcileRow
	changed := false

	// rowSync 是一条待应用的条目变更计划（正文在写库前就读好，读不到就让整次对账中止）。
	type rowSync struct {
		row           reconcileRow
		disk          diskFileStat
		restored      bool   // 之前是缺失态，本次重新出现
		requeue       bool   // 需要重排 OCR/缩略图（内容确实变了）
		body          string // 新的可搜索正文（requeue 为 true 时读好）
		inodeBaseline bool   // 只补写 inode 基线，内容没变
	}

	// 2. 第一遍只读比对：先把所有待重排条目的新正文读完，任何一篇读不出来就整次中止，
	//    绝不用空正文覆盖已有 body/FTS（正文读取失败不是「文件没有正文」）。
	var plans []rowSync
	for _, row := range rows {
		disk, ok := disks[row.relPath]
		if !ok {
			if !row.missing {
				disappeared = append(disappeared, row)
			}
			continue
		}
		present[row.relPath] = true
		switch {
		case row.missing:
			// 重新出现：清除缺失标记，内容确实变了才重排 OCR/缩略图
			plan := rowSync{row: row, disk: disk, restored: true, requeue: rowContentChanged(row, disk)}
			if plan.requeue {
				body, err := ingest.ReadBodyForKind(row.kind, disk.absPath)
				if err != nil {
					return result, fmt.Errorf("条目「%s」内容已变化但正文读取失败，本次对账已中止（未覆盖旧索引）: %w", row.name, err)
				}
				plan.body = body
			}
			plans = append(plans, plan)
		case rowContentChanged(row, disk):
			// size/mtime（或同路径 inode）变化：刷新字段并重排 OCR/缩略图
			body, err := ingest.ReadBodyForKind(row.kind, disk.absPath)
			if err != nil {
				return result, fmt.Errorf("条目「%s」内容已变化但正文读取失败，本次对账已中止（未覆盖旧索引）: %w", row.name, err)
			}
			plans = append(plans, rowSync{row: row, disk: disk, requeue: true, body: body})
		case row.inode == 0 && disk.inode != 0:
			// 旧记录没写过 inode：本轮首次启用 inode，只补基线不重排（内容没变）
			plans = append(plans, rowSync{row: row, disk: disk, inodeBaseline: true})
		}
	}

	// 3. 第二遍落库
	for _, plan := range plans {
		id := dbItemID(plan.row.id)
		switch {
		case plan.inodeBaseline:
			if err := ds.reconcileSetInodeBaseline(ctx, plan.row.id, plan.disk); err != nil {
				return result, err
			}
		case plan.requeue:
			if err := s.reconcileSyncStat(ctx, ds, plan.row, plan.disk, plan.body, nowMs); err != nil {
				return result, err
			}
			// 条目内容认定已变：缩略图任务的版本号必须前进，旧内容的在飞结果一律作废
			s.bumpItemRevision(id)
			s.clearThumbAttempts(id)
			if plan.restored {
				result.Restored++
			} else {
				result.Updated++
			}
			changed = true
		default:
			// 重新出现且内容没变：只清缺失标记并刷新 stat 字段
			if err := ds.reconcileRestoreOnly(ctx, plan.row.id, plan.disk, nowMs); err != nil {
				return result, err
			}
			result.Restored++
			changed = true
		}
	}

	// 4. 磁盘上有、库里没有的文件：先尝试按 inode+size+mtime 识别为改名，再当作新增
	// 正在后台收容、尚未提交的落位路径必须跳过：它们马上会由主线程提交产生正式记录，
	// 对账提前登记会造成重复条目。
	inflight := s.ingestRuntime.InflightSnapshot()
	newFiles := make([]diskFileStat, 0, len(disks))
	for rel, disk := range disks {
		if present[rel] {
			continue
		}
		if _, busy := inflight[rel]; busy {
			result.SkippedInFlight++
			continue
		}
		newFiles = append(newFiles, disk)
	}
	// 按相对路径排序：对账结果稳定，日志与测试可复现
	sort.Slice(newFiles, func(i, j int) bool { return newFiles[i].relPath < newFiles[j].relPath })

	renamed := make([]bool, len(disappeared))
	for _, disk := range newFiles {
		match := -1
		for i, row := range disappeared {
			if renamed[i] {
				continue
			}
			// inode 相同但 size/mtime 不符 → 按替换/新文件处理，避免 inode 复用误判
			if row.inode == 0 || disk.inode == 0 || row.inode != disk.inode {
				continue
			}
			if row.size != disk.size || row.mtime != disk.mtime {
				continue
			}
			match = i
			break
		}
		if match >= 0 {
			renamed[match] = true
			if err := ds.reconcileRenameItem(ctx, disappeared[match], disk, nowMs); err != nil {
				return result, err
			}
			// 改名换了条目指向的文件位置：在飞的缩略图结果必须作废
			s.bumpItemRevision(dbItemID(disappeared[match].id))
			result.Renamed++
			changed = true
			continue
		}
		if err := s.reconcileInsertItem(disk); err != nil {
			if errors.Is(err, errReconcileAlreadyIndexed) {
				// 极罕见：扫描与后台提交正好交错，文件已由正常收容入库；跳过而不中止整轮对账
				result.SkippedInFlight++
				continue
			}
			return result, err
		}
		result.Added++
		changed = true
	}

	// 5. 确实消失的文件：只标记 missing，记录与标签/备注/OCR 全部保留
	for i, row := range disappeared {
		if renamed[i] {
			continue
		}
		if err := ds.reconcileMarkMissing(ctx, row.id, nowMs); err != nil {
			return result, err
		}
		result.Missing++
		changed = true
	}

	if changed {
		s.reloadAfterReconcile()
	}
	// 6. 对账收尾清理普通软删除行（废纸篓已空的文件行 + 满 30 天普通 note/link），外部书签/剪藏保留作墓碑
	if purgedTrash, err := s.purgeGoneTrashedFiles(ctx, nil); err == nil {
		result.Purged += purgedTrash
	}
	if purgedExpired, err := s.purgeExpiredSoftDeletes(ctx); err == nil {
		result.Purged += purgedExpired
	}
	if wasDisconnected {
		s.notifyMain(model.NoticeInfo, "库目录已恢复可达，已完成一次对账")
	}
	return result, nil
}

// purgeGoneTrashedFiles 在对账收尾检查普通文件软删除行对应的废纸篓路径：
// 仅当废纸篓目录本身在线可达且目标文件明确不存在（os.ErrNotExist）时物理清除该软删除行，
// 外接盘离线或无权访问时保守跳过，外部书签/剪藏软删除行始终保留作墓碑。
func (s *LibraryStore) purgeGoneTrashedFiles(ctx context.Context, mountID *int64) (int, error) {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return 0, nil
	}
	ds := &dbStore{db: s.db}
	candidates, err := ds.softDeletedFileRows(ctx, mountID)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	var toDeleteDBIDs []int64
	var toDeleteItemIDs []string
	for _, row := range candidates {
		trashDir := filepath.Dir(row.trashPath)
		dirInfo, dirErr := os.Stat(trashDir)
		if dirErr != nil || !dirInfo.IsDir() {
			// 废纸篓目录不可达（如外接盘未挂载或无权限）：保守跳过，绝不误清
			continue
		}
		if _, statErr := os.Lstat(row.trashPath); errors.Is(statErr, os.ErrNotExist) {
			toDeleteDBIDs = append(toDeleteDBIDs, row.id)
			toDeleteItemIDs = append(toDeleteItemIDs, dbItemID(row.id))
		}
	}
	if len(toDeleteDBIDs) == 0 {
		return 0, nil
	}
	if err := ds.hardDeleteItemsByIDs(ctx, toDeleteDBIDs); err != nil {
		return 0, err
	}
	s.removeFromDeleteUndoStack(toDeleteItemIDs)
	return len(toDeleteDBIDs), nil
}

// purgeExpiredSoftDeletes 清理软删除满 30 天的普通 note/link 行（保留外部书签/剪藏墓碑）。
func (s *LibraryStore) purgeExpiredSoftDeletes(ctx context.Context) (int, error) {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return 0, nil
	}
	ds := &dbStore{db: s.db}
	cutoffMs := s.nowFn().Add(-SoftDeleteRetention).UnixMilli()
	purgedIDs, err := ds.purgeExpiredSoftDeletedNotesAndLinks(ctx, cutoffMs)
	if err != nil || len(purgedIDs) == 0 {
		return 0, err
	}
	s.removeFromDeleteUndoStack(purgedIDs)
	return len(purgedIDs), nil
}

// scanLibraryFiles 遍历库根下全部资产文件（跳过 .assetry 元数据目录）并只取 stat 信息。
// 目录符号链接不跟随（防循环）；文件符号链接只在真实目标仍落在库内时才计入，与 ingest 的库内判定一致。
//
// 快照必须是完整的：返回的这个 map 会被 Reconcile 当作「磁盘上现在有什么」的唯一事实，
// 只要有一条记录没扫到就会被标成缺失。因此这里只允许两类「主动跳过」——.assetry 元数据目录与 .DS_Store；
// 另外只把「确定不存在」（fs.ErrNotExist，例如扫描过程中文件被外部删掉）当作该文件不在快照里。
// 其余任何错误（权限不足、I/O 错误、符号链接无法解析等无法归类的失败）都必须让整个函数返回错误，
// 由 Reconcile 直接中止本次对账、不写任何库变更——宁可这次不对账，也不能拿不完整快照去改库。
func scanLibraryFiles(loc libfs.LibraryLocation) (map[string]diskFileStat, error) {
	metaDir := loc.MetaDirPath()
	found := make(map[string]diskFileStat)

	walkErr := filepath.WalkDir(loc.RootPath, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// 目录读不出来（权限等）或路径本身无法分类：中止整次扫描，绝不当成「文件不存在」
			return fmt.Errorf("读取路径「%s」失败: %w", path, err)
		}
		if path == loc.RootPath {
			return nil
		}
		if entry.Name() == ".DS_Store" {
			return nil
		}
		if path == metaDir {
			// .assetry 存索引库、缩略图、备份与临时文件，不属于资产内容
			return fs.SkipDir
		}
		if entry.IsDir() {
			return nil
		}

		info, statErr := os.Stat(path) // 跟随符号链接取真实目标
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				// 确定不存在（扫描期间被外部删除 / 悬空符号链接）：不进快照，交给 Reconcile 按「消失」处理
				return nil
			}
			return fmt.Errorf("读取文件「%s」状态失败: %w", path, statErr)
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			// 指向目录的符号链接、设备文件、FIFO 等不是资产内容
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			within, withinErr := libfs.RealPathWithinLibrary(loc, path)
			if withinErr != nil {
				return fmt.Errorf("解析符号链接「%s」失败: %w", path, withinErr)
			}
			if !within {
				// 库外目标由 ingest 走托管复制，不在这里当 in_place 索引
				return nil
			}
		}
		rel := libfs.RelPathFromRoot(loc, path)
		found[rel] = diskFileStat{
			relPath: rel,
			absPath: filepath.Join(loc.RootPath, filepath.FromSlash(rel)),
			size:    info.Size(),
			mtime:   info.ModTime().UnixMilli(),
			inode:   statInode(info),
		}
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("扫描库目录失败: %w", walkErr)
	}
	return found, nil
}

// statInode 取文件 inode（改名识别依赖它）。平台不提供时返回 0，此时退化为按路径对账。
func statInode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// rowContentChanged 判断磁盘文件内容相对数据库记录是否发生变化：
// in_place 比对 size、mtime 与（双方都已知时的）inode；managed 副本的 mtime 落库的是源文件时间，
// 只比对 size 与 inode，避免对账把每个副本都判成「内容变了」而无限重排。
func rowContentChanged(row reconcileRow, disk diskFileStat) bool {
	if row.size != disk.size {
		return true
	}
	if row.inode != 0 && disk.inode != 0 && row.inode != disk.inode {
		return true
	}
	if row.storage == "in_place" && row.mtime != disk.mtime {
		return true
	}
	return false
}

// ocrStatusForFileKind 返回文件类条目重排 OCR 时的目标状态：图片 pending，其余类型不参与识别。
func ocrStatusForFileKind(kind model.AssetKind) model.OCRStatusKind {
	if kind == model.AssetKindImage {
		return model.OCRStatusPending
	}
	return model.OCRStatusNotApplicable
}

// reconcileSyncStat 刷新条目的 stat 字段并清除缺失标记，同时把 OCR/缩略图重排为 pending。
// body 必须由调用方先读好（读取失败要在写库前就中止），这里绝不自己吞掉读取错误写空正文。
func (s *LibraryStore) reconcileSyncStat(ctx context.Context, ds *dbStore, row reconcileRow, disk diskFileStat, body string, nowMs int64) error {
	ocrKind := ocrStatusForFileKind(row.kind)
	fts, err := ds.reconcileFTSStatements(ctx, row, row.name, body, model.OCRStatus{Kind: ocrKind})
	if err != nil {
		return err
	}
	stmts := append([]sqlite.Statement{
		{SQL: `UPDATE items SET missing = 0, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`,
			Args: []any{disk.size, disk.mtime, int64(disk.inode), nowMs, row.id}},
		{SQL: `UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = 0, thumb_status = ?, body = ? WHERE id = ?`,
			Args: []any{string(ocrKind), string(model.OCRStatusPending), schema.NullableString(body), row.id}},
		// 重排 OCR：旧正文先清空，避免搜索继续命中已过期的识别文字
		{SQL: `DELETE FROM ocr_text WHERE item_id = ?`, Args: []any{row.id}},
	}, fts...)
	if _, err := ds.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("刷新条目「%s」的文件状态失败: %w", row.name, err)
	}
	return nil
}

// reloadAfterReconcile 对账改了库之后整体重读条目，保证内存与数据库一致（含 missing/缩略图装饰）。
func (s *LibraryStore) reloadAfterReconcile() {
	items, err := s.loadItems()
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("对账后重新读取条目失败：%v", err))
		return
	}
	s.baseItems = items
	s.invalidateSearchCache()
}

// reconcileInsertItem 把对账新发现的文件登记为 in_place 条目（不算哈希，文本类仍取正文进搜索）。
func (s *LibraryStore) reconcileInsertItem(disk diskFileStat) error {
	info, err := os.Stat(disk.absPath)
	if err != nil {
		return fmt.Errorf("新文件在落库前已不可读（%s）: %w", disk.relPath, err)
	}
	ext := strings.ToLower(filepath.Ext(disk.absPath))
	base := filepath.Base(disk.absPath)
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}
	kind := model.AssetKindFromFileExt(ext)

	// 正文读不到时绝不建条目：宁可这次不登记，也不留一条永远搜不到内容的记录
	body, err := ingest.ReadBodyForKind(kind, disk.absPath)
	if err != nil {
		return fmt.Errorf("新增文件「%s」正文读取失败，本次对账已中止: %w", disk.relPath, err)
	}
	item, err := s.buildFileItemForDB(disk.absPath, base, ext, kind, title, info)
	if err != nil {
		return err
	}
	rec := ingest.ItemRecordFor(item, "in_place", disk.relPath, title, ext, info, disk.absPath, "", body)
	ds := &dbStore{db: s.db}
	// 先显式查一次：若同一 rel_path 已入库（扫描与后台提交交错），直接按「已存在」跳过。
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 15*time.Second)
	exists, existsErr := ds.itemExistsByRelPath(checkCtx, disk.relPath)
	checkCancel()
	if existsErr != nil {
		return fmt.Errorf("检查对账新增文件是否已入库失败（%s）: %w", disk.relPath, existsErr)
	}
	if exists {
		return errReconcileAlreadyIndexed
	}
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		if schema.IsSQLiteRelPathUniqueConstraint(err) {
			return errReconcileAlreadyIndexed
		}
		return fmt.Errorf("新增对账条目失败（%s）: %w", disk.relPath, err)
	}
	// insertItem 不写 inode 列：落库后补写一次，后续改名识别与内容比对都依赖它
	dbID := parseDBID(saved.ID)
	if dbID <= 0 {
		return fmt.Errorf("新增条目的主键无效: %s", saved.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return (&dbStore{db: s.db}).reconcileSetInodeBaseline(ctx, dbID, disk)
}

// itemExistsByRelPath 判断给定相对路径是否已有未删除的条目（对账新增前的竞态预检）。
func (d *dbStore) itemExistsByRelPath(ctx context.Context, relPath string) (bool, error) {
	rows, err := d.db.Query(ctx, `SELECT 1 FROM items WHERE rel_path = ? AND deleted_at IS NULL LIMIT 1`, relPath)
	if err != nil {
		return false, err
	}
	return len(rows.Values) > 0, nil
}

// reconcileRows 读取需要参与对账的文件类条目快照。
func (d *dbStore) reconcileRows(ctx context.Context) ([]reconcileRow, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, size, mtime, inode, missing
FROM items
WHERE deleted_at IS NULL AND storage IN ('in_place', 'managed') AND rel_path IS NOT NULL AND rel_path <> ''
ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("读取对账条目失败: %w", err)
	}
	out := make([]reconcileRow, 0, len(rows.Values))
	for _, raw := range rows.Values {
		if len(raw) < 9 {
			continue
		}
		row := reconcileRow{}
		row.id, _ = raw[0].(int64)
		if kind, ok := raw[1].(string); ok {
			row.kind = model.AssetKind(kind)
		}
		row.storage, _ = raw[2].(string)
		row.relPath, _ = raw[3].(string)
		row.name, _ = raw[4].(string)
		row.size, _ = raw[5].(int64)
		row.mtime, _ = raw[6].(int64)
		row.inode = asInode(raw[7])
		row.missing = asBool(raw[8])
		if row.id <= 0 || row.relPath == "" {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// reconcileMarkMissing 标记原文件缺失：保留记录与全部用户数据，撤回/恢复后仍可回填。
func (d *dbStore) reconcileMarkMissing(ctx context.Context, id int64, nowMs int64) error {
	if _, err := d.db.Execute(ctx, `UPDATE items SET missing = 1, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, nowMs, id); err != nil {
		return fmt.Errorf("标记原文件缺失失败: %w", err)
	}
	return nil
}

// reconcileRestoreOnly 只清除缺失标记并刷新 stat 字段（文件重新出现且内容没变）。
func (d *dbStore) reconcileRestoreOnly(ctx context.Context, id int64, disk diskFileStat, nowMs int64) error {
	if _, err := d.db.Execute(ctx, `UPDATE items SET missing = 0, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`,
		disk.size, disk.mtime, int64(disk.inode), nowMs, id); err != nil {
		return fmt.Errorf("恢复条目文件状态失败: %w", err)
	}
	return nil
}

// reconcileSetInodeBaseline 只补写 inode 与 mtime 基线，不动内容与队列状态。
func (d *dbStore) reconcileSetInodeBaseline(ctx context.Context, id int64, disk diskFileStat) error {
	if _, err := d.db.Execute(ctx, `UPDATE items SET inode = ?, mtime = ? WHERE id = ?`,
		int64(disk.inode), disk.mtime, id); err != nil {
		return fmt.Errorf("写入条目 inode 失败: %w", err)
	}
	return nil
}

// reconcileRenameItem 识别出改名后更新 rel_path/name 与 FTS（完整保留已有正文、AI 概要、标签、备注与 OCR）。
func (d *dbStore) reconcileRenameItem(ctx context.Context, row reconcileRow, disk diskFileStat, nowMs int64) error {
	base := filepath.Base(filepath.FromSlash(disk.relPath))
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}
	ocr, err := d.reconcileOCRState(ctx, row.id)
	if err != nil {
		return err
	}
	body, err := d.queryItemBody(ctx, row.id)
	if err != nil {
		return err
	}
	bodyChanged := false
	if rowContentChanged(row, disk) && model.IsSearchableTextKind(row.kind) {
		if freshBody, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath); rErr == nil {
			body = freshBody
			bodyChanged = true
		}
	}
	fts, err := d.reconcileFTSStatements(ctx, row, title, body, ocr)
	if err != nil {
		return err
	}
	updateStmt := sqlite.Statement{
		SQL:  `UPDATE items SET rel_path = ?, name = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`,
		Args: []any{disk.relPath, title, disk.size, disk.mtime, int64(disk.inode), nowMs, row.id},
	}
	if bodyChanged {
		updateStmt = sqlite.Statement{
			SQL:  `UPDATE items SET rel_path = ?, name = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`,
			Args: []any{disk.relPath, title, schema.NullableString(body), disk.size, disk.mtime, int64(disk.inode), nowMs, row.id},
		}
	}
	stmts := append([]sqlite.Statement{updateStmt}, fts...)
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新改名条目的相对路径失败: %w", err)
	}
	return nil
}

// reconcileFTSStatements 重建条目的 FTS 行（文件名/备注/标签/URL/AI 概要与产出 + OCR 正文 + 可选新正文）。
func (d *dbStore) reconcileFTSStatements(ctx context.Context, row reconcileRow, title, body string, ocr model.OCRStatus) ([]sqlite.Statement, error) {
	note, url, extMeta, err := d.reconcileItemNoteURLAndMeta(ctx, row.id)
	if err != nil {
		return nil, err
	}
	tags, err := d.reconcileItemTags(ctx, row.id)
	if err != nil {
		return nil, err
	}
	item := model.AssetItem{
		ID:        dbItemID(row.id),
		Kind:      row.kind,
		Title:     title,
		Note:      note,
		SourceURL: url,
		Tags:      tags,
		OCR:       ocr,
	}
	if extMeta != "" {
		model.AttachExternalMetaFacts(&item, extMeta)
	}
	return []sqlite.Statement{
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{row.id}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{row.id, schema.BuildItemFTSBody(item, body)}},
	}, nil
}

// reconcileItemNoteURLAndMeta 读取条目备注、来源 URL 与 external_meta（重建 FTS 时原样带上 AI 概要与规则产出）。
func (d *dbStore) reconcileItemNoteURLAndMeta(ctx context.Context, id int64) (note, url, extMeta string, err error) {
	rows, err := d.db.Query(ctx, `SELECT IFNULL(note, ''), IFNULL(url, ''), IFNULL(external_meta, '') FROM items WHERE id = ?`, id)
	if err != nil {
		// 兼容无 external_meta 列的旧 V1 只读库
		rows, err = d.db.Query(ctx, `SELECT IFNULL(note, ''), IFNULL(url, '') FROM items WHERE id = ?`, id)
		if err != nil {
			return "", "", "", fmt.Errorf("读取条目备注失败: %w", err)
		}
	}
	if len(rows.Values) == 0 || len(rows.Values) < 1 {
		return "", "", "", nil
	}
	row := rows.Values[0]
	if len(row) > 0 {
		note, _ = row[0].(string)
	}
	if len(row) > 1 {
		url, _ = row[1].(string)
	}
	if len(row) > 2 {
		extMeta, _ = row[2].(string)
	}
	return note, url, extMeta, nil
}

// reconcileItemTags 读取条目标签（重建 FTS 时需要把标签一起带上）。
func (d *dbStore) reconcileItemTags(ctx context.Context, id int64) ([]string, error) {
	rows, err := d.db.Query(ctx, `SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, id)
	if err != nil {
		return nil, fmt.Errorf("读取条目标签失败: %w", err)
	}
	tags := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) == 0 {
			continue
		}
		if name, ok := row[0].(string); ok && name != "" {
			tags = append(tags, name)
		}
	}
	return tags, nil
}

// reconcileOCRState 读取条目的 OCR 状态与已落库正文（改名重建 FTS 时保持识别结果不变）。
func (d *dbStore) reconcileOCRState(ctx context.Context, id int64) (model.OCRStatus, error) {
	rows, err := d.db.Query(ctx, `SELECT ocr_status, IFNULL((SELECT text FROM ocr_text WHERE item_id = items.id), '') FROM items WHERE id = ?`, id)
	if err != nil {
		return model.OCRStatus{}, fmt.Errorf("读取条目 OCR 状态失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return model.OCRStatus{}, nil
	}
	row := rows.Values[0]
	status := model.OCRStatus{}
	if len(row) > 0 {
		if kind, ok := row[0].(string); ok {
			status.Kind = model.OCRStatusKind(kind)
		}
	}
	if len(row) > 1 {
		status.Text, _ = row[1].(string)
	}
	return status, nil
}

// asInode 把 SQLite 取回的 inode 列转成 uint64（NULL 视为 0，未知）。
func asInode(v any) uint64 {
	switch n := v.(type) {
	case int64:
		if n < 0 {
			return 0
		}
		return uint64(n)
	case float64:
		if n < 0 {
			return 0
		}
		return uint64(n)
	default:
		return 0
	}
}

// asBool 把 SQLite 的 0/1 列转成 bool。
func asBool(v any) bool {
	switch n := v.(type) {
	case int64:
		return n != 0
	case float64:
		return n != 0
	default:
		return false
	}
}
