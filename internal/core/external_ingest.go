package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

// 外部来源标识（写入 items.external_source）。
const (
	ExternalSourceBrowserClip = "browser_clip"
	ExternalSourceXBookmark   = "x_bookmark"
)

// ExternalMetaMaxBytes 是 items.external_meta 允许的最大 JSON 字节数。
const ExternalMetaMaxBytes = 16 * 1024

// 外部条目标签约束：单个标签最多 64 字，单条最多 10 个标签。
const (
	ExternalTagMaxRunes  = 64
	ExternalTagsMaxCount = 10
)

// externalTempSeq 让同一纳秒内的多次暂存写入也不会撞名。
var externalTempSeq atomic.Int64

// BridgeLibraryStatus 是桥接服务对外暴露的库状态（只给状态，不含任何路径）。
type BridgeLibraryStatus string

const (
	BridgeLibraryReady        BridgeLibraryStatus = "ready"
	BridgeLibraryUnmounted    BridgeLibraryStatus = "unmounted"
	BridgeLibraryReadOnly     BridgeLibraryStatus = "read_only"
	BridgeLibraryDisconnected BridgeLibraryStatus = "disconnected"
)

// ExternalErrorKind 描述外部入库失败的业务原因，由桥接层映射成对应 HTTP 状态码。
type ExternalErrorKind int

const (
	// ExternalErrorInvalidInput 参数不合法（400）。
	ExternalErrorInvalidInput ExternalErrorKind = iota
	// ExternalErrorUnmounted 尚未挂载资产库（409）。
	ExternalErrorUnmounted
	// ExternalErrorReadOnly 库处于只读保护（423）。
	ExternalErrorReadOnly
	// ExternalErrorDisconnected 库路径失联（503）。
	ExternalErrorDisconnected
	// ExternalErrorImageBytesRequired 图片条目没有图片字节（422）。
	ExternalErrorImageBytesRequired
	// ExternalErrorDatabase 数据库级错误（500）。
	ExternalErrorDatabase
)

// ExternalError 是外部入库路径唯一会返回的错误类型，Message 恒为可直接展示的中文说明。
type ExternalError struct {
	Kind    ExternalErrorKind
	Message string
}

func (e *ExternalError) Error() string { return e.Message }

// externalErrorf 构造一条带业务原因的外部入库错误。
func externalErrorf(kind ExternalErrorKind, format string, args ...any) *ExternalError {
	return &ExternalError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// BridgeStatus 返回桥接服务需要的库状态与展示名；返回值不含绝对路径。
func (s *LibraryStore) BridgeStatus() (BridgeLibraryStatus, string) {
	if s == nil {
		return BridgeLibraryUnmounted, ""
	}
	name := ""
	if s.CurrentLocation != nil {
		name = s.LibraryDisplayName()
	}
	switch {
	case !s.HasActiveLibrary():
		return BridgeLibraryUnmounted, name
	case s.IsLibraryDisconnected:
		return BridgeLibraryDisconnected, name
	case s.IsLibraryReadOnly:
		return BridgeLibraryReadOnly, name
	default:
		return BridgeLibraryReady, name
	}
}

// ExternalClipInput 描述一次来自浏览器扩展的通用收集请求；图片字节由桥接层解码后传入。
type ExternalClipInput struct {
	// Kind 只能是 link / note / image。
	Kind string
	// URL 是链接地址；图片条目里是图片直链。
	URL string
	// SourceURL 是来源网页地址。
	SourceURL string
	// Title 是标题（图片条目可为空，空则用文件名主干）。
	Title string
	// Note 是备注列内容。
	Note string
	// Body 是 note 条目的正文。
	Body string
	// FileName 是图片条目提交的文件名（会被消毒，客户端无法用它指定路径）。
	FileName string
	// ImageBytes 是图片原始字节。
	ImageBytes []byte
}

// ExternalQuotedTweet 是被引用推文的精简信息。
type ExternalQuotedTweet struct {
	URL          string
	AuthorHandle string
	AuthorName   string
	// Text 是被引用推文的正文；旧版本只并入 note、不单独传，可能为空，核心层安全降级处理。
	Text string
}

// ExternalMediaItem 是视频/GIF 等多媒体的精简信息。
type ExternalMediaItem struct {
	Type       string
	PosterURL  string
	VideoURL   string
	DurationMs int64
	Width      int
	Height     int
}

// ExternalImageInput 是一条推文图片的原始数据。
type ExternalImageInput struct {
	URL         string
	FallbackURL string
	MIMEType    string
	FileName    string
	AltText     string
	Size        int64
	Width       int
	Height      int
	// Bytes 是桥接层解码后的图片字节；为空表示扩展没拿到图片（inline_omitted 或下载失败）。
	Bytes []byte
}

// ExternalSyncItem 是 X 书签同步里的单条推文卡片。
type ExternalSyncItem struct {
	ExternalID   string
	TweetID      string
	Kind         string
	Name         string
	Text         string
	Note         string
	URL          string
	AuthorHandle string
	AuthorName   string
	CreatedAt    string
	CreatedAtMs  int64
	QuotedTweet  *ExternalQuotedTweet
	FolderName   string
	Tags         []string
	MediaIndex   *int
	MediaTotal   int
	MediaType    string
	PosterURL    string
	VideoURL     string
	MediaItems   []ExternalMediaItem
	Image        *ExternalImageInput
	// PrepareError 由桥接层填写（如 base64 解码失败）：该条直接计 failed，不进库。
	PrepareError string
}

// ExternalSyncBatch 是一批 X 书签同步请求。
type ExternalSyncBatch struct {
	Source     string
	FolderName string
	Tags       []string
	Items      []ExternalSyncItem
	// Ctx 带着整批的截止时间：每开始处理一条前检查，到点就不再开始新条目；nil 表示不限时。
	Ctx context.Context
}

// externalSyncDeadlineMessage 是截止时间到了、还没开始处理的条目的失败原因。
// 文案与桥接层 syncDeadlineMessage 保持一致，扩展看到的提示才统一。
const externalSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"

// ExternalSyncItemError 描述单条同步失败的外部 ID 与中文原因。
type ExternalSyncItemError struct {
	ExternalID string
	Message    string
}

// ExternalSyncReport 是一批同步的汇总结果。
type ExternalSyncReport struct {
	Inserted int
	Updated  int
	Skipped  int
	Failed   int
	Errors   []ExternalSyncItemError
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
		return externalErrorf(ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if s.IsLibraryDisconnected {
		return externalErrorf(ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if s.IsLibraryReadOnly {
		return externalErrorf(ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	}
	if s.db == nil {
		return externalErrorf(ExternalErrorDatabase, "数据库连接未建立，无法写入条目")
	}
	return nil
}

// requireExternalReadable 校验只读查询前的库状态：只读库照常可查。
func (s *LibraryStore) requireExternalReadable() error {
	if !s.HasActiveLibrary() {
		return externalErrorf(ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if s.IsLibraryDisconnected {
		return externalErrorf(ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if s.db == nil {
		return externalErrorf(ExternalErrorDatabase, "数据库连接未建立，无法查询")
	}
	return nil
}

// IngestExternalClip 把浏览器扩展提交的链接 / 笔记片段 / 图片入库。
// 图片必须带真实字节；只给图片地址时返回 ExternalErrorImageBytesRequired，绝不自行下载或建空卡。
func (s *LibraryStore) IngestExternalClip(in ExternalClipInput) (AssetItem, error) {
	if err := s.requireExternalWritable(); err != nil {
		return AssetItem{}, err
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "link":
		return s.insertExternalClipLink(in)
	case "note":
		return s.insertExternalClipNote(in)
	case "image":
		if len(in.ImageBytes) == 0 {
			return AssetItem{}, externalErrorf(ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
		}
		return s.insertExternalClipImage(in)
	default:
		return AssetItem{}, externalErrorf(ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}

// insertExternalClipLink 落一条 browser_clip 链接卡片。
func (s *LibraryStore) insertExternalClipLink(in ExternalClipInput) (AssetItem, error) {
	linkURL, err := normalizeExternalHTTPURL(in.URL)
	if err != nil {
		return AssetItem{}, err
	}
	if linkURL == "" {
		return AssetItem{}, externalErrorf(ExternalErrorInvalidInput, "链接条目缺少 url")
	}
	sourceURL, err := normalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return AssetItem{}, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = linkURL
	}
	title := cleanExternalTitle(in.Title)
	if title == "" {
		title = cleanExternalTitle(linkURL)
	}

	now := s.nowFn()
	item := AssetItem{
		Title:       title,
		Kind:        AssetKindLink,
		Note:        in.Note,
		SourceURL:   urlColumn,
		OCR:         OCRStatus{Kind: OCRStatusNotApplicable},
		AspectRatio: 1.38,
		CreatedAt:   now,
		UpdatedAt:   now,
		ThumbStatus: OCRStatusNotApplicable,
	}
	rec := itemRecordFor(item, "", "", title, "", nil, "", urlColumn, "")
	meta, err := encodeExternalMeta(map[string]any{
		"kind":       "link",
		"url":        linkURL,
		"source_url": sourceURL,
		"title":      title,
	})
	if err != nil {
		return AssetItem{}, err
	}
	saved, err := s.insertExternalRecord(rec, ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return AssetItem{}, err
	}
	s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// insertExternalClipNote 落一条 browser_clip 笔记片段（正文进 body，备注进 note 列）。
func (s *LibraryStore) insertExternalClipNote(in ExternalClipInput) (AssetItem, error) {
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return AssetItem{}, externalErrorf(ExternalErrorInvalidInput, "笔记片段缺少正文")
	}
	sourceURL, err := normalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return AssetItem{}, err
	}
	pageURL, err := normalizeExternalHTTPURL(in.URL)
	if err != nil {
		return AssetItem{}, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = pageURL
	}
	title := cleanExternalTitle(in.Title)
	if title == "" {
		firstLine := body
		if idx := strings.IndexAny(body, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(body[:idx])
		}
		title = truncateRunes(filenameSafeText(firstLine), 28)
	}
	title = truncateRunes(title, 120)

	now := s.nowFn()
	item := AssetItem{
		Title:         title,
		Kind:          AssetKindNote,
		Note:          in.Note,
		SourceURL:     urlColumn,
		OCR:           OCRStatus{Kind: OCRStatusNotApplicable},
		AspectRatio:   1.18,
		BodyRuneCount: utf8.RuneCountInString(body),
		BodyBytes:     len(body),
		CreatedAt:     now,
		UpdatedAt:     now,
		ThumbStatus:   OCRStatusNotApplicable,
	}
	rec := itemRecordFor(item, "", "", title, "", nil, "", urlColumn, body)
	meta, err := encodeExternalMeta(map[string]any{
		"kind":       "note",
		"url":        pageURL,
		"source_url": sourceURL,
		"title":      title,
	})
	if err != nil {
		return AssetItem{}, err
	}
	saved, err := s.insertExternalRecord(rec, ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return AssetItem{}, err
	}
	s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// insertExternalClipImage 把图片字节独占落位到库内 files/，再落一条 browser_clip 图片卡片。
func (s *LibraryStore) insertExternalClipImage(in ExternalClipInput) (AssetItem, error) {
	ext, ok := normalizeImageExt(filepath.Ext(in.FileName), in.ImageBytes)
	if !ok {
		return AssetItem{}, externalErrorf(ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	imageURL, err := normalizeExternalHTTPURL(in.URL)
	if err != nil {
		return AssetItem{}, err
	}
	sourceURL, err := normalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return AssetItem{}, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = imageURL
	}
	title := cleanExternalTitle(in.Title)
	saved, err := s.storeExternalImage(externalImageWrite{
		Bytes:      in.ImageBytes,
		FileName:   in.FileName,
		Ext:        ext,
		Title:      title,
		Note:       in.Note,
		URLColumn:  urlColumn,
		Source:     ExternalSourceBrowserClip,
		ExternalID: "",
		Meta: map[string]any{
			"kind":       "image",
			"url":        imageURL,
			"source_url": sourceURL,
			"title":      title,
		},
	})
	if err != nil {
		return AssetItem{}, err
	}
	s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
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
func (s *LibraryStore) storeExternalImage(in externalImageWrite) (AssetItem, error) {
	if s.CurrentLocation == nil {
		return AssetItem{}, externalErrorf(ExternalErrorUnmounted, "尚未挂载资产库，无法写入图片")
	}
	loc := *s.CurrentLocation
	rawName := sanitizeExternalFileName(in.FileName, in.Ext)
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", s.nowFn().UnixNano(), externalTempSeq.Add(1)))
	if err := writeBytesToTemp(in.Bytes, tmpPath); err != nil {
		return AssetItem{}, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	targetName, err := placeStagedFile(loc, tmpPath, rawName)
	if err != nil {
		return AssetItem{}, removeResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
	}
	targetPath := filepath.Join(loc.FilesDirPath(), targetName)

	info, err := os.Stat(targetPath)
	if err != nil {
		return AssetItem{}, removeResidual(targetPath, fmt.Errorf("读取刚写入的图片失败: %w", err))
	}
	title := cleanExternalTitle(in.Title)
	if title == "" {
		title = cleanExternalTitle(strings.TrimSuffix(targetName, filepath.Ext(targetName)))
	}
	item, err := s.buildFileItemForDB(targetPath, targetName, in.Ext, AssetKindImage, title, info)
	if err != nil {
		return AssetItem{}, removeResidual(targetPath, err)
	}
	if in.Note != "" {
		item.Note = in.Note
	}
	if len(in.Tags) > 0 {
		item.Tags = append([]string(nil), in.Tags...)
	}
	item.SourceURL = in.URLColumn
	sum := sha256.Sum256(in.Bytes)
	rec := itemRecordFor(item, "managed", filepath.ToSlash(filepath.Join(FilesDirName, targetName)), title, in.Ext, info, "", in.URLColumn, "")
	rec.sha256 = hex.EncodeToString(sum[:])

	meta := in.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	meta["filename"] = targetName
	metaJSON, err := encodeExternalMeta(meta)
	if err != nil {
		return AssetItem{}, removeResidual(targetPath, err)
	}
	saved, err := s.insertExternalRecord(rec, in.Source, in.ExternalID, metaJSON)
	if err != nil {
		return AssetItem{}, removeResidual(targetPath, err)
	}
	return saved, nil
}

// insertExternalRecord 落库并同步内存视图（新条目置顶、版本号递增、搜索缓存失效）。
func (s *LibraryStore) insertExternalRecord(rec itemRecord, source, externalID, metaJSON string) (AssetItem, error) {
	if s.db == nil {
		return AssetItem{}, externalErrorf(ExternalErrorDatabase, "数据库连接未建立，无法入库")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	saved, err := ds.insertExternalItem(ctx, rec, source, externalID, metaJSON)
	if err != nil {
		return AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	// AI 已开启且配置合法时，新收藏夹组卡立即入队等后台异步出标题；未开启时这里是纯空操作。
	if IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}

// insertExternalItem 在单个事务里写入含 external_* 列的条目、标签、OCR 正文与 FTS 行。
func (d *dbStore) insertExternalItem(ctx context.Context, rec itemRecord, source, externalID, metaJSON string) (AssetItem, error) {
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, external_source, external_id, external_meta)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{
				string(rec.item.Kind), nullableString(rec.storage), nullableString(rec.relPath), rec.name, nullableString(rec.ext),
				rec.size, rec.mtime, nullableString(rec.sha256), nullableString(rec.sourcePath), nullableString(rec.url), nullableString(rec.body), nullableString(rec.item.Note),
				rec.item.CreatedAt.UnixMilli(), rec.item.UpdatedAt.UnixMilli(),
				string(rec.item.OCR.Kind), nullableString(rec.item.OCR.Error), rec.item.OCR.Attempts,
				string(itemThumbStatusForInsert(rec.item)),
				nullableString(source), nullableString(externalID), nullableString(metaJSON),
			}},
	}

	tags := append([]string(nil), rec.item.Tags...)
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
	if rec.item.OCR.Kind == OCRStatusReady && rec.ocrText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`,
			Args: []any{rec.ocrText},
		})
	}
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
		Args: []any{buildItemFTSBody(rec.item, rec.body)},
	})

	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return AssetItem{}, fmt.Errorf("写入外部条目与索引失败: %w", err)
	}
	rec.item.ID = dbItemID(results[0].LastInsertID)
	rec.item.Storage = rec.storage
	rec.item.RelativePath = rec.relPath
	rec.item.Sha256 = rec.sha256
	rec.item.ExternalSource = source
	// 刚入库就在内存里带上与重启加载完全一致的媒体与帖子内容事实，避免「同步后」与「重开后」两个世界
	rec.item.ExternalID = externalID
	rec.item.MediaIndex, rec.item.HasExternalVideo = externalMediaFacts(externalID, metaJSON)
	attachExternalMetaFacts(&rec.item, metaJSON)
	return rec.item, nil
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
		if row.kind == string(AssetKindLink) {
			existing[tweetID] = true
			continue
		}
		if row.kind != string(AssetKindImage) {
			continue
		}
		mediaTotals[tweetID] = externalMediaTotal(row.metaJSON)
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
		return nil, externalErrorf(ExternalErrorInvalidInput, "缺少外部来源标识")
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
		args = append(args, ExternalSourceXBookmark)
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

// externalMediaTotal 从 external_meta 读 media_total；缺失或异常时按 1 张处理。
func externalMediaTotal(metaJSON string) int {
	if strings.TrimSpace(metaJSON) == "" {
		return 1
	}
	var meta struct {
		MediaTotal int `json:"media_total"`
	}
	if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
		return 1
	}
	if meta.MediaTotal <= 0 {
		return 1
	}
	if meta.MediaTotal > 100 {
		// 异常的 media_total 会让 check 永远判定「缺图」，宁可按 1 张保守处理
		return 1
	}
	return meta.MediaTotal
}

// SyncExternalXBookmarks 幂等写入一批 X 书签卡片：
// 新条目入库；已存在的条目只补缺失标签（补了算 updated，否则 skipped），绝不覆盖用户改过的名称与备注。
func (s *LibraryStore) SyncExternalXBookmarks(batch ExternalSyncBatch) (ExternalSyncReport, error) {
	report := ExternalSyncReport{Errors: []ExternalSyncItemError{}}
	if err := s.requireExternalWritable(); err != nil {
		return report, err
	}
	source := strings.TrimSpace(batch.Source)
	if source == "" {
		source = ExternalSourceXBookmark
	}
	if source != ExternalSourceXBookmark {
		return report, externalErrorf(ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source)
	}

	for index, item := range batch.Items {
		// 截止时间到了就不再开始新条目。每条各自一个事务，停在条目之间不会写一半：
		// 已写入的照实计数，剩下的计 failed（原本就失败的保留自己的原因），扩展重发是幂等的。
		if batch.Ctx != nil && batch.Ctx.Err() != nil {
			for _, rest := range batch.Items[index:] {
				message := rest.PrepareError
				if message == "" {
					message = externalSyncDeadlineMessage
				}
				report.Failed++
				report.Errors = append(report.Errors, ExternalSyncItemError{ExternalID: rest.ExternalID, Message: message})
			}
			break
		}
		outcome, message, err := s.syncExternalXItem(item, batch, source)
		if err != nil {
			if isFatalExternalDatabaseError(err) {
				return report, err
			}
			report.Failed++
			report.Errors = append(report.Errors, ExternalSyncItemError{ExternalID: item.ExternalID, Message: err.Error()})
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
			report.Errors = append(report.Errors, ExternalSyncItemError{ExternalID: item.ExternalID, Message: message})
		}
	}
	return report, nil
}

// syncExternalXItem 处理单条推文卡片；返回的第三个值非 nil 表示数据库级错误（整批中止）。
func (s *LibraryStore) syncExternalXItem(item ExternalSyncItem, batch ExternalSyncBatch, source string) (externalSyncOutcome, string, error) {
	if item.PrepareError != "" {
		return externalOutcomeFailed, item.PrepareError, nil
	}
	externalID := strings.TrimSpace(item.ExternalID)
	if externalID == "" {
		return externalOutcomeFailed, "条目缺少 external_id", nil
	}
	tags := normalizeExternalTags(effectiveExternalTags(item.Tags, batch.Tags))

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
		missing := missingExternalTags(existing.Tags, tags)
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
		ext, ok := normalizeImageExt(filepath.Ext(item.Image.FileName), item.Image.Bytes)
		if !ok {
			return externalOutcomeFailed, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）", nil
		}
		urlColumn, urlErr := normalizeExternalHTTPURL(item.URL)
		if urlErr != nil {
			return externalOutcomeFailed, urlErr.Error(), nil
		}
		baseTitle := strings.TrimSuffix(cleanExternalTitle(item.Name), filepath.Ext(item.Name))
		imageTitle := baseTitle
		if baseTitle == "" || IsAutoGeneratedXTitle(item.Name) {
			if summary := generatedXPostTitle(item, item.Image.AltText); summary != "" {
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
			Meta:       buildXBookmarkMeta(item, batch.FolderName, item.Image.URL, item.Image.AltText),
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
func (s *LibraryStore) insertExternalXLink(item ExternalSyncItem, batch ExternalSyncBatch, source, externalID string, tags []string) (externalSyncOutcome, string, error) {
	tweetURL, err := normalizeExternalHTTPURL(item.URL)
	if err != nil {
		return externalOutcomeFailed, err.Error(), nil
	}
	name := resolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = externalXDefaultName(item)
	}
	now := s.nowFn()
	// 视频 / 动图帖有轻封面图地址时才排队拉缩略图；纯文字或普通链接帖不参与缩略图队列。
	thumbStatus := OCRStatusNotApplicable
	if strings.TrimSpace(item.PosterURL) != "" || firstMediaPosterURL(item.MediaItems) != "" {
		thumbStatus = OCRStatusPending
	}
	asset := AssetItem{
		Title:          name,
		Kind:           AssetKindLink,
		Note:           item.Note,
		Tags:           tags,
		SourceURL:      tweetURL,
		OCR:            OCRStatus{Kind: OCRStatusNotApplicable},
		AspectRatio:    1.38,
		CreatedAt:      now,
		UpdatedAt:      now,
		ThumbStatus:    thumbStatus,
		ExternalSource: source,
	}
	rec := itemRecordFor(asset, "", "", name, "", nil, "", tweetURL, "")
	meta, metaErr := encodeExternalMeta(buildXBookmarkMeta(item, batch.FolderName, "", ""))
	if metaErr != nil {
		return externalOutcomeFailed, metaErr.Error(), nil
	}
	if _, err := s.insertExternalRecord(rec, source, externalID, meta); err != nil {
		return externalOutcomeFailed, "", err
	}
	return externalOutcomeInserted, "", nil
}

// insertExternalXNote 落纯文字推文卡片（正文进 body，note 列留空）。
func (s *LibraryStore) insertExternalXNote(item ExternalSyncItem, batch ExternalSyncBatch, source, externalID string, tags []string) (externalSyncOutcome, string, error) {
	body := strings.TrimSpace(item.Note)
	if body == "" {
		body = strings.TrimSpace(item.Text)
	}
	if body == "" {
		return externalOutcomeFailed, "纯文字推文没有正文内容", nil
	}
	tweetURL, err := normalizeExternalHTTPURL(item.URL)
	if err != nil {
		return externalOutcomeFailed, err.Error(), nil
	}
	name := resolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = externalXDefaultName(item)
	}
	now := s.nowFn()
	asset := AssetItem{
		Title:          name,
		Kind:           AssetKindNote,
		Tags:           tags,
		SourceURL:      tweetURL,
		OCR:            OCRStatus{Kind: OCRStatusNotApplicable},
		AspectRatio:    1.18,
		BodyRuneCount:  utf8.RuneCountInString(body),
		BodyBytes:      len(body),
		CreatedAt:      now,
		UpdatedAt:      now,
		ThumbStatus:    OCRStatusNotApplicable,
		ExternalSource: source,
	}
	rec := itemRecordFor(asset, "", "", name, "", nil, "", tweetURL, body)
	meta, metaErr := encodeExternalMeta(buildXBookmarkMeta(item, batch.FolderName, "", ""))
	if metaErr != nil {
		return externalOutcomeFailed, metaErr.Error(), nil
	}
	if _, err := s.insertExternalRecord(rec, source, externalID, meta); err != nil {
		return externalOutcomeFailed, "", err
	}
	return externalOutcomeInserted, "", nil
}

// externalXDefaultName 在扩展没给名称时按推文内容拼一个可读名称。
func externalXDefaultName(item ExternalSyncItem) string {
	handle := strings.TrimSpace(item.AuthorHandle)
	if handle == "" {
		handle = "x"
	}
	if item.TweetID != "" {
		return fmt.Sprintf("X-%s-%s", handle, item.TweetID)
	}
	return "X-" + handle
}

// resolveXItemTitle 决定写入 items.name 的标题：原名为空或是旧版机器生成的无信息量标题
// （X-<handle>-<推文ID>(-<序号>)?(.<ext>)?），且能从推文内容（正文/旧版 note/引用/alt 文本）
// 提炼出有意义的摘要时，改用该摘要；否则保留调用方传入的清洗后原名（可能为空，由调用方套用默认命名）。
func resolveXItemTitle(originalName string, item ExternalSyncItem, altText string) string {
	cleaned := cleanExternalTitle(originalName)
	if cleaned == "" || IsAutoGeneratedXTitle(originalName) {
		if summary := generatedXPostTitle(item, altText); summary != "" {
			return summary
		}
	}
	return cleaned
}

// buildXBookmarkMeta 组装 X 书签条目的精简 external_meta（≤16 KB 由 encodeExternalMeta 保证）。
func buildXBookmarkMeta(item ExternalSyncItem, folderName, imageURL, altText string) map[string]any {
	folder := strings.TrimSpace(item.FolderName)
	if folder == "" {
		folder = strings.TrimSpace(folderName)
	}
	meta := map[string]any{
		"tweet_id":    item.TweetID,
		"folder_name": folder,
	}
	if item.Text != "" {
		meta["text"] = truncateUTF8Bytes([]byte(item.Text), 8000)
	}
	if item.AuthorHandle != "" {
		meta["author_handle"] = item.AuthorHandle
	}
	if item.AuthorName != "" {
		meta["author_name"] = item.AuthorName
	}
	if item.CreatedAt != "" {
		meta["created_at"] = item.CreatedAt
	}
	if item.CreatedAtMs > 0 {
		meta["created_at_ms"] = item.CreatedAtMs
	}
	if item.QuotedTweet != nil {
		quoted := map[string]any{}
		if item.QuotedTweet.URL != "" {
			quoted["url"] = item.QuotedTweet.URL
		}
		if item.QuotedTweet.AuthorHandle != "" {
			quoted["author_handle"] = item.QuotedTweet.AuthorHandle
		}
		if item.QuotedTweet.AuthorName != "" {
			quoted["author_name"] = item.QuotedTweet.AuthorName
		}
		if item.QuotedTweet.Text != "" {
			quoted["text"] = truncateUTF8Bytes([]byte(item.QuotedTweet.Text), 2000)
		}
		if len(quoted) > 0 {
			meta["quoted_tweet"] = quoted
		}
	}
	if item.MediaIndex != nil {
		meta["media_index"] = *item.MediaIndex
	}
	total := item.MediaTotal
	if total <= 0 && item.MediaIndex != nil {
		total = *item.MediaIndex + 1
	}
	if total > 0 {
		meta["media_total"] = total
	}
	if item.MediaType != "" {
		meta["media_type"] = item.MediaType
	}
	if imageURL != "" {
		meta["image_url"] = imageURL
	}
	if altText != "" {
		meta["alt_text"] = altText
	}
	if item.PosterURL != "" {
		meta["poster_url"] = item.PosterURL
	}
	if item.VideoURL != "" {
		meta["video_url"] = item.VideoURL
	}
	if len(item.MediaItems) > 0 {
		media := make([]map[string]any, 0, len(item.MediaItems))
		for _, entry := range item.MediaItems {
			one := map[string]any{"type": entry.Type}
			if entry.PosterURL != "" {
				one["poster_url"] = entry.PosterURL
			}
			if entry.VideoURL != "" {
				one["video_url"] = entry.VideoURL
			}
			if entry.DurationMs > 0 {
				one["duration_ms"] = entry.DurationMs
			}
			if entry.Width > 0 {
				one["width"] = entry.Width
			}
			if entry.Height > 0 {
				one["height"] = entry.Height
			}
			media = append(media, one)
		}
		meta["media_items"] = media
	}
	return meta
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
		`SELECT id, deleted_at FROM items WHERE external_source = ? AND external_id = ? ORDER BY id LIMIT 1`, source, externalID)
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
	newFTS := strings.TrimSpace(existingFTS + " " + tokenizeForFTS(strings.Join(tags, " ")))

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

// effectiveExternalTags 优先用条目自带标签，缺失时退回批次标签。
func effectiveExternalTags(itemTags, batchTags []string) []string {
	if len(itemTags) > 0 {
		return itemTags
	}
	return batchTags
}

// normalizeExternalTags 去空白、去重（大小写不敏感）、单标签 ≤64 字、最多 10 个。
func normalizeExternalTags(tags []string) []string {
	out := make([]string, 0, min(len(tags), ExternalTagsMaxCount))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		if clean == "" {
			continue
		}
		if runes := []rune(clean); len(runes) > ExternalTagMaxRunes {
			clean = string(runes[:ExternalTagMaxRunes])
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
		if len(out) >= ExternalTagsMaxCount {
			break
		}
	}
	return out
}

// missingExternalTags 返回期望标签里现有标签尚未覆盖的部分（大小写不敏感）。
func missingExternalTags(existing, desired []string) []string {
	have := make(map[string]bool, len(existing))
	for _, tag := range existing {
		have[strings.ToLower(tag)] = true
	}
	missing := make([]string, 0, len(desired))
	for _, tag := range desired {
		if have[strings.ToLower(tag)] {
			continue
		}
		missing = append(missing, tag)
	}
	return missing
}

// cleanExternalTitle 把外部标题压成单行可读文本：去掉换行、制表与控制字符并截断 120 字。
func cleanExternalTitle(raw string) string {
	return truncateRunes(filenameSafeText(raw), 120)
}

// filenameSafeText 去掉控制字符与换行，保留其余可见文本。
func filenameSafeText(raw string) string {
	var builder strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String())
}

// normalizeExternalHTTPURL 只接受 http/https 网页地址；空串保持为空，其他协议（含本地路径）一律拒绝。
func normalizeExternalHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, ok := parseHTTPURL(trimmed)
	if !ok {
		return "", externalErrorf(ExternalErrorInvalidInput, "地址必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）")
	}
	return parsed.String(), nil
}

// sanitizeExternalFileName 把扩展传来的文件名消毒成单层安全文件名：
// 去掉目录、控制字符与首尾点号，保留可读主干，扩展名统一换成按内容嗅探出的 ext。
func sanitizeExternalFileName(raw, ext string) string {
	cleaned := strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(cleaned)
	base = strings.TrimSpace(base)
	stem := strings.TrimSuffix(base, path.Ext(base))
	var builder strings.Builder
	for _, r := range stem {
		if r < 0x20 || r == 0x7f {
			continue
		}
		builder.WriteRune(r)
	}
	stem = strings.Trim(builder.String(), " ._")
	if stem == "" || stem == "." || stem == ".." {
		stem = "外部图片"
	}
	stem = truncateRunes(stem, 120)
	return stem + ext
}

// encodeExternalMeta 序列化 external_meta 并守住 16 KB 上限：
// 超限时按「媒体明细 → 引用推文 → alt 文本 → 字符串截断」的顺序瘦身，瘦不下来就明确报错。
func encodeExternalMeta(meta map[string]any) (string, error) {
	if len(meta) == 0 {
		return "", nil
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("生成外部元信息失败: %w", err)
	}
	if len(data) <= ExternalMetaMaxBytes {
		return string(data), nil
	}
	for _, key := range []string{"media_items", "quoted_tweet", "alt_text"} {
		if _, ok := meta[key]; !ok {
			continue
		}
		delete(meta, key)
		if data, err = json.Marshal(meta); err != nil {
			return "", fmt.Errorf("生成外部元信息失败: %w", err)
		}
		if len(data) <= ExternalMetaMaxBytes {
			return string(data), nil
		}
	}
	for round := 0; round < 3; round++ {
		shrunk := false
		for key, value := range meta {
			text, ok := value.(string)
			if !ok || len(text) <= 64 {
				continue
			}
			meta[key] = truncateUTF8Bytes([]byte(text), 64)
			shrunk = true
		}
		if data, err = json.Marshal(meta); err != nil {
			return "", fmt.Errorf("生成外部元信息失败: %w", err)
		}
		if len(data) <= ExternalMetaMaxBytes {
			return string(data), nil
		}
		if !shrunk {
			break
		}
	}
	return "", fmt.Errorf("外部元信息超过 %d 字节上限，已拒绝写入该条", ExternalMetaMaxBytes)
}

// isFatalExternalDatabaseError 判断错误是否属于数据库级故障（整批中止，如实报 500），
// 单条内容问题与文件落盘失败不属于此类，只计该条 failed。
func isFatalExternalDatabaseError(err error) bool {
	if err == nil {
		return false
	}
	var externalErr *ExternalError
	if errors.As(err, &externalErr) {
		return externalErr.Kind == ExternalErrorDatabase
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		// 主结果码 19 = SQLITE_CONSTRAINT：唯一索引冲突属于单条问题
		return sqliteErr.Code != 19
	}
	return false
}
