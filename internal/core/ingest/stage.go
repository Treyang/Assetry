package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

const (
	ingestConcurrency   = 2
	ingestStuckLimit    = 4
	ingestCopyChunkSize = 1 << 20
	ingestStuckGrace    = 100 * time.Millisecond
)

var (
	ErrIngestStuck              = errors.New("磁盘写入卡住了，请检查外接盘")
	ErrIngestCanceled           = errors.New("收容已取消")
	ErrIngestLibraryUnavailable = errors.New("资产库尚未就绪，无法收容")
	ingestTempSeq               atomic.Int64
	commonIngestGate            = NewIngestGate(ingestConcurrency, ingestStuckLimit)
)

func CommonIngestGate() *IngestGate { return commonIngestGate }

type IngestRuntime struct {
	ctx              context.Context
	cancel           context.CancelFunc
	placeMu, mu      sync.Mutex
	inflight         map[string]struct{}
	active, cleaning atomic.Int32
}

func NewIngestRuntime() *IngestRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	return &IngestRuntime{ctx: ctx, cancel: cancel, inflight: make(map[string]struct{})}
}

func (r *IngestRuntime) Ctx() context.Context {
	if r == nil || r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}
func (r *IngestRuntime) Cancel() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}
func (r *IngestRuntime) ActiveCount() int32 {
	if r == nil {
		return 0
	}
	return r.active.Load()
}
func (r *IngestRuntime) CleaningCount() int32 {
	if r == nil {
		return 0
	}
	return r.cleaning.Load()
}
func decFloorZero(a *atomic.Int32) {
	if a.Add(-1) < 0 {
		a.Store(0)
	}
}
func (r *IngestRuntime) setInflight(key string, add bool) {
	if r == nil || key == "" {
		return
	}
	r.mu.Lock()
	if add {
		r.inflight[key] = struct{}{}
	} else {
		delete(r.inflight, key)
	}
	r.mu.Unlock()
}
func (r *IngestRuntime) RemoveInflight(relPath string) { r.setInflight(relPath, false) }
func MountInflightKey(mountID int64, relPath string) string {
	return fmt.Sprintf("m:%d:%s", mountID, filepath.ToSlash(strings.TrimSpace(relPath)))
}
func (r *IngestRuntime) RegisterMountInflight(mountID int64, relPath string) {
	if mountID > 0 && strings.TrimSpace(relPath) != "" {
		r.setInflight(MountInflightKey(mountID, relPath), true)
	}
}
func (r *IngestRuntime) RemoveMountInflight(mountID int64, relPath string) {
	if mountID > 0 && strings.TrimSpace(relPath) != "" {
		r.setInflight(MountInflightKey(mountID, relPath), false)
	}
}
func (r *IngestRuntime) IsMountPathInflight(mountID int64, relPath string) bool {
	if r == nil || mountID <= 0 || strings.TrimSpace(relPath) == "" {
		return false
	}
	r.mu.Lock()
	_, ok := r.inflight[MountInflightKey(mountID, relPath)]
	r.mu.Unlock()
	return ok
}
func (r *IngestRuntime) InflightSnapshot() map[string]struct{} {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]struct{}, len(r.inflight))
	for k := range r.inflight {
		out[k] = struct{}{}
	}
	return out
}
func IngestRelPathForName(name string) string {
	return filepath.ToSlash(filepath.Join(libfs.FilesDirName, name))
}

type IngestGate struct {
	slots chan struct{}
	stuck atomic.Int32
	limit int32
}

func NewIngestGate(concurrency, stuckLimit int) *IngestGate {
	return &IngestGate{slots: make(chan struct{}, max(concurrency, 1)), limit: int32(stuckLimit)}
}
func (g *IngestGate) acquire(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case g.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			g.release()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g *IngestGate) release() {
	if g != nil {
		select {
		case <-g.slots:
		default:
		}
	}
}
func (g *IngestGate) StuckExceeded() bool { return g != nil && g.stuck.Load() > g.limit }
func (g *IngestGate) StuckCount() int32 {
	if g == nil {
		return 0
	}
	return g.stuck.Load()
}

type IngestIOHooks struct {
	CloneFails   bool
	ChunkDelay   time.Duration
	OnChunk      func()
	Stall        <-chan struct{}
	StallMatch   func() bool
	StallEntered chan<- struct{}
}

func (h *IngestIOHooks) beforeChunk(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if h == nil {
		return ctx.Err()
	}
	if h.OnChunk != nil {
		h.OnChunk()
	}
	if h.Stall != nil && (h.StallMatch == nil || h.StallMatch()) {
		if h.StallEntered != nil {
			select {
			case h.StallEntered <- struct{}{}:
			default:
			}
		}
		<-h.Stall
		return ctx.Err()
	}
	if h.ChunkDelay > 0 {
		t := time.NewTimer(h.ChunkDelay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

type ingestIO struct {
	ctx   context.Context
	hooks *IngestIOHooks
}

func (r ingestIO) context() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

func (r ingestIO) copyAndHash(in io.Reader, out io.Writer) (string, error) {
	h := sha256.New()
	dst := io.Writer(h)
	if out != nil {
		dst = io.MultiWriter(out, h)
	}
	buf := make([]byte, ingestCopyChunkSize)
	for {
		n, readErr := in.Read(buf)
		if n > 0 {
			if err := r.hooks.beforeChunk(r.context()); err != nil {
				return "", err
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return "", fmt.Errorf("写入临时文件失败: %w", wErr)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if readErr != nil {
			return "", fmt.Errorf("读取文件失败: %w", readErr)
		}
	}
}

func (r ingestIO) hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件计算 sha256 失败: %w", err)
	}
	defer f.Close()
	return r.copyAndHash(f, nil)
}

func (r ingestIO) writeReaderChunked(dst string, in io.Reader) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("暂存文件已存在，已拒绝覆盖: %s", dst)
		}
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	sum, err := r.copyAndHash(in, out)
	if err != nil {
		_ = out.Close()
		return "", libfs.RemoveResidual(dst, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", libfs.RemoveResidual(dst, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return "", libfs.RemoveResidual(dst, fmt.Errorf("关闭临时文件失败: %w", err))
	}
	return sum, nil
}

func (r ingestIO) stageManagedFile(src, staged string) (string, string, error) {
	if r.hooks == nil || !r.hooks.CloneFails {
		if libfs.TryCloneFile(src, staged) == nil {
			if err := libfs.FsyncFile(staged); err != nil {
				return "", "", libfs.RemoveResidual(staged, err)
			}
			sum, err := r.hashFile(staged)
			if err != nil {
				return "", "", libfs.RemoveResidual(staged, err)
			}
			return sum, libfs.CopyStrategyClone, nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return "", "", fmt.Errorf("打开待复制文件失败: %w", err)
	}
	defer in.Close()
	sum, err := r.writeReaderChunked(staged, in)
	if err != nil {
		return "", "", err
	}
	return sum, libfs.CopyStrategyCopy, nil
}

func stageAndPlaceImageBytes(ctx context.Context, ticket *IngestTicket, prefix string, seq int64, data []byte, rawName string) (name, relPath, targetPath, sum string, info os.FileInfo, err error) {
	diskIO := ingestIO{ctx: ctx, hooks: ticket.Hooks}
	tmpPath := filepath.Join(ticket.Loc.TmpDirPath(), fmt.Sprintf("%s-%d-%d.tmp", prefix, ticket.Now.UnixNano(), seq))
	if sum, err = diskIO.writeReaderChunked(tmpPath, bytes.NewReader(data)); err != nil {
		return "", "", "", "", nil, fmt.Errorf("写入暂存图片失败: %w", err)
	}
	if name, relPath, targetPath, err = placeIngestStaged(ticket, diskIO, tmpPath, rawName); err != nil {
		return "", "", "", "", nil, libfs.RemoveResidual(tmpPath, fmt.Errorf("提交入库图片失败: %w", err))
	}
	if err = diskIO.context().Err(); err != nil {
		return "", "", "", "", nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	if info, err = os.Stat(targetPath); err != nil {
		return "", "", "", "", nil, errors.Join(fmt.Errorf("读取刚写入的图片失败: %w", err), discardPlacedTarget(ticket, targetPath, relPath))
	}
	return name, relPath, targetPath, sum, info, nil
}

func placeIngestStaged(ticket *IngestTicket, diskIO ingestIO, stagedPath, rawName string) (name, relPath, targetPath string, err error) {
	if ticket == nil {
		return "", "", "", errors.New("收容票据缺失，无法落位")
	}
	isMount := ticket.MountID > 0 && strings.TrimSpace(ticket.MountRoot) != ""
	place := func() (string, string, string, error) {
		if isMount {
			n, pErr := libfs.PlaceStagedFileIntoDir(ticket.MountRoot, stagedPath, rawName)
			if pErr != nil {
				return "", "", "", pErr
			}
			return n, n, filepath.Join(ticket.MountRoot, n), nil
		}
		n, pErr := libfs.PlaceStagedFile(ticket.Loc, stagedPath, rawName)
		if pErr != nil {
			return "", "", "", pErr
		}
		return n, IngestRelPathForName(n), filepath.Join(ticket.Loc.FilesDirPath(), n), nil
	}
	rt := ticket.Runtime
	if rt == nil {
		return place()
	}
	rt.placeMu.Lock()
	defer rt.placeMu.Unlock()
	if err := diskIO.context().Err(); err != nil {
		return "", "", "", err
	}
	if name, relPath, targetPath, err = place(); err != nil {
		return "", "", "", err
	}
	if isMount {
		rt.RegisterMountInflight(ticket.MountID, relPath)
	} else {
		rt.setInflight(IngestRelPathForName(name), true)
	}
	return name, relPath, targetPath, nil
}

func discardPlacedTarget(ticket *IngestTicket, targetPath, relPath string) error {
	var err error
	if targetPath != "" {
		if rErr := os.Remove(targetPath); rErr != nil && !os.IsNotExist(rErr) {
			err = fmt.Errorf("%w: %v（残留文件: %s）", libfs.ErrIngestCleanup, rErr, targetPath)
		}
	}
	if ticket != nil && ticket.Runtime != nil {
		if ticket.MountID > 0 {
			ticket.Runtime.RemoveMountInflight(ticket.MountID, relPath)
		} else {
			ticket.Runtime.RemoveInflight(relPath)
		}
	}
	return err
}

type ingestSlot struct {
	gate *IngestGate
	held atomic.Bool
}

func (s *ingestSlot) release() {
	if s != nil && s.gate != nil && s.held.CompareAndSwap(true, false) {
		s.gate.release()
	}
}

type ingestResult struct {
	prepared *PreparedIngest
	err      error
}

type ingestRunner struct {
	job               *IngestJob
	ticket            *IngestTicket
	ctx               context.Context
	gate              *IngestGate
	slot              *ingestSlot
	ch                chan ingestResult
	stuck, workerDone atomic.Bool
}

func (j *IngestJob) Transition(from, to int32) bool {
	return j != nil && j.state.CompareAndSwap(from, to)
}
func (j *IngestJob) abandon() bool {
	if j == nil {
		return false
	}
	for {
		cur := j.state.Load()
		if cur == StateAbandoned || cur == StateCommitting {
			return false
		}
		if j.state.CompareAndSwap(cur, StateAbandoned) {
			return true
		}
	}
}
func (j *IngestJob) RejectCommit() {
	if j != nil && !j.state.CompareAndSwap(StateCommitting, StateAbandoned) {
		j.abandon()
	}
}
func (j *IngestJob) Finish() {
	if j == nil || !j.finished.CompareAndSwap(false, true) {
		return
	}
	if j.stopWatch != nil {
		j.stopWatch()
	}
	if j.cancel != nil {
		j.cancel()
	}
	if j.Ticket != nil && j.Ticket.Runtime != nil {
		decFloorZero(&j.Ticket.Runtime.active)
	}
}

func initIngestJob(job *IngestJob, ticket *IngestTicket, watchCtx context.Context) *IngestJob {
	job.state.Store(StatePreparing)
	base := context.Background()
	if ticket != nil && ticket.Ctx != nil {
		base = ticket.Ctx
	}
	job.ctx, job.cancel = context.WithCancel(base)
	if watchCtx != nil {
		job.stopWatch = context.AfterFunc(watchCtx, job.cancel)
	}
	if ticket != nil && ticket.Runtime != nil {
		ticket.Runtime.active.Add(1)
	}
	return job
}

func NewIngestJob(ticket *IngestTicket, batch *IngestBatch, sourcePath string, data []byte, ext string, isImage bool) *IngestJob {
	var watchCtx context.Context
	if batch != nil {
		watchCtx = batch.Ctx()
	}
	return initIngestJob(&IngestJob{Ticket: ticket, Batch: batch, SourcePath: sourcePath, ImageBytes: data, ImageExt: ext, IsImage: isImage}, ticket, watchCtx)
}

func NewExternalIngestJob(ctx context.Context, ticket *IngestTicket) *IngestJob {
	return initIngestJob(&IngestJob{Ticket: ticket, IsImage: true}, ticket, ctx)
}

func RunIngestJob(job *IngestJob) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	r := &ingestRunner{job: job, ticket: job.Ticket, ctx: job.ctx}
	return executeIngestPrepare(job, func(context.Context) (*PreparedIngest, error) {
		if r.job.IsImage {
			return r.prepareImageBytes()
		}
		return r.prepareFile()
	})
}

func executeIngestPrepare(job *IngestJob, prepareFn func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	abort := func(err error) (*PreparedIngest, error) { job.abandon(); job.Finish(); return nil, err }
	ticket := job.Ticket
	if ticket.Runtime == nil || ticket.Gate == nil {
		return abort(errors.New("收容任务缺少调度句柄"))
	}
	ctx := job.Ctx()
	if err := ctx.Err(); err != nil {
		return abort(fmt.Errorf("%w: %v", ErrIngestCanceled, err))
	}
	if ticket.Gate.StuckExceeded() {
		return abort(ErrIngestStuck)
	}
	if err := ticket.Gate.acquire(ctx); err != nil {
		return abort(fmt.Errorf("%w: %v", ErrIngestCanceled, err))
	}
	runner := &ingestRunner{job: job, ticket: ticket, ctx: ctx, gate: ticket.Gate, slot: &ingestSlot{gate: ticket.Gate}, ch: make(chan ingestResult, 1)}
	runner.slot.held.Store(true)
	go runner.workWith(prepareFn)
	finish := func(res ingestResult) (*PreparedIngest, error) {
		runner.slot.release()
		if res.err != nil {
			job.Finish()
		}
		return res.prepared, res.err
	}
	waitCanceled := func() (*PreparedIngest, error) {
		select {
		case res := <-runner.ch:
			return finish(res)
		case <-time.After(ingestStuckGrace):
			if job.Transition(StatePreparing, StateAbandoned) {
				runner.declareStuck()
				runner.slot.release()
				job.Finish()
				cErr := ctx.Err()
				if cErr == nil {
					cErr = context.Canceled
				}
				return nil, fmt.Errorf("%w: %v", ErrIngestCanceled, cErr)
			}
			return finish(<-runner.ch)
		}
	}
	var batchDone <-chan struct{}
	if job.Batch != nil {
		batchDone = job.Batch.Ctx().Done()
	}
	select {
	case res := <-runner.ch:
		return finish(res)
	case <-ctx.Done():
		return waitCanceled()
	case <-batchDone:
		return waitCanceled()
	}
}

func (r *ingestRunner) clearStuck() {
	if r.stuck.CompareAndSwap(true, false) {
		if r.gate != nil {
			decFloorZero(&r.gate.stuck)
		}
		if r.ticket != nil && r.ticket.Runtime != nil {
			decFloorZero(&r.ticket.Runtime.cleaning)
		}
	}
}

func (r *ingestRunner) declareStuck() {
	if !r.stuck.CompareAndSwap(false, true) {
		return
	}
	if r.gate != nil {
		r.gate.stuck.Add(1)
	}
	if r.ticket != nil && r.ticket.Runtime != nil {
		r.ticket.Runtime.cleaning.Add(1)
	}
	if r.workerDone.Load() {
		r.clearStuck()
	}
}

func (r *ingestRunner) workWith(prepareFn func(context.Context) (*PreparedIngest, error)) {
	defer func() { r.workerDone.Store(true); r.clearStuck() }()
	prepared, err := prepareFn(r.ctx)
	if err != nil {
		if r.ctx != nil && r.ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ErrIngestCanceled, err)
		}
		r.job.abandon()
		r.ch <- ingestResult{err: err}
		return
	}
	if prepared != nil && prepared.Job == nil {
		prepared.Job = r.job
	}
	if !r.job.Transition(StatePreparing, StateReady) {
		dErr := prepared.discardFiles()
		r.job.Finish()
		retErr := fmt.Errorf("%w: 准备结果已过期", ErrIngestCanceled)
		if dErr != nil {
			retErr = fmt.Errorf("%w；%w", retErr, dErr)
		}
		r.ch <- ingestResult{err: retErr}
		return
	}
	r.ch <- ingestResult{prepared: prepared}
}

func (r *ingestRunner) prepareFile() (*PreparedIngest, error) {
	job, ticket := r.job, r.job.Ticket
	loc, diskIO := ticket.Loc, ingestIO{ctx: r.ctx, hooks: ticket.Hooks}
	absPath, err := filepath.Abs(job.SourcePath)
	if err != nil {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	ext, base := strings.ToLower(filepath.Ext(absPath)), filepath.Base(absPath)
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}
	kind, targetLoc := model.AssetKindFromFileExt(ext), loc
	if ticket.MountID > 0 && strings.TrimSpace(ticket.MountRoot) != "" {
		targetLoc = libfs.NewLibraryLocation(ticket.MountRoot)
	}
	within, err := libfs.RealPathWithin(targetLoc.RootPath, absPath)
	if err != nil {
		return nil, fmt.Errorf("校验文件真实位置失败: %w", err)
	}
	if within {
		sum, err := diskIO.hashFile(absPath)
		if err != nil {
			return nil, fmt.Errorf("计算原地索引文件 sha256 失败: %w", err)
		}
		item := BuildFileItemForKind(absPath, ext, kind, title, info.Size(), ticket.Now)
		ticket.applyMountMeta(&item, model.ItemSpaceMount)
		rec := ItemRecordFor(item, "in_place", libfs.RelPathFromRoot(targetLoc, absPath), title, ext, info, absPath, "", ExtractBodyForKind(kind, absPath, info))
		rec.Sha256 = sum
		return &PreparedIngest{Ticket: ticket, Job: job, Record: rec}, nil
	}
	stagedPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("ingest-%d-%d.tmp", ticket.Now.UnixNano(), ingestTempSeq.Add(1)))
	sum, strategy, err := diskIO.stageManagedFile(absPath, stagedPath)
	if err != nil {
		return nil, fmt.Errorf("复制文件入库失败: %w", err)
	}
	body := ExtractBodyForKind(kind, absPath, info)
	_, relPath, targetPath, err := placeIngestStaged(ticket, diskIO, stagedPath, base)
	if err != nil {
		return nil, libfs.RemoveResidual(stagedPath, fmt.Errorf("提交入库文件失败: %w", err))
	}
	if err := r.ctx.Err(); err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	item := BuildFileItemForKind(targetPath, ext, kind, title, info.Size(), ticket.Now)
	ticket.applyMountMeta(&item, model.ItemSpaceMount)
	rec := ItemRecordFor(item, "managed", relPath, title, ext, info, absPath, "", body)
	rec.Sha256 = sum
	return &PreparedIngest{Ticket: ticket, Job: job, Storage: "managed", RelativePath: relPath, TargetPath: targetPath, CopyStrategy: strategy, Record: rec, Placed: true}, nil
}

func (r *ingestRunner) prepareImageBytes() (*PreparedIngest, error) {
	job, ticket := r.job, r.job.Ticket
	if len(job.ImageBytes) == 0 {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	ext := strings.TrimSpace(job.ImageExt)
	if ext == "" {
		var ok bool
		if ext, ok = NormalizeImageExt("", job.ImageBytes); !ok {
			return nil, errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
		}
	}
	rawName := strings.TrimSpace(job.ImageFileName)
	if rawName == "" {
		rawName = fmt.Sprintf("剪贴板-%s%s", ticket.Now.Format("20060102-150405.000"), ext)
	}
	name, relPath, targetPath, sum, info, err := stageAndPlaceImageBytes(r.ctx, ticket, "paste", ingestTempSeq.Add(1), job.ImageBytes, rawName)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSuffix(name, filepath.Ext(name))
	item := BuildFileItemForKind(targetPath, ext, model.AssetKindImage, title, info.Size(), ticket.Now)
	ticket.applyMountMeta(&item, model.ItemSpaceMount)
	rec := ItemRecordFor(item, "managed", relPath, title, ext, info, "", "", "")
	rec.Sha256 = sum
	return &PreparedIngest{Ticket: ticket, Job: job, Storage: "managed", RelativePath: relPath, TargetPath: targetPath, Record: rec, Placed: true}, nil
}

func (p *PreparedIngest) discardFiles() error {
	if p == nil {
		return nil
	}
	var errs []error
	if p.Placed && p.TargetPath != "" {
		if err := discardPlacedTarget(p.Ticket, p.TargetPath, p.RelativePath); err != nil {
			errs = append(errs, err)
		}
	}
	if p.StagedPath != "" {
		if err := os.Remove(p.StagedPath); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("%w: 暂存文件 %v（残留文件: %s）", libfs.ErrIngestCleanup, err, p.StagedPath))
		}
	}
	p.Placed, p.TargetPath, p.StagedPath = false, "", ""
	return errors.Join(errs...)
}

func DiscardPreparedIngest(p *PreparedIngest) error {
	if p == nil {
		return nil
	}
	err := p.discardFiles()
	if p.Job != nil {
		p.Job.abandon()
		p.Job.Finish()
	}
	return err
}

func AbandonIngestJob(job *IngestJob) {
	if job != nil {
		job.abandon()
		job.Finish()
	}
}
