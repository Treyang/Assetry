package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"assetry/internal/core/ingest"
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

// BeginFileIngest 阶段 0：为主线程本地文件拖入/导入创建异步收容批次与任务列表。
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	ticket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
	jobs := make([]*ingest.IngestJob, 0, len(paths))
	for _, source := range paths {
		jobs = append(jobs, ingest.NewIngestJob(ticket, batch, source, nil, "", false))
	}
	return batch, jobs, nil
}

// BeginImageBytesIngest 阶段 0：为主线程剪贴板/拖放图片字节创建异步收容批次与任务。
func (s *LibraryStore) BeginImageBytesIngest(data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	if len(data) == 0 {
		return nil, nil, errors.New("图片内容为空，未创建空白卡片")
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		return nil, nil, errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
	}
	ticket, err := s.beginIngestTicket(fromNotch, "当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）")
	if err != nil {
		return nil, nil, err
	}
	batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, 1)
	job := ingest.NewIngestJob(ticket, batch, "", append([]byte(nil), data...), normalizedExt, true)
	return batch, job, nil
}
