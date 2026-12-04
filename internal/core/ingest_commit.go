package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

// ingestCommitTimeout 是单条主线程提交的写库超时上限；调用方截止时间更早时取剩余时间。
const ingestCommitTimeout = 15 * time.Second

// sqliteConstraintCode 是 SQLITE_CONSTRAINT 的主结果码。
const sqliteConstraintCode = 19

// isSQLiteUniqueConstraint 判断错误是否是指定列/索引上的唯一约束冲突。
func isSQLiteUniqueConstraint(err error, contains string) bool {
	if err == nil {
		return false
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqliteConstraintCode {
		return contains == "" || strings.Contains(sqliteErr.Message, contains)
	}
	return contains != "" && strings.Contains(err.Error(), "UNIQUE constraint failed: "+contains)
}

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
func (s *LibraryStore) CommitIngest(ctx context.Context, p *PreparedIngest) (AssetItem, CommitOutcome, error) {
	if s == nil || p == nil || p.Ticket == nil {
		return AssetItem{}, CommitRejected, errors.New("收容准备结果无效")
	}
	if p.Job == nil {
		return AssetItem{}, CommitRejected, errors.New("收容准备结果缺少任务句柄")
	}
	reject := func(err error) (AssetItem, CommitOutcome, error) {
		p.Job.rejectCommit()
		p.Job.finish()
		return AssetItem{}, CommitRejected, err
	}
	if !p.Job.transition(ingestStateReady, ingestStateCommitting) {
		return AssetItem{}, CommitRejected, errors.New("收容任务已结束，无法提交")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ticket := p.Ticket
	if ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.runtime {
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
	if p.Job.ctx != nil && p.Job.ctx.Err() != nil {
		return reject(errors.New("收容批次已取消，本次未入库"))
	}
	if p.Skipped {
		// 空文件/目录/失效路径：按跳过处理，不写库也不留文件
		p.Job.rejectCommit()
		p.Job.finish()
		return AssetItem{}, CommitRejected, nil
	}
	commitCtx, cancel, err := ingestWriteContext(ctx)
	if err != nil {
		return reject(fmt.Errorf("收容提交已超时，本次未入库：%w", err))
	}
	defer cancel()

	ds := &dbStore{db: s.db}
	// 本地收容条目不携带外部媒体序号：保持「未指定序号 = -1」的统一语义
	if p.Record.item.ExternalSource == "" {
		p.Record.item.MediaIndex = -1
	}
	saved, err := ds.insertItem(commitCtx, p.Record)
	if err != nil {
		if p.Record.storage == "in_place" && isSQLiteUniqueConstraint(err, "items.rel_path") {
			// 原地文件已在库中：保留用户磁盘原文件零改动，如实返回「已入库」
			p.Job.rejectCommit()
			p.Job.finish()
			return AssetItem{}, CommitAlreadyIndexed, nil
		}
		return reject(err)
	}
	if p.Storage == "managed" && p.CopyStrategy != "" {
		s.lastManagedCopyStrategy = p.CopyStrategy
	}
	s.finishPreparedCommit(p, saved)
	return saved, CommitInserted, nil
}

// finishPreparedCommit 在提交成功后统一注销在途落位并刷新内存视图与队列。
func (s *LibraryStore) finishPreparedCommit(p *PreparedIngest, saved AssetItem) {
	if p.placed && p.RelativePath != "" && p.Ticket != nil && p.Ticket.runtime != nil {
		p.Ticket.runtime.removeInflight(p.RelativePath)
	}
	// 文件已转为正式条目：清掉落位字段，避免误调 Discard 时删掉刚提交的文件
	p.placed = false
	p.TargetPath = ""
	p.StagedPath = ""
	if p.Job != nil {
		p.Job.finish()
	}
	p.Ticket.finishActive()
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
}

// BeginExternalImageTicket 阶段 0（主线程只读）：校验库可写与卡死上限，返回外部图片后台写盘票据。
func (s *LibraryStore) BeginExternalImageTicket(ctx context.Context) (*IngestTicket, error) {
	if s == nil {
		return nil, externalErrorf(ExternalErrorUnmounted, "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
	}
	if err := s.requireExternalWritable(); err != nil {
		return nil, err
	}
	ticket, err := s.beginIngestTicket(false, "资产库处于只读保护状态，无法写入新条目")
	if err != nil {
		if errors.Is(err, ErrIngestStuck) {
			return nil, externalErrorf(ExternalErrorDatabase, "%s", ErrIngestStuck.Error())
		}
		var externalErr *ExternalError
		if errors.As(err, &externalErr) {
			return nil, err
		}
		return nil, externalErrorf(ExternalErrorDatabase, "%s", err.Error())
	}
	ticket.runtime.addActive()
	ticket.counted = true
	return ticket, nil
}

// runExternalIngestPrepare 用与本地收容相同的取消/卡死语义执行一次外部图片准备：
// 后台协程写盘，外层在取消后宽限等待；卡死时立即归还槽位与在途计数，晚到的结果自行清理。
func runExternalIngestPrepare(ctx context.Context, ticket *IngestTicket, prepare func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if ticket == nil || ticket.runtime == nil || ticket.gate == nil {
		return nil, externalErrorf(ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	base := context.Background()
	if ticket.Ctx != nil {
		base = ticket.Ctx
	}
	merged, cancelMerged := context.WithCancel(base)
	stopWatch := context.AfterFunc(ctx, cancelMerged)
	defer func() {
		stopWatch()
		cancelMerged()
	}()
	if err := merged.Err(); err != nil {
		ticket.finishActive()
		return nil, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
	}
	gate := ticket.gate
	if gate.stuckExceeded() {
		ticket.finishActive()
		return nil, externalErrorf(ExternalErrorDatabase, "%s", ErrIngestStuck.Error())
	}
	if err := gate.acquire(merged); err != nil {
		ticket.finishActive()
		return nil, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
	}
	slot := &ingestSlot{gate: gate}
	slot.held.Store(true)
	ch := make(chan ingestResult, 1)
	var state atomic.Int32
	var stuck, workerDone atomic.Bool
	declareStuck := func() {
		if stuck.CompareAndSwap(false, true) {
			gate.enterStuck()
			ticket.runtime.cleaning.Add(1)
			// 工作协程恰好已经收尾：撤回刚加上的计数，避免永久泄漏
			if workerDone.Load() && stuck.CompareAndSwap(true, false) {
				gate.leaveStuck()
				if ticket.runtime.cleaning.Add(-1) < 0 {
					ticket.runtime.cleaning.Store(0)
				}
			}
		}
	}
	finishStuck := func() {
		workerDone.Store(true)
		if stuck.CompareAndSwap(true, false) {
			gate.leaveStuck()
			if ticket.runtime.cleaning.Add(-1) < 0 {
				ticket.runtime.cleaning.Store(0)
			}
		}
	}

	go func() {
		prepared, err := prepare(merged)
		if err != nil {
			state.Store(ingestStateAbandoned)
			ch <- ingestResult{err: err}
			finishStuck()
			return
		}
		if !state.CompareAndSwap(ingestStatePreparing, ingestStateReady) {
			_ = prepared.discardFiles()
			ch <- ingestResult{err: fmt.Errorf("%w: 准备结果已过期", ErrIngestCanceled)}
			finishStuck()
			return
		}
		ch <- ingestResult{prepared: prepared}
		finishStuck()
	}()

	select {
	case result := <-ch:
		slot.release()
		if result.err != nil {
			ticket.finishActive()
		}
		return result.prepared, result.err
	case <-merged.Done():
		select {
		case result := <-ch:
			slot.release()
			if result.err != nil {
				ticket.finishActive()
			}
			return result.prepared, result.err
		case <-time.After(ingestStuckGrace):
			if state.CompareAndSwap(ingestStatePreparing, ingestStateAbandoned) {
				declareStuck()
				slot.release()
				ticket.finishActive()
				return nil, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", merged.Err())
			}
			result := <-ch
			slot.release()
			if result.err != nil {
				ticket.finishActive()
			}
			return result.prepared, result.err
		}
	}
}

// externalImagePrepare 描述一次外部图片的纯写盘准备参数。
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

// prepareExternalImageBytes 把外部图片字节分块写暂存、独占落位到 files/ 并构造落库记录。
func prepareExternalImageBytes(ctx context.Context, ticket *IngestTicket, spec externalImagePrepare) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, externalErrorf(ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	loc := ticket.Loc
	io := ingestIO{ctx: ctx, hooks: ticket.hooks}
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("bridge-%d-%d.tmp", ticket.Now.UnixNano(), externalTempSeq.Add(1)))
	sum, err := io.writeBytes(tmpPath, spec.Bytes)
	if err != nil {
		return nil, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	name, err := placeIngestStaged(ticket, io, tmpPath, spec.RawName)
	if err != nil {
		return nil, removeResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
	}
	relPath := ingestRelPathForName(name)
	targetPath := filepath.Join(loc.FilesDirPath(), name)
	if err := io.context().Err(); err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		cause := fmt.Errorf("读取刚写入的图片失败: %w", err)
		return nil, errors.Join(cause, discardPlacedTarget(ticket, targetPath, relPath))
	}
	title := cleanExternalTitle(spec.Title)
	if title == "" {
		title = cleanExternalTitle(strings.TrimSuffix(name, filepath.Ext(name)))
	}
	item := buildFileItemForKind(targetPath, spec.Ext, AssetKindImage, title, info.Size(), ticket.Now)
	if spec.Note != "" {
		item.Note = spec.Note
	}
	if len(spec.Tags) > 0 {
		item.Tags = append([]string(nil), spec.Tags...)
	}
	item.SourceURL = spec.URLColumn
	rec := itemRecordFor(item, "managed", relPath, title, spec.Ext, info, "", spec.URLColumn, "")
	rec.sha256 = sum

	meta := spec.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	meta["filename"] = name
	metaJSON, err := encodeExternalMeta(meta)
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
		placed:           true,
	}, nil
}

// PrepareExternalImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为通用浏览器收图执行后台写盘与落位。
func PrepareExternalImage(ctx context.Context, ticket *IngestTicket, in ExternalClipInput) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, externalErrorf(ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if len(in.ImageBytes) == 0 {
		return nil, externalErrorf(ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
	}
	ext, ok := normalizeImageExt(filepath.Ext(in.FileName), in.ImageBytes)
	if !ok {
		return nil, externalErrorf(ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	imageURL, err := normalizeExternalHTTPURL(in.URL)
	if err != nil {
		return nil, err
	}
	sourceURL, err := normalizeExternalHTTPURL(in.SourceURL)
	if err != nil {
		return nil, err
	}
	urlColumn := sourceURL
	if urlColumn == "" {
		urlColumn = imageURL
	}
	title := cleanExternalTitle(in.Title)
	rawName := sanitizeExternalFileName(in.FileName, ext)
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
			Source:     ExternalSourceBrowserClip,
			ExternalID: "",
			Meta:       meta,
		})
	})
}

// PrepareExternalSyncImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为 X 书签同步图片执行后台写盘与落位。
func PrepareExternalSyncImage(ctx context.Context, ticket *IngestTicket, item ExternalSyncItem) (*PreparedIngest, error) {
	if ticket == nil {
		return nil, externalErrorf(ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if item.Image == nil || len(item.Image.Bytes) == 0 {
		return nil, externalErrorf(ExternalErrorImageBytesRequired, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡")
	}
	ext, ok := normalizeImageExt(filepath.Ext(item.Image.FileName), item.Image.Bytes)
	if !ok {
		return nil, externalErrorf(ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	urlColumn, err := normalizeExternalHTTPURL(item.URL)
	if err != nil {
		return nil, err
	}
	baseTitle := strings.TrimSuffix(cleanExternalTitle(item.Name), filepath.Ext(item.Name))
	imageTitle := baseTitle
	if baseTitle == "" || IsAutoGeneratedXTitle(item.Name) {
		if summary := generatedXPostTitle(item, item.Image.AltText); summary != "" {
			imageTitle = summary
		}
	}
	rawName := sanitizeExternalFileName(item.Image.FileName, ext)
	return runExternalIngestPrepare(ctx, ticket, func(ioCtx context.Context) (*PreparedIngest, error) {
		return prepareExternalImageBytes(ioCtx, ticket, externalImagePrepare{
			Bytes:      item.Image.Bytes,
			Ext:        ext,
			RawName:    rawName,
			Title:      imageTitle,
			Note:       item.Note,
			URLColumn:  urlColumn,
			Source:     ExternalSourceXBookmark,
			ExternalID: strings.TrimSpace(item.ExternalID),
			// external_meta 依赖整批 folder 名，提交时统一组装
			Meta: nil,
		})
	})
}

// externalCommitGuard 复验外部提交前置条件；返回的错误均为可直接展示的 ExternalError。
func (s *LibraryStore) externalCommitGuard(ctx context.Context, ticket *IngestTicket) error {
	if s == nil {
		return externalErrorf(ExternalErrorUnmounted, "尚未挂载资产库，无法写入条目")
	}
	if ticket == nil {
		return externalErrorf(ExternalErrorDatabase, "收容票据缺失，本次未写入")
	}
	if ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.runtime {
		return externalErrorf(ExternalErrorDatabase, "资产库已切换，本次收容已放弃")
	}
	if s.db == nil {
		return externalErrorf(ExternalErrorDatabase, "数据库连接未建立，无法写入条目")
	}
	if s.IsLibraryReadOnly {
		return externalErrorf(ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	}
	if s.IsLibraryDisconnected {
		return externalErrorf(ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	}
	if ctx != nil && ctx.Err() != nil {
		return externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", ctx.Err())
	}
	if ticket.Ctx != nil && ticket.Ctx.Err() != nil {
		return externalErrorf(ExternalErrorDatabase, "本次收容已取消，未写入条目")
	}
	return nil
}

// commitPreparedExternal 把已落位的外部图片单事务落库；失败时不删文件（交给调用方 Discard）。
func (s *LibraryStore) commitPreparedExternal(ctx context.Context, p *PreparedIngest) (AssetItem, error) {
	if p == nil || p.Ticket == nil {
		return AssetItem{}, externalErrorf(ExternalErrorDatabase, "收容准备结果无效")
	}
	if err := s.externalCommitGuard(ctx, p.Ticket); err != nil {
		return AssetItem{}, err
	}
	commitCtx, cancel, err := ingestWriteContext(ctx)
	if err != nil {
		return AssetItem{}, externalErrorf(ExternalErrorDatabase, "提交已超时，本次未入库：%v", err)
	}
	defer cancel()
	saved, err := (&dbStore{db: s.db}).insertExternalItem(commitCtx, p.Record, p.ExternalSource, p.ExternalID, p.ExternalMetaJSON)
	if err != nil {
		return AssetItem{}, err
	}
	s.finishPreparedCommit(p, saved)
	return saved, nil
}

// CommitExternalImage 阶段 2（主线程）：把准备好的浏览器收图提交写入 SQLite。
func (s *LibraryStore) CommitExternalImage(ctx context.Context, p *PreparedIngest) (AssetItem, error) {
	if p == nil || p.Ticket == nil {
		return AssetItem{}, externalErrorf(ExternalErrorDatabase, "收容准备结果无效")
	}
	if !p.IsExternal {
		return AssetItem{}, externalErrorf(ExternalErrorDatabase, "收容准备结果不是外部图片")
	}
	return s.commitPreparedExternal(ctx, p)
}

// IngestExternalClipContext 带请求上下文的外部剪藏入口（用于 link / note 在主线程限期写入）。
// 图片走与桥接完全一致的三段式：取票 → 后台写盘落位 → 主线程提交。
func (s *LibraryStore) IngestExternalClipContext(ctx context.Context, in ExternalClipInput) (AssetItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "image":
		if err := ctx.Err(); err != nil {
			return AssetItem{}, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		ticket, err := s.BeginExternalImageTicket(ctx)
		if err != nil {
			return AssetItem{}, err
		}
		prepared, err := PrepareExternalImage(ctx, ticket, in)
		if err != nil {
			return AssetItem{}, err
		}
		saved, err := s.CommitExternalImage(ctx, prepared)
		if err != nil {
			_ = DiscardPreparedIngest(prepared)
			return AssetItem{}, err
		}
		s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
		return saved, nil
	case "link":
		if err := s.requireExternalWritable(); err != nil {
			return AssetItem{}, err
		}
		if err := ctx.Err(); err != nil {
			return AssetItem{}, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		return s.insertExternalClipLinkContext(ctx, in)
	case "note":
		if err := s.requireExternalWritable(); err != nil {
			return AssetItem{}, err
		}
		if err := ctx.Err(); err != nil {
			return AssetItem{}, externalErrorf(ExternalErrorDatabase, "本次收容已取消：%v", err)
		}
		return s.insertExternalClipNoteContext(ctx, in)
	default:
		return AssetItem{}, externalErrorf(ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}

// LookupExternalRecords 批量查询外部条目存在状态（含软删除行），供 X 书签阶段 0 去重。
func (s *LibraryStore) LookupExternalRecords(ctx context.Context, source string, externalIDs []string) (map[string]ExternalExistingState, error) {
	result := make(map[string]ExternalExistingState)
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
			result[id] = ExternalExistingState{Exists: true, SoftDeleted: deleted}
		}
	}
	return result, nil
}

// insertExternalClipLinkContext 在主线程限期写入一条 browser_clip 链接卡片。
func (s *LibraryStore) insertExternalClipLinkContext(ctx context.Context, in ExternalClipInput) (AssetItem, error) {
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
	saved, err := s.insertExternalRecordContext(ctx, rec, ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return AssetItem{}, err
	}
	s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// insertExternalClipNoteContext 在主线程限期写入一条 browser_clip 笔记片段。
func (s *LibraryStore) insertExternalClipNoteContext(ctx context.Context, in ExternalClipInput) (AssetItem, error) {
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
	saved, err := s.insertExternalRecordContext(ctx, rec, ExternalSourceBrowserClip, "", meta)
	if err != nil {
		return AssetItem{}, err
	}
	s.notifyMain(NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}

// buildExternalXLinkRecord 组装视频 / GIF 推文的链接卡片记录与 external_meta。
func buildExternalXLinkRecord(item ExternalSyncItem, batch ExternalSyncBatch, source string, tags []string, now time.Time) (itemRecord, string, error) {
	tweetURL, err := normalizeExternalHTTPURL(item.URL)
	if err != nil {
		return itemRecord{}, "", err
	}
	name := resolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = externalXDefaultName(item)
	}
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
	meta, err := encodeExternalMeta(buildXBookmarkMeta(item, batch.FolderName, "", ""))
	if err != nil {
		return itemRecord{}, "", err
	}
	return rec, meta, nil
}

// buildExternalXNoteRecord 组装纯文字推文卡片记录与 external_meta。
func buildExternalXNoteRecord(item ExternalSyncItem, batch ExternalSyncBatch, source string, tags []string, now time.Time) (itemRecord, string, error) {
	body := strings.TrimSpace(item.Note)
	if body == "" {
		body = strings.TrimSpace(item.Text)
	}
	if body == "" {
		return itemRecord{}, "", errors.New("纯文字推文没有正文内容")
	}
	tweetURL, err := normalizeExternalHTTPURL(item.URL)
	if err != nil {
		return itemRecord{}, "", err
	}
	name := resolveXItemTitle(item.Name, item, "")
	if name == "" {
		name = externalXDefaultName(item)
	}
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
	meta, err := encodeExternalMeta(buildXBookmarkMeta(item, batch.FolderName, "", ""))
	if err != nil {
		return itemRecord{}, "", err
	}
	return rec, meta, nil
}

// SyncOneExternalXBookmark 在主线程单事务提交一条 X 书签条目（已存在则按需补标签，新图使用预落位结果 prep）。
// 返回 outcome（"inserted" / "updated" / "skipped"）；"failed" 时同时返回带中文原因的错误。
func (s *LibraryStore) SyncOneExternalXBookmark(ctx context.Context, batch ExternalSyncBatch, item ExternalSyncItem, prep *PreparedIngest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) (string, error) {
		if prep != nil {
			_ = DiscardPreparedIngest(prep)
		}
		return "failed", err
	}
	if err := s.requireExternalWritable(); err != nil {
		return fail(err)
	}
	source := strings.TrimSpace(batch.Source)
	if source == "" {
		source = ExternalSourceXBookmark
	}
	if source != ExternalSourceXBookmark {
		return fail(externalErrorf(ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source))
	}
	if err := ctx.Err(); err != nil {
		return fail(externalErrorf(ExternalErrorDatabase, "桌面端处理超时，本次未写入，下次同步会重试"))
	}
	if item.PrepareError != "" {
		return fail(externalErrorf(ExternalErrorInvalidInput, "%s", item.PrepareError))
	}
	externalID := strings.TrimSpace(item.ExternalID)
	if externalID == "" {
		return fail(externalErrorf(ExternalErrorInvalidInput, "条目缺少 external_id，已跳过"))
	}
	tags := normalizeExternalTags(effectiveExternalTags(item.Tags, batch.Tags))

	existing, found, err := s.findExternalItem(source, externalID)
	if err != nil {
		return fail(err)
	}
	if found {
		if prep != nil {
			_ = DiscardPreparedIngest(prep)
		}
		// 用户删掉的书签卡视为已处理过：计 skipped，不补标签、不改那一行，
		// 否则会与唯一索引冲突、让撤回删除失败。
		if existing.DeletedAt {
			return "skipped", nil
		}
		missing := missingExternalTags(existing.Tags, tags)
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
			return fail(externalErrorf(ExternalErrorImageBytesRequired, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡"))
		}
		preparedName := filepath.Base(prep.TargetPath)
		imageURL, altText := "", ""
		if item.Image != nil {
			imageURL = item.Image.URL
			altText = item.Image.AltText
		}
		meta := buildXBookmarkMeta(item, batch.FolderName, imageURL, altText)
		meta["filename"] = preparedName
		metaJSON, err := encodeExternalMeta(meta)
		if err != nil {
			return fail(err)
		}
		prep.Record.item.Tags = tags
		prep.Record.item.ExternalSource = source
		prep.ExternalSource = source
		prep.ExternalID = externalID
		prep.ExternalMetaJSON = metaJSON
		if _, err := s.commitPreparedExternal(ctx, prep); err != nil {
			if isSQLiteUniqueConstraint(err, "items.external_source") {
				// 极端并发下同一条已被另一条投递写入：按已存在安全处理并清掉多余副本
				_ = DiscardPreparedIngest(prep)
				return "skipped", nil
			}
			return fail(err)
		}
		return "inserted", nil
	case "link":
		rec, meta, err := buildExternalXLinkRecord(item, batch, source, tags, s.nowFn())
		if err != nil {
			return fail(err)
		}
		if _, err := s.insertExternalRecordContext(ctx, rec, source, externalID, meta); err != nil {
			if isSQLiteUniqueConstraint(err, "items.external_source") {
				return "skipped", nil
			}
			return "failed", err
		}
		return "inserted", nil
	case "note":
		rec, meta, err := buildExternalXNoteRecord(item, batch, source, tags, s.nowFn())
		if err != nil {
			return fail(err)
		}
		if _, err := s.insertExternalRecordContext(ctx, rec, source, externalID, meta); err != nil {
			if isSQLiteUniqueConstraint(err, "items.external_source") {
				return "skipped", nil
			}
			return "failed", err
		}
		return "inserted", nil
	default:
		return fail(externalErrorf(ExternalErrorInvalidInput, "不支持的条目类型: %q（只支持 image / link / note）", item.Kind))
	}
}

// InFlightIngestCount 返回当前正在后台准备或等待提交的本地/外部收容任务数。
func (s *LibraryStore) InFlightIngestCount() int {
	if s == nil {
		return 0
	}
	rt := s.ingestRuntime
	if rt == nil {
		return 0
	}
	return int(rt.active.Load())
}

// CancelAllIngest 取消当前全部在途收容任务（切库、关闭、用户点击取消或退出时调用）。
// 这里只取消、不立刻换代号：退出流程需要在这个 runtime 上等待清理完成；
// 之后若再次取票，beginIngestTicket 会发现上下文已取消并自动推进代号。
func (s *LibraryStore) CancelAllIngest() {
	if s == nil || s.ingestRuntime == nil {
		return
	}
	s.ingestRuntime.cancel()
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
		remaining := int(rt.active.Load()) + int(rt.cleaning.Load())
		if remaining <= 0 {
			return 0
		}
		if !time.Now().Before(deadline) {
			return remaining
		}
		time.Sleep(5 * time.Millisecond)
	}
}
