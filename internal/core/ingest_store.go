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

// currentIngestRuntime 返回当前库代号的收容协调器（只在主线程调用）。
func (s *LibraryStore) currentIngestRuntime() *ingest.IngestRuntime {
	if s == nil {
		return nil
	}
	return s.ingestRuntime
}

// rotateIngestRuntime 推进库代号并取消旧库的全部在途任务：旧任务只持有旧 runtime 的锁与在途表。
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

// ingestGateOrDefault 返回本库使用的写盘闸门（nil 时退回进程级共享闸门）。
func (s *LibraryStore) ingestGateOrDefault() *ingest.IngestGate {
	if s == nil {
		return ingest.CommonIngestGate()
	}
	if s.ingestGate != nil {
		return s.ingestGate
	}
	return ingest.CommonIngestGate()
}

// beginIngestTicket 阶段 0：只读内存地拍下不可变票据；磁盘卡死超限时快速失败。
func (s *LibraryStore) beginIngestTicket(fromNotch bool, readonlyMessage string) (*ingest.IngestTicket, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: %s", ingest.ErrIngestLibraryUnavailable, "请先选定一个文件夹作为资产库")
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
		Loc:       *s.CurrentLocation,
		Gen:       s.ingestGen,
		Ctx:       rt.Ctx(),
		Now:       now,
		FromNotch: fromNotch,
		Runtime:   rt,
		Gate:      gate,
		Hooks:     s.ingestHooks,
	}, nil
}

// writableIngestMount 解析一个可接收新文件的在线可写挂载点（内置收件箱与用户文件夹一视同仁）。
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

// applyMountIngestTarget 把票据绑定到目标挂载：文件平铺落位到挂载根，并按挂载默认归属定阶段。
func applyMountIngestTarget(ticket *ingest.IngestTicket, m model.Mount) {
	if ticket == nil {
		return
	}
	ticket.MountID = m.ID
	ticket.MountUID = m.UID
	ticket.MountRoot = m.RootPath
	ticket.DefaultTier = m.DefaultTier.DefaultTierForScannedFile()
	ticket.Space = model.ItemSpaceMount
}

// hubInboxIngestMount 返回 Hub 模式下默认收容落点：内置「收件箱」必须在线且可写，
// 否则失败关闭（绝不把文件落到 Hub 根目录形成无挂载归属的孤儿条目）。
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

// mountContainingSource 返回包含该源文件的最深层可写在线挂载（用于原地索引，不复制文件）。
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
		within, withinErr := libfs.RealPathWithin(m.RootPath, absPath)
		if withinErr != nil || !within {
			continue
		}
		if len(m.RootPath) > bestLen {
			best = m
			bestLen = len(m.RootPath)
		}
	}
	return best, bestLen >= 0
}

// hubIngestTargetForPath 选择 Hub 模式下的收容目标：
// 源文件已在某个可写挂载内时原地索引到该挂载；其余一律落入内置收件箱。
func (s *LibraryStore) hubIngestTargetForPath(sourcePath string) (model.Mount, error) {
	if m, ok := s.mountContainingSource(sourcePath); ok {
		return m, nil
	}
	return s.hubInboxIngestMount()
}

// BeginMountFileIngest 阶段 0：为指定可写挂载文件夹创建异步三段式收容批次与任务列表。
// 文件将平铺独占落位到目标挂载根目录（不建 files/ 与 .assetry/），并按 (mountID, relPath) 登记在途落位表。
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
// Hub 模式下逐条文件绑定目标挂载：已在可写挂载内的文件原地索引，其余默认落入内置收件箱
// （绝不写进不成挂载的 files/ 目录）。历史单库模式保持原有 files/ 托管行为。
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	baseTicket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	// 先逐条解析目标挂载：任一失败必须在创建任务前返回，避免已创建任务的在途计数泄漏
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

// BeginImageBytesIngest 阶段 0：为主线程剪贴板/拖放图片字节创建异步收容批次与任务。
func (s *LibraryStore) BeginImageBytesIngest(data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	normalizedExt, err := normalizeIngestImagePayload(data, ext)
	if err != nil {
		return nil, nil, err
	}
	ticket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	if s.hubMode {
		// Hub 模式：粘贴 / 拖放图片默认落内置收件箱，不再写进没有挂载归属的 files/
		m, mErr := s.hubInboxIngestMount()
		if mErr != nil {
			return nil, nil, mErr
		}
		applyMountIngestTarget(ticket, m)
	}
	batch := ingest.NewIngestBatch(context.Background(), fromNotch, 1)
	job := ingest.NewIngestJob(ticket, batch, "", append([]byte(nil), data...), normalizedExt, true)
	return batch, job, nil
}

// BeginMountImageBytesIngest 阶段 0：为指定可写挂载文件夹创建图片字节收容批次与任务。
// 图片平铺独占落位到挂载根目录，并按 (mountID, relPath) 登记在途落位表。
func (s *LibraryStore) BeginMountImageBytesIngest(mountUID string, data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	normalizedExt, err := normalizeIngestImagePayload(data, ext)
	if err != nil {
		return nil, nil, err
	}
	m, err := s.writableIngestMount(mountUID)
	if err != nil {
		return nil, nil, err
	}
	ticket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新图片")
	if err != nil {
		return nil, nil, err
	}
	applyMountIngestTarget(ticket, m)
	batch := ingest.NewIngestBatch(context.Background(), fromNotch, 1)
	job := ingest.NewIngestJob(ticket, batch, "", append([]byte(nil), data...), normalizedExt, true)
	return batch, job, nil
}

// normalizeIngestImagePayload 校验图片字节与扩展名并返回规范化扩展名（空数据/未知格式直接拒绝）。
func normalizeIngestImagePayload(data []byte, ext string) (string, error) {
	if len(data) == 0 {
		return "", errors.New("图片内容为空，未创建空白卡片")
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		return "", errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
	}
	return normalizedExt, nil
}
