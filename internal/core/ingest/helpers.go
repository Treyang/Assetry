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

// externalTempSeq 让同一纳秒内的多次外部暂存写入也不会撞名。
var externalTempSeq atomic.Int64

// NextExternalTempSeq 返回单调递增的外部暂存序号。
func NextExternalTempSeq() int64 {
	return externalTempSeq.Add(1)
}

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
	ratio := float64(cfg.Width) / float64(cfg.Height)
	ratio = min(max(ratio, 0.55), 2.1)
	return ratio, cfg.Width, cfg.Height
}

// ItemRecordFor 组装 ItemRecord；info 为 nil（纯文本/链接条目）时 size 与 mtime 归零。
func ItemRecordFor(item model.AssetItem, storage, relPath, name, ext string, info os.FileInfo, sourcePath, url, body string) ItemRecord {
	var size int64
	var mtime int64
	if info != nil {
		size = info.Size()
		mtime = info.ModTime().UnixMilli()
	}
	return ItemRecord{
		Item:       item,
		Storage:    storage,
		RelPath:    relPath,
		Name:       name,
		Ext:        ext,
		Size:       size,
		Mtime:      mtime,
		SourcePath: sourcePath,
		URL:        url,
		Body:       body,
	}
}

// ExtractBodyForKind 为文本类资产抽取正文（收容/重连等「新建条目」路径使用）。
// 读取失败时退化为空串；对账场景必须直接调用 ReadBodyForKind。
func ExtractBodyForKind(kind model.AssetKind, path string, info os.FileInfo) string {
	body, _ := ReadBodyForKind(kind, path)
	return body
}

// ReadBodyForKind 为文本类资产抽取正文：读取前 256 KB（按 UTF-8 边界截断），HTML 先去标签再截断。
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
	const maxHTMLReadBytes = 4 * 1024 * 1024
	if kind == model.AssetKindWeb {
		b, err := io.ReadAll(io.LimitReader(f, maxHTMLReadBytes))
		if err != nil {
			return "", fmt.Errorf("读取文件失败: %w", err)
		}
		text := model.StripHTMLTags(string(b))
		return model.TruncateUTF8Bytes([]byte(text), maxBodyBytes), nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBodyBytes+4))
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return model.TruncateUTF8Bytes(b, maxBodyBytes), nil
}

// BuildFileItemForKind 是文件类条目构造的纯函数版：阶段 1 在后台构造条目事实时使用，不读 LibraryStore。
func BuildFileItemForKind(path, ext string, kind model.AssetKind, title string, size int64, now time.Time) model.AssetItem {
	item := model.AssetItem{
		Title:         title,
		Kind:          kind,
		AspectRatio:   1.24,
		LocalFilePath: path,
		SizeBytes:     size,
		Ext:           ext,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	switch kind {
	case model.AssetKindImage:
		aspect, width, height := ReadImageDimensions(path)
		if aspect <= 0 {
			aspect = 1.28
		}
		item.AspectRatio = aspect
		item.PixelWidth = width
		item.PixelHeight = height
		item.OCR = model.OCRStatus{Kind: model.OCRStatusPending}
		item.ThumbStatus = model.OCRStatusPending
	default:
		item.OCR = model.OCRStatus{Kind: model.OCRStatusNotApplicable}
		item.ThumbStatus = model.OCRStatusNotApplicable
	}
	return item
}

// NormalizeImageExt 按文件头嗅探图片扩展名；无法识别时拒绝 HTML/文本伪装，绝不凭空造卡片。
func NormalizeImageExt(providedExt string, data []byte) (string, bool) {
	switch {
	case len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return ".png", true
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg", true
	case len(data) >= 4 && string(data[0:4]) == "GIF8":
		return ".gif", true
	case len(data) >= 4 && (string(data[0:4]) == "II\x2a\x00" || string(data[0:4]) == "MM\x00\x2a"):
		return ".tiff", true
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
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
	clean := strings.ToLower(strings.TrimSpace(providedExt))
	if !strings.HasPrefix(clean, ".") {
		clean = "." + clean
	}
	if model.AssetKindFromFileExt(clean) == model.AssetKindImage {
		return clean, true
	}
	return "", false
}

// EffectiveExternalTags 优先用条目自带标签，缺失时退回批次标签。
func EffectiveExternalTags(itemTags, batchTags []string) []string {
	if len(itemTags) > 0 {
		return itemTags
	}
	return batchTags
}

// NormalizeExternalTags 去空白、去重（大小写不敏感）、单标签 ≤64 字、最多 10 个。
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
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
		if len(out) >= model.ExternalTagsMaxCount {
			break
		}
	}
	return out
}

// MissingExternalTags 返回期望标签里现有标签尚未覆盖的部分（大小写不敏感）。
func MissingExternalTags(existing, desired []string) []string {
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

// CleanExternalTitle 把外部标题压成单行可读文本：去掉换行、制表与控制字符并截断 120 字。
func CleanExternalTitle(raw string) string {
	return model.TruncateRunes(FilenameSafeText(raw), 120)
}

// FilenameSafeText 去掉控制字符与换行，保留其余可见文本。
func FilenameSafeText(raw string) string {
	var builder strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String())
}

// NormalizeExternalHTTPURL 只接受 http/https 网页地址；空串保持为空，其他协议（含本地路径）一律拒绝。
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

// SanitizeExternalFileName 把扩展传来的文件名消毒成单层安全文件名：
// 去掉目录、控制字符与首尾点号，保留可读主干，扩展名统一换成按内容嗅探出的 ext。
func SanitizeExternalFileName(raw, ext string) string {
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
	stem = model.TruncateRunes(stem, 120)
	return stem + ext
}

// ExternalMediaTotal 从 external_meta 读 media_total；缺失或异常时按 1 张处理。
func ExternalMediaTotal(metaJSON string) int {
	if strings.TrimSpace(metaJSON) == "" {
		return 1
	}
	var meta struct {
		MediaTotal int `json:"media_total"`
	}
	if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
		return 1
	}
	if meta.MediaTotal <= 0 || meta.MediaTotal > 100 {
		return 1
	}
	return meta.MediaTotal
}

// ExternalXDefaultName 在扩展没给名称时按推文内容拼一个可读名称。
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

// ResolveXItemTitle 决定写入 items.name 的标题：原名为空或是旧版机器生成的无信息量标题时尝试提炼摘要。
func ResolveXItemTitle(originalName string, item model.ExternalSyncItem, altText string) string {
	cleaned := CleanExternalTitle(originalName)
	if cleaned == "" || model.IsAutoGeneratedXTitle(originalName) {
		if summary := model.GeneratedXPostTitle(item, altText); summary != "" {
			return summary
		}
	}
	return cleaned
}

// BuildXBookmarkMeta 组装 X 书签条目的精简 external_meta（≤16 KB 由 model.EncodeExternalMeta 保证）。
func BuildXBookmarkMeta(item model.ExternalSyncItem, folderName, imageURL, altText string) map[string]any {
	folder := strings.TrimSpace(item.FolderName)
	if folder == "" {
		folder = strings.TrimSpace(folderName)
	}
	meta := map[string]any{
		"tweet_id":    item.TweetID,
		"folder_name": folder,
	}
	if item.Text != "" {
		meta["text"] = model.TruncateUTF8Bytes([]byte(item.Text), 8000)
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
			quoted["text"] = model.TruncateUTF8Bytes([]byte(item.QuotedTweet.Text), 2000)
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

func runExternalIngestPrepare(ctx context.Context, ticket *IngestTicket, prepare func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if ticket == nil || ticket.Runtime == nil || ticket.Gate == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	job := NewExternalIngestJob(ctx, ticket)
	prepared, err := executeIngestPrepare(job, prepare)
	if err != nil {
		if errors.Is(err, ErrIngestStuck) {
			return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", ErrIngestStuck.Error())
		}
		var extErr *model.ExternalError
		if errors.As(err, &extErr) {
			return nil, err
		}
		if errors.Is(err, ErrIngestCanceled) {
			return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", err.Error())
		}
		return nil, err
	}
	return prepared, nil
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
	loc := ticket.Loc
	diskIO := ingestIO{ctx: ctx, hooks: ticket.Hooks}
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", ticket.Now.UnixNano(), externalTempSeq.Add(1)))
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
		cause := fmt.Errorf("读取刚写入的图片失败: %w", err)
		return nil, errors.Join(cause, discardPlacedTarget(ticket, targetPath, relPath))
	}
	title := CleanExternalTitle(spec.Title)
	if title == "" {
		title = CleanExternalTitle(strings.TrimSuffix(name, filepath.Ext(name)))
	}
	item := BuildFileItemForKind(targetPath, spec.Ext, model.AssetKindImage, title, info.Size(), ticket.Now)
	if spec.Note != "" {
		item.Note = spec.Note
	}
	if len(spec.Tags) > 0 {
		item.Tags = append([]string(nil), spec.Tags...)
	}
	item.SourceURL = spec.URLColumn
	if ticket.MountID > 0 {
		item.MountID = ticket.MountID
		item.MountUID = ticket.MountUID
	}
	if ticket.Space != "" {
		item.Space = ticket.Space
	}
	if ticket.DefaultTier != "" {
		item.AssetTier = ticket.DefaultTier
	}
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
		Ticket:           ticket,
		Storage:          "managed",
		RelativePath:     relPath,
		TargetPath:       targetPath,
		Record:           rec,
		ExternalSource:   spec.Source,
		ExternalID:       spec.ExternalID,
		ExternalMetaJSON: metaJSON,
		IsExternal:       true,
		Placed:           true,
	}, nil
}

// PrepareExternalImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为通用浏览器收图执行后台写盘与落位。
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
	rawName := SanitizeExternalFileName(in.FileName, ext)
	meta := map[string]any{
		"kind":       "image",
		"url":        imageURL,
		"source_url": sourceURL,
		"title":      title,
	}
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{
			Bytes:      in.ImageBytes,
			Ext:        ext,
			RawName:    rawName,
			Title:      title,
			Note:       in.Note,
			URLColumn:  urlColumn,
			Source:     model.ExternalSourceBrowserClip,
			ExternalID: "",
			Meta:       meta,
		})
	})
}

// PrepareExternalSyncImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为 X 书签同步图片执行后台写盘与落位。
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
	baseTitle := strings.TrimSuffix(CleanExternalTitle(item.Name), filepath.Ext(item.Name))
	imageTitle := baseTitle
	if baseTitle == "" || model.IsAutoGeneratedXTitle(item.Name) {
		if summary := model.GeneratedXPostTitle(item, item.Image.AltText); summary != "" {
			imageTitle = summary
		}
	}
	rawName := SanitizeExternalFileName(item.Image.FileName, ext)
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{
			Bytes:      item.Image.Bytes,
			Ext:        ext,
			RawName:    rawName,
			Title:      imageTitle,
			Note:       item.Note,
			URLColumn:  urlColumn,
			Source:     model.ExternalSourceXBookmark,
			ExternalID: strings.TrimSpace(item.ExternalID),
			Meta:       nil,
		})
	})
}

// BuildExternalXLinkRecord 组装视频 / GIF 推文的链接卡片记录与 external_meta。
func BuildExternalXLinkRecord(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source string, tags []string, now time.Time) (ItemRecord, string, error) {
	tweetURL, err := NormalizeExternalHTTPURL(item.URL)
	if err != nil {
		return ItemRecord{}, "", err
	}
	name := ResolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = ExternalXDefaultName(item)
	}
	thumbStatus := model.OCRStatusNotApplicable
	if strings.TrimSpace(item.PosterURL) != "" || model.FirstMediaPosterURL(item.MediaItems) != "" {
		thumbStatus = model.OCRStatusPending
	}
	asset := model.AssetItem{
		Title:          name,
		Kind:           model.AssetKindLink,
		Note:           item.Note,
		Tags:           tags,
		SourceURL:      tweetURL,
		OCR:            model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio:    1.38,
		CreatedAt:      now,
		UpdatedAt:      now,
		ThumbStatus:    thumbStatus,
		ExternalSource: source,
	}
	rec := ItemRecordFor(asset, "", "", name, "", nil, "", tweetURL, "")
	meta, err := model.EncodeExternalMeta(BuildXBookmarkMeta(item, batch.FolderName, "", ""))
	if err != nil {
		return ItemRecord{}, "", err
	}
	return rec, meta, nil
}

// BuildExternalXNoteRecord 组装纯文字推文卡片记录与 external_meta。
func BuildExternalXNoteRecord(item model.ExternalSyncItem, batch model.ExternalSyncBatch, source string, tags []string, now time.Time) (ItemRecord, string, error) {
	body := strings.TrimSpace(item.Note)
	if body == "" {
		body = strings.TrimSpace(item.Text)
	}
	if body == "" {
		return ItemRecord{}, "", errors.New("纯文字推文没有正文内容")
	}
	tweetURL, err := NormalizeExternalHTTPURL(item.URL)
	if err != nil {
		return ItemRecord{}, "", err
	}
	name := ResolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = ExternalXDefaultName(item)
	}
	asset := model.AssetItem{
		Title:          name,
		Kind:           model.AssetKindNote,
		Tags:           tags,
		SourceURL:      tweetURL,
		OCR:            model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio:    1.18,
		BodyRuneCount:  utf8.RuneCountInString(body),
		BodyBytes:      len(body),
		CreatedAt:      now,
		UpdatedAt:      now,
		ThumbStatus:    model.OCRStatusNotApplicable,
		ExternalSource: source,
	}
	rec := ItemRecordFor(asset, "", "", name, "", nil, "", tweetURL, body)
	meta, err := model.EncodeExternalMeta(BuildXBookmarkMeta(item, batch.FolderName, "", ""))
	if err != nil {
		return ItemRecord{}, "", err
	}
	return rec, meta, nil
}
