package ingest

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var externalTempSeq atomic.Int64

func NextExternalTempSeq() int64 { return externalTempSeq.Add(1) }
func ReadImageDimensions(p string) (float64, int, int) {
	f, err := os.Open(p)
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, 0
	}
	return min(max(float64(cfg.Width)/float64(cfg.Height), 0.55), 2.1), cfg.Width, cfg.Height
}
func ItemRecordFor(item model.AssetItem, storage, relPath, name, ext string, info os.FileInfo, sourcePath, url, body string) ItemRecord {
	var size, mtime int64
	if info != nil {
		size, mtime = info.Size(), info.ModTime().UnixMilli()
	}
	return ItemRecord{Item: item, Storage: storage, RelPath: relPath, Name: name, Ext: ext, Size: size, Mtime: mtime, SourcePath: sourcePath, URL: url, Body: body}
}
func ExtractBodyForKind(kind model.AssetKind, p string, _ os.FileInfo) string {
	b, _ := ReadBodyForKind(kind, p)
	return b
}
func ReadBodyForKind(kind model.AssetKind, p string) (string, error) {
	if !model.IsSearchableTextKind(kind) {
		return "", nil
	}
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()
	const maxBody = 256 * 1024
	limit := int64(maxBody + 4)
	if kind == model.AssetKindWeb {
		limit = 4 * 1024 * 1024
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	if kind == model.AssetKindWeb {
		b = []byte(model.StripHTMLTags(string(b)))
	}
	return model.TruncateUTF8Bytes(b, maxBody), nil
}
func BuildFileItemForKind(p, ext string, kind model.AssetKind, title string, size int64, now time.Time) model.AssetItem {
	item := model.AssetItem{Title: title, Kind: kind, AspectRatio: 1.24, LocalFilePath: p, SizeBytes: size, Ext: ext, CreatedAt: now, UpdatedAt: now, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, ThumbStatus: model.OCRStatusNotApplicable}
	if kind == model.AssetKindImage {
		aspect, w, h := ReadImageDimensions(p)
		if aspect <= 0 {
			aspect = 1.28
		}
		item.AspectRatio, item.PixelWidth, item.PixelHeight = aspect, w, h
		item.OCR, item.ThumbStatus = model.OCRStatus{Kind: model.OCRStatusPending}, model.OCRStatusPending
	}
	return item
}
func NormalizeImageExt(providedExt string, data []byte) (string, bool) {
	s := string(data[:min(len(data), 12)])
	switch {
	case len(data) >= 8 && strings.HasPrefix(s, "\x89PNG"):
		return ".png", true
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg", true
	case len(data) >= 4 && strings.HasPrefix(s, "GIF8"):
		return ".gif", true
	case len(data) >= 4 && (strings.HasPrefix(s, "II\x2a\x00") || strings.HasPrefix(s, "MM\x00\x2a")):
		return ".tiff", true
	case len(data) >= 12 && s[:4] == "RIFF" && s[8:12] == "WEBP":
		return ".webp", true
	case len(data) >= 2 && s[:2] == "BM":
		return ".bmp", true
	case len(data) >= 12 && s[4:8] == "ftyp":
		if strings.Contains("heic|heix|hevc|hevx", s[8:12]) {
			return ".heic", true
		}
		if strings.Contains("mif1|msf1|heif", s[8:12]) {
			return ".heif", true
		}
	}
	if prefix := strings.TrimSpace(string(data[:min(len(data), 64)])); prefix == "" || prefix[0] == '<' || prefix[0] == '{' {
		return "", false
	}
	if clean := model.NormalizeExt(providedExt); clean != "" && model.AssetKindFromFileExt(clean) == model.AssetKindImage {
		return clean, true
	}
	return "", false
}
func EffectiveExternalTags(itemTags, batchTags []string) []string {
	if len(itemTags) > 0 {
		return itemTags
	}
	return batchTags
}
func NormalizeExternalTags(tags []string) []string {
	out, seen := make([]string, 0, min(len(tags), model.ExternalTagsMaxCount)), make(map[string]bool, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		if clean == "" {
			continue
		}
		if r := []rune(clean); len(r) > model.ExternalTagMaxRunes {
			clean = string(r[:model.ExternalTagMaxRunes])
		}
		if k := strings.ToLower(clean); !seen[k] {
			seen[k], out = true, append(out, clean)
			if len(out) >= model.ExternalTagsMaxCount {
				break
			}
		}
	}
	return out
}
func MissingExternalTags(existing, desired []string) []string {
	have := make(map[string]bool, len(existing))
	for _, t := range existing {
		have[strings.ToLower(t)] = true
	}
	missing := make([]string, 0, len(desired))
	for _, t := range desired {
		if !have[strings.ToLower(t)] {
			missing = append(missing, t)
		}
	}
	return missing
}
func CleanExternalTitle(raw string) string { return model.TruncateRunes(FilenameSafeText(raw), 120) }
func FilenameSafeText(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}
func NormalizeExternalHTTPURL(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", nil
	}
	u, ok := model.ParseHTTPURL(t)
	if !ok {
		return "", model.ExternalErrorf(model.ExternalErrorInvalidInput, "地址必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）")
	}
	return u.String(), nil
}
func SanitizeExternalFileName(raw, ext string) string {
	base := strings.TrimSpace(path.Base(strings.ReplaceAll(raw, "\\", "/")))
	stem := strings.Trim(FilenameSafeText(strings.TrimSuffix(base, path.Ext(base))), " ._")
	if stem == "" || stem == "." || stem == ".." {
		stem = "外部图片"
	}
	return model.TruncateRunes(stem, 120) + ext
}
func ExternalMediaTotal(metaJSON string) int {
	var meta struct {
		MediaTotal int `json:"media_total"`
	}
	if strings.TrimSpace(metaJSON) == "" || json.Unmarshal([]byte(metaJSON), &meta) != nil || meta.MediaTotal <= 0 || meta.MediaTotal > 100 {
		return 1
	}
	return meta.MediaTotal
}
func ExternalXDefaultName(item model.ExternalSyncItem) string {
	h := strings.TrimSpace(item.AuthorHandle)
	if h == "" {
		h = "x"
	}
	if item.TweetID != "" {
		return fmt.Sprintf("X-%s-%s", h, item.TweetID)
	}
	return "X-" + h
}
func ResolveXItemTitle(originalName string, item model.ExternalSyncItem, altText string) string {
	cleaned := CleanExternalTitle(originalName)
	if cleaned == "" || model.IsAutoGeneratedXTitle(originalName) {
		if s := model.GeneratedXPostTitle(item, altText); s != "" {
			return s
		}
	}
	return cleaned
}
func setNonEmpty(m map[string]any, pairs ...string) {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			m[pairs[i]] = pairs[i+1]
		}
	}
}
func BuildXBookmarkMeta(item model.ExternalSyncItem, folderName, imageURL, altText string) map[string]any {
	folder := strings.TrimSpace(item.FolderName)
	if folder == "" {
		folder = strings.TrimSpace(folderName)
	}
	meta := map[string]any{"tweet_id": item.TweetID, "folder_name": folder}
	if item.Text != "" {
		meta["text"] = model.TruncateUTF8Bytes([]byte(item.Text), 8000)
	}
	setNonEmpty(meta, "author_handle", item.AuthorHandle, "author_name", item.AuthorName, "created_at", item.CreatedAt, "media_type", item.MediaType, "image_url", imageURL, "alt_text", altText, "poster_url", item.PosterURL, "video_url", item.VideoURL)
	if item.CreatedAtMs > 0 {
		meta["created_at_ms"] = item.CreatedAtMs
	}
	if q := item.QuotedTweet; q != nil {
		quoted := map[string]any{}
		setNonEmpty(quoted, "url", q.URL, "author_handle", q.AuthorHandle, "author_name", q.AuthorName)
		if q.Text != "" {
			quoted["text"] = model.TruncateUTF8Bytes([]byte(q.Text), 2000)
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
	if len(item.MediaItems) > 0 {
		media := make([]map[string]any, 0, len(item.MediaItems))
		for _, e := range item.MediaItems {
			one := map[string]any{"type": e.Type}
			setNonEmpty(one, "poster_url", e.PosterURL, "video_url", e.VideoURL)
			if e.DurationMs > 0 {
				one["duration_ms"] = e.DurationMs
			}
			if e.Width > 0 {
				one["width"] = e.Width
			}
			if e.Height > 0 {
				one["height"] = e.Height
			}
			media = append(media, one)
		}
		meta["media_items"] = media
	}
	return meta
}
func runExternalIngestPrepare(ctx context.Context, ticket *IngestTicket, prepare func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if ticket == nil || ticket.Runtime == nil || ticket.Gate == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	prepared, err := executeIngestPrepare(NewExternalIngestJob(ctx, ticket), prepare)
	if err == nil {
		return prepared, nil
	}
	var extErr *model.ExternalError
	if errors.As(err, &extErr) {
		return nil, err
	}
	if errors.Is(err, ErrIngestStuck) {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", ErrIngestStuck.Error())
	}
	if errors.Is(err, ErrIngestCanceled) {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", err.Error())
	}
	return nil, err
}

type externalImagePrepare struct {
	Bytes                                                    []byte
	Ext, RawName, Title, Note, URLColumn, Source, ExternalID string
	Tags                                                     []string
	Meta                                                     map[string]any
}

func prepareExternalImageBytes(ctx context.Context, ticket *IngestTicket, spec externalImagePrepare) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	name, relPath, targetPath, sum, info, err := stageAndPlaceImageBytes(ctx, ticket, "bridge", externalTempSeq.Add(1), spec.Bytes, spec.RawName)
	if err != nil {
		return nil, err
	}
	title := CleanExternalTitle(spec.Title)
	if title == "" {
		title = CleanExternalTitle(strings.TrimSuffix(name, filepath.Ext(name)))
	}
	item := BuildFileItemForKind(targetPath, spec.Ext, model.AssetKindImage, title, info.Size(), ticket.Now)
	item.Note, item.SourceURL = spec.Note, spec.URLColumn
	if len(spec.Tags) > 0 {
		item.Tags = append([]string(nil), spec.Tags...)
	}
	ticket.applyMountMeta(&item, "")
	rec := ItemRecordFor(item, "managed", relPath, title, spec.Ext, info, "", spec.URLColumn, "")
	rec.Sha256 = sum
	meta := spec.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	meta["filename"] = name
	metaJSON, err := model.EncodeExternalMeta(meta)
	if err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	return &PreparedIngest{Ticket: ticket, Storage: "managed", RelativePath: relPath, TargetPath: targetPath, Record: rec, ExternalSource: spec.Source, ExternalID: spec.ExternalID, ExternalMetaJSON: metaJSON, IsExternal: true, Placed: true}, nil
}
func PrepareExternalImage(ctx context.Context, ticket *IngestTicket, in model.ExternalClipInput) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if len(in.ImageBytes) == 0 {
		return nil, model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
	}
	ext, ok := NormalizeImageExt(filepath.Ext(in.FileName), in.ImageBytes)
	if !ok {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	imageURL, err := NormalizeExternalHTTPURL(in.URL)
	if err != nil {
		return nil, err
	}
	sourceURL, err := NormalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return nil, err
	}
	urlCol := sourceURL
	if urlCol == "" {
		urlCol = imageURL
	}
	title := CleanExternalTitle(in.Title)
	meta := map[string]any{"kind": "image", "url": imageURL, "source_url": sourceURL, "title": title}
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{Bytes: in.ImageBytes, Ext: ext, RawName: SanitizeExternalFileName(in.FileName, ext), Title: title, Note: in.Note, URLColumn: urlCol, Source: model.ExternalSourceBrowserClip, Meta: meta})
	})
}
func PrepareExternalSyncImage(ctx context.Context, ticket *IngestTicket, item model.ExternalSyncItem) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if item.Image == nil || len(item.Image.Bytes) == 0 {
		return nil, model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡")
	}
	ext, ok := NormalizeImageExt(filepath.Ext(item.Image.FileName), item.Image.Bytes)
	if !ok {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	urlCol, err := NormalizeExternalHTTPURL(item.URL)
	if err != nil {
		return nil, err
	}
	imageTitle := strings.TrimSuffix(CleanExternalTitle(item.Name), filepath.Ext(item.Name))
	if imageTitle == "" || model.IsAutoGeneratedXTitle(item.Name) {
		if s := model.GeneratedXPostTitle(item, item.Image.AltText); s != "" {
			imageTitle = s
		}
	}
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{Bytes: item.Image.Bytes, Ext: ext, RawName: SanitizeExternalFileName(item.Image.FileName, ext), Title: imageTitle, Note: item.Note, URLColumn: urlCol, Source: model.ExternalSourceXBookmark, ExternalID: strings.TrimSpace(item.ExternalID)})
	})
}
func buildExternalXRecordBase(item model.ExternalSyncItem, batch model.ExternalSyncBatch) (tweetURL, name, meta string, err error) {
	if tweetURL, err = NormalizeExternalHTTPURL(item.URL); err != nil {
		return "", "", "", err
	}
	if name = ResolveXItemTitle(item.Name, item, ""); name == "" {
		name = ExternalXDefaultName(item)
	}
	meta, err = model.EncodeExternalMeta(BuildXBookmarkMeta(item, batch.FolderName, "", ""))
	return tweetURL, name, meta, err
}
func BuildExternalXLinkRecord(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source string, tags []string, now time.Time) (ItemRecord, string, error) {
	tweetURL, name, meta, err := buildExternalXRecordBase(item, batch)
	if err != nil {
		return ItemRecord{}, "", err
	}
	thumb := model.OCRStatusNotApplicable
	if strings.TrimSpace(item.PosterURL) != "" || model.FirstMediaPosterURL(item.MediaItems) != "" {
		thumb = model.OCRStatusPending
	}
	asset := model.AssetItem{Title: name, Kind: model.AssetKindLink, Note: item.Note, Tags: tags, SourceURL: tweetURL, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now, ThumbStatus: thumb, ExternalSource: source}
	return ItemRecordFor(asset, "", "", name, "", nil, "", tweetURL, ""), meta, nil
}
func BuildExternalXNoteRecord(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source string, tags []string, now time.Time) (ItemRecord, string, error) {
	body := strings.TrimSpace(item.Note)
	if body == "" {
		body = strings.TrimSpace(item.Text)
	}
	if body == "" {
		return ItemRecord{}, "", errors.New("纯文字推文没有正文内容")
	}
	tweetURL, name, meta, err := buildExternalXRecordBase(item, batch)
	if err != nil {
		return ItemRecord{}, "", err
	}
	asset := model.AssetItem{Title: name, Kind: model.AssetKindNote, Tags: tags, SourceURL: tweetURL, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18, BodyRuneCount: utf8.RuneCountInString(body), BodyBytes: len(body), CreatedAt: now, UpdatedAt: now, ThumbStatus: model.OCRStatusNotApplicable, ExternalSource: source}
	return ItemRecordFor(asset, "", "", name, "", nil, "", tweetURL, body), meta, nil
}

type ItemRecord struct {
	Item                                                                model.AssetItem
	Storage, RelPath, Name, Ext, Sha256, SourcePath, URL, Body, OCRText string
	Size, Mtime                                                         int64
}
type CommitOutcome int

const (
	CommitInserted CommitOutcome = iota
	CommitAlreadyIndexed
	CommitRejected
)

type IngestTicket struct {
	Loc                 libfs.LibraryLocation
	Gen                 uint64
	Ctx                 context.Context
	Now                 time.Time
	FromNotch           bool
	MountID             int64
	MountUID, MountRoot string
	DefaultTier         model.AssetTier
	Space               model.ItemSpace
	Runtime             *IngestRuntime
	Gate                *IngestGate
	Hooks               *IngestIOHooks
}

func (t *IngestTicket) applyMountMeta(item *model.AssetItem, defaultSpace model.ItemSpace) {
	if t == nil {
		return
	}
	if t.MountID > 0 {
		item.MountID, item.MountUID = t.MountID, t.MountUID
		if t.Space == "" && defaultSpace != "" {
			item.Space = defaultSpace
		}
	}
	if t.Space != "" {
		item.Space = t.Space
	}
	if t.DefaultTier != "" {
		item.AssetTier = t.DefaultTier
	}
}

type IngestBatch struct {
	ctx                                 context.Context
	cancel                              context.CancelFunc
	fromNotch                           bool
	total                               int
	mu                                  sync.Mutex
	submitted, skipped, abandoned, done int
}

func NewIngestBatch(ctx context.Context, fromNotch bool, total int) *IngestBatch {
	if ctx == nil {
		ctx = context.Background()
	}
	subCtx, cancel := context.WithCancel(ctx)
	return &IngestBatch{ctx: subCtx, cancel: cancel, fromNotch: fromNotch, total: total}
}
func (b *IngestBatch) Ctx() context.Context {
	if b == nil {
		return context.Background()
	}
	return b.ctx
}
func (b *IngestBatch) FromNotch() bool { return b != nil && b.fromNotch }
func (b *IngestBatch) Total() int {
	if b == nil {
		return 0
	}
	return b.total
}
func (b *IngestBatch) Cancel() {
	if b != nil && b.cancel != nil {
		b.cancel()
	}
}
func (b *IngestBatch) Canceled() bool { return b != nil && b.ctx != nil && b.ctx.Err() != nil }
func (b *IngestBatch) record(field *int) {
	if b != nil {
		b.mu.Lock()
		*field++
		b.done++
		b.mu.Unlock()
	}
}
func (b *IngestBatch) RecordSubmitted() {
	if b != nil {
		b.record(&b.submitted)
	}
}
func (b *IngestBatch) RecordSkipped() {
	if b != nil {
		b.record(&b.skipped)
	}
}
func (b *IngestBatch) RecordAbandoned() {
	if b != nil {
		b.record(&b.abandoned)
	}
}
func (b *IngestBatch) Counts() (submitted, skipped, abandoned int) {
	if b == nil {
		return 0, 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.submitted, b.skipped, b.abandoned
}

type IngestJob struct {
	Ticket                              *IngestTicket
	Batch                               *IngestBatch
	SourcePath, ImageExt, ImageFileName string
	ImageBytes                          []byte
	IsImage                             bool
	state                               atomic.Int32
	finished                            atomic.Bool
	ctx                                 context.Context
	cancel                              context.CancelFunc
	stopWatch                           func() bool
}

func (j *IngestJob) Ctx() context.Context {
	if j == nil || j.ctx == nil {
		return context.Background()
	}
	return j.ctx
}

type PreparedIngest struct {
	Ticket                                                      *IngestTicket
	Job                                                         *IngestJob
	Storage, RelativePath, TargetPath, StagedPath, CopyStrategy string
	Record                                                      ItemRecord
	ExternalSource, ExternalID, ExternalMetaJSON                string
	IsExternal, Skipped, Placed                                 bool
}

const (
	StatePreparing int32 = iota
	StateReady
	StateCommitting
	StateAbandoned
)
