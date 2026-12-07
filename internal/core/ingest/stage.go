package ingest

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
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

	ingestTempSeq    atomic.Int64
	commonIngestGate = NewIngestGate(ingestConcurrency, ingestStuckLimit)
)

func CommonIngestGate() *IngestGate { return commonIngestGate }

// IngestRuntime 负责单库代号对应的在途落位表、落位互斥锁与取消计数协调。
type IngestRuntime struct {
	ctx      context.Context
	cancel   context.CancelFunc
	placeMu  sync.Mutex
	mu       sync.Mutex
	inflight map[string]struct{}
	active   atomic.Int32
	cleaning atomic.Int32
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
func (r *IngestRuntime) addActive() {
	if r != nil {
		r.active.Add(1)
	}
}
func (r *IngestRuntime) doneActive() {
	if r != nil && r.active.Add(-1) < 0 {
		r.active.Store(0)
	}
}
func (r *IngestRuntime) decCleaning() {
	if r != nil && r.cleaning.Add(-1) < 0 {
		r.cleaning.Store(0)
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

func (r *IngestRuntime) addInflight(name string) {
	if name != "" {
		r.setInflight(IngestRelPathForName(name), true)
	}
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
	for key := range r.inflight {
		out[key] = struct{}{}
	}
	return out
}

func IngestRelPathForName(name string) string {
	return filepath.ToSlash(filepath.Join(libfs.FilesDirName, name))
}

// IngestGate 控制进程级并发写盘槽位与卡死上限。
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
	if g == nil {
		return
	}
	select {
	case <-g.slots:
	default:
	}
}

func (g *IngestGate) StuckExceeded() bool { return g != nil && g.stuck.Load() > g.limit }
func (g *IngestGate) StuckCount() int32 {
	if g == nil {
		return 0
	}
	return g.stuck.Load()
}
func (g *IngestGate) enterStuck() {
	if g != nil {
		g.stuck.Add(1)
	}
}
func (g *IngestGate) leaveStuck() {
	if g != nil && g.stuck.Add(-1) < 0 {
		g.stuck.Store(0)
	}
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
		timer := time.NewTimer(h.ChunkDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

type ingestIO struct {
	ctx   context.Context
	hooks *IngestIOHooks
}

func (reader ingestIO) context() context.Context {
	if reader.ctx == nil {
		return context.Background()
	}
	return reader.ctx
}

func (reader ingestIO) hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件计算 sha256 失败: %w", err)
	}
	defer f.Close()
	return reader.hashReader(f)
}

func (reader ingestIO) hashReader(r io.Reader) (string, error) {
	h := sha256.New()
	buf := make([]byte, ingestCopyChunkSize)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if err := reader.hooks.beforeChunk(reader.context()); err != nil {
				return "", err
			}
			h.Write(buf[:n])
		}
		if errors.Is(readErr, io.EOF) {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if readErr != nil {
			return "", fmt.Errorf("读取文件计算 sha256 失败: %w", readErr)
		}
	}
}

func (reader ingestIO) writeReaderChunked(dst string, in io.Reader) (string, error) {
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
	h := sha256.New()
	writer := io.MultiWriter(out, h)
	buf := make([]byte, ingestCopyChunkSize)
	for {
		n, readErr := in.Read(buf)
		if n > 0 {
			if err := reader.hooks.beforeChunk(reader.context()); err != nil {
				_ = out.Close()
				return "", libfs.RemoveResidual(dst, err)
			}
			if _, wErr := writer.Write(buf[:n]); wErr != nil {
				_ = out.Close()
				return "", libfs.RemoveResidual(dst, fmt.Errorf("写入临时文件失败: %w", wErr))
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = out.Close()
			return "", libfs.RemoveResidual(dst, fmt.Errorf("读取待复制文件失败: %w", readErr))
		}
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", libfs.RemoveResidual(dst, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return "", libfs.RemoveResidual(dst, fmt.Errorf("关闭临时文件失败: %w", err))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (reader ingestIO) copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("打开待复制文件失败: %w", err)
	}
	defer in.Close()
	return reader.writeReaderChunked(dst, in)
}

func (reader ingestIO) writeBytes(tmpPath string, data []byte) (string, error) {
	return reader.writeReaderChunked(tmpPath, bytes.NewReader(data))
}

func (reader ingestIO) stageManagedFile(src, staged string) (string, string, error) {
	if reader.hooks == nil || !reader.hooks.CloneFails {
		if err := libfs.TryCloneFile(src, staged); err == nil {
			if err := libfs.FsyncFile(staged); err != nil {
				return "", "", libfs.RemoveResidual(staged, err)
			}
			sum, err := reader.hashFile(staged)
			if err != nil {
				return "", "", libfs.RemoveResidual(staged, err)
			}
			return sum, libfs.CopyStrategyClone, nil
		}
	}
	sum, err := reader.copyFile(src, staged)
	if err != nil {
		return "", "", err
	}
	return sum, libfs.CopyStrategyCopy, nil
}

func placeIngestStaged(ticket *IngestTicket, diskIO ingestIO, stagedPath, rawName string) (name, relPath, targetPath string, err error) {
	if ticket == nil {
		return "", "", "", errors.New("收容票据缺失，无法落位")
	}
	isMountTarget := ticket.MountID > 0 && strings.TrimSpace(ticket.MountRoot) != ""
	place := func() (string, string, string, error) {
		if isMountTarget {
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
	name, relPath, targetPath, err = place()
	if err != nil {
		return "", "", "", err
	}
	if isMountTarget {
		rt.RegisterMountInflight(ticket.MountID, relPath)
	} else {
		rt.addInflight(name)
	}
	return name, relPath, targetPath, nil
}

func discardPlacedTarget(ticket *IngestTicket, targetPath, relPath string) error {
	var errs []error
	if targetPath != "" {
		if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("%w: %v（残留文件: %s）", libfs.ErrIngestCleanup, err, targetPath))
		}
	}
	if ticket != nil && ticket.Runtime != nil {
		if ticket.MountID > 0 {
			ticket.Runtime.RemoveMountInflight(ticket.MountID, relPath)
		} else {
			ticket.Runtime.RemoveInflight(relPath)
		}
	}
	return errors.Join(errs...)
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
	job        *IngestJob
	ticket     *IngestTicket
	ctx        context.Context
	gate       *IngestGate
	slot       *ingestSlot
	ch         chan ingestResult
	stuck      atomic.Bool
	workerDone atomic.Bool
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
		j.Ticket.Runtime.doneActive()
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
		ticket.Runtime.addActive()
	}
	return job
}

func NewIngestJob(ticket *IngestTicket, batch *IngestBatch, sourcePath string, data []byte, ext string, isImage bool) *IngestJob {
	var watchCtx context.Context
	if batch != nil {
		watchCtx = batch.Ctx()
	}
	return initIngestJob(&IngestJob{
		Ticket: ticket, Batch: batch, SourcePath: sourcePath,
		ImageBytes: data, ImageExt: ext, IsImage: isImage,
	}, ticket, watchCtx)
}

func NewExternalIngestJob(ctx context.Context, ticket *IngestTicket) *IngestJob {
	return initIngestJob(&IngestJob{Ticket: ticket, IsImage: true}, ticket, ctx)
}

// RunIngestJob 阶段 1：在后台安全执行写盘、哈希、独占落位与正文抽取。
func RunIngestJob(job *IngestJob) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	runner := &ingestRunner{job: job, ticket: job.Ticket, ctx: job.ctx}
	return executeIngestPrepare(job, runner.prepare)
}

func executeIngestPrepare(job *IngestJob, prepareFn func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	abort := func(err error) (*PreparedIngest, error) {
		job.abandon()
		job.Finish()
		return nil, err
	}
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
	runner := &ingestRunner{
		job: job, ticket: ticket, ctx: ctx, gate: ticket.Gate,
		slot: &ingestSlot{gate: ticket.Gate}, ch: make(chan ingestResult, 1),
	}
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
				cancelErr := ctx.Err()
				if cancelErr == nil {
					cancelErr = context.Canceled
				}
				return nil, fmt.Errorf("%w: %v", ErrIngestCanceled, cancelErr)
			}
			return finish(<-runner.ch)
		}
	}

	select {
	case res := <-runner.ch:
		return finish(res)
	case <-ctx.Done():
		return waitCanceled()
	case <-job.batchDone():
		return waitCanceled()
	}
}

func (j *IngestJob) batchDone() <-chan struct{} {
	if j == nil || j.Batch == nil {
		return nil
	}
	return j.Batch.Ctx().Done()
}

func (r *ingestRunner) declareStuck() {
	if !r.stuck.CompareAndSwap(false, true) {
		return
	}
	r.gate.enterStuck()
	if r.ticket != nil && r.ticket.Runtime != nil {
		r.ticket.Runtime.cleaning.Add(1)
	}
	if r.workerDone.Load() && r.stuck.CompareAndSwap(true, false) {
		r.gate.leaveStuck()
		if r.ticket != nil {
			r.ticket.Runtime.decCleaning()
		}
	}
}

func (r *ingestRunner) finishStuck() {
	r.workerDone.Store(true)
	if r.stuck.CompareAndSwap(true, false) {
		r.gate.leaveStuck()
		if r.ticket != nil {
			r.ticket.Runtime.decCleaning()
		}
	}
}

func (r *ingestRunner) workWith(prepareFn func(context.Context) (*PreparedIngest, error)) {
	prepared, err := prepareFn(r.ctx)
	if err != nil {
		if r.ctx != nil && r.ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ErrIngestCanceled, err)
		}
		r.job.abandon()
		r.ch <- ingestResult{err: err}
		r.finishStuck()
		return
	}
	if prepared != nil && prepared.Job == nil {
		prepared.Job = r.job
	}
	if !r.job.Transition(StatePreparing, StateReady) {
		discardErr := prepared.discardFiles()
		r.job.Finish()
		retErr := fmt.Errorf("%w: 准备结果已过期", ErrIngestCanceled)
		if discardErr != nil {
			retErr = fmt.Errorf("%w；%w", retErr, discardErr)
		}
		r.ch <- ingestResult{err: retErr}
		r.finishStuck()
		return
	}
	r.ch <- ingestResult{prepared: prepared}
	r.finishStuck()
}

func (r *ingestRunner) prepare(context.Context) (*PreparedIngest, error) {
	if r.job.IsImage {
		return r.prepareImageBytes()
	}
	return r.prepareFile()
}

func (r *ingestRunner) prepareFile() (*PreparedIngest, error) {
	job, ticket := r.job, r.job.Ticket
	loc := ticket.Loc
	diskIO := ingestIO{ctx: r.ctx, hooks: ticket.Hooks}

	absPath, err := filepath.Abs(job.SourcePath)
	if err != nil {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	base := filepath.Base(absPath)
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}
	kind := model.AssetKindFromFileExt(ext)

	targetLoc := loc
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
		body := ExtractBodyForKind(kind, absPath, info)
		item := BuildFileItemForKind(absPath, ext, kind, title, info.Size(), ticket.Now)
		ticket.applyMountMeta(&item, model.ItemSpaceMount)
		rec := ItemRecordFor(item, "in_place", libfs.RelPathFromRoot(targetLoc, absPath), title, ext, info, absPath, "", body)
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
	return &PreparedIngest{
		Ticket: ticket, Job: job, Storage: "managed", RelativePath: relPath,
		TargetPath: targetPath, CopyStrategy: strategy, Record: rec, Placed: true,
	}, nil
}

func (r *ingestRunner) prepareImageBytes() (*PreparedIngest, error) {
	job, ticket := r.job, r.job.Ticket
	diskIO := ingestIO{ctx: r.ctx, hooks: ticket.Hooks}
	if len(job.ImageBytes) == 0 {
		return &PreparedIngest{Ticket: ticket, Job: job, Skipped: true}, nil
	}
	ext := strings.TrimSpace(job.ImageExt)
	if ext == "" {
		normalized, ok := NormalizeImageExt("", job.ImageBytes)
		if !ok {
			return nil, errors.New("图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据）")
		}
		ext = normalized
	}
	rawName := strings.TrimSpace(job.ImageFileName)
	if rawName == "" {
		rawName = fmt.Sprintf("剪贴板-%s%s", ticket.Now.Format("20060102-150405.000"), ext)
	}
	tmpPath := filepath.Join(ticket.Loc.TmpDirPath(), fmt.Sprintf("paste-%d-%d.tmp", ticket.Now.UnixNano(), ingestTempSeq.Add(1)))
	sum, err := diskIO.writeBytes(tmpPath, job.ImageBytes)
	if err != nil {
		return nil, err
	}
	name, relPath, targetPath, err := placeIngestStaged(ticket, diskIO, tmpPath, rawName)
	if err != nil {
		return nil, libfs.RemoveResidual(tmpPath, err)
	}
	if err := r.ctx.Err(); err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("读取刚写入的图片失败: %w", err), discardPlacedTarget(ticket, targetPath, relPath))
	}
	title := strings.TrimSuffix(name, filepath.Ext(name))
	item := BuildFileItemForKind(targetPath, ext, model.AssetKindImage, title, info.Size(), ticket.Now)
	ticket.applyMountMeta(&item, model.ItemSpaceMount)
	rec := ItemRecordFor(item, "managed", relPath, title, ext, info, "", "", "")
	rec.Sha256 = sum
	return &PreparedIngest{
		Ticket: ticket, Job: job, Storage: "managed", RelativePath: relPath,
		TargetPath: targetPath, Record: rec, Placed: true,
	}, nil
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
