package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// BridgeStatus 返回桥接服务需要的库状态与展示名；返回值不含绝对路径。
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

// externalSyncOutcome 是单条同步的处理结论。
type externalSyncOutcome string

const (
	externalOutcomeInserted externalSyncOutcome = "inserted"
	externalOutcomeUpdated  externalSyncOutcome = "updated"
	externalOutcomeSkipped  externalSyncOutcome = "skipped"
	externalOutcomeFailed   externalSyncOutcome = "failed"
)

// requireExternalWritable 校验外部写入前的库状态；只读/未挂载/失联分别给出明确业务错误。
func (s *LibraryStore) requireExternalWritable() error {
	if !s.HasActiveLibrary() {
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if s.IsLibraryDisconnected {
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if s.IsLibraryReadOnly {
		return model.ExternalErrorf(model.ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	}
	if s.db == nil {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立，无法写入条目")
	}
	return nil
}

// requireExternalReadable 校验只读查询前的库状态：只读库照常可查。
func (s *LibraryStore) requireExternalReadable() error {
	if !s.HasActiveLibrary() {
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if s.IsLibraryDisconnected {
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if s.db == nil {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立，无法查询")
	}
	return nil
}

// IngestExternalClip 把浏览器扩展提交的链接 / 笔记片段 / 图片入库。
// 图片必须带真实字节；只给图片地址时返回 ExternalErrorImageBytesRequired，绝不自行下载或建空卡。
func (s *LibraryStore) IngestExternalClip(in model.ExternalClipInput) (model.AssetItem, error) {
	if err := s.requireExternalWritable(); err != nil {
		return model.AssetItem{}, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "link":
		return s.insertExternalClipLink(in)
	case "note":
		return s.insertExternalClipNote(in)
	case "image":
		if len(in.ImageBytes) == 0 {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
		}
		return s.insertExternalClipImage(in)
	default:
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}

// insertExternalClipLink 落一条 browser_clip 链接卡片。
func (s *LibraryStore) insertExternalClipLink(in model.ExternalClipInput) (model.AssetItem, error) {
	return s.insertExternalClipLinkContext(context.Background(), in)
}

// insertExternalClipNote 落一条 browser_clip 笔记片段（正文进 body，备注进 note 列）。
func (s *LibraryStore) insertExternalClipNote(in model.ExternalClipInput) (model.AssetItem, error) {
	return s.insertExternalClipNoteContext(context.Background(), in)
}

// insertExternalClipImage 把图片字节独占落位到库内 files/，再落一条 browser_clip 图片卡片。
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
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = imageURL
	}
	title := ingest.CleanExternalTitle(in.Title)
	saved, err := s.storeExternalImage(externalImageWrite{
		Bytes:      in.ImageBytes,
		FileName:   in.FileName,
		Ext:        ext,
		Title:      title,
		Note:       in.Note,
		URLColumn:  urlColumn,
		Source:     model.ExternalSourceBrowserClip,
		ExternalID: "",
		Meta: map[string]any{
			"kind":       "image",
			"url":        imageURL,
			"source_url": sourceURL,
			"title":      title,
		},
	})
	if err != nil {
		return model.AssetItem{}, err
	}
	s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// externalImageWrite 描述一次外部图片落盘 + 落库。
type externalImageWrite struct {
	Bytes      []byte
	FileName   string
	Ext        string
	Title      string
	Note       string
	Tags       []string
	URLColumn  string
	Source     string
	ExternalID string
	Meta       map[string]any
}

// storeExternalImage 用既有「暂存 → placeStagedFile 独占落位」流程写入库内 files/，
// 写入成功但落库失败时清理刚写的副本，绝不留下孤儿文件。
func (s *LibraryStore) storeExternalImage(in externalImageWrite) (model.AssetItem, error) {
	if s.CurrentLocation == nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库，无法写入图片")
	}
	loc := *s.CurrentLocation
	rawName := ingest.SanitizeExternalFileName(in.FileName, in.Ext)
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", s.nowFn().UnixNano(), ingest.NextExternalTempSeq()))
	if err := libfs.WriteBytesToTemp(in.Bytes, tmpPath); err != nil {
		return model.AssetItem{}, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	var (
		targetName string
		targetPath string
		relPath    string
		mountID    int64
		mountUID   string
		err        error
	)
	if s.hubMode {
		coll, ok := s.CollectionsMount()
		if !ok || coll.State != model.MountStateOnline || !coll.Capability.CanWrite() {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, model.ExternalErrorf(model.ExternalErrorReadOnly, "内置收藏夹媒体目录不可用或只读，无法保存外部图片"))
		}
		targetName, err = libfs.PlaceStagedFileIntoDir(coll.RootPath, tmpPath, rawName)
		if err != nil {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交收藏夹图片失败: %w", err))
		}
		targetPath = filepath.Join(coll.RootPath, targetName)
		relPath = targetName
		mountID = coll.ID
		mountUID = coll.UID
	} else {
		targetName, err = libfs.PlaceStagedFile(loc, tmpPath, rawName)
		if err != nil {
			return model.AssetItem{}, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
		}
		targetPath = filepath.Join(loc.FilesDirPath(), targetName)
		relPath = filepath.ToSlash(filepath.Join(libfs.FilesDirName, targetName))
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return model.AssetItem{}, libfs.RemoveResidual(targetPath, fmt.Errorf("读取刚写入的图片失败: %w", err))
	}
	title := ingest.CleanExternalTitle(in.Title)
	if title == "" {
		title = ingest.CleanExternalTitle(strings.TrimSuffix(targetName, filepath.Ext(targetName)))
	}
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
		item.MountID = mountID
		item.MountUID = mountUID
		item.Space = model.ItemSpaceCollection
		item.AssetTier = ""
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

// insertExternalRecord 落库并同步内存视图（新条目置顶、版本号递增、搜索缓存失效）。
func (s *LibraryStore) insertExternalRecord(rec ingest.ItemRecord, source, externalID, metaJSON string) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertExternalRecordContext(ctx, rec, source, externalID, metaJSON)
}

// insertExternalRecordContext 在给定上下文与超时内落库并同步内存视图。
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
		rec.Item.Space = model.ItemSpaceCollection
		rec.Item.AssetTier = ""
		if rec.RelPath != "" && rec.Item.MountID == 0 {
			if coll, ok := s.CollectionsMount(); ok {
				rec.Item.MountID = coll.ID
				rec.Item.MountUID = coll.UID
			}
		}
	}
	ds := s.newDBStore()
	saved, err := ds.insertExternalItem(ctx, rec, source, externalID, metaJSON)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	// AI 已开启且配置合法时，新收藏夹组卡立即入队等后台异步出标题；未开启时这里是纯空操作。
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}

// insertExternalItem 在单个事务里写入含 external_* 列与 014 V4 空间/挂载列的条目、标签、OCR 正文与 FTS 行。
func (d *dbStore) insertExternalItem(ctx context.Context, rec ingest.ItemRecord, source, externalID, metaJSON string) (model.AssetItem, error) {
	uid := rec.Item.UID
	if norm, ok := identity.ParseULID(uid); ok {
		uid = norm
	} else {
		uid = identity.NewULID(rec.Item.CreatedAt)
	}
	var mountIDArg any
	if rec.Item.MountID > 0 {
		mountIDArg = rec.Item.MountID
	}
	space := rec.Item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	var tierArg any
	if rec.Item.AssetTier == model.AssetTierAsset || rec.Item.AssetTier == model.AssetTierSource {
		tierArg = string(rec.Item.AssetTier)
	}
	tierLocked := 0
	if rec.Item.TierLocked {
		tierLocked = 1
	}
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, external_source, external_id, external_meta, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{
				string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext),
				rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note),
				rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(),
				string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts,
				string(itemThumbStatusForInsert(rec.Item)),
				schema.NullableString(source), schema.NullableString(externalID), schema.NullableString(metaJSON), uid,
				mountIDArg, string(space), tierArg, tierLocked,
			}},
	}

	tags := append([]string(nil), rec.Item.Tags...)
	sort.Strings(tags)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO tags(name) VALUES (?)`,
			Args: []any{tag},
		})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id)
SELECT (SELECT MAX(id) FROM items), (SELECT id FROM tags WHERE name = ?)`,
			Args: []any{tag},
		})
	}
	if rec.Item.OCR.Kind == model.OCRStatusReady && rec.OCRText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`,
			Args: []any{rec.OCRText},
		})
	}
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
		Args: []any{schema.BuildItemFTSBody(rec.Item, rec.Body)},
	})

	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("写入外部条目与索引失败: %w", err)
	}
	rec.Item.ID = dbItemID(results[0].LastInsertID)
	rec.Item.UID = uid
	rec.Item.Storage = rec.Storage
	rec.Item.RelativePath = rec.RelPath
	rec.Item.Sha256 = rec.Sha256
	rec.Item.Space = space
	if rec.Item.MountID > 0 && rec.Item.MountUID == "" && d.mounts != nil {
		if m, ok := d.mounts[rec.Item.MountID]; ok {
			rec.Item.MountUID = m.UID
		}
	}
	rec.Item.ExternalSource = source
	// 刚入库就在内存里带上与重启加载完全一致的媒体与帖子内容事实，避免「同步后」与「重开后」两个世界
	rec.Item.ExternalID = externalID
	rec.Item.MediaIndex, rec.Item.HasExternalVideo = model.ExternalMediaFacts(externalID, metaJSON)
	model.AttachExternalMetaFacts(&rec.Item, metaJSON)
	return rec.Item, nil
}

// ExistingXBookmarkTweetIDs 返回给定的推文 ID 里「已完整归档」的那部分（保持入参顺序）。
// 口径：
//   - 纯文字推文：external_id=<tid> 存在；
//   - 视频/GIF 推文：external_id=<tid>#0 且 kind=link；
//   - 图片推文：<tid>#0 … <tid>#(media_total-1) 全部存在（media_total 记在每张图的 external_meta）。
//
// 软删除的行也算已存在：用户删掉的书签卡视为已处理过，再次同步不会重新建卡，
// 想重新收回来要先撤回删除（否则会与唯一索引冲突、撤回失败）。
func (s *LibraryStore) ExistingXBookmarkTweetIDs(tweetIDs []string) ([]string, error) {
	if err := s.requireExternalReadable(); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(tweetIDs))
	seen := make(map[string]bool, len(tweetIDs))
	for _, id := range tweetIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return []string{}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	existing := make(map[string]bool, len(ids))
	rows, err := s.queryExternalRows(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		existing[row.externalID] = true
	}

	firstImageIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if existing[id] {
			continue
		}
		firstImageIDs = append(firstImageIDs, id+"#0")
	}
	firstRows, err := s.queryExternalRows(ctx, firstImageIDs)
	if err != nil {
		return nil, err
	}
	mediaTotals := make(map[string]int)
	for _, row := range firstRows {
		tweetID := strings.TrimSuffix(row.externalID, "#0")
		if row.kind == string(model.AssetKindLink) {
			existing[tweetID] = true
			continue
		}
		if row.kind != string(model.AssetKindImage) {
			continue
		}
		mediaTotals[tweetID] = ingest.ExternalMediaTotal(row.metaJSON)
	}

	var required []string
	tweetOfRequired := make(map[string]string)
	for tweetID, total := range mediaTotals {
		for i := 0; i < total; i++ {
			id := fmt.Sprintf("%s#%d", tweetID, i)
			required = append(required, id)
			tweetOfRequired[id] = tweetID
		}
	}
	presentImages := make(map[string]bool, len(required))
	if len(required) > 0 {
		imageRows, err := s.queryExternalRows(ctx, required)
		if err != nil {
			return nil, err
		}
		for _, row := range imageRows {
			presentImages[row.externalID] = true
		}
	}
	for tweetID, total := range mediaTotals {
		complete := true
		for i := 0; i < total; i++ {
			if !presentImages[fmt.Sprintf("%s#%d", tweetID, i)] {
				complete = false
				break
			}
		}
		if complete {
			existing[tweetID] = true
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

// ExistingExternalIDs 返回给定 external_id 里已存在的那部分（含软删除行），保持入参顺序。
// 供桥接层在代下载大图前先去重：用户删掉的书签卡同样算已存在，不再重复下载。
func (s *LibraryStore) ExistingExternalIDs(source string, externalIDs []string) ([]string, error) {
	if err := s.requireExternalReadable(); err != nil {
		return nil, err
	}
	cleanSource := strings.TrimSpace(source)
	if cleanSource == "" {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "缺少外部来源标识")
	}
	ids := make([]string, 0, len(externalIDs))
	seen := make(map[string]bool, len(externalIDs))
	for _, id := range externalIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return []string{}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	present := make(map[string]bool, len(ids))
	const chunkSize = 200
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		chunk := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, cleanSource)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(ctx,
			`SELECT external_id FROM items WHERE external_source = ? AND external_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询已存在的外部条目失败: %w", err)
		}
		for _, row := range rows.Values {
			if len(row) == 0 {
				continue
			}
			if id, ok := row[0].(string); ok {
				present[id] = true
			}
		}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if present[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// externalRow 是 check 查询需要的最小行投影。
type externalRow struct {
	externalID string
	kind       string
	metaJSON   string
}

// queryExternalRows 分块查询 x_bookmark 外部条目；软删除的行也一并返回（见 ExistingXBookmarkTweetIDs 口径）。
func (s *LibraryStore) queryExternalRows(ctx context.Context, externalIDs []string) ([]externalRow, error) {
	if len(externalIDs) == 0 {
		return nil, nil
	}
	const chunkSize = 200
	out := make([]externalRow, 0, len(externalIDs))
	for start := 0; start < len(externalIDs); start += chunkSize {
		end := min(start+chunkSize, len(externalIDs))
		chunk := externalIDs[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, model.ExternalSourceXBookmark)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(ctx,
			`SELECT external_id, kind, COALESCE(external_meta, '') FROM items
WHERE external_source = ? AND external_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询已归档推文失败: %w", err)
		}
		for _, row := range rows.Values {
			if len(row) < 3 {
				continue
			}
			externalID, _ := row[0].(string)
			kind, _ := row[1].(string)
			metaJSON, _ := row[2].(string)
			out = append(out, externalRow{externalID: externalID, kind: kind, metaJSON: metaJSON})
		}
	}
	return out, nil
}

// SyncExternalXBookmarks 幂等写入一批 X 书签卡片：
// 新条目入库；已存在的条目只补缺失标签（补了算 updated，否则 skipped），绝不覆盖用户改过的名称与备注。
func (s *LibraryStore) SyncExternalXBookmarks(batch model.ExternalSyncBatch) (model.ExternalSyncReport, error) {
	report := model.ExternalSyncReport{Errors: []model.ExternalSyncItemError{}}
	if err := s.requireExternalWritable(); err != nil {
		return report, err
	}
	source := strings.TrimSpace(batch.Source)
	if source == "" {
		source = model.ExternalSourceXBookmark
	}
	if source != model.ExternalSourceXBookmark {
		return report, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source)
	}

	for index, item := range batch.Items {
		// 截止时间到了就不再开始新条目。每条各自一个事务，停在条目之间不会写一半：
		// 已写入的照实计数，剩下的计 failed（原本就失败的保留自己的原因），扩展重发是幂等的。
		if batch.Ctx != nil && batch.Ctx.Err() != nil {
			for _, rest := range batch.Items[index:] {
				message := rest.PrepareError
				if message == "" {
					message = model.ExternalSyncDeadlineMessage
				}
				report.Failed++
				report.Errors = append(report.Errors, model.ExternalSyncItemError{ExternalID: rest.ExternalID, Message: message})
			}
			break
		}
		outcome, message, err := s.syncExternalXItem(item, batch, source)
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
			report.Errors = append(report.Errors, model.ExternalSyncItemError{ExternalID: item.ExternalID, Message: message})
		}
	}
	return report, nil
}

// syncExternalXItem 处理单条推文卡片；返回的第三个值非 nil 表示数据库级错误（整批中止）。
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
		// 用户删掉的书签卡视为已处理过：计 skipped，不补标签、不改那一行，
		// 否则会与唯一索引冲突、让撤回删除失败。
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

	kind := strings.ToLower(strings.TrimSpace(item.Kind))
	switch kind {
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
		baseTitle := strings.TrimSuffix(ingest.CleanExternalTitle(item.Name), filepath.Ext(item.Name))
		imageTitle := baseTitle
		if baseTitle == "" || model.IsAutoGeneratedXTitle(item.Name) {
			if summary := model.GeneratedXPostTitle(item, item.Image.AltText); summary != "" {
				imageTitle = summary
			}
		}
		_, writeErr := s.storeExternalImage(externalImageWrite{
			Bytes:      item.Image.Bytes,
			FileName:   item.Image.FileName,
			Ext:        ext,
			Title:      imageTitle,
			Note:       item.Note,
			Tags:       tags,
			URLColumn:  urlColumn,
			Source:     source,
			ExternalID: externalID,
			Meta:       ingest.BuildXBookmarkMeta(item, batch.FolderName, item.Image.URL, item.Image.AltText),
		})
		if writeErr != nil {
			return externalOutcomeFailed, "", writeErr
		}
		return externalOutcomeInserted, "", nil

	case "link":
		return s.insertExternalXLink(item, batch, source, externalID, tags)
	case "note":
		return s.insertExternalXNote(item, batch, source, externalID, tags)
	default:
		return externalOutcomeFailed, fmt.Sprintf("不支持的条目类型: %q（只支持 image / link / note）", item.Kind), nil
	}
}

// insertExternalXLink 落视频 / GIF 推文的链接卡片（封面与原视频地址进 external_meta）。
func (s *LibraryStore) insertExternalXLink(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source, externalID string, tags []string) (externalSyncOutcome, string, error) {
	rec, meta, err := ingest.BuildExternalXLinkRecord(item, batch, source, tags, s.nowFn())
	if err != nil {
		return externalOutcomeFailed, err.Error(), nil
	}
	if _, err := s.insertExternalRecord(rec, source, externalID, meta); err != nil {
		return externalOutcomeFailed, "", err
	}
	return externalOutcomeInserted, "", nil
}

// insertExternalXNote 落纯文字推文卡片（正文进 body，note 列留空）。
func (s *LibraryStore) insertExternalXNote(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source, externalID string, tags []string) (externalSyncOutcome, string, error) {
	rec, meta, err := ingest.BuildExternalXNoteRecord(item, batch, source, tags, s.nowFn())
	if err != nil {
		return externalOutcomeFailed, err.Error(), nil
	}
	if _, err := s.insertExternalRecord(rec, source, externalID, meta); err != nil {
		return externalOutcomeFailed, "", err
	}
	return externalOutcomeInserted, "", nil
}

// existingExternalItem 描述一条已同步过的外部条目。
type existingExternalItem struct {
	ID        int64
	Tags      []string
	DeletedAt bool
}

// findExternalItem 按 (source, external_id) 查找已同步过的条目及其现有标签。
// 软删除的行也会被找到并标记 DeletedAt：再次同步时计 skipped，绝不重建、也不改那一行。
func (s *LibraryStore) findExternalItem(source, externalID string) (existingExternalItem, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT id, deleted_at FROM items WHERE external_source = ? AND external_id = ? ORDER BY (deleted_at IS NOT NULL) ASC, id ASC LIMIT 1`, source, externalID)
	if err != nil {
		return existingExternalItem{}, false, fmt.Errorf("查询已同步条目失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return existingExternalItem{}, false, nil
	}
	id, ok := rows.Values[0][0].(int64)
	if !ok || id <= 0 {
		return existingExternalItem{}, false, fmt.Errorf("已同步条目的主键异常: %v", rows.Values[0][0])
	}
	found := existingExternalItem{ID: id}
	if len(rows.Values[0]) > 1 {
		found.DeletedAt = rows.Values[0][1] != nil
	}
	tagRows, err := s.db.Query(ctx,
		`SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, id)
	if err != nil {
		return existingExternalItem{}, false, fmt.Errorf("读取已同步条目标签失败: %w", err)
	}
	tags := make([]string, 0, len(tagRows.Values))
	for _, row := range tagRows.Values {
		if len(row) == 0 {
			continue
		}
		if name, ok := row[0].(string); ok {
			tags = append(tags, name)
		}
	}
	found.Tags = tags
	return found, true, nil
}

// appendExternalTags 只补标签：写 tags / item_tags、刷新 FTS 行与 updated_at，绝不碰名称与备注。
func (s *LibraryStore) appendExternalTags(itemID int64, tags []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ftsRows, err := s.db.Query(ctx, `SELECT COALESCE(body, '') FROM items_fts WHERE rowid = ?`, itemID)
	if err != nil {
		return fmt.Errorf("读取条目搜索索引失败: %w", err)
	}
	existingFTS := ""
	if len(ftsRows.Values) > 0 && len(ftsRows.Values[0]) > 0 {
		if body, ok := ftsRows.Values[0][0].(string); ok {
			existingFTS = body
		}
	}
	newFTS := strings.TrimSpace(existingFTS + " " + schema.TokenizeForFTS(strings.Join(tags, " ")))

	stmts := make([]sqlite.Statement, 0, len(tags)*2+4)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT ?, id FROM tags WHERE name = ?`,
			Args: []any{itemID, tag},
		})
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `UPDATE items SET updated_at = ? WHERE id = ?`, Args: []any{s.nowFn().UnixMilli(), itemID}},
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{itemID}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{itemID, newFTS}},
	)
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("补齐条目标签失败: %w", err)
	}
	return nil
}

// applyExternalTagsToMemory 把补上的标签同步到内存视图，界面立刻可见且搜索缓存失效。
func (s *LibraryStore) applyExternalTagsToMemory(itemID int64, tags []string) {
	id := dbItemID(itemID)
	for i := range s.baseItems {
		if s.baseItems[i].ID != id {
			continue
		}
		for _, tag := range tags {
			duplicate := false
			for _, existing := range s.baseItems[i].Tags {
				if strings.EqualFold(existing, tag) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				s.baseItems[i].Tags = append(s.baseItems[i].Tags, tag)
			}
		}
		s.baseItems[i].UpdatedAt = s.nowFn()
		break
	}
	s.invalidateSearchCache()
}

// isFatalExternalDatabaseError 判断错误是否属于数据库级故障（整批中止，如实报 500），
// 单条内容问题与文件落盘失败不属于此类，只计该条 failed。
func isFatalExternalDatabaseError(err error) bool {
	if err == nil {
		return false
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		return externalErr.Kind == model.ExternalErrorDatabase
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		// 主结果码 19 = SQLITE_CONSTRAINT：唯一索引冲突属于单条问题
		return sqliteErr.Code != 19
	}
	return false
}
