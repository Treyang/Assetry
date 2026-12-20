package ingest

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

type ItemRecord struct {
	Item                                                                model.AssetItem
	Storage, RelPath, Name, Ext, Sha256, SourcePath, URL, Body, OCRText string
	Size, Mtime                                                         int64
}

type CommitOutcome int

const (
	CommitInserted CommitOutcome = iota
	CommitAlreadyIndexed
	CommitRejected
)

type IngestTicket struct {
	Loc                 libfs.LibraryLocation
	Gen                 uint64
	Ctx                 context.Context
	Now                 time.Time
	FromNotch           bool
	MountID             int64
	MountUID, MountRoot string
	DefaultTier         model.AssetTier
	Space               model.ItemSpace
	Runtime             *IngestRuntime
	Gate                *IngestGate
	Hooks               *IngestIOHooks
}

func (t *IngestTicket) applyMountMeta(item *model.AssetItem, defaultSpace model.ItemSpace) {
	if t == nil {
		return
	}
	if t.MountID > 0 {
		item.MountID, item.MountUID = t.MountID, t.MountUID
		if t.Space == "" && defaultSpace != "" {
			item.Space = defaultSpace
		}
	}
	if t.Space != "" {
		item.Space = t.Space
	}
	if t.DefaultTier != "" {
		item.AssetTier = t.DefaultTier
	}
}

type IngestBatch struct {
	ctx                                 context.Context
	cancel                              context.CancelFunc
	fromNotch                           bool
	total                               int
	mu                                  sync.Mutex
	submitted, skipped, abandoned, done int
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
	if b != nil {
		b.mu.Lock()
		*field++
		b.done++
		b.mu.Unlock()
	}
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

type IngestJob struct {
	Ticket                              *IngestTicket
	Batch                               *IngestBatch
	SourcePath, ImageExt, ImageFileName string
	ImageBytes                          []byte
	IsImage                             bool
	state                               atomic.Int32
	finished                            atomic.Bool
	ctx                                 context.Context
	cancel                              context.CancelFunc
	stopWatch                           func() bool
}

func (j *IngestJob) Ctx() context.Context {
	if j == nil || j.ctx == nil {
		return context.Background()
	}
	return j.ctx
}

type PreparedIngest struct {
	Ticket                                                      *IngestTicket
	Job                                                         *IngestJob
	Storage, RelativePath, TargetPath, StagedPath, CopyStrategy string
	Record                                                      ItemRecord
	ExternalSource, ExternalID, ExternalMetaJSON                string
	IsExternal, Skipped, Placed                                 bool
}

const (
	StatePreparing int32 = iota
	StateReady
	StateCommitting
	StateAbandoned
)
