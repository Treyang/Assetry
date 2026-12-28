package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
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
	if s.IsLibraryDisconnected {
		return nil, fmt.Errorf("%w: 当前资产库路径已失联，请先重新定位目录或切换库", ingest.ErrIngestLibraryUnavailable)
	}
	if s.IsLibraryReadOnly {
		return nil, errors.New(readonlyMessage)
	}
	if s.db == nil {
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
		return model.Mount{}, fmt.Errorf("内置收件箱未就绪、离线或只读保护，无法收容新文件")
	}
	return m, nil
}
func (s *LibraryStore) mountContainingSource(sourcePath string) (model.Mount, bool) {
	if !s.hubMode || strings.TrimSpace(sourcePath) == "" || s.CurrentLocation == nil {
		return model.Mount{}, false
	}
	absPath, err := filepath.Abs(sourcePath)
	if err != nil {
		return model.Mount{}, false
	}
	var best model.Mount
	bestLen := -1
	for _, m := range s.mounts {
		if m.State == model.MountStateOnline && m.Capability.CanWrite() && strings.TrimSpace(m.RootPath) != "" {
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
func (s *LibraryStore) BeginMountFileIngest(mountUID string, paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	m, err := s.writableIngestMount(mountUID)
	if err != nil {
		return nil, nil, err
	}
	ticket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件")
	if err != nil {
		return nil, nil, err
	}
	applyMountIngestTarget(ticket, m)
	batch, jobs := ingest.NewIngestBatch(context.Background(), fromNotch, len(paths)), make([]*ingest.IngestJob, 0, len(paths))
	for _, source := range paths {
		jobs = append(jobs, ingest.NewIngestJob(ticket, batch, source, nil, "", false))
	}
	return batch, jobs, nil
}
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	baseTicket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	targets := make([]model.Mount, 0, len(paths))
	if s.hubMode {
		for _, source := range paths {
			m, err := s.hubIngestTargetForPath(source)
			if err != nil {
				return nil, nil, err
			}
			targets = append(targets, m)
		}
	}
	batch, jobs := ingest.NewIngestBatch(context.Background(), fromNotch, len(paths)), make([]*ingest.IngestJob, 0, len(paths))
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
func (s *LibraryStore) beginImageBytesIngestFor(mountUID string, data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	if len(data) == 0 {
		return nil, nil, errors.New("图片内容为空，未创建空白卡片")
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		return nil, nil, errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
	}
	var target model.Mount
	var hasTarget bool
	var err error
	readonlyMsg := "当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）"
	if mountUID != "" {
		readonlyMsg = "当前库处于只读保护模式，无法收容新图片"
		if target, err = s.writableIngestMount(mountUID); err != nil {
			return nil, nil, err
		}
		hasTarget = true
	}
	ticket, err := s.beginIngestTicket(fromNotch, readonlyMsg)
	if err != nil {
		return nil, nil, err
	}
	if !hasTarget && s.hubMode {
		if target, err = s.hubInboxIngestMount(); err != nil {
			return nil, nil, err
		}
		hasTarget = true
	}
	if hasTarget {
		applyMountIngestTarget(ticket, target)
	}
	batch := ingest.NewIngestBatch(context.Background(), fromNotch, 1)
	return batch, ingest.NewIngestJob(ticket, batch, "", append([]byte(nil), data...), normalizedExt, true), nil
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
		if len(payload.ImageBytes) == 0 && strings.TrimSpace(payload.Text) == "" {
			return nil
		}
	}
	if len(payload.ImageBytes) > 0 {
		return s.IngestImageBytes(payload.ImageBytes, payload.ImageExt, fromNotch)
	}
	if strings.TrimSpace(payload.Text) != "" {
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
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, "已收容："+item.Title)
	}
	return &item
}
