package ingest

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// ItemRecord 汇总一条 items 行的全部落库列值（AssetItem 之外的字段）。
type ItemRecord struct {
	Item       model.AssetItem
	Storage    string // 'managed' | 'in_place' | ''（link/note）
	RelPath    string
	Name       string
	Ext        string
	Size       int64
	Mtime      int64
	Sha256     string
	SourcePath string
	URL        string
	Body       string
	OCRText    string
}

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

// IngestTicket 是阶段 0 在主线程拍摄的不可变收容快照，供阶段 1 在后台安全使用而不触碰 LibraryStore。
// 取票本身不占在途任务计数；只有真正构造并派发单条准备任务（本地或外部）时才按任务精确加减计数。
type IngestTicket struct {
	Loc       libfs.LibraryLocation
	Gen       uint64
	Ctx       context.Context
	Now       time.Time
	FromNotch bool

	// 014 多文件夹挂载目标上下文：MountID > 0 时落位平铺到 MountRoot 并按 (MountID, relPath) 登记在途。
	MountID     int64
	MountUID    string
	MountRoot   string
	DefaultTier model.AssetTier
	Space       model.ItemSpace

	// 内部调度与落位协调句柄（阶段 1 只操作这些并发安全对象，不读取 LibraryStore 其它字段）
	Runtime *IngestRuntime
	Gate    *IngestGate
	Hooks   *IngestIOHooks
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

// NewIngestBatch 构造带可取消上下文的异步收容批次句柄。
func NewIngestBatch(ctx context.Context, fromNotch bool, total int) *IngestBatch {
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
	// ImageFileName 是图片字节收容时的建议文件名主干（外部收容用；本地剪贴板为空时按时间戳生成）。
	ImageFileName string

	state    atomic.Int32
	finished atomic.Bool

	ctx       context.Context
	cancel    context.CancelFunc
	stopWatch func() bool
}

// Ctx 返回本任务的取消上下文。
func (j *IngestJob) Ctx() context.Context {
	if j == nil || j.ctx == nil {
		return context.Background()
	}
	return j.ctx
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
	Record           ItemRecord
	ExternalSource   string
	ExternalID       string
	ExternalMetaJSON string
	IsExternal       bool
	Skipped          bool

	// Placed 表示 TargetPath 是本次收容落位的库内副本（清理时只删这个文件）；
	// in_place 与跳过项恒为 false，绝不触碰用户原文件。
	Placed bool
}

// 收容任务状态机：preparing → ready → committing（或任意准备/提交前状态 → abandoned）。
const (
	StatePreparing int32 = iota
	StateReady
	StateCommitting
	StateAbandoned
)
