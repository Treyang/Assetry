package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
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
	if s == nil {
		return nil, fmt.Errorf("%w: 请先选定一个文件夹作为资产库", ingest.ErrIngestLibraryUnavailable)
	}
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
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
	now := time.Now()
	if s.nowFn != nil {
		now = s.nowFn()
	}
	return &ingest.IngestTicket{
		Loc: *s.CurrentLocation, Gen: s.ingestGen, Ctx: rt.Ctx(), Now: now,
		FromNotch: fromNotch, Runtime: rt, Gate: gate, Hooks: s.ingestHooks,
	}, nil
}

func (s *LibraryStore) writableIngestMount(mountUID string) (model.Mount, error) {
	m, ok := s.MountByUID(mountUID)
	if !ok || m.State == model.MountStateRemoved {
		return model.Mount{}, fmt.Errorf("找不到目标挂载文件夹: %s", mountUID)
	}
	if m.State != model.MountStateOnline {
		return model.Mount{}, fmt.Errorf("文件夹「%s」当前离线，无法收容新文件", m.DisplayName)
	}
	if !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("文件夹「%s」已设为只读保护，无法收容新文件", m.DisplayName)
	}
	return m, nil
}

func applyMountIngestTarget(ticket *ingest.IngestTicket, m model.Mount) {
	if ticket != nil {
		ticket.MountID, ticket.MountUID, ticket.MountRoot = m.ID, m.UID, m.RootPath
		ticket.DefaultTier, ticket.Space = m.DefaultTier.DefaultTierForScannedFile(), model.ItemSpaceMount
	}
}

func (s *LibraryStore) hubInboxIngestMount() (model.Mount, error) {
	m, ok := s.InboxMount()
	if !ok {
		return model.Mount{}, fmt.Errorf("内置收件箱未就绪，无法收容新文件（请重新打开数据目录）")
	}
	if m.State != model.MountStateOnline {
		return model.Mount{}, fmt.Errorf("内置收件箱当前离线，无法收容新文件: %s", m.RootPath)
	}
	if !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("内置收件箱已设为只读保护，无法收容新文件")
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
		if m.State != model.MountStateOnline || !m.Capability.CanWrite() || strings.TrimSpace(m.RootPath) == "" {
			continue
		}
		if within, wErr := libfs.RealPathWithin(m.RootPath, absPath); wErr == nil && within && len(m.RootPath) > bestLen {
			best, bestLen = m, len(m.RootPath)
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

// BeginMountFileIngest 阶段 0：为指定可写挂载文件夹创建异步三段式收容批次与任务列表。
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
	batch := ingest.NewIngestBatch(context.Background(), fromNotch, len(paths))
	jobs := make([]*ingest.IngestJob, 0, len(paths))
	for _, source := range paths {
		jobs = append(jobs, ingest.NewIngestJob(ticket, batch, source, nil, "", false))
	}
	return batch, jobs, nil
}

// BeginFileIngest 阶段 0：为主线程本地文件拖入/导入创建异步收容批次与任务列表。
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	baseTicket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	targets := make([]model.Mount, 0, len(paths))
	if s.hubMode {
		for _, source := range paths {
			m, targetErr := s.hubIngestTargetForPath(source)
			if targetErr != nil {
				return nil, nil, targetErr
			}
			targets = append(targets, m)
		}
	}
	batch := ingest.NewIngestBatch(context.Background(), fromNotch, len(paths))
	jobs := make([]*ingest.IngestJob, 0, len(paths))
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
	normalizedExt, err := normalizeIngestImagePayload(data, ext)
	if err != nil {
		return nil, nil, err
	}
	var target model.Mount
	var hasTarget bool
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

func normalizeIngestImagePayload(data []byte, ext string) (string, error) {
	if len(data) == 0 {
		return "", errors.New("图片内容为空，未创建空白卡片")
	}
	if normalizedExt, ok := ingest.NormalizeImageExt(ext, data); ok {
		return normalizedExt, nil
	}
	return "", errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
}
