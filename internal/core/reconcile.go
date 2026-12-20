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

var (
	errLibraryOffline          = errors.New("库根目录不可达，已进入库离线只读态")
	errReconcileAlreadyIndexed = errors.New("文件已由正常收容入库")
)

type ReconcileResult struct {
	Added, Missing, Restored, Renamed, Updated, SkippedInFlight, Purged int
}

type diskFileStat struct {
	relPath, absPath string
	size, mtime      int64
	inode            uint64
}

type reconcileRow struct {
	id                     int64
	kind                   model.AssetKind
	storage, relPath, name string
	size, mtime            int64
	inode                  uint64
	missing                bool
}

func (s *LibraryStore) Reconcile() (ReconcileResult, error) {
	var result ReconcileResult
	if s.hubMode {
		if err := s.requireDBWritable("对账"); err != nil {
			return result, err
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
	if rootInfo, err := os.Stat(loc.RootPath); err != nil || !rootInfo.IsDir() {
		s.rotateIngestRuntime()
		s.IsLibraryDisconnected, s.DisconnectedPathText = true, loc.RootPath
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("库目录「%s」不可达，已进入库离线只读态（记录原样保留，不标记缺失）", loc.DisplayName()))
		return ReconcileResult{}, errLibraryOffline
	}
	if s.db == nil {
		return result, fmt.Errorf("数据库连接未建立，无法对账")
	}
	wasDisconnected := s.IsLibraryDisconnected
	s.IsLibraryDisconnected, s.DisconnectedPathText = false, ""
	if s.IsLibraryReadOnly {
		return result, fmt.Errorf("当前库处于只读保护模式，对账已跳过")
	}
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
	nowMs, present, changed := s.nowFn().UnixMilli(), make(map[string]bool, len(disks)), false
	var disappeared []reconcileRow
	type rowSync struct {
		row                          reconcileRow
		disk                         diskFileStat
		restored, requeue, inodeBase bool
		body                         string
	}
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
		if needRequeue := rowContentChanged(row, disk); row.missing || needRequeue {
			plan := rowSync{row: row, disk: disk, restored: row.missing, requeue: needRequeue}
			if needRequeue {
				if plan.body, err = ingest.ReadBodyForKind(row.kind, disk.absPath); err != nil {
					return result, fmt.Errorf("条目「%s」内容已变化但正文读取失败，本次对账已中止（未覆盖旧索引）: %w", row.name, err)
				}
			}
			plans = append(plans, plan)
		} else if row.inode == 0 && disk.inode != 0 {
			plans = append(plans, rowSync{row: row, disk: disk, inodeBase: true})
		}
	}
	for _, plan := range plans {
		id := dbItemID(plan.row.id)
		switch {
		case plan.inodeBase:
			if err := ds.reconcileSetInodeBaseline(ctx, plan.row.id, plan.disk); err != nil {
				return result, err
			}
		case plan.requeue:
			if err := s.reconcileSyncStat(ctx, ds, plan.row, plan.disk, plan.body, nowMs); err != nil {
				return result, err
			}
			s.bumpItemRevision(id)
			s.clearThumbAttempts(id)
			if plan.restored {
				result.Restored++
			} else {
				result.Updated++
			}
			changed = true
		default:
			if err := ds.reconcileRestoreOnly(ctx, plan.row.id, plan.disk, nowMs); err != nil {
				return result, err
			}
			result.Restored, changed = result.Restored+1, true
		}
	}
	inflight, newFiles := s.ingestRuntime.InflightSnapshot(), make([]diskFileStat, 0, len(disks))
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
	sort.Slice(newFiles, func(i, j int) bool { return newFiles[i].relPath < newFiles[j].relPath })
	renamed := make([]bool, len(disappeared))
	for _, disk := range newFiles {
		match := -1
		for i, row := range disappeared {
			if !renamed[i] && row.inode != 0 && disk.inode != 0 && row.inode == disk.inode && row.size == disk.size && row.mtime == disk.mtime {
				match = i
				break
			}
		}
		if match >= 0 {
			renamed[match] = true
			if err := ds.reconcileRenameItem(ctx, disappeared[match], disk, nowMs); err != nil {
				return result, err
			}
			s.bumpItemRevision(dbItemID(disappeared[match].id))
			result.Renamed, changed = result.Renamed+1, true
			continue
		}
		if err := s.reconcileInsertItem(disk); errors.Is(err, errReconcileAlreadyIndexed) {
			result.SkippedInFlight++
		} else if err != nil {
			return result, err
		} else {
			result.Added, changed = result.Added+1, true
		}
	}
	for i, row := range disappeared {
		if !renamed[i] {
			if err := ds.reconcileMarkMissing(ctx, row.id, nowMs); err != nil {
				return result, err
			}
			result.Missing, changed = result.Missing+1, true
		}
	}
	if changed {
		if items, err := s.loadItems(); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("对账后重新读取条目失败：%v", err))
		} else {
			s.baseItems = items
			s.invalidateSearchCache()
		}
	}
	if n, err := s.purgeGoneTrashedFiles(ctx, nil); err == nil {
		result.Purged += n
	}
	if n, err := s.purgeExpiredSoftDeletes(ctx); err == nil {
		result.Purged += n
	}
	if wasDisconnected {
		s.notifyMain(model.NoticeInfo, "库目录已恢复可达，已完成一次对账")
	}
	return result, nil
}

func (s *LibraryStore) purgeGoneTrashedFiles(ctx context.Context, mountID *int64) (int, error) {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return 0, nil
	}
	ds := &dbStore{db: s.db}
	candidates, err := ds.softDeletedFileRows(ctx, mountID)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	var dbIDs []int64
	var itemIDs []string
	for _, row := range candidates {
		if dirInfo, err := os.Stat(filepath.Dir(row.trashPath)); err == nil && dirInfo.IsDir() {
			if _, statErr := os.Lstat(row.trashPath); errors.Is(statErr, os.ErrNotExist) {
				dbIDs, itemIDs = append(dbIDs, row.id), append(itemIDs, dbItemID(row.id))
			}
		}
	}
	if len(dbIDs) == 0 {
		return 0, nil
	}
	if err := ds.hardDeleteItemsByIDs(ctx, dbIDs); err != nil {
		return 0, err
	}
	s.removeFromDeleteUndoStack(itemIDs)
	return len(dbIDs), nil
}

func (s *LibraryStore) purgeExpiredSoftDeletes(ctx context.Context) (int, error) {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return 0, nil
	}
	purgedIDs, err := (&dbStore{db: s.db}).purgeExpiredSoftDeletedNotesAndLinks(ctx, s.nowFn().Add(-SoftDeleteRetention).UnixMilli())
	if err != nil || len(purgedIDs) == 0 {
		return 0, err
	}
	s.removeFromDeleteUndoStack(purgedIDs)
	return len(purgedIDs), nil
}

func scanLibraryFiles(loc libfs.LibraryLocation) (map[string]diskFileStat, error) {
	metaDir, found := loc.MetaDirPath(), make(map[string]diskFileStat)
	err := filepath.WalkDir(loc.RootPath, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("读取路径「%s」失败: %w", p, err)
		}
		if p == loc.RootPath || entry.Name() == ".DS_Store" {
			return nil
		}
		if p == metaDir {
			return fs.SkipDir
		}
		if entry.IsDir() {
			return nil
		}
		info, sErr := os.Stat(p)
		if sErr != nil {
			if errors.Is(sErr, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("读取文件「%s」状态失败: %w", p, sErr)
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if within, wErr := libfs.RealPathWithinLibrary(loc, p); wErr != nil {
				return fmt.Errorf("解析符号链接「%s」失败: %w", p, wErr)
			} else if !within {
				return nil
			}
		}
		rel := libfs.RelPathFromRoot(loc, p)
		var ino uint64
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			ino = uint64(st.Ino)
		}
		found[rel] = diskFileStat{rel, filepath.Join(loc.RootPath, filepath.FromSlash(rel)), info.Size(), info.ModTime().UnixMilli(), ino}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("扫描库目录失败: %w", err)
	}
	return found, nil
}

func rowContentChanged(row reconcileRow, disk diskFileStat) bool {
	return row.size != disk.size || (row.inode != 0 && disk.inode != 0 && row.inode != disk.inode) || (row.storage == "in_place" && row.mtime != disk.mtime)
}

func (s *LibraryStore) reconcileSyncStat(ctx context.Context, ds *dbStore, row reconcileRow, disk diskFileStat, body string, nowMs int64) error {
	ocrKind := model.OCRStatusNotApplicable
	if row.kind == model.AssetKindImage {
		ocrKind = model.OCRStatusPending
	}
	fts, err := ds.reconcileFTSStatements(ctx, row, row.name, body, model.OCRStatus{Kind: ocrKind})
	if err != nil {
		return err
	}
	stmts := append([]sqlite.Statement{
		{SQL: `UPDATE items SET missing = 0, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`, Args: []any{disk.size, disk.mtime, int64(disk.inode), nowMs, row.id}},
		{SQL: `UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = 0, thumb_status = ?, body = ? WHERE id = ?`, Args: []any{string(ocrKind), string(model.OCRStatusPending), schema.NullableString(body), row.id}},
		{SQL: `DELETE FROM ocr_text WHERE item_id = ?`, Args: []any{row.id}},
	}, fts...)
	_, err = ds.db.Transaction(ctx, stmts)
	return err
}

func (s *LibraryStore) reconcileInsertItem(disk diskFileStat) error {
	info, err := os.Stat(disk.absPath)
	if err != nil {
		return fmt.Errorf("新文件在落库前已不可读（%s）: %w", disk.relPath, err)
	}
	ext, base := strings.ToLower(filepath.Ext(disk.absPath)), filepath.Base(disk.absPath)
	title, kind := firstNonEmpty(strings.TrimSuffix(base, filepath.Ext(base)), base), model.AssetKindFromFileExt(ext)
	body, err := ingest.ReadBodyForKind(kind, disk.absPath)
	if err != nil {
		return fmt.Errorf("新增文件「%s」正文读取失败，本次对账已中止: %w", disk.relPath, err)
	}
	item, _ := s.buildFileItemForDB(disk.absPath, base, ext, kind, title, info)
	ds := &dbStore{db: s.db}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if rows, err := ds.db.Query(ctx, `SELECT 1 FROM items WHERE rel_path = ? AND deleted_at IS NULL LIMIT 1`, disk.relPath); err != nil {
		return fmt.Errorf("检查对账新增文件失败（%s）: %w", disk.relPath, err)
	} else if len(rows.Values) > 0 {
		return errReconcileAlreadyIndexed
	}
	saved, err := s.insertItemRecord(ingest.ItemRecordFor(item, "in_place", disk.relPath, title, ext, info, disk.absPath, "", body))
	if err != nil {
		if schema.IsSQLiteRelPathUniqueConstraint(err) {
			return errReconcileAlreadyIndexed
		}
		return fmt.Errorf("新增对账条目失败（%s）: %w", disk.relPath, err)
	}
	dbID := parseDBID(saved.ID)
	if dbID <= 0 {
		return fmt.Errorf("新增条目的主键无效: %s", saved.ID)
	}
	return ds.reconcileSetInodeBaseline(ctx, dbID, disk)
}

func (d *dbStore) reconcileRows(ctx context.Context) ([]reconcileRow, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, size, mtime, inode, missing FROM items WHERE deleted_at IS NULL AND storage IN ('in_place', 'managed') AND rel_path IS NOT NULL AND rel_path <> '' ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("读取对账条目失败: %w", err)
	}
	out := make([]reconcileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) < 9 {
			continue
		}
		if id, rel := rowInt(r, 0), rowStr(r, 3); id > 0 && rel != "" {
			out = append(out, reconcileRow{id, model.AssetKind(rowStr(r, 1)), rowStr(r, 2), rel, rowStr(r, 4), rowInt(r, 5), rowInt(r, 6), asInode(r[7]), asBool(r[8])})
		}
	}
	return out, nil
}

func (d *dbStore) reconcileMarkMissing(ctx context.Context, id, nowMs int64) error {
	_, err := d.db.Execute(ctx, `UPDATE items SET missing = 1, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, nowMs, id)
	return err
}
func (d *dbStore) reconcileRestoreOnly(ctx context.Context, id int64, disk diskFileStat, nowMs int64) error {
	_, err := d.db.Execute(ctx, `UPDATE items SET missing = 0, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`, disk.size, disk.mtime, int64(disk.inode), nowMs, id)
	return err
}
func (d *dbStore) reconcileSetInodeBaseline(ctx context.Context, id int64, disk diskFileStat) error {
	_, err := d.db.Execute(ctx, `UPDATE items SET inode = ?, mtime = ? WHERE id = ?`, int64(disk.inode), disk.mtime, id)
	return err
}

func (d *dbStore) reconcileRenameItem(ctx context.Context, row reconcileRow, disk diskFileStat, nowMs int64) error {
	base := filepath.Base(filepath.FromSlash(disk.relPath))
	title := firstNonEmpty(strings.TrimSuffix(base, filepath.Ext(base)), base)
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
		if fresh, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath); rErr == nil {
			body, bodyChanged = fresh, true
		}
	}
	fts, err := d.reconcileFTSStatements(ctx, row, title, body, ocr)
	if err != nil {
		return err
	}
	upd := sqlite.Statement{SQL: `UPDATE items SET rel_path = ?, name = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, Args: []any{disk.relPath, title, disk.size, disk.mtime, int64(disk.inode), nowMs, row.id}}
	if bodyChanged {
		upd = sqlite.Statement{SQL: `UPDATE items SET rel_path = ?, name = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, Args: []any{disk.relPath, title, schema.NullableString(body), disk.size, disk.mtime, int64(disk.inode), nowMs, row.id}}
	}
	_, err = d.db.Transaction(ctx, append([]sqlite.Statement{upd}, fts...))
	return err
}

func (d *dbStore) reconcileFTSStatements(ctx context.Context, row reconcileRow, title, body string, ocr model.OCRStatus) ([]sqlite.Statement, error) {
	rows, err := d.db.Query(ctx, `SELECT IFNULL(note,''), IFNULL(url,''), IFNULL(external_meta,'') FROM items WHERE id = ?`, row.id)
	if err != nil {
		if rows, err = d.db.Query(ctx, `SELECT IFNULL(note,''), IFNULL(url,'') FROM items WHERE id = ?`, row.id); err != nil {
			return nil, fmt.Errorf("读取条目备注失败: %w", err)
		}
	}
	var note, url, extMeta string
	if len(rows.Values) > 0 {
		note, url, extMeta = rowStr(rows.Values[0], 0), rowStr(rows.Values[0], 1), rowStr(rows.Values[0], 2)
	}
	tagRows, err := d.db.Query(ctx, `SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, row.id)
	if err != nil {
		return nil, fmt.Errorf("读取条目标签失败: %w", err)
	}
	tags := make([]string, 0, len(tagRows.Values))
	for _, r := range tagRows.Values {
		if name := rowStr(r, 0); name != "" {
			tags = append(tags, name)
		}
	}
	item := model.AssetItem{ID: dbItemID(row.id), Kind: row.kind, Title: title, Note: note, SourceURL: url, Tags: tags, OCR: ocr}
	if extMeta != "" {
		model.AttachExternalMetaFacts(&item, extMeta)
	}
	return []sqlite.Statement{
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{row.id}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{row.id, schema.BuildItemFTSBody(item, body)}},
	}, nil
}

func (d *dbStore) reconcileOCRState(ctx context.Context, id int64) (model.OCRStatus, error) {
	rows, err := d.db.Query(ctx, `SELECT ocr_status, IFNULL((SELECT text FROM ocr_text WHERE item_id = items.id), '') FROM items WHERE id = ?`, id)
	if err != nil {
		return model.OCRStatus{}, fmt.Errorf("读取条目 OCR 状态失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return model.OCRStatus{}, nil
	}
	return model.OCRStatus{Kind: model.OCRStatusKind(rowStr(rows.Values[0], 0)), Text: rowStr(rows.Values[0], 1)}, nil
}

func asInode(v any) uint64 {
	switch n := v.(type) {
	case int64:
		if n > 0 {
			return uint64(n)
		}
	case float64:
		if n > 0 {
			return uint64(n)
		}
	}
	return 0
}

func statInode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func asBool(v any) bool {
	switch n := v.(type) {
	case int64:
		return n != 0
	case float64:
		return n != 0
	}
	return false
}
