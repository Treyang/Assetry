package core

import (
	"context"
	"errors"
	"time"
)

// errNotImplemented 标记 P0 契约桩：签名已锁定，实现由 S4 槽位补齐。
var errNotImplemented = errors.New("OCR 队列尚未实现（P0 契约桩）")

// OCRJob 是主线程从队列领取的一次识字任务；携带条目 id 与版本用于回传时丢弃过期结果。
type OCRJob struct {
	ItemID       string
	Revision     int64  // 条目版本：结果回传时若已变化则丢弃
	AbsolutePath string // 待识别图片的绝对路径
}

// NextOCRJob 按 created_at 升序领取下一条 pending 图片并标记 processing，attempts+1。
// 无任务时 ok=false。只在主线程调用。
func (s *LibraryStore) NextOCRJob() (job OCRJob, ok bool, err error) {
	return OCRJob{}, false, errNotImplemented
}

// CompleteOCR 把 worker 回传的结果写库（ready/no_text/failed），并处理自动重试 1 次。
// 已删除或版本已变的条目结果被丢弃。只在主线程调用。
func (s *LibraryStore) CompleteOCR(job OCRJob, res OCRHelperResult, runErr error) error {
	return errNotImplemented
}

// RetryOCR 手动重试：ocr_attempts 清零并置 pending。
func (s *LibraryStore) RetryOCR(id string) error {
	return errNotImplemented
}

// ResetInterruptedOCR 打开可写库时把遗留 processing 改回 pending。
func (s *LibraryStore) ResetInterruptedOCR() error {
	return errNotImplemented
}

// PendingOCRCount 返回 pending + processing 的任务数（供 UI 展示/调度判断）。
func (s *LibraryStore) PendingOCRCount() int {
	return 0
}

// SetOCRClient 注入 Helper 客户端（单测用替身）；nil 恢复 Swift 子进程实现。
func (s *LibraryStore) SetOCRClient(c OCRClient) {
	s.ocrClient = c
}

// SetOCRTimeout 设置单张超时（默认 30s，单测可注入更短值）。
func (s *LibraryStore) SetOCRTimeout(d time.Duration) {
	if d > 0 {
		s.ocrTimeout = d
	}
}

// OCRContext 返回带超时的 context，供 worker 起子进程。
func (s *LibraryStore) OCRContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.ocrTimeout)
}
