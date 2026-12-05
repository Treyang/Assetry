package ingest

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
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

// 收容写盘阶段的进程级参数：并发上限、卡死上限、分块大小与卡死判定宽限期。
const (
	ingestConcurrency   = 2
	ingestStuckLimit    = 4
	ingestCopyChunkSize = 1 << 20
	// ingestStuckGrace 是取消后等待后台协程自行退出的宽限期：
	// 超过它仍未返回即认定为阻塞在不可中断的系统调用（按卡死处理并立刻归还并发槽位）。
	ingestStuckGrace = 100 * time.Millisecond
)

// ErrIngestStuck 是磁盘彻底卡住时的快速失败错误：此时新收容一律拒绝，避免继续堆积阻塞任务。
var ErrIngestStuck = errors.New("磁盘写入卡住了，请检查外接盘")

// ErrIngestCanceled 表示收容在准备阶段被取消（用户取消、切库、退出或截止时间已到）。
var ErrIngestCanceled = errors.New("收容已取消")

// ErrIngestLibraryUnavailable 表示库尚未就绪（未挂载、离线或只读），阶段 0 直接拒绝取票。
var ErrIngestLibraryUnavailable = errors.New("资产库尚未就绪，无法收容")

// ingestTempSeq 让同一纳秒内的多次暂存写入也不会撞名。
var ingestTempSeq atomic.Int64

// commonIngestGate 是进程级写盘闸门：全局最多 2 个任务同时写盘，卡死计数也由全进程共享。
var commonIngestGate = NewIngestGate(ingestConcurrency, ingestStuckLimit)

// CommonIngestGate 返回进程级共享写盘闸门。
func CommonIngestGate() *IngestGate {
	return commonIngestGate
}

// IngestRuntime 是一个库代号（ingestGen）对应的并发协调器：
// 持有库级取消上下文、落位互斥锁、在途落位表与在途任务计数。
// 阶段 1 只操作本对象，绝不读取或修改 LibraryStore 的其它字段。
type IngestRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc

	// placeMu 串行化同一库内的独占落位（大小写/规范化冲突由文件系统判定）。
	placeMu sync.Mutex

	mu       sync.Mutex
	inflight map[string]struct{}

	// active 是仍在准备或等待提交的任务数；cleaning 是已判定卡死、仍在后台清理的协程数。
	active   atomic.Int32
	cleaning atomic.Int32
}

// NewIngestRuntime 构造一个绑定独立取消上下文的收容协调器。
func NewIngestRuntime() *IngestRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	return &IngestRuntime{
		ctx:      ctx,
		cancel:   cancel,
		inflight: make(map[string]struct{}),
	}
}

// Ctx 返回本库代号协调器的取消上下文。
func (r *IngestRuntime) Ctx() context.Context {
	if r == nil || r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// Cancel 取消当前协调器对应的全部在途收容任务。
func (r *IngestRuntime) Cancel() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}

// ActiveCount 返回正在后台准备或等待提交的任务数。
func (r *IngestRuntime) ActiveCount() int32 {
	if r == nil {
		return 0
	}
	return r.active.Load()
}

// CleaningCount 返回已被判卡死并正在后台收尾的任务数。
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
		// 计数只应回到 0；出现负数说明重复注销，修回 0 避免界面提示卡死
		r.active.Store(0)
	}
}

func (r *IngestRuntime) addInflight(name string) {
	if r == nil || name == "" {
		return
	}
	r.mu.Lock()
	r.inflight[IngestRelPathForName(name)] = struct{}{}
	r.mu.Unlock()
}

// RemoveInflight 从在途落位表移除相对路径。
func (r *IngestRuntime) RemoveInflight(relPath string) {
	if r == nil || relPath == "" {
		return
	}
	r.mu.Lock()
	delete(r.inflight, relPath)
	r.mu.Unlock()
}

// MountInflightKey 返回按挂载 ID 隔离的在途落位键，避免双挂载同名文件互相误判跳过。
func MountInflightKey(mountID int64, relPath string) string {
	return fmt.Sprintf("m:%d:%s", mountID, filepath.ToSlash(strings.TrimSpace(relPath)))
}

// RegisterMountInflight 登记指定挂载下的在途落位相对路径。
func (r *IngestRuntime) RegisterMountInflight(mountID int64, relPath string) {
	if r == nil || mountID <= 0 || strings.TrimSpace(relPath) == "" {
		return
	}
	r.mu.Lock()
	r.inflight[MountInflightKey(mountID, relPath)] = struct{}{}
	r.mu.Unlock()
}

// RemoveMountInflight 注销指定挂载下的在途落位相对路径。
func (r *IngestRuntime) RemoveMountInflight(mountID int64, relPath string) {
	if r == nil || mountID <= 0 || strings.TrimSpace(relPath) == "" {
		return
	}
	r.mu.Lock()
	delete(r.inflight, MountInflightKey(mountID, relPath))
	r.mu.Unlock()
}

// IsMountPathInflight 查询指定挂载下的相对路径是否正处于在途落位中（绝不跨挂载误判）。
func (r *IngestRuntime) IsMountPathInflight(mountID int64, relPath string) bool {
	if r == nil || mountID <= 0 || strings.TrimSpace(relPath) == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.inflight[MountInflightKey(mountID, relPath)]
	return ok
}

// InflightSnapshot 返回当前在途落位相对路径快照（供对账跳过正在入库的文件）。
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

// IngestRelPathForName 把落位文件名折算成对账使用的标准相对路径（files/<名>）。
func IngestRelPathForName(name string) string {
	return filepath.ToSlash(filepath.Join(libfs.FilesDirName, name))
}

// IngestGate 是写盘并发与卡死计数的闸门。
type IngestGate struct {
	slots chan struct{}
	stuck atomic.Int32
	limit int32
}

// NewIngestGate 构造指定并发数与卡死上限的写盘闸门。
func NewIngestGate(concurrency, stuckLimit int) *IngestGate {
	if concurrency < 1 {
		concurrency = 1
	}
	return &IngestGate{slots: make(chan struct{}, concurrency), limit: int32(stuckLimit)}
}

// acquire 在上下文约束下占用一个写盘槽位；排队期间被取消时零磁盘写入直接返回。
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

// StuckExceeded 报告当前卡死任务数是否已超出闸门阈值。
func (g *IngestGate) StuckExceeded() bool {
	return g != nil && g.stuck.Load() > g.limit
}

// StuckCount 返回当前处于卡死挂起状态的写盘任务数。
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
	if g == nil {
		return
	}
	if g.stuck.Add(-1) < 0 {
		g.stuck.Store(0)
	}
}

// IngestIOHooks 是收容写盘的可注入测试钩子（生产恒为 nil）。
// 慢盘用 ChunkDelay 模拟（每块等待且响应 ctx），卡死盘用 Stall 模拟（阻塞到放行且不响应 ctx）。
type IngestIOHooks struct {
	// CloneFails 为 true 时强制走普通分块复制（模拟卷不支持 clonefile）。
	CloneFails bool
	// ChunkDelay 是每处理一个分块后的等待时长（响应当前上下文取消）。
	ChunkDelay time.Duration
	// OnChunk 在每个分块后回调（测试用来确认写盘已经开始）。
	OnChunk func()
	// Stall 非 nil 时模拟不可中断的系统调用：首个分块后阻塞到该通道关闭。
	Stall <-chan struct{}
	// StallMatch 决定本次写盘是否进入 Stall（nil 表示总是进入）。
	StallMatch func() bool
	// StallEntered 在进入 Stall 前收到一次通知（测试用来确认已卡住）。
	StallEntered chan<- struct{}
}

// beforeChunk 在每个 1 MiB 分块处执行延迟与取消检查。
// 返回 nil 表示可以继续；返回 ctx.Err() 表示本次收容应中止。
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
			return ctx.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

// ingestIO 是阶段 1 的纯文件读写器：只持有不可变上下文与测试钩子。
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

// hashFile 分块计算文件 sha256（每块检查取消）。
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
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("读取文件计算 sha256 失败: %w", readErr)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyFile 按 1 MiB 分块把 src 复制到 dst（O_EXCL 创建）并边写边算 sha256。
func (reader ingestIO) copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("打开待复制文件失败: %w", err)
	}
	defer in.Close()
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
			if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
				_ = out.Close()
				return "", libfs.RemoveResidual(dst, fmt.Errorf("写入临时文件失败: %w", writeErr))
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

// writeBytes 按 1 MiB 分块把内存字节写入暂存文件并 fsync（O_EXCL 创建），返回内容 sha256。
func (reader ingestIO) writeBytes(tmpPath string, data []byte) (string, error) {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("暂存文件已存在，已拒绝覆盖: %s", tmpPath)
		}
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	h := sha256.New()
	for start := 0; start < len(data); start += ingestCopyChunkSize {
		end := min(start+ingestCopyChunkSize, len(data))
		if err := reader.hooks.beforeChunk(reader.context()); err != nil {
			_ = out.Close()
			return "", libfs.RemoveResidual(tmpPath, err)
		}
		if _, writeErr := out.Write(data[start:end]); writeErr != nil {
			_ = out.Close()
			return "", libfs.RemoveResidual(tmpPath, fmt.Errorf("写入临时文件失败: %w", writeErr))
		}
		h.Write(data[start:end])
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", libfs.RemoveResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return "", libfs.RemoveResidual(tmpPath, fmt.Errorf("关闭临时文件失败: %w", err))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// stageManagedFile 把库外文件暂存到 .assetry/tmp/：同卷优先 clonefile，失败按 1 MiB 分块复制，
// 两条路径都 fsync 并返回内容 sha256 与实际策略。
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

// placeIngestStaged 持库级 placeMu 独占落位，并在锁内按单库或 (mountID, relPath) 登记在途落位表。
// 返回最终文件名、相对路径与绝对目标路径。
func placeIngestStaged(ticket *IngestTicket, diskIO ingestIO, stagedPath, rawName string) (name string, relPath string, targetPath string, err error) {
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

// discardPlacedTarget 删除本次落位的库内副本并按票据作用域注销在途落位表（绝不触碰 in_place 用户原文件）。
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

// ingestSlot 持有一个写盘槽位的所有权：外层正常返回或判定卡死时归还，且只归还一次。
type ingestSlot struct {
	gate *IngestGate
	held atomic.Bool
}

func (s *ingestSlot) release() {
	if s == nil || s.gate == nil {
		return
	}
	if s.held.CompareAndSwap(true, false) {
		s.gate.release()
	}
}

type ingestResult struct {
	prepared *PreparedIngest
	err      error
}

// ingestRunner 是后台写盘的执行状态：外层负责等待与卡死裁决，内层负责纯磁盘准备。
type ingestRunner struct {
	job    *IngestJob
	ticket *IngestTicket
	ctx    context.Context
	gate   *IngestGate
	slot   *ingestSlot
	ch     chan ingestResult
	stuck  atomic.Bool
	// workerDone 标记工作协程已收尾，用来消解「外层刚判定卡死、工作协程同时退出」的计数竞态。
	workerDone atomic.Bool
}

// Transition 原子推进任务状态机。
func (j *IngestJob) Transition(from, to int32) bool {
	return j != nil && j.state.CompareAndSwap(from, to)
}

// abandon 把尚未进入提交的任务标记为放弃（提交阶段的状态由调用方独立处理）。
func (j *IngestJob) abandon() bool {
	if j == nil {
		return false
	}
	for {
		switch current := j.state.Load(); current {
		case StateAbandoned:
			return false
		case StateCommitting:
			return false
		default:
			if j.state.CompareAndSwap(current, StateAbandoned) {
				return true
			}
		}
	}
}

// RejectCommit 把提交阶段的失败收敛为 abandoned（本次没有写入任何行）。
func (j *IngestJob) RejectCommit() {
	if j == nil {
		return
	}
	if j.state.CompareAndSwap(StateCommitting, StateAbandoned) {
		return
	}
	j.abandon()
}

// Finish 注销在途计数并摘除批次监听（可重复调用）。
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

// NewIngestJob 构造一条收容任务：任务上下文同时受库级上下文与批次取消约束。
func NewIngestJob(ticket *IngestTicket, batch *IngestBatch, sourcePath string, data []byte, ext string, isImage bool) *IngestJob {
	job := &IngestJob{
		Ticket:     ticket,
		Batch:      batch,
		SourcePath: sourcePath,
		ImageBytes: data,
		ImageExt:   ext,
		IsImage:    isImage,
	}
	job.state.Store(StatePreparing)
	base := context.Background()
	if ticket != nil && ticket.Ctx != nil {
		base = ticket.Ctx
	}
	ctx, cancel := context.WithCancel(base)
	job.ctx = ctx
	job.cancel = cancel
	if batch != nil && batch.Ctx() != nil {
		job.stopWatch = context.AfterFunc(batch.Ctx(), cancel)
	}
	if ticket != nil && ticket.Runtime != nil {
		ticket.Runtime.addActive()
	}
	return job
}

// NewExternalIngestJob 为单次外部图片写盘准备创建独立任务句柄：按任务精确加减 runtime.active，
// 同时监听外部请求 ctx 与库级 ticket.Ctx 的取消。
func NewExternalIngestJob(ctx context.Context, ticket *IngestTicket) *IngestJob {
	job := &IngestJob{
		Ticket:  ticket,
		IsImage: true,
	}
	job.state.Store(StatePreparing)
	base := context.Background()
	if ticket != nil && ticket.Ctx != nil {
		base = ticket.Ctx
	}
	jobCtx, cancel := context.WithCancel(base)
	job.ctx = jobCtx
	job.cancel = cancel
	if ctx != nil {
		job.stopWatch = context.AfterFunc(ctx, cancel)
	}
	if ticket != nil && ticket.Runtime != nil {
		ticket.Runtime.addActive()
	}
	return job
}

// RunIngestJob 阶段 1（自由函数，不接触 LibraryStore）：执行后台写盘、校验、哈希、落位与正文抽取。
//
// 取消语义：排队阶段直接返回、零磁盘写入；准备阶段 CAS preparing → abandoned 后尽快返回；
// 若底层阻塞在不可中断的系统调用，外层在宽限期后立即返回取消错误、归还写盘槽位并把卡死计数 +1，
// 真正的工作协程最终返回时自行清理暂存/落位文件、注销在途路径并把卡死计数 -1，永不提交。
func RunIngestJob(job *IngestJob) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	runner := &ingestRunner{
		job:    job,
		ticket: job.Ticket,
		ctx:    job.ctx,
		gate:   job.Ticket.Gate,
		slot:   &ingestSlot{gate: job.Ticket.Gate},
		ch:     make(chan ingestResult, 1),
	}
	return executeIngestPrepare(job, runner.prepare)
}

// executeIngestPrepare 统一执行本地与外部收容的阶段 1 写盘、取消、宽限期卡死裁决与计数收敛。
func executeIngestPrepare(job *IngestJob, prepareFn func(context.Context) (*PreparedIngest, error)) (*PreparedIngest, error) {
	if job == nil || job.Ticket == nil {
		return nil, errors.New("收容任务缺少票据")
	}
	ticket := job.Ticket
	if ticket.Runtime == nil || ticket.Gate == nil {
		job.abandon()
		job.Finish()
		return nil, errors.New("收容任务缺少调度句柄")
	}
	ctx := job.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	// 排队阶段就被取消（批次取消/切库/截止时间到）：不发任何磁盘写入
	if err := ctx.Err(); err != nil {
		job.abandon()
		job.Finish()
		return nil, fmt.Errorf("%w: %v", ErrIngestCanceled, err)
	}
	if ticket.Gate.StuckExceeded() {
		job.abandon()
		job.Finish()
		return nil, ErrIngestStuck
	}
	if err := ticket.Gate.acquire(ctx); err != nil {
		job.abandon()
		job.Finish()
		return nil, fmt.Errorf("%w: %v", ErrIngestCanceled, err)
	}
	runner := &ingestRunner{
		job:    job,
		ticket: ticket,
		ctx:    ctx,
		gate:   ticket.Gate,
		slot:   &ingestSlot{gate: ticket.Gate},
		ch:     make(chan ingestResult, 1),
	}
	runner.slot.held.Store(true)

	go runner.workWith(prepareFn)

	// waitCanceled 处理「库级上下文或批次已取消」：先给后台协程一个宽限期，超过即按卡死裁决。
	waitCanceled := func() (*PreparedIngest, error) {
		select {
		case result := <-runner.ch:
			runner.slot.release()
			if result.err != nil {
				job.Finish()
			}
			return result.prepared, result.err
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
			// 后台刚好完成并进入 ready：按正常结果返回，由提交阶段复验取消状态
			result := <-runner.ch
			runner.slot.release()
			if result.err != nil {
				job.Finish()
			}
			return result.prepared, result.err
		}
	}

	select {
	case result := <-runner.ch:
		runner.slot.release()
		if result.err != nil {
			job.Finish()
		}
		return result.prepared, result.err
	case <-ctx.Done():
		return waitCanceled()
	case <-job.batchDone():
		return waitCanceled()
	}
}

// batchDone 返回批次取消信号（无批次时返回 nil 通道，select 会一直忽略）。
func (j *IngestJob) batchDone() <-chan struct{} {
	if j == nil || j.Batch == nil {
		return nil
	}
	return j.Batch.Ctx().Done()
}

// declareStuck 记录卡死：卡死计数与后台清理计数各 +1，由工作协程最终返回时抵消。
// 若工作协程恰好已经收尾（workerDone），这里立即把刚加上去的计数撤回，避免永久泄漏。
func (r *ingestRunner) declareStuck() {
	if r.stuck.CompareAndSwap(false, true) {
		r.gate.enterStuck()
		if r.ticket != nil && r.ticket.Runtime != nil {
			r.ticket.Runtime.cleaning.Add(1)
		}
		if r.workerDone.Load() && r.stuck.CompareAndSwap(true, false) {
			r.gate.leaveStuck()
			if r.ticket != nil && r.ticket.Runtime != nil {
				if r.ticket.Runtime.cleaning.Add(-1) < 0 {
					r.ticket.Runtime.cleaning.Store(0)
				}
			}
		}
	}
}

func (r *ingestRunner) finishStuck() {
	r.workerDone.Store(true)
	if r.stuck.CompareAndSwap(true, false) {
		r.gate.leaveStuck()
		if r.ticket != nil && r.ticket.Runtime != nil {
			if r.ticket.Runtime.cleaning.Add(-1) < 0 {
				r.ticket.Runtime.cleaning.Store(0)
			}
		}
	}
}

// workWith 在后台协程执行写盘并交付结果；被外层判定卡死时负责兜底清理，绝不提交。
func (r *ingestRunner) workWith(prepareFn func(context.Context) (*PreparedIngest, error)) {
	prepared, err := prepareFn(r.ctx)
	if err != nil {
		if r.ctx != nil && r.ctx.Err() != nil {
			// 底层分块/落位感知到取消：统一包成可识别的「收容已取消」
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
		// 外层已放弃（或状态异常）：清掉本次落位/暂存文件，绝不提交；若清理本身失败则如实并入错误。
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

// prepareFile 准备一条本地文件收容：库外文件托管复制 + 落位，库内文件原地索引。
func (r *ingestRunner) prepareFile() (*PreparedIngest, error) {
	job := r.job
	ticket := job.Ticket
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

	applyTicketMountMeta := func(item *model.AssetItem) {
		if ticket.MountID > 0 {
			item.MountID = ticket.MountID
			item.MountUID = ticket.MountUID
			if ticket.Space != "" {
				item.Space = ticket.Space
			} else {
				item.Space = model.ItemSpaceMount
			}
			item.AssetTier = ticket.DefaultTier
		}
	}

	targetLoc := loc
	if ticket.MountID > 0 && strings.TrimSpace(ticket.MountRoot) != "" {
		targetLoc = libfs.NewLibraryLocation(ticket.MountRoot)
	}
	within, withinErr := libfs.RealPathWithin(targetLoc.RootPath, absPath)
	if withinErr != nil {
		return nil, fmt.Errorf("校验文件真实位置失败: %w", withinErr)
	}
	if within {
		// 目标目录内文件：原地索引，不复制、不改动用户原文件，也不登记在途落位。
		sum, err := diskIO.hashFile(absPath)
		if err != nil {
			return nil, fmt.Errorf("计算原地索引文件 sha256 失败: %w", err)
		}
		body := ExtractBodyForKind(kind, absPath, info)
		item := BuildFileItemForKind(absPath, ext, kind, title, info.Size(), ticket.Now)
		applyTicketMountMeta(&item)
		rec := ItemRecordFor(item, "in_place", libfs.RelPathFromRoot(targetLoc, absPath), title, ext, info, absPath, "", body)
		rec.Sha256 = sum
		return &PreparedIngest{Ticket: ticket, Job: job, Record: rec}, nil
	}

	// 目录外文件：先写 .assetry/tmp/（O_EXCL），再独占落位到目标目录（单库 files/ 或挂载根）。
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
	// 落位完成后才收到取消：立刻回收本次副本，绝不留下无主文件
	if err := r.ctx.Err(); err != nil {
		return nil, errors.Join(err, discardPlacedTarget(ticket, targetPath, relPath))
	}
	item := BuildFileItemForKind(targetPath, ext, kind, title, info.Size(), ticket.Now)
	applyTicketMountMeta(&item)
	rec := ItemRecordFor(item, "managed", relPath, title, ext, info, absPath, "", body)
	rec.Sha256 = sum
	return &PreparedIngest{
		Ticket:       ticket,
		Job:          job,
		Storage:      "managed",
		RelativePath: relPath,
		TargetPath:   targetPath,
		CopyStrategy: strategy,
		Record:       rec,
		Placed:       true,
	}, nil
}

// prepareImageBytes 准备一条图片字节收容：分块写暂存、内存算 sha256、独占落位到目标目录。
func (r *ingestRunner) prepareImageBytes() (*PreparedIngest, error) {
	job := r.job
	ticket := job.Ticket
	loc := ticket.Loc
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
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("paste-%d-%d.tmp", ticket.Now.UnixNano(), ingestTempSeq.Add(1)))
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
		cause := fmt.Errorf("读取刚写入的图片失败: %w", err)
		return nil, errors.Join(cause, discardPlacedTarget(ticket, targetPath, relPath))
	}
	title := strings.TrimSuffix(name, filepath.Ext(name))
	item := BuildFileItemForKind(targetPath, ext, model.AssetKindImage, title, info.Size(), ticket.Now)
	if ticket.MountID > 0 {
		item.MountID = ticket.MountID
		item.MountUID = ticket.MountUID
		if ticket.Space != "" {
			item.Space = ticket.Space
		} else {
			item.Space = model.ItemSpaceMount
		}
		item.AssetTier = ticket.DefaultTier
	}
	rec := ItemRecordFor(item, "managed", relPath, title, ext, info, "", "", "")
	rec.Sha256 = sum
	return &PreparedIngest{
		Ticket:       ticket,
		Job:          job,
		Storage:      "managed",
		RelativePath: relPath,
		TargetPath:   targetPath,
		Record:       rec,
		Placed:       true,
	}, nil
}

// discardFiles 删除本次落位的库内副本与暂存文件，并注销在途落位表；绝不触碰 in_place 原文件。
// 清理后把落位字段清空：同一份准备结果被重复丢弃时不会误删已提交的正式文件。
func (p *PreparedIngest) discardFiles() error {
	if p == nil {
		return nil
	}
	var errs []error
	targetPath, relPath, stagedPath := p.TargetPath, p.RelativePath, p.StagedPath
	if p.Placed && targetPath != "" {
		if err := discardPlacedTarget(p.Ticket, targetPath, relPath); err != nil {
			errs = append(errs, err)
		}
	}
	if stagedPath != "" {
		if err := os.Remove(stagedPath); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("%w: 暂存文件 %v（残留文件: %s）", libfs.ErrIngestCleanup, err, stagedPath))
		}
	}
	p.Placed = false
	p.TargetPath = ""
	p.StagedPath = ""
	return errors.Join(errs...)
}

// DiscardPreparedIngest 清理未提交或被拒的临时文件与本次落位文件，并注销在途落位表；绝不触碰 in_place 原文件。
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

// AbandonIngestJob 放弃尚未进入阶段 1 的任务并注销其在途计数（已启动或已结束时幂等安全）。
func AbandonIngestJob(job *IngestJob) {
	if job == nil {
		return
	}
	job.abandon()
	job.Finish()
}
