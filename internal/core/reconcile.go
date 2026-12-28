package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

var (
	errLibraryOffline          = errors.New("库根目录不可达，已进入库离线只读态")
	errReconcileAlreadyIndexed = errors.New("文件已由正常收容入库")
)

type ReconcileResult struct{ Added, Missing, Restored, Renamed, Updated, SkippedInFlight, Purged int }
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

func (s *LibraryStore) Reconcile() (result ReconcileResult, err error) {
	defer catchErr(&err)
	if s.hubMode {
		check(s.requireDBWritable("对账"))
		s.RefreshMountOnlineStates()
		for _, m := range s.Mounts() {
			if m.IsSystemHidden() || m.State != model.MountStateOnline {
				continue
			}
			sub := must(s.ReconcileMount(m.UID))
			result.Added += sub.Added
			result.Missing += sub.Missing
			result.Restored += sub.Restored
			result.Renamed += sub.Renamed
			result.Updated += sub.Updated
			result.SkippedInFlight += sub.SkippedInFlight
			result.Purged += sub.Purged
		}
		ctx, cancel := dbCtx()
		defer cancel()
		if purged, e := s.purgeExpiredSoftDeletes(ctx); e == nil {
			result.Purged += purged
		}
		return result, nil
	}
	guard(s.CurrentLocation == nil, "尚未挂载资产库，无法对账")
	loc := *s.CurrentLocation
	if rootInfo, e := os.Stat(loc.RootPath); e != nil || !rootInfo.IsDir() {
		s.rotateIngestRuntime()
		s.IsLibraryDisconnected, s.DisconnectedPathText = true, loc.RootPath
		s.notifyMain(model.NoticeInfo, fmt.Sprintf("库目录「%s」不可达，已进入库离线只读态（记录原样保留，不标记缺失）", loc.DisplayName()))
		return ReconcileResult{}, errLibraryOffline
	}
	guard(s.db == nil, "数据库连接未建立，无法对账")
	wasDisconnected := s.IsLibraryDisconnected
	s.IsLibraryDisconnected, s.DisconnectedPathText = false, ""
	guard(s.IsLibraryReadOnly, "当前库处于只读保护模式，对账已跳过")
	disks, e := scanLibraryFiles(loc)
	if e != nil {
		msg := fmt.Errorf("库扫描未完成，本次对账已中止（库内记录未做任何改动）: %w", e)
		s.notifyMain(model.NoticeError, msg.Error())
		return result, msg
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	rows := must(ds.reconcileRows(ctx))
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
				plan.body = mustWrap(ingest.ReadBodyForKind(row.kind, disk.absPath))("条目「%s」内容已变化但正文读取失败，本次对账已中止（未覆盖旧索引）", row.name)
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
			check(ds.reconcileSetInodeBaseline(ctx, plan.row.id, plan.disk))
		case plan.requeue:
			check(s.reconcileSyncStat(ctx, ds, plan.row, plan.disk, plan.body, nowMs))
			s.bumpItemRevision(id)
			s.clearThumbAttempts(id)
			if plan.restored {
				result.Restored++
			} else {
				result.Updated++
			}
			changed = true
		default:
			check(ds.reconcileRestoreOnly(ctx, plan.row.id, plan.disk, nowMs))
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
			check(ds.reconcileRenameItem(ctx, disappeared[match], disk, nowMs))
			s.bumpItemRevision(dbItemID(disappeared[match].id))
			result.Renamed, changed = result.Renamed+1, true
			continue
		}
		if e := s.reconcileInsertItem(disk); errors.Is(e, errReconcileAlreadyIndexed) {
			result.SkippedInFlight++
		} else {
			check(e)
			result.Added, changed = result.Added+1, true
		}
	}
	for i, row := range disappeared {
		if !renamed[i] {
			check(ds.reconcileMarkMissing(ctx, row.id, nowMs))
			result.Missing, changed = result.Missing+1, true
		}
	}
	if changed {
		if items, e := s.loadItems(); e != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("对账后重新读取条目失败：%v", e))
		} else {
			s.baseItems = items
			s.invalidateSearchCache()
		}
	}
	if n, e := s.purgeGoneTrashedFiles(ctx, nil); e == nil {
		result.Purged += n
	}
	if n, e := s.purgeExpiredSoftDeletes(ctx); e == nil {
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
		found[rel] = diskFileStat{rel, filepath.Join(loc.RootPath, filepath.FromSlash(rel)), info.Size(), info.ModTime().UnixMilli(), statInode(info)}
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
func (s *LibraryStore) reconcileSyncStat(ctx context.Context, ds *dbStore, row reconcileRow, disk diskFileStat, body string, nowMs int64) (err error) {
	defer catchErr(&err)
	ocrKind := pick(row.kind == model.AssetKindImage, model.OCRStatusPending, model.OCRStatusNotApplicable)
	fts := must(ds.reconcileFTSStatements(ctx, row, row.name, body, model.OCRStatus{Kind: ocrKind}))
	stmts := append([]sqlite.Statement{stmt(`UPDATE items SET missing = 0, size = ?, mtime = ?, inode = ?, updated_at = ? WHERE id = ?`, disk.size, disk.mtime, int64(disk.inode), nowMs, row.id), stmt(`UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = 0, thumb_status = ?, body = ? WHERE id = ?`, string(ocrKind), string(model.OCRStatusPending), schema.NullableString(body), row.id), stmt(`DELETE FROM ocr_text WHERE item_id = ?`, row.id)}, fts...)
	_, err = ds.db.Transaction(ctx, stmts)
	return err
}
func (s *LibraryStore) reconcileInsertItem(disk diskFileStat) (err error) {
	defer catchErr(&err)
	info := mustWrap(os.Stat(disk.absPath))("新文件在落库前已不可读（%s）", disk.relPath)
	ext, base := strings.ToLower(filepath.Ext(disk.absPath)), filepath.Base(disk.absPath)
	title, kind := firstNonEmpty(strings.TrimSuffix(base, filepath.Ext(base)), base), model.AssetKindFromFileExt(ext)
	body := mustWrap(ingest.ReadBodyForKind(kind, disk.absPath))("新增文件「%s」正文读取失败，本次对账已中止", disk.relPath)
	item, _ := s.buildFileItemForDB(disk.absPath, base, ext, kind, title, info)
	ds := &dbStore{db: s.db}
	ctx, cancel := dbCtx()
	defer cancel()
	if len(mustWrap(ds.db.Query(ctx, `SELECT 1 FROM items WHERE rel_path = ? AND deleted_at IS NULL LIMIT 1`, disk.relPath))("检查对账新增文件失败（%s）", disk.relPath).Values) > 0 {
		return errReconcileAlreadyIndexed
	}
	saved, e := s.insertItemRecord(ingest.ItemRecordFor(item, "in_place", disk.relPath, title, ext, info, disk.absPath, "", body))
	if e != nil {
		if schema.IsSQLiteRelPathUniqueConstraint(e) {
			return errReconcileAlreadyIndexed
		}
		checkf(e, "新增对账条目失败（%s）", disk.relPath)
	}
	dbID := parseDBID(saved.ID)
	guardf(dbID <= 0, "新增条目的主键无效: %s", saved.ID)
	return ds.reconcileSetInodeBaseline(ctx, dbID, disk)
}
func (d *dbStore) reconcileRows(ctx context.Context) (out []reconcileRow, err error) {
	defer catchErr(&err)
	rows := mustWrap(d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, size, mtime, inode, missing FROM items WHERE deleted_at IS NULL AND storage IN ('in_place', 'managed') AND rel_path IS NOT NULL AND rel_path <> '' ORDER BY id ASC`))("读取对账条目失败")
	out = make([]reconcileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if len(r) >= 9 {
			if id, rel := rowInt(r, 0), rowStr(r, 3); id > 0 && rel != "" {
				out = append(out, reconcileRow{id, model.AssetKind(rowStr(r, 1)), rowStr(r, 2), rel, rowStr(r, 4), rowInt(r, 5), rowInt(r, 6), asInode(r[7]), asBool(r[8])})
			}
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
func (d *dbStore) reconcileRenameItem(ctx context.Context, row reconcileRow, disk diskFileStat, nowMs int64) (err error) {
	defer catchErr(&err)
	base := filepath.Base(filepath.FromSlash(disk.relPath))
	title := firstNonEmpty(strings.TrimSuffix(base, filepath.Ext(base)), base)
	ocr, body := must(d.reconcileOCRState(ctx, row.id)), must(d.queryItemBody(ctx, row.id))
	bodyChanged := false
	if rowContentChanged(row, disk) && model.IsSearchableTextKind(row.kind) {
		if fresh, rErr := ingest.ReadBodyForKind(row.kind, disk.absPath); rErr == nil {
			body, bodyChanged = fresh, true
		}
	}
	fts := must(d.reconcileFTSStatements(ctx, row, title, body, ocr))
	upd := stmt(`UPDATE items SET rel_path = ?, name = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, disk.relPath, title, disk.size, disk.mtime, int64(disk.inode), nowMs, row.id)
	if bodyChanged {
		upd = stmt(`UPDATE items SET rel_path = ?, name = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, disk.relPath, title, schema.NullableString(body), disk.size, disk.mtime, int64(disk.inode), nowMs, row.id)
	}
	_, err = d.db.Transaction(ctx, append([]sqlite.Statement{upd}, fts...))
	return err
}
func (d *dbStore) reconcileFTSStatements(ctx context.Context, row reconcileRow, title, body string, ocr model.OCRStatus) (stmts []sqlite.Statement, err error) {
	defer catchErr(&err)
	rows, e := d.db.Query(ctx, `SELECT IFNULL(note,''), IFNULL(url,''), IFNULL(external_meta,'') FROM items WHERE id = ?`, row.id)
	if e != nil {
		rows = mustWrap(d.db.Query(ctx, `SELECT IFNULL(note,''), IFNULL(url,'') FROM items WHERE id = ?`, row.id))("读取条目备注失败")
	}
	var note, url, extMeta string
	if len(rows.Values) > 0 {
		note, url, extMeta = rowStr(rows.Values[0], 0), rowStr(rows.Values[0], 1), rowStr(rows.Values[0], 2)
	}
	tagRows := mustWrap(d.db.Query(ctx, `SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, row.id))("读取条目标签失败")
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
	return []sqlite.Statement{stmt(`DELETE FROM items_fts WHERE rowid = ?`, row.id), stmt(`INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, row.id, schema.BuildItemFTSBody(item, body))}, nil
}
func (d *dbStore) reconcileOCRState(ctx context.Context, id int64) (st model.OCRStatus, err error) {
	defer catchErr(&err)
	rows := mustWrap(d.db.Query(ctx, `SELECT ocr_status, IFNULL((SELECT text FROM ocr_text WHERE item_id = items.id), '') FROM items WHERE id = ?`, id))("读取条目 OCR 状态失败")
	if len(rows.Values) == 0 {
		return model.OCRStatus{}, nil
	}
	return model.OCRStatus{Kind: model.OCRStatusKind(rowStr(rows.Values[0], 0)), Text: rowStr(rows.Values[0], 1)}, nil
}
func asInode(v any) uint64 {
	if n := rowInt([]any{v}, 0); n > 0 {
		return uint64(n)
	}
	return 0
}
func statInode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}
func asBool(v any) bool { return rowInt([]any{v}, 0) != 0 }
