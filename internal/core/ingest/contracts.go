package ingest

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// ItemRecord 汇总一条 items 行的全部落库列值。
type ItemRecord struct {
	Item       model.AssetItem
	Storage    string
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

type CommitOutcome int

const (
	CommitInserted CommitOutcome = iota
	CommitAlreadyIndexed
	CommitRejected
)

// IngestTicket 是阶段 0 在主线程拍摄的不可变收容快照，供阶段 1 在后台无锁执行。
type IngestTicket struct {
	Loc         libfs.LibraryLocation
	Gen         uint64
	Ctx         context.Context
	Now         time.Time
	FromNotch   bool
	MountID     int64
	MountUID    string
	MountRoot   string
	DefaultTier model.AssetTier
	Space       model.ItemSpace
	Runtime     *IngestRuntime
	Gate        *IngestGate
	Hooks       *IngestIOHooks
}

func (t *IngestTicket) applyMountMeta(item *model.AssetItem, defaultSpace model.ItemSpace) {
	if t == nil {
		return
	}
	if t.MountID > 0 {
		item.MountID = t.MountID
		item.MountUID = t.MountUID
		if t.Space != "" {
			item.Space = t.Space
		} else if defaultSpace != "" {
			item.Space = defaultSpace
		}
		if t.DefaultTier != "" {
			item.AssetTier = t.DefaultTier
		}
		return
	}
	if t.Space != "" {
		item.Space = t.Space
	}
	if t.DefaultTier != "" {
		item.AssetTier = t.DefaultTier
	}
}

// IngestBatch 表示一次本地异步收容批次的取消与计数句柄。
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

func NewIngestBatch(ctx context.Context, fromNotch bool, total int) *IngestBatch {
	if ctx == nil {
		ctx = context.Background()
	}
	subCtx, cancel := context.WithCancel(ctx)
	return &IngestBatch{ctx: subCtx, cancel: cancel, fromNotch: fromNotch, total: total}
}

func (b *IngestBatch) Ctx() context.Context {
	if b == nil {
		return context.Background()
	}
	return b.ctx
}

func (b *IngestBatch) FromNotch() bool { return b != nil && b.fromNotch }
func (b *IngestBatch) Total() int {
	if b == nil {
		return 0
	}
	return b.total
}
func (b *IngestBatch) Cancel() {
	if b != nil && b.cancel != nil {
		b.cancel()
	}
}
func (b *IngestBatch) Canceled() bool { return b != nil && b.ctx != nil && b.ctx.Err() != nil }

func (b *IngestBatch) record(field *int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	*field++
	b.done++
	b.mu.Unlock()
}

func (b *IngestBatch) RecordSubmitted() {
	if b != nil {
		b.record(&b.submitted)
	}
}
func (b *IngestBatch) RecordSkipped() {
	if b != nil {
		b.record(&b.skipped)
	}
}
func (b *IngestBatch) RecordAbandoned() {
	if b != nil {
		b.record(&b.abandoned)
	}
}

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
	Ticket        *IngestTicket
	Batch         *IngestBatch
	SourcePath    string
	ImageBytes    []byte
	ImageExt      string
	IsImage       bool
	ImageFileName string

	state     atomic.Int32
	finished  atomic.Bool
	ctx       context.Context
	cancel    context.CancelFunc
	stopWatch func() bool
}

func (j *IngestJob) Ctx() context.Context {
	if j == nil || j.ctx == nil {
		return context.Background()
	}
	return j.ctx
}

// PreparedIngest 承载阶段 1 后台写盘与落位结果；in_place 与跳过项的 Placed 恒为 false。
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
	Placed           bool
}

const (
	StatePreparing int32 = iota
	StateReady
	StateCommitting
	StateAbandoned
)
