package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *LibraryStore) currentIngestRuntime() *ingest.IngestRuntime {
	if s == nil {
		return nil
	}
	return s.ingestRuntime
}
func (s *LibraryStore) rotateIngestRuntime() *ingest.IngestRuntime {
	if s == nil {
		return nil
	}
	if s.ingestRuntime != nil {
		s.ingestRuntime.Cancel()
	}
	s.ingestGen++
	s.ingestRuntime = ingest.NewIngestRuntime()
	return s.ingestRuntime
}
func (s *LibraryStore) ingestGateOrDefault() *ingest.IngestGate {
	if s != nil && s.ingestGate != nil {
		return s.ingestGate
	}
	return ingest.CommonIngestGate()
}
func (s *LibraryStore) beginIngestTicket(fromNotch bool, readonlyMessage string) (*ingest.IngestTicket, error) {
	if s == nil || !s.HasActiveLibrary() {
		if s != nil {
			s.ShowOnboardingWindow = true
		}
		return nil, fmt.Errorf("%w: 请先选定一个文件夹作为资产库，再开始收集内容", ingest.ErrIngestLibraryUnavailable)
	}
	switch {
	case s.IsLibraryDisconnected:
		return nil, fmt.Errorf("%w: 当前资产库路径已失联，请先重新定位目录或切换库", ingest.ErrIngestLibraryUnavailable)
	case s.IsLibraryReadOnly:
		return nil, errors.New(readonlyMessage)
	case s.db == nil:
		return nil, fmt.Errorf("%w: 数据库连接未建立", ingest.ErrIngestLibraryUnavailable)
	}
	rt := s.ingestRuntime
	if rt == nil || rt.Ctx().Err() != nil {
		rt = s.rotateIngestRuntime()
	}
	gate := s.ingestGateOrDefault()
	if gate.StuckExceeded() {
		return nil, ingest.ErrIngestStuck
	}
	return &ingest.IngestTicket{Loc: *s.CurrentLocation, Gen: s.ingestGen, Ctx: rt.Ctx(), Now: s.triageNow(), FromNotch: fromNotch, Runtime: rt, Gate: gate, Hooks: s.ingestHooks}, nil
}
func (s *LibraryStore) writableIngestMount(mountUID string) (model.Mount, error) {
	m, ok := s.MountByUID(mountUID)
	if !ok || m.State == model.MountStateRemoved {
		return model.Mount{}, fmt.Errorf("找不到目标挂载文件夹: %s", mountUID)
	}
	if m.State != model.MountStateOnline || !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("文件夹「%s」离线或只读保护，无法收容新文件", m.DisplayName)
	}
	return m, nil
}
func applyMountIngestTarget(ticket *ingest.IngestTicket, m model.Mount) {
	if ticket != nil {
		ticket.MountID, ticket.MountUID, ticket.MountRoot, ticket.DefaultTier, ticket.Space = m.ID, m.UID, m.RootPath, m.DefaultTier.DefaultTierForScannedFile(), model.ItemSpaceMount
	}
}
func (s *LibraryStore) hubInboxIngestMount() (model.Mount, error) {
	m, ok := s.InboxMount()
	if !ok || m.State != model.MountStateOnline || !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("「全部」目录未就绪、离线或只读保护，无法收容新文件")
	}
	return m, nil
}
func (s *LibraryStore) mountContainingSource(sourcePath string) (model.Mount, bool) {
	if !s.hubMode || trim(sourcePath) == "" || s.CurrentLocation == nil {
		return model.Mount{}, false
	}
	absPath, err := filepath.Abs(sourcePath)
	if err != nil {
		return model.Mount{}, false
	}
	var best model.Mount
	bestLen := -1
	for _, m := range s.mounts {
		if m.State == model.MountStateOnline && m.Capability.CanWrite() && trim(m.RootPath) != "" {
			if within, wErr := libfs.RealPathWithin(m.RootPath, absPath); wErr == nil && within && len(m.RootPath) > bestLen {
				best, bestLen = m, len(m.RootPath)
			}
		}
	}
	return best, bestLen >= 0
}
func (s *LibraryStore) hubIngestTargetForPath(sourcePath string) (model.Mount, error) {
	if m, ok := s.mountContainingSource(sourcePath); ok {
		return m, nil
	}
	return s.hubInboxIngestMount()
}
func (s *LibraryStore) BeginMountFileIngest(mountUID string, paths []string, fromNotch bool) (batch *ingest.IngestBatch, jobs []*ingest.IngestJob, err error) {
	defer catchErr(&err)
	m := must(s.writableIngestMount(mountUID))
	ticket := must(s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件"))
	applyMountIngestTarget(ticket, m)
	batch, jobs = ingest.NewIngestBatch(context.Background(), fromNotch, len(paths)), make([]*ingest.IngestJob, 0, len(paths))
	for _, source := range paths {
		jobs = append(jobs, ingest.NewIngestJob(ticket, batch, source, nil, "", false))
	}
	return batch, jobs, nil
}
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (batch *ingest.IngestBatch, jobs []*ingest.IngestJob, err error) {
	defer catchErr(&err)
	baseTicket := must(s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）"))
	targets := make([]model.Mount, 0, len(paths))
	if s.hubMode {
		for _, source := range paths {
			targets = append(targets, must(s.hubIngestTargetForPath(source)))
		}
	}
	batch, jobs = ingest.NewIngestBatch(context.Background(), fromNotch, len(paths)), make([]*ingest.IngestJob, 0, len(paths))
	for i, source := range paths {
		ticket := baseTicket
		if s.hubMode {
			perFile := *baseTicket
			applyMountIngestTarget(&perFile, targets[i])
			ticket = &perFile
		}
		jobs = append(jobs, ingest.NewIngestJob(ticket, batch, source, nil, "", false))
	}
	return batch, jobs, nil
}
func (s *LibraryStore) beginImageBytesIngestFor(mountUID string, data []byte, ext string, fromNotch bool) (batch *ingest.IngestBatch, job *ingest.IngestJob, err error) {
	defer catchErr(&err)
	guardf(len(data) == 0, "图片内容为空，未创建空白卡片")
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	guardf(!ok, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
	var target model.Mount
	hasTarget := mountUID != ""
	readonlyMsg := pick(hasTarget, "当前库处于只读保护模式，无法收容新图片", "当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）")
	if hasTarget {
		target = must(s.writableIngestMount(mountUID))
	}
	ticket := must(s.beginIngestTicket(fromNotch, readonlyMsg))
	if !hasTarget && s.hubMode {
		target, hasTarget = must(s.hubInboxIngestMount()), true
	}
	if hasTarget {
		applyMountIngestTarget(ticket, target)
	}
	batch = ingest.NewIngestBatch(context.Background(), fromNotch, 1)
	return batch, ingest.NewIngestJob(ticket, batch, "", slices.Clone(data), normalizedExt, true), nil
}
func (s *LibraryStore) BeginImageBytesIngest(data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	return s.beginImageBytesIngestFor("", data, ext, fromNotch)
}
func (s *LibraryStore) BeginMountImageBytesIngest(mountUID string, data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	return s.beginImageBytesIngestFor(mountUID, data, ext, fromNotch)
}

type ClipboardPayload struct {
	Text, ImageExt string
	FilePaths      []string
	ImageBytes     []byte
}

func (s *LibraryStore) IngestClipboard(payload ClipboardPayload, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	if len(payload.FilePaths) > 0 {
		if created := s.IngestFiles(payload.FilePaths, fromNotch); len(created) > 0 {
			cp := created[0]
			return &cp
		}
		if len(payload.ImageBytes) == 0 && trim(payload.Text) == "" {
			return nil
		}
	}
	if len(payload.ImageBytes) > 0 {
		return s.IngestImageBytes(payload.ImageBytes, payload.ImageExt, fromNotch)
	}
	if trim(payload.Text) != "" {
		return s.IngestTextOrURL(payload.Text, fromNotch)
	}
	s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板里现在没有可收容的图片、文字或链接")
	return nil
}
func (s *LibraryStore) IngestImageBytes(data []byte, ext string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	if len(data) == 0 {
		s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板图片内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
		return nil
	}
	_, job, err := s.BeginImageBytesIngest(data, normalizedExt, fromNotch)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	item, created, err := s.runIngestJobSync(job)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	if !created {
		return nil
	}
	s.notifyChannel(fromNotch, pick(fromNotch, model.NoticeClear, model.NoticeInfo), pick(fromNotch, "", "已收容："+item.Title))
	return &item
}

const ingestCommitTimeout = 15 * time.Second

func ingestWriteContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	timeout := ingestCommitTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining <= 0 {
			return nil, nil, context.DeadlineExceeded
		} else {
			timeout = min(timeout, remaining)
		}
	}
	commitCtx, cancel := context.WithTimeout(ctx, timeout)
	return commitCtx, cancel, nil
}
func (s *LibraryStore) CommitIngest(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
	if s == nil || p == nil || p.Ticket == nil || p.Job == nil {
		return model.AssetItem{}, ingest.CommitRejected, errors.New("收容准备结果无效或缺少任务句柄")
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
	switch {
	case ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.Runtime:
		return reject(errors.New("资产库已切换，本次收容已放弃"))
	case s.db == nil:
		return reject(errors.New("数据库连接未建立，本次收容已放弃"))
	case s.IsLibraryReadOnly:
		return reject(errors.New("资产库处于只读保护模式，本次收容已放弃"))
	case s.IsLibraryDisconnected:
		return reject(errors.New("资产库当前离线，本次收容已放弃"))
	case ctx.Err() != nil:
		return reject(fmt.Errorf("收容提交已取消：%w", ctx.Err()))
	case ticket.Ctx != nil && ticket.Ctx.Err() != nil:
		return reject(errors.New("收容已被取消，本次未入库"))
	case (p.Job.Batch != nil && p.Job.Batch.Canceled()) || (p.Job.Ctx() != nil && p.Job.Ctx().Err() != nil):
		return reject(errors.New("收容批次已取消，本次未入库"))
	case p.Skipped:
		return reject(nil)
	}
	commitCtx, cancel, err := ingestWriteContext(ctx)
	if err != nil {
		return reject(fmt.Errorf("收容提交已超时，本次未入库：%w", err))
	}
	defer cancel()
	if ticket.MountID > 0 {
		if m, ok := s.MountByID(ticket.MountID); !ok || m.State != model.MountStateOnline || !m.Capability.CanWrite() || !strings.EqualFold(m.UID, ticket.MountUID) || m.RootPath != ticket.MountRoot {
			return reject(fmt.Errorf("目标挂载文件夹状态已变化或不可写，已放弃提交"))
		}
	}
	if p.Record.Item.ExternalSource == "" {
		p.Record.Item.MediaIndex = -1
	}
	saved, err := s.newDBStore().insertItem(commitCtx, p.Record)
	if err != nil {
		if p.Record.Storage == "in_place" && schema.IsSQLiteRelPathUniqueConstraint(err) {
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
func (s *LibraryStore) finishPreparedCommit(p *ingest.PreparedIngest, saved model.AssetItem) {
	if p.Placed && p.RelativePath != "" && p.Ticket != nil && p.Ticket.Runtime != nil {
		if p.Ticket.MountID > 0 {
			p.Ticket.Runtime.RemoveMountInflight(p.Ticket.MountID, p.RelativePath)
		} else {
			p.Ticket.Runtime.RemoveInflight(p.RelativePath)
		}
	}
	p.Placed, p.TargetPath, p.StagedPath = false, "", ""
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
func (s *LibraryStore) BeginExternalMediaTicket(ctx context.Context) (*ingest.IngestTicket, error) {
	if s == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 AsseTry 桌面端选择或打开库文件夹")
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", ctx.Err())
	}
	if err := s.requireExternalWritable(); err != nil {
		return nil, err
	}
	ticket, err := s.beginIngestTicket(false, "资产库处于只读保护状态，无法写入新条目")
	if err != nil {
		var externalErr *model.ExternalError
		if errors.As(err, &externalErr) {
			return nil, err
		}
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "%s", err.Error())
	}
	if s.hubMode {
		inbox, err := s.hubInboxIngestMount()
		if err != nil {
			return nil, model.ExternalErrorf(model.ExternalErrorReadOnly, "「全部」目录不可用或只读，无法保存网页媒体")
		}
		applyMountIngestTarget(ticket, inbox)
	}
	return ticket, nil
}

func (s *LibraryStore) BeginExternalImageTicket(ctx context.Context) (*ingest.IngestTicket, error) {
	if s == nil {
		return nil, model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 AsseTry 桌面端选择或打开库文件夹")
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", ctx.Err())
	}
	if err := s.requireExternalWritable(); err != nil {
		return nil, err
	}
	ticket, err := s.beginIngestTicket(false, "资产库处于只读保护状态，无法写入新条目")
	if err != nil {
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
		ticket.MountID, ticket.MountUID, ticket.MountRoot, ticket.Space, ticket.DefaultTier = coll.ID, coll.UID, coll.RootPath, model.ItemSpaceCollection, ""
	}
	return ticket, nil
}
func (s *LibraryStore) externalCommitGuard(ctx context.Context, ticket *ingest.IngestTicket) error {
	switch {
	case s == nil:
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库，无法写入条目")
	case ticket == nil:
		return model.ExternalErrorf(model.ExternalErrorDatabase, "收容票据缺失，本次未写入")
	case ticket.Gen != s.ingestGen || s.ingestRuntime != ticket.Runtime:
		return model.ExternalErrorf(model.ExternalErrorDatabase, "资产库已切换，本次收容已放弃")
	case s.db == nil:
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立，无法写入条目")
	case s.IsLibraryReadOnly:
		return model.ExternalErrorf(model.ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	case s.IsLibraryDisconnected:
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	case ctx != nil && ctx.Err() != nil:
		return fmt.Errorf("%w: %w", ingest.ErrIngestCanceled, ctx.Err())
	case ticket.Ctx != nil && ticket.Ctx.Err() != nil:
		return fmt.Errorf("%w: 库级操作已取消", ingest.ErrIngestCanceled)
	}
	return nil
}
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
func (s *LibraryStore) CommitExternalImage(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, error) {
	if p == nil || p.Ticket == nil || !p.IsExternal {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "收容准备结果无效或不是外部图片")
	}
	return s.commitPreparedExternal(ctx, p)
}

func clipLookupID(in model.ExternalClipInput) string {
	if strings.EqualFold(strings.TrimSpace(in.Kind), "link") && in.Destination == "collection" {
		return ingest.ClipLinkExternalID(in)
	}
	return ingest.ClipMediaID(in)
}

// ReuseBrowserClip 复用已入库媒体或收藏链接，重复整理时只追加缺少的标签。
func (s *LibraryStore) ReuseBrowserClip(ctx context.Context, in model.ExternalClipInput) (string, error) {
	if err := s.requireExternalReadable(); err != nil {
		return "", err
	}
	id := strings.TrimSpace(clipLookupID(in))
	if id == "" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(queryCtx, `SELECT id FROM items WHERE external_source = ? AND external_id = ? AND deleted_at IS NULL LIMIT 1`, model.ExternalSourceBrowserClip, id)
	if err != nil {
		return "", model.ExternalErrorf(model.ExternalErrorDatabase, "查询网页媒体去重状态失败: %v", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return "", nil
	}
	itemID := rowInt(rows.Values[0], 0)
	item, ok := s.ItemByID(dbItemID(itemID))
	if !ok {
		return "", model.ExternalErrorf(model.ExternalErrorDatabase, "无法读取已保存的媒体")
	}
	if in.Destination != "" && s.IsCollectionBoundItem(item) != (in.Destination == "collection") {
		return "", model.ExternalErrorf(model.ExternalErrorInvalidInput, "已有媒体归属不一致，未修改条目")
	}
	if in.Destination == "collection" && len(in.Tags) > 0 {
		if err := s.requireExternalWritable(); err != nil {
			return "", err
		}
		if _, err := s.syncExistingExternalTags(existingExternalItem{ID: itemID, Tags: item.Tags}, ingest.NormalizeExternalTags(in.Tags)); err != nil {
			return "", err
		}
	}
	return dbItemID(itemID), nil
}

func (s *LibraryStore) IngestExternalClipContext(ctx context.Context, in model.ExternalClipInput) (saved model.AssetItem, err error) {
	defer catchErr(&err)
	if ctx == nil {
		ctx = context.Background()
	}
	check(in.ValidateDestination())
	if in.Destination == "asset" && len(in.Tags) > 0 {
		in.Tags = must(s.TagCatalog()).resolveAll(in.Tags)
	}
	kind := strings.ToLower(trim(in.Kind))
	if kind != "image" && kind != "video" && kind != "link" && kind != "note" {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image / video）", in.Kind)
	}
	if ctx.Err() != nil {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "本次收容已取消：%v", ctx.Err())
	}
	if kind == "video" && in.Destination == "collection" {
		in.Kind = "link"
		in.URL = firstNonEmpty(trim(in.SourceURL), trim(in.URL))
		in.SourceURL = firstNonEmpty(trim(in.SourceURL), in.URL)
		in.MediaType = firstNonEmpty(strings.ToLower(trim(in.MediaType)), "video")
		kind = "link"
	}
	if kind == "image" || kind == "video" {
		in.ExternalID = ingest.ClipMediaID(in)
		if in.ExternalID != "" {
			existingID, lookupErr := s.ReuseBrowserClip(ctx, in)
			if lookupErr != nil {
				return model.AssetItem{}, lookupErr
			}
			if existingID != "" {
				existing, found := s.ItemByID(existingID)
				if !found {
					return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "已存在的网页媒体条目读取失败")
				}
				return existing, nil
			}
		}
		begin := s.BeginExternalMediaTicket
		if in.Destination == "collection" {
			begin = s.BeginExternalImageTicket
		}
		ticket := must(begin(ctx))
		prepared := must(ingest.PrepareExternalMedia(ctx, ticket, in))
		saved, cErr := s.CommitExternalImage(ctx, prepared)
		if cErr != nil {
			if in.ExternalID != "" && schema.IsSQLiteUniqueConstraint(cErr, "items.external_source") {
				if discardErr := ingest.DiscardPreparedIngest(prepared); discardErr != nil {
					return model.AssetItem{}, errors.Join(cErr, discardErr)
				}
				existingID, lookupErr := s.ReuseBrowserClip(ctx, in)
				if lookupErr != nil {
					return model.AssetItem{}, lookupErr
				}
				if existingID != "" {
					existing, found := s.ItemByID(existingID)
					if found {
						return existing, nil
					}
				}
			}
			if dErr := ingest.DiscardPreparedIngest(prepared); dErr != nil {
				return model.AssetItem{}, fmt.Errorf("%w；%w", cErr, dErr)
			}
			return model.AssetItem{}, cErr
		}
		s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
		return saved, nil
	}
	check(s.requireExternalWritable())
	return s.insertExternalClipTextOrLink(ctx, in, kind)
}
func (s *LibraryStore) LookupExternalRecords(ctx context.Context, source string, externalIDs []string) (result map[string]model.ExternalExistingState, err error) {
	defer catchErr(&err)
	result = map[string]model.ExternalExistingState{}
	check(s.requireExternalReadable())
	cleanSource := trim(source)
	if cleanSource == "" {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "缺少外部来源标识")
	}
	ids := dedupNonEmpty(externalIDs)
	if len(ids) == 0 {
		return result, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	check(chunked(ids, 200, func(chunk []string) error {
		args := append(make([]any, 0, len(chunk)+1), cleanSource)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, qErr := s.db.Query(queryCtx, `SELECT external_id, deleted_at FROM items WHERE external_source = ? AND external_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if qErr != nil {
			return fmt.Errorf("查询外部条目状态失败: %w", qErr)
		}
		for _, row := range rows.Values {
			if id := rowStr(row, 0); id != "" && len(row) >= 2 {
				result[id] = model.ExternalExistingState{Exists: true, SoftDeleted: row[1] != nil}
			}
		}
		return nil
	}))
	return result, nil
}
func (s *LibraryStore) insertExternalClipTextOrLink(ctx context.Context, in model.ExternalClipInput, kind string) (saved model.AssetItem, err error) {
	defer catchErr(&err)
	pageURL := must(ingest.NormalizeExternalHTTPURL(in.URL))
	sourceURL := must(ingest.NormalizeExternalHTTPURL(in.SourceURL))
	now, urlColumn := s.nowFn(), firstNonEmpty(sourceURL, pageURL)
	var item model.AssetItem
	var body, title string
	if kind == "link" {
		if pageURL == "" {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "链接条目缺少 url")
		}
		posterURL := ""
		if rawPoster := trim(in.PosterURL); rawPoster != "" {
			if normalized, pErr := ingest.NormalizeExternalHTTPURL(rawPoster); pErr == nil {
				posterURL = normalized
			}
		}
		mediaType := strings.ToLower(trim(in.MediaType))
		in.Kind, in.URL, in.SourceURL = "link", pageURL, urlColumn
		externalID := ""
		if in.Destination == "collection" {
			externalID = ingest.ClipLinkExternalID(in)
			if externalID != "" {
				existingID, lookupErr := s.ReuseBrowserClip(ctx, in)
				if lookupErr != nil {
					return model.AssetItem{}, lookupErr
				}
				if existingID != "" {
					existing, found := s.ItemByID(existingID)
					if !found {
						return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorDatabase, "已存在的收藏链接条目读取失败")
					}
					return existing, nil
				}
			}
		}
		title = firstNonEmpty(ingest.CleanExternalTitle(in.Title), ingest.CleanExternalTitle(pageURL))
		thumbStatus := model.OCRStatusNotApplicable
		if posterURL != "" {
			thumbStatus = model.OCRStatusPending
		}
		item = model.AssetItem{Title: title, Kind: model.AssetKindLink, Note: in.Note, SourceURL: urlColumn, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now, ThumbStatus: thumbStatus}
		item.Tags = ingest.NormalizeExternalTags(in.Tags)
		if in.Destination == "asset" {
			item.Space = model.ItemSpaceMount
		}
		if in.Destination == "collection" {
			item.Space = model.ItemSpaceCollection
		}
		rec := ingest.ItemRecordFor(item, "", "", title, "", nil, "", urlColumn, body)
		metaMap := map[string]any{"kind": kind, "url": pageURL, "source_url": sourceURL, "title": title}
		if posterURL != "" {
			metaMap["poster_url"] = posterURL
		}
		if mediaType != "" {
			metaMap["media_type"] = mediaType
		}
		meta := must(model.EncodeExternalMeta(metaMap))
		saved, err = s.insertExternalRecordContext(ctx, rec, model.ExternalSourceBrowserClip, externalID, meta)
		if err != nil && externalID != "" && schema.IsSQLiteUniqueConstraint(err, "items.external_source") {
			if existingID, lookupErr := s.ReuseBrowserClip(ctx, in); lookupErr == nil && existingID != "" {
				if existing, found := s.ItemByID(existingID); found {
					return existing, nil
				}
			}
		}
		check(err)
		s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
		return saved, nil
	} else {
		body = trim(in.Body)
		if body == "" {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "笔记片段缺少正文")
		}
		if title = ingest.CleanExternalTitle(in.Title); title == "" {
			firstLine := body
			if idx := strings.IndexAny(body, "\r\n"); idx >= 0 {
				firstLine = trim(body[:idx])
			}
			title = model.TruncateRunes(ingest.FilenameSafeText(firstLine), 28)
		}
		title = model.TruncateRunes(title, 120)
		item = model.AssetItem{Title: title, Kind: model.AssetKindNote, Note: in.Note, SourceURL: urlColumn, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18, BodyRuneCount: utf8.RuneCountInString(body), BodyBytes: len(body), CreatedAt: now, UpdatedAt: now, ThumbStatus: model.OCRStatusNotApplicable}
	}
	item.Tags = ingest.NormalizeExternalTags(in.Tags)
	if in.Destination == "asset" {
		item.Space = model.ItemSpaceMount
	}
	if in.Destination == "collection" {
		item.Space = model.ItemSpaceCollection
	}
	if kind == "note" && in.Destination != "" {
		item.Note = body
	}
	rec := ingest.ItemRecordFor(item, "", "", title, "", nil, "", urlColumn, body)
	meta := must(model.EncodeExternalMeta(map[string]any{"kind": kind, "url": pageURL, "source_url": sourceURL, "title": title}))
	saved = must(s.insertExternalRecordContext(ctx, rec, model.ExternalSourceBrowserClip, "", meta))
	s.notifyMain(model.NoticeInfo, "已从浏览器收容："+saved.Title)
	return saved, nil
}
func (s *LibraryStore) syncExistingExternalTags(existing existingExternalItem, tags []string) (externalSyncOutcome, error) {
	if existing.DeletedAt {
		return externalOutcomeSkipped, nil
	}
	missing := ingest.MissingExternalTags(existing.Tags, tags)
	if len(missing) == 0 {
		return externalOutcomeSkipped, nil
	}
	if err := s.appendExternalTags(existing.ID, missing); err != nil {
		return externalOutcomeFailed, err
	}
	s.applyExternalTagsToMemory(existing.ID, missing)
	return externalOutcomeUpdated, nil
}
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
	source := firstNonEmpty(trim(batch.Source), model.ExternalSourceXBookmark)
	if source != model.ExternalSourceXBookmark {
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source))
	}
	if ctx.Err() != nil {
		return fail(fmt.Errorf("%w: 桌面端处理超时，本次未写入，下次同步会重试", ingest.ErrIngestCanceled))
	}
	if item.PrepareError != "" {
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "%s", item.PrepareError))
	}
	externalID := trim(item.ExternalID)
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
		outcome, sErr := s.syncExistingExternalTags(existing, tags)
		return string(outcome), sErr
	}
	switch strings.ToLower(trim(item.Kind)) {
	case "image":
		if prep == nil || !prep.IsExternal {
			return fail(model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "未收到图片字节（inline_omitted 或下载失败），已跳过该图，不建空卡"))
		}
		imageURL, altText := "", ""
		if item.Image != nil {
			imageURL, altText = item.Image.URL, item.Image.AltText
		}
		meta := ingest.BuildXBookmarkMeta(item, batch.FolderName, imageURL, altText)
		meta["filename"] = filepath.Base(prep.TargetPath)
		metaJSON, mErr := model.EncodeExternalMeta(meta)
		if mErr != nil {
			return fail(mErr)
		}
		prep.Record.Item.Tags, prep.Record.Item.ExternalSource, prep.ExternalSource, prep.ExternalID, prep.ExternalMetaJSON = tags, source, source, externalID, metaJSON
		if _, cErr := s.commitPreparedExternal(ctx, prep); cErr != nil {
			if schema.IsSQLiteUniqueConstraint(cErr, "items.external_source") {
				if dErr := ingest.DiscardPreparedIngest(prep); dErr != nil {
					return "failed", fmt.Errorf("%w: 书签并发去重成功，但清理多余图片失败（%v）", libfs.ErrIngestCleanup, dErr)
				}
				return "skipped", nil
			}
			return fail(cErr)
		}
		return "inserted", nil
	case "link", "note":
		var rec ingest.ItemRecord
		var meta string
		if strings.EqualFold(trim(item.Kind), "link") {
			rec, meta, err = ingest.BuildExternalXLinkRecord(item, batch, source, tags, s.nowFn())
		} else {
			rec, meta, err = ingest.BuildExternalXNoteRecord(item, batch, source, tags, s.nowFn())
		}
		if err != nil {
			return fail(err)
		}
		if _, iErr := s.insertExternalRecordContext(ctx, rec, source, externalID, meta); iErr != nil {
			return pick(schema.IsSQLiteUniqueConstraint(iErr, "items.external_source"), "skipped", "failed"), pick[error](schema.IsSQLiteUniqueConstraint(iErr, "items.external_source"), nil, iErr)
		}
		return "inserted", nil
	default:
		return fail(model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的条目类型: %q（只支持 image / link / note）", item.Kind))
	}
}
func (s *LibraryStore) InFlightIngestCount() int {
	if s == nil {
		return 0
	}
	return int(s.ingestRuntime.ActiveCount())
}
func (s *LibraryStore) CancelAllIngest() {
	if s != nil && s.ingestRuntime != nil {
		s.ingestRuntime.Cancel()
	}
}
func (s *LibraryStore) WaitIngestCleanup(timeout time.Duration) int {
	if s == nil || s.ingestRuntime == nil {
		return 0
	}
	rt, deadline := s.ingestRuntime, time.Now().Add(timeout)
	for {
		if remaining := int(rt.ActiveCount()) + int(rt.CleaningCount()); remaining <= 0 || !time.Now().Before(deadline) {
			return max(0, remaining)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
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
	switch {
	case !s.HasActiveLibrary():
		return model.ExternalErrorf(model.ExternalErrorUnmounted, "尚未挂载资产库：请先在 AsseTry 桌面端选择或打开库文件夹")
	case s.IsLibraryDisconnected:
		return model.ExternalErrorf(model.ExternalErrorDisconnected, "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
	case writable && s.IsLibraryReadOnly:
		return model.ExternalErrorf(model.ExternalErrorReadOnly, "资产库处于只读保护状态，无法写入新条目")
	case s.db == nil:
		return model.ExternalErrorf(model.ExternalErrorDatabase, "数据库连接未建立")
	}
	return nil
}
func (s *LibraryStore) requireExternalWritable() error { return s.requireExternalState(true) }
func (s *LibraryStore) requireExternalReadable() error { return s.requireExternalState(false) }
func (s *LibraryStore) IngestExternalClip(in model.ExternalClipInput) (model.AssetItem, error) {
	if in.Destination != "" {
		return s.IngestExternalClipContext(context.Background(), in)
	}
	if err := s.requireExternalWritable(); err != nil {
		return model.AssetItem{}, err
	}
	switch strings.ToLower(trim(in.Kind)) {
	case "link", "note":
		return s.insertExternalClipTextOrLink(context.Background(), in, strings.ToLower(trim(in.Kind)))
	case "image":
		if len(in.ImageBytes) == 0 {
			return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorImageBytesRequired, "图片条目缺少图片字节：请让扩展重新下载原图后再提交（桌面端不会自行下载图片）")
		}
		return s.insertExternalClipImage(in)
	default:
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "不支持的收容类型: %q（只支持 link / note / image）", in.Kind)
	}
}
func (s *LibraryStore) insertExternalClipImage(in model.ExternalClipInput) (saved model.AssetItem, err error) {
	defer catchErr(&err)
	ext, ok := ingest.NormalizeImageExt(filepath.Ext(in.FileName), in.ImageBytes)
	if !ok {
		return model.AssetItem{}, model.ExternalErrorf(model.ExternalErrorInvalidInput, "图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
	}
	imageURL := must(ingest.NormalizeExternalHTTPURL(in.URL))
	sourceURL := must(ingest.NormalizeExternalHTTPURL(in.SourceURL))
	title := ingest.CleanExternalTitle(in.Title)
	saved = must(s.storeExternalImage(externalImageWrite{Bytes: in.ImageBytes, FileName: in.FileName, Ext: ext, Title: title, Note: in.Note, URLColumn: firstNonEmpty(sourceURL, imageURL), Source: model.ExternalSourceBrowserClip, Meta: map[string]any{"kind": "image", "url": imageURL, "source_url": sourceURL, "title": title}}))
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
	item.Tags, item.SourceURL = slices.Clone(in.Tags), in.URLColumn
	if s.hubMode {
		item.MountID, item.MountUID, item.Space, item.AssetTier = mountID, mountUID, model.ItemSpaceCollection, ""
	}
	sum := sha256.Sum256(in.Bytes)
	rec := ingest.ItemRecordFor(item, "managed", relPath, title, in.Ext, info, "", in.URLColumn, "")
	rec.Sha256 = hex.EncodeToString(sum[:])
	meta := nonNilMap(in.Meta)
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
	if s.hubMode && (source == model.ExternalSourceXBookmark || rec.RelPath == "" && rec.Item.Space == "" && model.PlatformForURL(rec.Item.SourceURL) != "") {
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
	stmts := appendInsertPostStmts([]sqlite.Statement{stmt(
		`INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, external_source, external_id, external_meta, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext), rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note), rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(), string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts, string(itemThumbStatusForInsert(rec.Item)), schema.NullableString(source), schema.NullableString(externalID), schema.NullableString(metaJSON), uid, mountIDArg, string(space), tierArg, tierLocked,
	)}, rec)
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
func (s *LibraryStore) ExistingXBookmarkTweetIDs(tweetIDs []string) (out []string, err error) {
	defer catchErr(&err)
	check(s.requireExternalReadable())
	ids := dedupNonEmpty(tweetIDs)
	if len(ids) == 0 {
		return []string{}, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	existing := make(map[string]bool, len(ids))
	for _, r := range must(s.queryExternalRows(ctx, model.ExternalSourceXBookmark, ids)) {
		existing[r.externalID] = true
	}
	firstIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if !existing[id] {
			firstIDs = append(firstIDs, id+"#0")
		}
	}
	mediaTotals := make(map[string]int)
	for _, r := range must(s.queryExternalRows(ctx, model.ExternalSourceXBookmark, firstIDs)) {
		if tid := strings.TrimSuffix(r.externalID, "#0"); r.kind == string(model.AssetKindLink) {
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
	for _, r := range must(s.queryExternalRows(ctx, model.ExternalSourceXBookmark, required)) {
		present[r.externalID] = true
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
	out = make([]string, 0, len(ids))
	for _, id := range ids {
		if existing[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
func (s *LibraryStore) ExistingExternalIDs(source string, externalIDs []string) (out []string, err error) {
	defer catchErr(&err)
	check(s.requireExternalReadable())
	cleanSource := trim(source)
	if cleanSource == "" {
		return nil, model.ExternalErrorf(model.ExternalErrorInvalidInput, "缺少外部来源标识")
	}
	ids := dedupNonEmpty(externalIDs)
	if len(ids) == 0 {
		return []string{}, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rows := must(s.queryExternalRows(ctx, cleanSource, ids))
	present := make(map[string]bool, len(rows))
	for _, r := range rows {
		present[r.externalID] = true
	}
	out = make([]string, 0, len(ids))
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
	return out, chunked(externalIDs, 200, func(chunk []string) error {
		ph, args := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ","), append(make([]any, 0, len(chunk)+1), source)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(ctx, `SELECT external_id, kind, COALESCE(external_meta, '') FROM items WHERE external_source = ? AND external_id IN (`+ph+`)`, args...)
		if err != nil {
			return fmt.Errorf("查询已归档外部条目失败: %w", err)
		}
		for _, r := range rows.Values {
			if len(r) >= 3 {
				out = append(out, externalRow{rowStr(r, 0), rowStr(r, 1), rowStr(r, 2)})
			}
		}
		return nil
	})
}
func (s *LibraryStore) SyncExternalXBookmarks(batch model.ExternalSyncBatch) (model.ExternalSyncReport, error) {
	report := model.ExternalSyncReport{Errors: []model.ExternalSyncItemError{}}
	if err := s.requireExternalWritable(); err != nil {
		return report, err
	}
	source := firstNonEmpty(trim(batch.Source), model.ExternalSourceXBookmark)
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
	externalID := trim(item.ExternalID)
	if externalID == "" {
		return externalOutcomeFailed, "条目缺少 external_id", nil
	}
	tags := ingest.NormalizeExternalTags(ingest.EffectiveExternalTags(item.Tags, batch.Tags))
	existing, found, err := s.findExternalItem(source, externalID)
	if err != nil {
		return externalOutcomeFailed, "", err
	}
	if found {
		outcome, sErr := s.syncExistingExternalTags(existing, tags)
		return outcome, "", sErr
	}
	switch strings.ToLower(trim(item.Kind)) {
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
		if _, err := s.storeExternalImage(externalImageWrite{Bytes: item.Image.Bytes, FileName: item.Image.FileName, Ext: ext, Title: imageTitle, Note: item.Note, Tags: tags, URLColumn: urlColumn, Source: source, ExternalID: externalID, Meta: ingest.BuildXBookmarkMeta(item, batch.FolderName, item.Image.URL, item.Image.AltText)}); err != nil {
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

func (s *LibraryStore) findExternalItem(source, externalID string) (found existingExternalItem, ok bool, err error) {
	defer catchErr(&err)
	ctx, cancel := dbCtx()
	defer cancel()
	rows := mustWrap(s.db.Query(ctx, `SELECT id, deleted_at FROM items WHERE external_source = ? AND external_id = ? ORDER BY (deleted_at IS NOT NULL) ASC, id ASC LIMIT 1`, source, externalID))("查询已同步条目失败")
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return existingExternalItem{}, false, nil
	}
	id := rowInt(rows.Values[0], 0)
	guardf(id <= 0, "已同步条目的主键异常: %v", rows.Values[0][0])
	found = existingExternalItem{ID: id, DeletedAt: len(rows.Values[0]) > 1 && rows.Values[0][1] != nil}
	tagRows := mustWrap(s.db.Query(ctx, `SELECT t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = ? ORDER BY t.name`, id))("读取已同步条目标签失败")
	for _, r := range tagRows.Values {
		if name := rowStr(r, 0); name != "" {
			found.Tags = append(found.Tags, name)
		}
	}
	return found, true, nil
}
func (s *LibraryStore) appendExternalTags(itemID int64, tags []string) error {
	ftsRows, err := s.dbQuery(`SELECT COALESCE(body, '') FROM items_fts WHERE rowid = ?`, itemID)
	if err != nil {
		return fmt.Errorf("读取条目搜索索引失败: %w", err)
	}
	existingFTS := ""
	if len(ftsRows.Values) > 0 {
		existingFTS = rowStr(ftsRows.Values[0], 0)
	}
	stmts := make([]sqlite.Statement, 0, len(tags)*2+3)
	for _, tag := range tags {
		stmts = append(stmts, stmt(`INSERT OR IGNORE INTO tags(name) VALUES (?)`, tag), stmt(`INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT ?, id FROM tags WHERE name = ?`, itemID, tag))
	}
	_, err = s.dbTx(appendFTSReplace(append(stmts, stmt(`UPDATE items SET updated_at = ? WHERE id = ?`, s.nowFn().UnixMilli(), itemID)), itemID, trim(existingFTS+" "+schema.TokenizeForFTS(strings.Join(tags, " ")))))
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
