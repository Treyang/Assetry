package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// CommitOutcome 描述阶段 2 主线程提交一条收容准备结果后的结论。
type CommitOutcome int

const (
	// CommitInserted 成功插入新条目。
	CommitInserted CommitOutcome = iota
	// CommitAlreadyIndexed in_place 原地文件已在库中（碰撞唯一索引），未重复插入且保留原文件。
	CommitAlreadyIndexed
	// CommitRejected 库已切换、离线、只读、任务已取消或写库失败，需要清理本次临时/落位副本。
	CommitRejected
)

// ExternalExistingState 描述主线程批量去重时查到的外部条目存在状态。
type ExternalExistingState struct {
	Exists      bool
	SoftDeleted bool
}

// IngestTicket 是阶段 0 在主线程拍摄的不可变收容快照，供阶段 1 在后台安全使用而不触碰 LibraryStore。
type IngestTicket struct {
	Loc       LibraryLocation
	Gen       uint64
	Ctx       context.Context
	Now       time.Time
	FromNotch bool
	// 内部调度与落位协调句柄（阶段 1 只操作这两个并发安全对象，不读取 LibraryStore 其它字段）
	runtime any
	gate    any
	hooks   any
}

// IngestBatch 表示一次本地异步收容批次（多文件或单张剪贴板/拖放图片）的取消与计数控制。
type IngestBatch struct {
	ctx       context.Context
	cancel    context.CancelFunc
	fromNotch bool
	total     int

	mu        sync.Mutex
	submitted int
	skipped   int
	abandoned int
	done      int
}

// NewIngestBatchForTest 供跨包单测构造可控批次句柄。
func NewIngestBatchForTest(ctx context.Context, fromNotch bool, total int) *IngestBatch {
	if ctx == nil {
		ctx = context.Background()
	}
	subCtx, cancel := context.WithCancel(ctx)
	return &IngestBatch{
		ctx:       subCtx,
		cancel:    cancel,
		fromNotch: fromNotch,
		total:     total,
	}
}

// Ctx 返回本批次的取消上下文。
func (b *IngestBatch) Ctx() context.Context {
	if b == nil {
		return context.Background()
	}
	return b.ctx
}

// FromNotch 报告本批次是否由顶部刘海发起。
func (b *IngestBatch) FromNotch() bool {
	return b != nil && b.fromNotch
}

// Total 返回本批次预计处理的任务总数。
func (b *IngestBatch) Total() int {
	if b == nil {
		return 0
	}
	return b.total
}

// Cancel 取消本批次尚未进入提交阶段的任务（线程安全，可重复调用）。
func (b *IngestBatch) Cancel() {
	if b != nil && b.cancel != nil {
		b.cancel()
	}
}

// Canceled 报告本批次是否已被取消。
func (b *IngestBatch) Canceled() bool {
	return b != nil && b.ctx != nil && b.ctx.Err() != nil
}

// RecordSubmitted 记录一条提交成功。
func (b *IngestBatch) RecordSubmitted() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.submitted++
	b.done++
	b.mu.Unlock()
}

// RecordSkipped 记录一条因空/目录/无效路径被跳过。
func (b *IngestBatch) RecordSkipped() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.skipped++
	b.done++
	b.mu.Unlock()
}

// RecordAbandoned 记录一条被取消或放弃的任务。
func (b *IngestBatch) RecordAbandoned() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.abandoned++
	b.done++
	b.mu.Unlock()
}

// Counts 返回当前已完成统计（submitted, skipped, abandoned）。
func (b *IngestBatch) Counts() (submitted, skipped, abandoned int) {
	if b == nil {
		return 0, 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.submitted, b.skipped, b.abandoned
}

// IngestJob 描述一条可交给后台准备的单文件或图片字节收容任务。
type IngestJob struct {
	Ticket     *IngestTicket
	Batch      *IngestBatch
	SourcePath string
	ImageBytes []byte
	ImageExt   string
	IsImage    bool
	state      atomic.Int32
}

// PreparedIngest 承载阶段 1 后台写盘与独占落位的产出，供阶段 2 在主线程提交或后台丢弃清理。
type PreparedIngest struct {
	Ticket           *IngestTicket
	Job              *IngestJob
	Storage          string
	RelativePath     string
	TargetPath       string
	StagedPath       string
	CopyStrategy     string
	Record           itemRecord
	ExternalSource   string
	ExternalID       string
	ExternalMetaJSON string
	IsExternal       bool
	Skipped          bool
}

// 以下方法签名在阶段 P1 公共契约阶段先锁定，供前后端并行开发各自通过编译与测试；
// 真实实现由 P1 后端任务在 ingest_stage.go / ingest_commit.go / external_ingest.go 中落地。

// BeginFileIngest 阶段 0：为主线程本地文件拖入/导入创建异步收容批次与任务列表。
func (s *LibraryStore) BeginFileIngest(paths []string, fromNotch bool) (*IngestBatch, []*IngestJob, error) {
	// P1 后端落地前临时占位：避免编译报错
	return nil, nil, nil
}

// BeginImageBytesIngest 阶段 0：为主线程剪贴板/拖放图片字节创建异步收容批次与任务。
func (s *LibraryStore) BeginImageBytesIngest(data []byte, ext string, fromNotch bool) (*IngestBatch, *IngestJob, error) {
	return nil, nil, nil
}

// RunIngestJob 阶段 1（自由函数，不接触 LibraryStore）：执行后台写盘、校验、哈希、落位与正文抽取。
func RunIngestJob(job *IngestJob) (*PreparedIngest, error) {
	return nil, nil
}

// DiscardPreparedIngest 清理未提交或被拒的临时文件与本次落位文件，并注销在途落位表；绝不触碰 in_place 原文件。
func DiscardPreparedIngest(p *PreparedIngest) error {
	return nil
}

// CommitIngest 阶段 2（主线程）：复验库代号与可写状态后单事务落库，并更新内存视图与队列。
func (s *LibraryStore) CommitIngest(ctx context.Context, p *PreparedIngest) (AssetItem, CommitOutcome, error) {
	return AssetItem{}, CommitRejected, nil
}

// BeginExternalImageTicket 阶段 0（主线程只读）：校验库可写与卡死上限，返回外部图片后台写盘票据。
func (s *LibraryStore) BeginExternalImageTicket(ctx context.Context) (*IngestTicket, error) {
	return nil, nil
}

// PrepareExternalImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为通用浏览器收图执行后台写盘与落位。
func PrepareExternalImage(ctx context.Context, ticket *IngestTicket, in ExternalClipInput) (*PreparedIngest, error) {
	return nil, nil
}

// PrepareExternalSyncImage 阶段 1（自由函数，可在 HTTP handler 协程执行）：为 X 书签同步图片执行后台写盘与落位。
func PrepareExternalSyncImage(ctx context.Context, ticket *IngestTicket, item ExternalSyncItem) (*PreparedIngest, error) {
	return nil, nil
}

// CommitExternalImage 阶段 2（主线程）：把准备好的浏览器收图提交写入 SQLite。
func (s *LibraryStore) CommitExternalImage(ctx context.Context, p *PreparedIngest) (AssetItem, error) {
	return AssetItem{}, nil
}

// IngestExternalClipContext 带请求上下文的外部剪藏入口（用于 link / note 在主线程限期写入）。
func (s *LibraryStore) IngestExternalClipContext(ctx context.Context, in ExternalClipInput) (AssetItem, error) {
	return s.IngestExternalClip(in)
}

// LookupExternalRecords 批量查询外部条目存在状态（含软删除行），供 X 书签阶段 0 去重。
func (s *LibraryStore) LookupExternalRecords(ctx context.Context, source string, externalIDs []string) (map[string]ExternalExistingState, error) {
	return map[string]ExternalExistingState{}, nil
}

// SyncOneExternalXBookmark 在主线程单事务提交一条 X 书签条目（已存在则按需补标签，新图使用预落位结果 prep）。
// 返回 outcome（"inserted" / "updated" / "skipped"）。
func (s *LibraryStore) SyncOneExternalXBookmark(ctx context.Context, batch ExternalSyncBatch, item ExternalSyncItem, prep *PreparedIngest) (string, error) {
	return "", nil
}

// InFlightIngestCount 返回当前正在后台准备或等待提交的本地/外部收容任务数。
func (s *LibraryStore) InFlightIngestCount() int {
	return 0
}

// CancelAllIngest 取消当前全部在途收容任务（切库、关闭、用户点击取消或退出时调用）。
func (s *LibraryStore) CancelAllIngest() {}

// WaitIngestCleanup 在给定超时内等待未卡死的后台清理完成，返回仍未退出的任务数。
func (s *LibraryStore) WaitIngestCleanup(timeout time.Duration) int {
	return 0
}
