package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
)

// ingestCommitTimeout 是单条主线程提交的写库超时上限；调用方截止时间更早时取剩余时间。
const ingestCommitTimeout = 15 * time.Second

// ingestWriteContext 从调用方上下文派生写库超时：上限 15s，且不超过调用方剩余截止时间。
func ingestWriteContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	timeout := ingestCommitTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil, context.DeadlineExceeded
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	commitCtx, cancel := context.WithTimeout(ctx, timeout)
	return commitCtx, cancel, nil
}

// CommitIngest 阶段 2（主线程）：复验库代号与可写状态后单事务落库，并更新内存视图与队列。
//
// 提交成功会注销在途落位、更新复制策略与内存视图；提交被拒或写库失败时绝不删任何文件，
// 由调用方交给 DiscardPreparedIngest 只清理本次落位的副本。
func (s *LibraryStore) CommitIngest(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
	if s == nil || p == nil || p.Ticket == nil {
		return model.AssetItem{}, ingest.CommitRejected, errors.New("收容准备结果无效")
	}
	if p.Job == nil {
		return model.AssetItem{}, ingest.CommitRejected, errors.New("收容准备结果缺少任务句柄")
	}
	reject := func(err error) (model.AssetItem, ingest.CommitOutcome, error) {
		p.Job.RejectCommit()
		p.Job.Finish()
		return model.AssetItem{}, ingest.CommitRejected, err
	}
	if !p.Job.Transition(ingest.StateReady, ingest.StateCommitting) {
		return model.AssetItem{}, ingest.CommitRejected, errors.New("收容任务已结束，无法提交")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ticket := p.Ticket
	if ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.Runtime {
		return reject(errors.New("资产库已切换，本次收容已放弃"))
	}
	if s.db == nil {
		return reject(errors.New("数据库连接未建立，本次收容已放弃"))
	}
	if s.IsLibraryReadOnly {
		return reject(errors.New("资产库处于只读保护模式，本次收容已放弃"))
	}
	if s.IsLibraryDisconnected {
		return reject(errors.New("资产库当前离线，本次收容已放弃"))
	}
	if err := ctx.Err(); err != nil {
		return reject(fmt.Errorf("收容提交已取消：%w", err))
	}
	if ticket.Ctx != nil && ticket.Ctx.Err() != nil {
		return reject(errors.New("收容已被取消，本次未入库"))
	}
	if p.Job.Batch != nil && p.Job.Batch.Canceled() {
		return reject(errors.New("收容批次已取消，本次未入库"))
	}
	if p.Job.Ctx() != nil && p.Job.Ctx().Err() != nil {
		return reject(errors.New("收容批次已取消，本次未入库"))
	}
	if p.Skipped {
		// 空文件/目录/失效路径：按跳过处理，不写库也不留文件
		p.Job.RejectCommit()
		p.Job.Finish()
		return model.AssetItem{}, ingest.CommitRejected, nil
	}
	commitCtx, cancel, err := ingestWriteContext(ctx)
	if err != nil {
		return reject(fmt.Errorf("收容提交已超时，本次未入库：%w", err))
	}
	defer cancel()

	if p.Ticket != nil && p.Ticket.MountID > 0 {
		m, ok := s.MountByID(p.Ticket.MountID)
		if !ok || m.State != model.MountStateOnline || !m.Capability.CanWrite() || !strings.EqualFold(m.UID, p.Ticket.MountUID) || m.RootPath != p.Ticket.MountRoot {
			return reject(fmt.Errorf("目标挂载文件夹状态已变化或不可写，已放弃提交"))
		}
	}

	ds := s.newDBStore()
	// 本地收容条目不携带外部媒体序号：保持「未指定序号 = -1」的统一语义
	if p.Record.Item.ExternalSource == "" {
		p.Record.Item.MediaIndex = -1
	}
	saved, err := ds.insertItem(commitCtx, p.Record)
	if err != nil {
		if p.Record.Storage == "in_place" && schema.IsSQLiteRelPathUniqueConstraint(err) {
			// 原地文件已在库中：保留用户磁盘原文件零改动，如实返回「已入库」
			p.Job.RejectCommit()
			p.Job.Finish()
			return model.AssetItem{}, ingest.CommitAlreadyIndexed, nil
		}
		return reject(err)
	}
	if p.Storage == "managed" && p.CopyStrategy != "" {
		s.lastManagedCopyStrategy = p.CopyStrategy
	}
	s.finishPreparedCommit(p, saved)
	return saved, ingest.CommitInserted, nil
}

// finishPreparedCommit 在提交成功后统一注销在途落位并刷新内存视图与队列。
func (s *LibraryStore) finishPreparedCommit(p *ingest.PreparedIngest, saved model.AssetItem) {
	if p.Placed && p.RelativePath != "" && p.Ticket != nil && p.Ticket.Runtime != nil {
		if p.Ticket.MountID > 0 {
			p.Ticket.Runtime.RemoveMountInflight(p.Ticket.MountID, p.RelativePath)
		} else {
			p.Ticket.Runtime.RemoveInflight(p.RelativePath)
		}
	}
	// 文件已转为正式条目：清掉落位字段，避免误调 Discard 时删掉刚提交的文件
	p.Placed = false
	p.TargetPath = ""
	p.StagedPath = ""
	if p.Job != nil {
		p.Job.Finish()
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
}

// BeginExternalImageTicket 阶段 0（主线程只读）：校验库可写与卡死上限，返回外部图片后台写盘票据。
func (s *LibraryStore) BeginExternalImageTicket(ctx context.Context) (*ingest.IngestTicket, error) {
	if s == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
	}
	if err := s.requireExternalWritable(); err != nil {
		return nil, err
	}
	ticket, err := s.beginIngestTicket(false, "资产库处于只读保护状态，无法写入新条目")
	if err != nil {
		if errors.Is(err, ingest.ErrIngestStuck) {
			return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", ingest.ErrIngestStuck.Error())
		}
		var externalErr *model.ExternalError
		if errors.As(err, &externalErr) {
			return nil, err
		}
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", err.Error())
	}
	if s.hubMode {
		coll, ok := s.CollectionsMount()
		if !ok || coll.State != model.MountStateOnline || !coll.Capability.CanWrite() {
			return nil, model.ExternalErrorf(model.ExternalErrorReadOnly, "内置收藏夹媒体目录不可用或只读，无法保存外部图片")
		}
		ticket.MountID = coll.ID
		ticket.MountUID = coll.UID
		ticket.MountRoot = coll.RootPath
		ticket.Space = model.ItemSpaceCollection
		ticket.DefaultTier = ""
	}
	return ticket, nil
}

// externalCommitGuard 复验外部提交前置条件；返回的错误均为可直接展示的 ExternalError。
func (s *LibraryStore) externalCommitGuard(ctx context.Context, ticket *ingest.IngestTicket) error {
	if s == nil {
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库，无法写入条目")
	}
	if ticket == nil {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.Runtime {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "资产库已切换，本次收容已放弃")
	}
	if s.db == nil {
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立，无法写入条目")
	}
	if s.IsLibraryReadOnly {
		return model.ExternalErrorf(model.ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	}
	if s.IsLibraryDisconnected {
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if ctx != nil && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ingest.ErrIngestCanceled, ctx.Err())
	}
	if ticket.Ctx != nil && ticket.Ctx.Err() != nil {
		return fmt.Errorf("%w: 库级操作已取消", ingest.ErrIngestCanceled)
	}
	return nil
}

// commitPreparedExternal 把已落位的外部图片单事务落库；失败时不删文件（交给调用方 Discard）。
func (s *LibraryStore) commitPreparedExternal(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, error) {
	if p == nil || p.Ticket == nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "收容准备结果无效")
	}
	if err := s.externalCommitGuard(ctx, p.Ticket); err != nil {
		return model.AssetItem{}, err
	}
	commitCtx, cancel, err := ingestWriteContext(ctx)
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("%w: 提交已超时，本次未入库：%w", ingest.ErrIngestCanceled, err)
	}
	defer cancel()
	saved, err := s.newDBStore().insertExternalItem(commitCtx, p.Record, p.ExternalSource, p.ExternalID, p.ExternalMetaJSON)
	if err != nil {
		return model.AssetItem{}, err
	}
	if p.Job != nil {
		p.Job.Transition(ingest.StateReady, ingest.StateCommitting)
	}
	s.finishPreparedCommit(p, saved)
	return saved, nil
}

// CommitExternalImage 阶段 2（主线程）：把准备好的浏览器收图提交写入 SQLite。
func (s *LibraryStore) CommitExternalImage(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, error) {
	if p == nil || p.Ticket == nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "收容准备结果无效")
	}
	if !p.IsExternal {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "收容准备结果不是外部图片")
	}
	return s.commitPreparedExternal(ctx, p)
}

// IngestExternalClipContext 带请求上下文的外部剪藏入口（用于 link / note 在主线程限期写入）。
// 图片走与桥接完全一致的三段式：取票 → 后台写盘落位 → 主线程提交。
func (s *LibraryStore) IngestExternalClipContext(ctx context.Context, in model.ExternalClipInput) (model.AssetItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "image":
		if err := ctx.Err(); err != nil {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		ticket, err := s.BeginExternalImageTicket(ctx)
		if err != nil {
			return model.AssetItem{}, err
		}
		prepared, err := ingest.PrepareExternalImage(ctx, ticket, in)
		if err != nil {
			return model.AssetItem{}, err
		}
		saved, err := s.CommitExternalImage(ctx, prepared)
		if err != nil {
			if dErr := ingest.DiscardPreparedIngest(prepared); dErr != nil {
				return model.AssetItem{}, fmt.Errorf("%w；%w", err, dErr)
			}
			return model.AssetItem{}, err
		}
		s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
		return saved, nil
	case "link":
		if err := s.requireExternalWritable(); err != nil {
			return model.AssetItem{}, err
		}
		if err := ctx.Err(); err != nil {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		return s.insertExternalClipLinkContext(ctx, in)
	case "note":
		if err := s.requireExternalWritable(); err != nil {
			return model.AssetItem{}, err
		}
		if err := ctx.Err(); err != nil {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		return s.insertExternalClipNoteContext(ctx, in)
	default:
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}

// LookupExternalRecords 批量查询外部条目存在状态（含软删除行），供 X 书签阶段 0 去重。
func (s *LibraryStore) LookupExternalRecords(ctx context.Context, source string, externalIDs []string) (map[string]model.ExternalExistingState, error) {
	result := make(map[string]model.ExternalExistingState)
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
		return result, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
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
		rows, err := s.db.Query(queryCtx,
			`SELECT external_id, deleted_at FROM items WHERE external_source = ? AND external_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询外部条目状态失败: %w", err)
		}
		for _, row := range rows.Values {
			if len(row) < 2 {
				continue
			}
			id, _ := row[0].(string)
			if id == "" {
				continue
			}
			deleted := row[1] != nil
			result[id] = model.ExternalExistingState{Exists: true, SoftDeleted: deleted}
		}
	}
	return result, nil
}

// insertExternalClipLinkContext 在主线程限期写入一条 browser_clip 链接卡片。
func (s *LibraryStore) insertExternalClipLinkContext(ctx context.Context, in model.ExternalClipInput) (model.AssetItem, error) {
	linkURL, err := ingest.NormalizeExternalHTTPURL(in.URL)
	if err != nil {
		return model.AssetItem{}, err
	}
	if linkURL == "" {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "链接条目缺少 url")
	}
	sourceURL, err := ingest.NormalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return model.AssetItem{}, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = linkURL
	}
	title := ingest.CleanExternalTitle(in.Title)
	if title == "" {
		title = ingest.CleanExternalTitle(linkURL)
	}

	now := s.nowFn()
	item := model.AssetItem{
		Title:       title,
		Kind:        model.AssetKindLink,
		Note:        in.Note,
		SourceURL:   urlColumn,
		OCR:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio: 1.38,
		CreatedAt:   now,
		UpdatedAt:   now,
		ThumbStatus: model.OCRStatusNotApplicable,
	}
	rec := ingest.ItemRecordFor(item, "", "", title, "", nil, "", urlColumn, "")
	meta, err := model.EncodeExternalMeta(map[string]any{
		"kind":       "link",
		"url":        linkURL,
		"source_url": sourceURL,
		"title":      title,
	})
	if err != nil {
		return model.AssetItem{}, err
	}
	saved, err := s.insertExternalRecordContext(ctx, rec, model.ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// insertExternalClipNoteContext 在主线程限期写入一条 browser_clip 笔记片段。
func (s *LibraryStore) insertExternalClipNoteContext(ctx context.Context, in model.ExternalClipInput) (model.AssetItem, error) {
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "笔记片段缺少正文")
	}
	sourceURL, err := ingest.NormalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return model.AssetItem{}, err
	}
	pageURL, err := ingest.NormalizeExternalHTTPURL(in.URL)
	if err != nil {
		return model.AssetItem{}, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = pageURL
	}
	title := ingest.CleanExternalTitle(in.Title)
	if title == "" {
		firstLine := body
		if idx := strings.IndexAny(body, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(body[:idx])
		}
		title = model.TruncateRunes(ingest.FilenameSafeText(firstLine), 28)
	}
	title = model.TruncateRunes(title, 120)

	now := s.nowFn()
	item := model.AssetItem{
		Title:         title,
		Kind:          model.AssetKindNote,
		Note:          in.Note,
		SourceURL:     urlColumn,
		OCR:           model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio:   1.18,
		BodyRuneCount: utf8.RuneCountInString(body),
		BodyBytes:     len(body),
		CreatedAt:     now,
		UpdatedAt:     now,
		ThumbStatus:   model.OCRStatusNotApplicable,
	}
	rec := ingest.ItemRecordFor(item, "", "", title, "", nil, "", urlColumn, body)
	meta, err := model.EncodeExternalMeta(map[string]any{
		"kind":       "note",
		"url":        pageURL,
		"source_url": sourceURL,
		"title":      title,
	})
	if err != nil {
		return model.AssetItem{}, err
	}
	saved, err := s.insertExternalRecordContext(ctx, rec, model.ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// SyncOneExternalXBookmark 在主线程单事务提交一条 X 书签条目（已存在则按需补标签，新图使用预落位结果 prep）。
// 返回 outcome（"inserted" / "updated" / "skipped"）；"failed" 时同时返回带中文原因的错误。
func (s *LibraryStore) SyncOneExternalXBookmark(ctx context.Context, batch model.ExternalSyncBatch, item model.ExternalSyncItem, prep *ingest.PreparedIngest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) (string, error) {
		if prep != nil {
			if dErr := ingest.DiscardPreparedIngest(prep); dErr != nil {
				return "failed", fmt.Errorf("%w；%w", err, dErr)
			}
		}
		return "failed", err
	}
	if err := s.requireExternalWritable(); err != nil {
		return fail(err)
	}
	source := strings.TrimSpace(batch.Source)
	if source == "" {
		source = model.ExternalSourceXBookmark
	}
	if source != model.ExternalSourceXBookmark {
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source))
	}
	if err := ctx.Err(); err != nil {
		return fail(fmt.Errorf("%w: 桌面端处理超时，本次未写入，下次同步会重试", ingest.ErrIngestCanceled))
	}
	if item.PrepareError != "" {
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "%s", item.PrepareError))
	}
	externalID := strings.TrimSpace(item.ExternalID)
	if externalID == "" {
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "条目缺少 external_id，已跳过"))
	}
	tags := ingest.NormalizeExternalTags(ingest.EffectiveExternalTags(item.Tags, batch.Tags))

	existing, found, err := s.findExternalItem(source, externalID)
	if err != nil {
		return fail(err)
	}
	if found {
		if prep != nil {
			if dErr := ingest.DiscardPreparedIngest(prep); dErr != nil {
				return "failed", fmt.Errorf("%w: 书签已存在，但清理多余图片失败（%v）", libfs.ErrIngestCleanup, dErr)
			}
		}
		// 用户删掉的书签卡视为已处理过：计 skipped，不补标签、不改那一行，
		// 否则会与唯一索引冲突、让撤回删除失败。
		if existing.DeletedAt {
			return "skipped", nil
		}
		missing := ingest.MissingExternalTags(existing.Tags, tags)
		if len(missing) == 0 {
			return "skipped", nil
		}
		if err := s.appendExternalTags(existing.ID, missing); err != nil {
			return "failed", err
		}
		s.applyExternalTagsToMemory(existing.ID, missing)
		return "updated", nil
	}

	kind := strings.ToLower(strings.TrimSpace(item.Kind))
	switch kind {
	case "image":
		if prep == nil || !prep.IsExternal {
			return fail(model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡"))
		}
		preparedName := filepath.Base(prep.TargetPath)
		imageURL, altText := "", ""
		if item.Image != nil {
			imageURL = item.Image.URL
			altText = item.Image.AltText
		}
		meta := ingest.BuildXBookmarkMeta(item, batch.FolderName, imageURL, altText)
		meta["filename"] = preparedName
		metaJSON, err := model.EncodeExternalMeta(meta)
		if err != nil {
			return fail(err)
		}
		prep.Record.Item.Tags = tags
		prep.Record.Item.ExternalSource = source
		prep.ExternalSource = source
		prep.ExternalID = externalID
		prep.ExternalMetaJSON = metaJSON
		if _, err := s.commitPreparedExternal(ctx, prep); err != nil {
			if schema.IsSQLiteUniqueConstraint(err, "items.external_source") {
				// 极端并发下同一条已被另一条投递写入：按已存在安全处理并清掉多余副本
				if dErr := ingest.DiscardPreparedIngest(prep); dErr != nil {
					return "failed", fmt.Errorf("%w: 书签并发去重成功，但清理多余图片失败（%v）", libfs.ErrIngestCleanup, dErr)
				}
				return "skipped", nil
			}
			return fail(err)
		}
		return "inserted", nil
	case "link":
		rec, meta, err := ingest.BuildExternalXLinkRecord(item, batch, source, tags, s.nowFn())
		if err != nil {
			return fail(err)
		}
		if _, err := s.insertExternalRecordContext(ctx, rec, source, externalID, meta); err != nil {
			if schema.IsSQLiteUniqueConstraint(err, "items.external_source") {
				return "skipped", nil
			}
			return "failed", err
		}
		return "inserted", nil
	case "note":
		rec, meta, err := ingest.BuildExternalXNoteRecord(item, batch, source, tags, s.nowFn())
		if err != nil {
			return fail(err)
		}
		if _, err := s.insertExternalRecordContext(ctx, rec, source, externalID, meta); err != nil {
			if schema.IsSQLiteUniqueConstraint(err, "items.external_source") {
				return "skipped", nil
			}
			return "failed", err
		}
		return "inserted", nil
	default:
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的条目类型: %q（只支持 image / link / note）", item.Kind))
	}
}

// InFlightIngestCount 返回当前正在后台准备或等待提交的本地/外部收容任务数。
func (s *LibraryStore) InFlightIngestCount() int {
	if s == nil {
		return 0
	}
	return int(s.ingestRuntime.ActiveCount())
}

// CancelAllIngest 取消当前全部在途收容任务（切库、关闭、用户点击取消或退出时调用）。
// 这里只取消、不立刻换代号：退出流程需要在这个 runtime 上等待清理完成；
// 之后若再次取票，beginIngestTicket 会发现上下文已取消并自动推进代号。
func (s *LibraryStore) CancelAllIngest() {
	if s == nil || s.ingestRuntime == nil {
		return
	}
	s.ingestRuntime.Cancel()
}

// WaitIngestCleanup 在给定超时内等待未卡死的后台清理完成，返回仍未退出的任务数。
func (s *LibraryStore) WaitIngestCleanup(timeout time.Duration) int {
	if s == nil {
		return 0
	}
	rt := s.ingestRuntime
	if rt == nil {
		return 0
	}
	deadline := time.Now().Add(timeout)
	for {
		remaining := int(rt.ActiveCount()) + int(rt.CleaningCount())
		if remaining <= 0 {
			return 0
		}
		if !time.Now().Before(deadline) {
			return remaining
		}
		time.Sleep(5 * time.Millisecond)
	}
}
