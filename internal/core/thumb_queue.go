package core

import (
	"context"
	"fmt"
	"time"
)

// ThumbJob 描述一次缩略图生成任务：复用 OCR Helper 协议（Op="thumb"），输出到库内 thumbs/ 目录。
type ThumbJob struct {
	ItemID       string
	Revision     int64  // 条目版本：结果回传时若已变化则丢弃
	AbsolutePath string // 待生成缩略图的原始文件绝对路径
	OutPath      string // Helper 写入的目标 jpg 路径（Go 侧落位前用 .tmp 中转）
}

// thumbHelperDefaultTimeout 是单次 Helper 缩略图调用的兜底超时，语义对齐 ocrHelperDefaultTimeout。
const thumbHelperDefaultTimeout = 30 * time.Second

// NextThumbJob 按 created_at 升序领取下一条待生成缩略图的条目并标记 processing。
// 适用范围：kind 非 link/note 且 rel_path 非空；无任务时 ok=false。只在主线程调用。
func (s *LibraryStore) NextThumbJob() (job ThumbJob, ok bool, err error) {
	return ThumbJob{}, false, fmt.Errorf("NextThumbJob: 未实现（S5 槽位 E 待实现）")
}

// CompleteThumb 把 worker 回传的缩略图结果写库（ready/failed），并处理自动重试 1 次。
// 已删除或版本已变的条目结果被丢弃。只在主线程调用。
func (s *LibraryStore) CompleteThumb(job ThumbJob, res OCRHelperResult, runErr error) error {
	return fmt.Errorf("CompleteThumb: 未实现（S5 槽位 E 待实现）")
}

// RetryThumb 清零重试计数并将条目缩略图状态置回 pending，供检查器/卡片手动重试按钮调用。
func (s *LibraryStore) RetryThumb(id string) error {
	return fmt.Errorf("RetryThumb: 未实现（S5 槽位 E 待实现）")
}

// ResetInterruptedThumb 在可写打开库时，把上次进程遗留的 processing 缩略图任务放回 pending。
func (s *LibraryStore) ResetInterruptedThumb() error {
	return fmt.Errorf("ResetInterruptedThumb: 未实现（S5 槽位 E 待实现）")
}

// PendingThumbCount 返回当前等待生成缩略图的条目数，供 UI 展示队列进度。
func (s *LibraryStore) PendingThumbCount() int {
	return 0
}

// SetThumbClient 注入缩略图 Helper 客户端（可替身用于单测）。
func (s *LibraryStore) SetThumbClient(c OCRClient) {
	s.thumbClient = c
}

// SetThumbTimeout 覆盖缩略图 Helper 调用超时（默认 30s）。
func (s *LibraryStore) SetThumbTimeout(d time.Duration) {
	s.thumbTimeout = d
}

// effectiveThumbTimeout 返回当前生效的缩略图超时：未设置时回退默认值。
func (s *LibraryStore) effectiveThumbTimeout() time.Duration {
	if s.thumbTimeout > 0 {
		return s.thumbTimeout
	}
	return thumbHelperDefaultTimeout
}

// ThumbContext 返回带缩略图默认超时的 context，供主线程派发 worker 前调用。
func (s *LibraryStore) ThumbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.effectiveThumbTimeout())
}

// RunThumbJob 在 worker goroutine 中执行一次缩略图生成子进程调用；不接触主线程状态。
func (s *LibraryStore) RunThumbJob(ctx context.Context, job ThumbJob) (OCRHelperResult, error) {
	return OCRHelperResult{}, fmt.Errorf("RunThumbJob: 未实现（S5 槽位 E 待实现）")
}
