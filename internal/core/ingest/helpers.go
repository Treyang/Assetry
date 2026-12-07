package ingest

import (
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
	"sync/atomic"
	"time"
	"unicode/utf8"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

var externalTempSeq atomic.Int64

func NextExternalTempSeq() int64 { return externalTempSeq.Add(1) }

// ReadImageDimensions 解码图片尺寸并返回截断后的宽高比与像素宽高。
func ReadImageDimensions(path string) (float64, int, int) {
	f, err := os.Open(path)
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
	return ItemRecord{
		Item: item, Storage: storage, RelPath: relPath, Name: name, Ext: ext,
		Size: size, Mtime: mtime, SourcePath: sourcePath, URL: url, Body: body,
	}
}

func ExtractBodyForKind(kind model.AssetKind, path string, _ os.FileInfo) string {
	body, _ := ReadBodyForKind(kind, path)
	return body
}

// ReadBodyForKind 为文本类资产抽取前 256 KB 正文（HTML 先去标签再按 UTF-8 边界截断）。
func ReadBodyForKind(kind model.AssetKind, path string) (string, error) {
	if !model.IsSearchableTextKind(kind) {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()
	const maxBodyBytes = 256 * 1024
	if kind == model.AssetKindWeb {
		b, err := io.ReadAll(io.LimitReader(f, 4*1024*1024))
		if err != nil {
			return "", fmt.Errorf("读取文件失败: %w", err)
		}
		return model.TruncateUTF8Bytes([]byte(model.StripHTMLTags(string(b))), maxBodyBytes), nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBodyBytes+4))
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return model.TruncateUTF8Bytes(b, maxBodyBytes), nil
}

// BuildFileItemForKind 构造文件类条目事实（纯函数，阶段 1 后台安全调用）。
func BuildFileItemForKind(path, ext string, kind model.AssetKind, title string, size int64, now time.Time) model.AssetItem {
	item := model.AssetItem{
		Title: title, Kind: kind, AspectRatio: 1.24, LocalFilePath: path,
		SizeBytes: size, Ext: ext, CreatedAt: now, UpdatedAt: now,
		OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, ThumbStatus: model.OCRStatusNotApplicable,
	}
	if kind == model.AssetKindImage {
		aspect, w, h := ReadImageDimensions(path)
		if aspect <= 0 {
			aspect = 1.28
		}
		item.AspectRatio, item.PixelWidth, item.PixelHeight = aspect, w, h
		item.OCR = model.OCRStatus{Kind: model.OCRStatusPending}
		item.ThumbStatus = model.OCRStatusPending
	}
	return item
}

// NormalizeImageExt 按魔数嗅探图片扩展名并拒绝 HTML/JSON 伪装。
func NormalizeImageExt(providedExt string, data []byte) (string, bool) {
	switch {
	case len(data) >= 8 && string(data[:4]) == "\x89PNG":
		return ".png", true
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg", true
	case len(data) >= 4 && string(data[:4]) == "GIF8":
		return ".gif", true
	case len(data) >= 4 && (string(data[:4]) == "II\x2a\x00" || string(data[:4]) == "MM\x00\x2a"):
		return ".tiff", true
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return ".webp", true
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return ".bmp", true
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		switch string(data[8:12]) {
		case "heic", "heix", "hevc", "hevx":
			return ".heic", true
		case "mif1", "msf1", "heif":
			return ".heif", true
		}
	}
	prefix := strings.TrimSpace(string(data[:min(len(data), 64)]))
	if prefix == "" || strings.HasPrefix(prefix, "<") || strings.HasPrefix(prefix, "{") {
		return "", false
	}
	clean := model.NormalizeExt(providedExt)
	if clean != "" && model.AssetKindFromFileExt(clean) == model.AssetKindImage {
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
	out := make([]string, 0, min(len(tags), model.ExternalTagsMaxCount))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		if clean == "" {
			continue
		}
		if runes := []rune(clean); len(runes) > model.ExternalTagMaxRunes {
			clean = string(runes[:model.ExternalTagMaxRunes])
		}
		if key := strings.ToLower(clean); !seen[key] {
			seen[key] = true
			out = append(out, clean)
			if len(out) >= model.ExternalTagsMaxCount {
				break
			}
		}
	}
	return out
}

func MissingExternalTags(existing, desired []string) []string {
	have := make(map[string]bool, len(existing))
	for _, tag := range existing {
		have[strings.ToLower(tag)] = true
	}
	missing := make([]string, 0, len(desired))
	for _, tag := range desired {
		if !have[strings.ToLower(tag)] {
			missing = append(missing, tag)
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
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, ok := model.ParseHTTPURL(trimmed)
	if !ok {
		return "", model.ExternalErrorf(model.ExternalErrorInvalidInput, "地址必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）")
	}
	return parsed.String(), nil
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
	handle := strings.TrimSpace(item.AuthorHandle)
	if handle == "" {
		handle = "x"
	}
	if item.TweetID != "" {
		return fmt.Sprintf("X-%s-%s", handle, item.TweetID)
	}
	return "X-" + handle
}

func ResolveXItemTitle(originalName string, item model.ExternalSyncItem, altText string) string {
	cleaned := CleanExternalTitle(originalName)
	if cleaned == "" || model.IsAutoGeneratedXTitle(originalName) {
		if summary := model.GeneratedXPostTitle(item, altText); summary != "" {
			return summary
		}
	}
	return cleaned
}

func setNonEmpty(m map[string]any, key, val string) {
	if val != "" {
		m[key] = val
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
	setNonEmpty(meta, "author_handle", item.AuthorHandle)
	setNonEmpty(meta, "author_name", item.AuthorName)
	setNonEmpty(meta, "created_at", item.CreatedAt)
	if item.CreatedAtMs > 0 {
		meta["created_at_ms"] = item.CreatedAtMs
	}
	if q := item.QuotedTweet; q != nil {
		quoted := map[string]any{}
		setNonEmpty(quoted, "url", q.URL)
		setNonEmpty(quoted, "author_handle", q.AuthorHandle)
		setNonEmpty(quoted, "author_name", q.AuthorName)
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
	setNonEmpty(meta, "media_type", item.MediaType)
	setNonEmpty(meta, "image_url", imageURL)
	setNonEmpty(meta, "alt_text", altText)
	setNonEmpty(meta, "poster_url", item.PosterURL)
	setNonEmpty(meta, "video_url", item.VideoURL)
	if len(item.MediaItems) > 0 {
		media := make([]map[string]any, 0, len(item.MediaItems))
		for _, entry := range item.MediaItems {
			one := map[string]any{"type": entry.Type}
			setNonEmpty(one, "poster_url", entry.PosterURL)
			setNonEmpty(one, "video_url", entry.VideoURL)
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
	Bytes      []byte
	Ext        string
	RawName    string
	Title      string
	Note       string
	Tags       []string
	URLColumn  string
	Source     string
	ExternalID string
	Meta       map[string]any
}

func prepareExternalImageBytes(ctx context.Context, ticket *IngestTicket, spec externalImagePrepare) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	diskIO := ingestIO{ctx: ctx, hooks: ticket.Hooks}
	tmpPath := filepath.Join(ticket.Loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", ticket.Now.UnixNano(), externalTempSeq.Add(1)))
	sum, err := diskIO.writeBytes(tmpPath, spec.Bytes)
	if err != nil {
		return nil, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	name, relPath, targetPath, err := placeIngestStaged(ticket, diskIO, tmpPath, spec.RawName)
	if err != nil {
		return nil, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
	}
	if err := diskIO.context().Err(); err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("读取刚写入的图片失败: %w", err), discardPlacedTarget(ticket, targetPath, relPath))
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
	return &PreparedIngest{
		Ticket: ticket, Storage: "managed", RelativePath: relPath, TargetPath: targetPath,
		Record: rec, ExternalSource: spec.Source, ExternalID: spec.ExternalID,
		ExternalMetaJSON: metaJSON, IsExternal: true, Placed: true,
	}, nil
}

// PrepareExternalImage 阶段 1：为通用浏览器收图执行后台写盘与落位。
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
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = imageURL
	}
	title := CleanExternalTitle(in.Title)
	meta := map[string]any{"kind": "image", "url": imageURL, "source_url": sourceURL, "title": title}
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{
			Bytes: in.ImageBytes, Ext: ext, RawName: SanitizeExternalFileName(in.FileName, ext),
			Title: title, Note: in.Note, URLColumn: urlColumn,
			Source: model.ExternalSourceBrowserClip, Meta: meta,
		})
	})
}

// PrepareExternalSyncImage 阶段 1：为 X 书签同步图片执行后台写盘与落位。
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
	urlColumn, err := NormalizeExternalHTTPURL(item.URL)
	if err != nil {
		return nil, err
	}
	imageTitle := strings.TrimSuffix(CleanExternalTitle(item.Name), filepath.Ext(item.Name))
	if imageTitle == "" || model.IsAutoGeneratedXTitle(item.Name) {
		if summary := model.GeneratedXPostTitle(item, item.Image.AltText); summary != "" {
			imageTitle = summary
		}
	}
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{
			Bytes: item.Image.Bytes, Ext: ext, RawName: SanitizeExternalFileName(item.Image.FileName, ext),
			Title: imageTitle, Note: item.Note, URLColumn: urlColumn,
			Source: model.ExternalSourceXBookmark, ExternalID: strings.TrimSpace(item.ExternalID),
		})
	})
}

func buildExternalXRecordBase(item model.ExternalSyncItem, batch model.ExternalSyncBatch) (tweetURL, name, meta string, err error) {
	if tweetURL, err = NormalizeExternalHTTPURL(item.URL); err != nil {
		return "", "", "", err
	}
	name = ResolveXItemTitle(item.Name, item, "")
	if name == "" {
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
	thumbStatus := model.OCRStatusNotApplicable
	if strings.TrimSpace(item.PosterURL) != "" || model.FirstMediaPosterURL(item.MediaItems) != "" {
		thumbStatus = model.OCRStatusPending
	}
	asset := model.AssetItem{
		Title: name, Kind: model.AssetKindLink, Note: item.Note, Tags: tags, SourceURL: tweetURL,
		OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38,
		CreatedAt: now, UpdatedAt: now, ThumbStatus: thumbStatus, ExternalSource: source,
	}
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
	asset := model.AssetItem{
		Title: name, Kind: model.AssetKindNote, Tags: tags, SourceURL: tweetURL,
		OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18,
		BodyRuneCount: utf8.RuneCountInString(body), BodyBytes: len(body),
		CreatedAt: now, UpdatedAt: now, ThumbStatus: model.OCRStatusNotApplicable, ExternalSource: source,
	}
	return ItemRecordFor(asset, "", "", name, "", nil, "", tweetURL, body), meta, nil
}
