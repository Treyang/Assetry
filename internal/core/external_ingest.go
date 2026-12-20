package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

func (s *LibraryStore) BridgeStatus() (model.BridgeLibraryStatus, string) {
	if s == nil {
		return model.BridgeLibraryUnmounted, ""
	}
	name := ""
	if s.CurrentLocation != nil {
		name = s.LibraryDisplayName()
	}
	switch {
	case !s.HasActiveLibrary():
		return model.BridgeLibraryUnmounted, name
	case s.IsLibraryDisconnected:
		return model.BridgeLibraryDisconnected, name
	case s.IsLibraryReadOnly:
		return model.BridgeLibraryReadOnly, name
	default:
		return model.BridgeLibraryReady, name
	}
}

type externalSyncOutcome string

const (
	externalOutcomeInserted externalSyncOutcome = "inserted"
	externalOutcomeUpdated  externalSyncOutcome = "updated"
	externalOutcomeSkipped  externalSyncOutcome = "skipped"
	externalOutcomeFailed   externalSyncOutcome = "failed"
)

func (s *LibraryStore) requireExternalState(writable bool) error {
	if !s.HasActiveLibrary() {
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if s.IsLibraryDisconnected {
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if writable && s.IsLibraryReadOnly {
		return model.ExternalErrorf(model.ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	}
	if s.db == nil {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立")
	}
	return nil
}

func (s *LibraryStore) requireExternalWritable() error { return s.requireExternalState(true) }
func (s *LibraryStore) requireExternalReadable() error { return s.requireExternalState(false) }

func (s *LibraryStore) IngestExternalClip(in model.ExternalClipInput) (model.AssetItem, error) {
	if err := s.requireExternalWritable(); err != nil {
		return model.AssetItem{}, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "link":
		return s.insertExternalClipLinkContext(context.Background(), in)
	case "note":
		return s.insertExternalClipNoteContext(context.Background(), in)
	case "image":
		if len(in.ImageBytes) == 0 {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
		}
		return s.insertExternalClipImage(in)
	default:
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}

func (s *LibraryStore) insertExternalClipImage(in model.ExternalClipInput) (model.AssetItem, error) {
	ext, ok := ingest.NormalizeImageExt(filepath.Ext(in.FileName), in.ImageBytes)
	if !ok {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	imageURL, err := ingest.NormalizeExternalHTTPURL(in.URL)
	if err != nil {
		return model.AssetItem{}, err
	}
	sourceURL, err := ingest.NormalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return model.AssetItem{}, err
	}
	title := ingest.CleanExternalTitle(in.Title)
	saved, err := s.storeExternalImage(externalImageWrite{
		Bytes: in.ImageBytes, FileName: in.FileName, Ext: ext, Title: title, Note: in.Note,
		URLColumn: firstNonEmpty(sourceURL, imageURL), Source: model.ExternalSourceBrowserClip,
		Meta: map[string]any{"kind": "image", "url": imageURL, "source_url": sourceURL, "title": title},
	})
	if err != nil {
		return model.AssetItem{}, err
	}
	s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

type externalImageWrite struct {
	Bytes                                                     []byte
	FileName, Ext, Title, Note, URLColumn, Source, ExternalID string
	Tags                                                      []string
	Meta                                                      map[string]any
}

func (s *LibraryStore) storeExternalImage(in externalImageWrite) (model.AssetItem, error) {
	if s.CurrentLocation == nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库，无法写入图片")
	}
	loc, rawName := *s.CurrentLocation, ingest.SanitizeExternalFileName(in.FileName, in.Ext)
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", s.nowFn().UnixNano(), ingest.NextExternalTempSeq()))
	if err := libfs.WriteBytesToTemp(in.Bytes, tmpPath); err != nil {
		return model.AssetItem{}, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	var targetName, targetPath, relPath, mountUID string
	var mountID int64
	var err error
	if s.hubMode {
		coll, ok := s.CollectionsMount()
		if !ok || coll.State != model.MountStateOnline || !coll.Capability.CanWrite() {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, model.ExternalErrorf(model.ExternalErrorReadOnly, "内置收藏夹媒体目录不可用或只读，无法保存外部图片"))
		}
		if targetName, err = libfs.PlaceStagedFileIntoDir(coll.RootPath, tmpPath, rawName); err != nil {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交收藏夹图片失败: %w", err))
		}
		targetPath, relPath, mountID, mountUID = filepath.Join(coll.RootPath, targetName), targetName, coll.ID, coll.UID
	} else {
		if targetName, err = libfs.PlaceStagedFile(loc, tmpPath, rawName); err != nil {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
		}
		targetPath, relPath = filepath.Join(loc.FilesDirPath(), targetName), filepath.ToSlash(filepath.Join(libfs.FilesDirName, targetName))
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		return model.AssetItem{}, libfs.RemoveResidual(targetPath, fmt.Errorf("读取刚写入的图片失败: %w", err))
	}
	title := firstNonEmpty(ingest.CleanExternalTitle(in.Title), ingest.CleanExternalTitle(strings.TrimSuffix(targetName, filepath.Ext(targetName))))
	item, err := s.buildFileItemForDB(targetPath, targetName, in.Ext, model.AssetKindImage, title, info)
	if err != nil {
		return model.AssetItem{}, libfs.RemoveResidual(targetPath, err)
	}
	if in.Note != "" {
		item.Note = in.Note
	}
	if len(in.Tags) > 0 {
		item.Tags = append([]string(nil), in.Tags...)
	}
	item.SourceURL = in.URLColumn
	if s.hubMode {
		item.MountID, item.MountUID, item.Space, item.AssetTier = mountID, mountUID, model.ItemSpaceCollection, ""
	}
	sum := sha256.Sum256(in.Bytes)
	rec := ingest.ItemRecordFor(item, "managed", relPath, title, in.Ext, info, "", in.URLColumn, "")
	rec.Sha256 = hex.EncodeToString(sum[:])
	meta := in.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	meta["filename"] = targetName
	metaJSON, err := model.EncodeExternalMeta(meta)
	if err != nil {
		return model.AssetItem{}, libfs.RemoveResidual(targetPath, err)
	}
	saved, err := s.insertExternalRecord(rec, in.Source, in.ExternalID, metaJSON)
	if err != nil {
		return model.AssetItem{}, libfs.RemoveResidual(targetPath, err)
	}
	return saved, nil
}

func (s *LibraryStore) insertExternalRecord(rec ingest.ItemRecord, source, externalID, metaJSON string) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertExternalRecordContext(ctx, rec, source, externalID, metaJSON)
}

func (s *LibraryStore) insertExternalRecordContext(ctx context.Context, rec ingest.ItemRecord, source, externalID, metaJSON string) (model.AssetItem, error) {
	if s.db == nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立，无法入库")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ingestCommitTimeout)
		defer cancel()
	}
	if s.hubMode {
		rec.Item.Space, rec.Item.AssetTier = model.ItemSpaceCollection, ""
		if rec.RelPath != "" && rec.Item.MountID == 0 {
			if coll, ok := s.CollectionsMount(); ok {
				rec.Item.MountID, rec.Item.MountUID = coll.ID, coll.UID
			}
		}
	}
	saved, err := s.newDBStore().insertExternalItem(ctx, rec, source, externalID, metaJSON)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}

func (d *dbStore) insertExternalItem(ctx context.Context, rec ingest.ItemRecord, source, externalID, metaJSON string) (model.AssetItem, error) {
	uid, mountIDArg, space, tierArg, tierLocked := normalizeInsertV4Fields(rec.Item)
	stmts := appendInsertPostStmts([]sqlite.Statement{{
		SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, external_source, external_id, external_meta, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{
			string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext),
			rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note),
			rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(), string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts,
			string(itemThumbStatusForInsert(rec.Item)), schema.NullableString(source), schema.NullableString(externalID), schema.NullableString(metaJSON), uid, mountIDArg, string(space), tierArg, tierLocked,
		},
	}}, rec)
	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("写入外部条目与索引失败: %w", err)
	}
	rec.Item.ID, rec.Item.UID, rec.Item.Storage, rec.Item.RelativePath, rec.Item.Sha256, rec.Item.Space = dbItemID(results[0].LastInsertID), uid, rec.Storage, rec.RelPath, rec.Sha256, space
	if rec.Item.MountID > 0 && rec.Item.MountUID == "" && d.mounts != nil {
		if m, ok := d.mounts[rec.Item.MountID]; ok {
			rec.Item.MountUID = m.UID
		}
	}
	rec.Item.ExternalSource, rec.Item.ExternalID = source, externalID
	rec.Item.MediaIndex, rec.Item.HasExternalVideo = model.ExternalMediaFacts(externalID, metaJSON)
	model.AttachExternalMetaFacts(&rec.Item, metaJSON)
	return rec.Item, nil
}

func dedupNonEmpty(list []string) []string {
	out, seen := make([]string, 0, len(list)), make(map[string]bool, len(list))
	for _, s := range list {
		if s != "" && !seen[s] {
			seen[s], out = true, append(out, s)
		}
	}
	return out
}

func (s *LibraryStore) ExistingXBookmarkTweetIDs(tweetIDs []string) ([]string, error) {
	if err := s.requireExternalReadable(); err != nil {
		return nil, err
	}
	ids := dedupNonEmpty(tweetIDs)
	if len(ids) == 0 {
		return []string{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	existing := make(map[string]bool, len(ids))
	rows, err := s.queryExternalRows(ctx, model.ExternalSourceXBookmark, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		existing[r.externalID] = true
	}
	firstIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if !existing[id] {
			firstIDs = append(firstIDs, id+"#0")
		}
	}
	firstRows, err := s.queryExternalRows(ctx, model.ExternalSourceXBookmark, firstIDs)
	if err != nil {
		return nil, err
	}
	mediaTotals := make(map[string]int)
	for _, r := range firstRows {
		tid := strings.TrimSuffix(r.externalID, "#0")
		if r.kind == string(model.AssetKindLink) {
			existing[tid] = true
		} else if r.kind == string(model.AssetKindImage) {
			mediaTotals[tid] = ingest.ExternalMediaTotal(r.metaJSON)
		}
	}
	var required []string
	for tid, total := range mediaTotals {
		for i := 0; i < total; i++ {
			required = append(required, fmt.Sprintf("%s#%d", tid, i))
		}
	}
	present := make(map[string]bool, len(required))
	if imgRows, err := s.queryExternalRows(ctx, model.ExternalSourceXBookmark, required); err != nil {
		return nil, err
	} else {
		for _, r := range imgRows {
			present[r.externalID] = true
		}
	}
	for tid, total := range mediaTotals {
		ok := true
		for i := 0; i < total; i++ {
			if !present[fmt.Sprintf("%s#%d", tid, i)] {
				ok = false
				break
			}
		}
		if ok {
			existing[tid] = true
		}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if existing[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *LibraryStore) ExistingExternalIDs(source string, externalIDs []string) ([]string, error) {
	if err := s.requireExternalReadable(); err != nil {
		return nil, err
	}
	cleanSource := strings.TrimSpace(source)
	if cleanSource == "" {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "缺少外部来源标识")
	}
	ids := dedupNonEmpty(externalIDs)
	if len(ids) == 0 {
		return []string{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.queryExternalRows(ctx, cleanSource, ids)
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(rows))
	for _, r := range rows {
		present[r.externalID] = true
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if present[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

type externalRow struct{ externalID, kind, metaJSON string }

func (s *LibraryStore) queryExternalRows(ctx context.Context, source string, externalIDs []string) ([]externalRow, error) {
	if len(externalIDs) == 0 {
		return nil, nil
	}
	out := make([]externalRow, 0, len(externalIDs))
	for start := 0; start < len(externalIDs); start += 200 {
		chunk := externalIDs[start:min(start+200, len(externalIDs))]
		ph, args := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ","), make([]any, 0, len(chunk)+1)
		args = append(args, source)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(ctx, `SELECT external_id, kind, COALESCE(external_meta, '') FROM items WHERE external_source = ? AND external_id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询已归档外部条目失败: %w", err)
		}
		for _, r := range rows.Values {
			if len(r) >= 3 {
				out = append(out, externalRow{rowStr(r, 0), rowStr(r, 1), rowStr(r, 2)})
			}
		}
	}
	return out, nil
}

func (s *LibraryStore) SyncExternalXBookmarks(batch model.ExternalSyncBatch) (model.ExternalSyncReport, error) {
	report := model.ExternalSyncReport{Errors: []model.ExternalSyncItemError{}}
	if err := s.requireExternalWritable(); err != nil {
		return report, err
	}
	source := firstNonEmpty(strings.TrimSpace(batch.Source), model.ExternalSourceXBookmark)
	if source != model.ExternalSourceXBookmark {
		return report, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source)
	}
	for i, item := range batch.Items {
		if batch.Ctx != nil && batch.Ctx.Err() != nil {
			for _, rest := range batch.Items[i:] {
				report.Failed++
				report.Errors = append(report.Errors, model.ExternalSyncItemError{ExternalID: rest.ExternalID, Message: firstNonEmpty(rest.PrepareError, model.ExternalSyncDeadlineMessage)})
			}
			break
		}
		outcome, msg, err := s.syncExternalXItem(item, batch, source)
		if err != nil {
			if isFatalExternalDatabaseError(err) {
				return report, err
			}
			report.Failed++
			report.Errors = append(report.Errors, model.ExternalSyncItemError{ExternalID: item.ExternalID, Message: err.Error()})
			continue
		}
		switch outcome {
		case externalOutcomeInserted:
			report.Inserted++
		case externalOutcomeUpdated:
			report.Updated++
		case externalOutcomeSkipped:
			report.Skipped++
		default:
			report.Failed++
			report.Errors = append(report.Errors, model.ExternalSyncItemError{ExternalID: item.ExternalID, Message: msg})
		}
	}
	return report, nil
}

func (s *LibraryStore) syncExternalXItem(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source string) (externalSyncOutcome, string, error) {
	if item.PrepareError != "" {
		return externalOutcomeFailed, item.PrepareError, nil
	}
	externalID := strings.TrimSpace(item.ExternalID)
	if externalID == "" {
		return externalOutcomeFailed, "条目缺少 external_id", nil
	}
	tags := ingest.NormalizeExternalTags(ingest.EffectiveExternalTags(item.Tags, batch.Tags))
	existing, found, err := s.findExternalItem(source, externalID)
	if err != nil {
		return externalOutcomeFailed, "", err
	}
	if found {
		if existing.DeletedAt {
			return externalOutcomeSkipped, "", nil
		}
		missing := ingest.MissingExternalTags(existing.Tags, tags)
		if len(missing) == 0 {
			return externalOutcomeSkipped, "", nil
		}
		if err := s.appendExternalTags(existing.ID, missing); err != nil {
			return externalOutcomeFailed, "", err
		}
		s.applyExternalTagsToMemory(existing.ID, missing)
		return externalOutcomeUpdated, "", nil
	}
	switch strings.ToLower(strings.TrimSpace(item.Kind)) {
	case "image":
		if item.Image == nil || len(item.Image.Bytes) == 0 {
			return externalOutcomeFailed, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡", nil
		}
		ext, ok := ingest.NormalizeImageExt(filepath.Ext(item.Image.FileName), item.Image.Bytes)
		if !ok {
			return externalOutcomeFailed, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）", nil
		}
		urlColumn, urlErr := ingest.NormalizeExternalHTTPURL(item.URL)
		if urlErr != nil {
			return externalOutcomeFailed, urlErr.Error(), nil
		}
		imageTitle := strings.TrimSuffix(ingest.CleanExternalTitle(item.Name), filepath.Ext(item.Name))
		if imageTitle == "" || model.IsAutoGeneratedXTitle(item.Name) {
			imageTitle = firstNonEmpty(model.GeneratedXPostTitle(item, item.Image.AltText), imageTitle)
		}
		if _, err := s.storeExternalImage(externalImageWrite{
			Bytes: item.Image.Bytes, FileName: item.Image.FileName, Ext: ext, Title: imageTitle, Note: item.Note,
			Tags: tags, URLColumn: urlColumn, Source: source, ExternalID: externalID,
			Meta: ingest.BuildXBookmarkMeta(item, batch.FolderName, item.Image.URL, item.Image.AltText),
		}); err != nil {
			return externalOutcomeFailed, "", err
		}
		return externalOutcomeInserted, "", nil
	case "link":
		return s.insertExternalBuilt(source, externalID, func() (ingest.ItemRecord, string, error) {
			return ingest.BuildExternalXLinkRecord(item, batch, source, tags, s.nowFn())
		})
	case "note":
		return s.insertExternalBuilt(source, externalID, func() (ingest.ItemRecord, string, error) {
			return ingest.BuildExternalXNoteRecord(item, batch, source, tags, s.nowFn())
		})
	default:
		return externalOutcomeFailed, fmt.Sprintf("不支持的条目类型: %q（只支持 image / link / note）", item.Kind), nil
	}
}

func (s *LibraryStore) insertExternalBuilt(source, externalID string, build func() (ingest.ItemRecord, string, error)) (externalSyncOutcome, string, error) {
	rec, meta, err := build()
	if err != nil {
		return externalOutcomeFailed, err.Error(), nil
	}
	if _, err := s.insertExternalRecord(rec, source, externalID, meta); err != nil {
		return externalOutcomeFailed, "", err
	}
	return externalOutcomeInserted, "", nil
}

type existingExternalItem struct {
	ID        int64
	Tags      []string
	DeletedAt bool
}

func (s *LibraryStore) findExternalItem(source, externalID string) (existingExternalItem, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT id, deleted_at FROM items WHERE external_source = ? AND external_id = ? ORDER BY (deleted_at IS NOT NULL) ASC, id ASC LIMIT 1`, source, externalID)
	if err != nil {
		return existingExternalItem{}, false, fmt.Errorf("查询已同步条目失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return existingExternalItem{}, false, nil
	}
	id := rowInt(rows.Values[0], 0)
	if id <= 0 {
		return existingExternalItem{}, false, fmt.Errorf("已同步条目的主键异常: %v", rows.Values[0][0])
	}
	found := existingExternalItem{ID: id, DeletedAt: len(rows.Values[0]) > 1 && rows.Values[0][1] != nil}
	tagRows, err := s.db.Query(ctx, `SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, id)
	if err != nil {
		return existingExternalItem{}, false, fmt.Errorf("读取已同步条目标签失败: %w", err)
	}
	for _, r := range tagRows.Values {
		if name := rowStr(r, 0); name != "" {
			found.Tags = append(found.Tags, name)
		}
	}
	return found, true, nil
}

func (s *LibraryStore) appendExternalTags(itemID int64, tags []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ftsRows, err := s.db.Query(ctx, `SELECT COALESCE(body, '') FROM items_fts WHERE rowid = ?`, itemID)
	if err != nil {
		return fmt.Errorf("读取条目搜索索引失败: %w", err)
	}
	existingFTS := ""
	if len(ftsRows.Values) > 0 {
		existingFTS = rowStr(ftsRows.Values[0], 0)
	}
	newFTS := strings.TrimSpace(existingFTS + " " + schema.TokenizeForFTS(strings.Join(tags, " ")))
	stmts := make([]sqlite.Statement, 0, len(tags)*2+3)
	for _, tag := range tags {
		stmts = append(stmts,
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}},
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT ?, id FROM tags WHERE name = ?`, Args: []any{itemID, tag}},
		)
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `UPDATE items SET updated_at = ? WHERE id = ?`, Args: []any{s.nowFn().UnixMilli(), itemID}},
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{itemID}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{itemID, newFTS}},
	)
	_, err = s.db.Transaction(ctx, stmts)
	return err
}

func (s *LibraryStore) applyExternalTagsToMemory(itemID int64, tags []string) {
	if idx := s.findItemIndex(dbItemID(itemID)); idx >= 0 {
		for _, tag := range tags {
			if !hasTagFold(s.baseItems[idx].Tags, tag) {
				s.baseItems[idx].Tags = append(s.baseItems[idx].Tags, tag)
			}
		}
		s.baseItems[idx].UpdatedAt = s.nowFn()
	}
	s.invalidateSearchCache()
}

func isFatalExternalDatabaseError(err error) bool {
	if err == nil {
		return false
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		return externalErr.Kind == model.ExternalErrorDatabase
	}
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code != 19
}
