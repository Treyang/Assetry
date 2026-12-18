package ocrhelper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 常驻进程池默认值（017 M1-A1）：2 槽、空闲 60s 退出、单进程 500 次轮换、单次 30s、单行 4 MiB。
const (
	defaultPoolSize         = 2
	maxPoolSize             = 4
	defaultPoolIdleExit     = 60 * time.Second
	defaultPoolMaxRequests  = 500
	defaultPoolTimeout      = 30 * time.Second
	defaultPoolMaxLineBytes = 4 * 1024 * 1024
	poolStderrTailBytes     = 4 * 1024
	poolHandshakeTimeout    = 5 * time.Second
	poolCloseGrace          = 2 * time.Second
	poolRetireGrace         = 500 * time.Millisecond
	poolProtoVersion        = 2
)

// PoolOptions 配置常驻 Helper 进程池；零值字段取上述默认值。
type PoolOptions struct {
	BinaryPath     string        // 为空时按 ResolveOCRHelperPath() 解析
	Size           int           // 并发槽位，默认 2，上限 4
	IdleExit       time.Duration // worker 空闲超期自动退出；负数表示禁用空闲回收
	MaxRequests    int           // 单 worker 累计处理达上限后回收重建
	RequestTimeout time.Duration // 单次请求超时（与调用 ctx 取较早者）
	MaxLineBytes   int           // 单行 NDJSON 上限

	// OnFallback 在握手失败永久降级到单次 exec 模式时回调一次（携带原因），不为空则必被通知，不静默吞错。
	OnFallback func(reason string)

	// 以下为同包替身子进程测试钩子，生产恒为 nil：serveArgs 非 nil 时替代默认 ["--serve"]，
	// extraEnv 追加到子进程环境（GO_WANT_HELPER_PROCESS 替身模式）。
	serveArgs []string
	extraEnv  []string
}

// Pool 是满足 OCRClient 接口的 Swift Helper 常驻长连接池（NDJSON Worker Pool）。
// 握手失败或旧二进制不认 --serve 时永久降级到 SwiftOCRHelperClient 单次 exec，调用点无感。
type Pool struct {
	opts PoolOptions

	mu               sync.Mutex
	workers          []*poolWorker
	closed           bool
	binaryPath       string
	binaryErr        error
	binaryResolved   bool
	fallbackNotified bool

	fallback      atomic.Bool
	nextID        atomic.Uint64
	highWaiters   []chan struct{}
	normalWaiters []chan struct{}
	done          chan struct{}
	closeOnce     sync.Once
}

var _ OCRClient = (*Pool)(nil)

// NewPool 按选项构造进程池并启动空闲回收 goroutine；子进程懒启动（首次请求时拉起并握手）。
func NewPool(opts PoolOptions) *Pool {
	if opts.Size <= 0 {
		opts.Size = defaultPoolSize
	}
	if opts.Size > maxPoolSize {
		opts.Size = maxPoolSize
	}
	if opts.IdleExit == 0 {
		opts.IdleExit = defaultPoolIdleExit
	}
	if opts.MaxRequests <= 0 {
		opts.MaxRequests = defaultPoolMaxRequests
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = defaultPoolTimeout
	}
	if opts.MaxLineBytes <= 0 {
		opts.MaxLineBytes = defaultPoolMaxLineBytes
	}
	p := &Pool{
		opts: opts,
		done: make(chan struct{}),
	}
	if opts.IdleExit > 0 {
		go p.reapIdleLoop()
	}
	return p
}

func (p *Pool) resolveBinary() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.binaryResolved {
		return p.binaryPath, p.binaryErr
	}
	p.binaryResolved = true
	if bp := strings.TrimSpace(p.opts.BinaryPath); bp != "" {
		p.binaryPath = bp
		return bp, nil
	}
	p.binaryPath, p.binaryErr = ResolveOCRHelperPath()
	return p.binaryPath, p.binaryErr
}

func (p *Pool) signalAvail() {
	p.mu.Lock()
	if !p.closed {
		p.wakeNextLocked()
	}
	p.mu.Unlock()
}

// wakeNextLocked 在持锁状态下按「高优优先、同级 FIFO」唤醒一个等待槽位的调用方。
func (p *Pool) wakeNextLocked() {
	for len(p.highWaiters) > 0 {
		ch := p.highWaiters[0]
		p.highWaiters[0] = nil
		p.highWaiters = p.highWaiters[1:]
		select {
		case ch <- struct{}{}:
			return
		default:
		}
	}
	for len(p.normalWaiters) > 0 {
		ch := p.normalWaiters[0]
		p.normalWaiters[0] = nil
		p.normalWaiters = p.normalWaiters[1:]
		select {
		case ch <- struct{}{}:
			return
		default:
		}
	}
}

func removeWaiterChan(queue []chan struct{}, target chan struct{}) ([]chan struct{}, bool) {
	for i, ch := range queue {
		if ch == target {
			copy(queue[i:], queue[i+1:])
			queue[len(queue)-1] = nil
			return queue[:len(queue)-1], true
		}
	}
	return queue, false
}

func (p *Pool) cancelWaiter(waitCh chan struct{}, high bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var removed bool
	if high {
		p.highWaiters, removed = removeWaiterChan(p.highWaiters, waitCh)
	} else {
		p.normalWaiters, removed = removeWaiterChan(p.normalWaiters, waitCh)
	}
	// 若已不在队列中，说明刚被 wakeNextLocked 唤醒却命中 ctx.Done；把唤醒接力给下一个等待者防丢令牌。
	if !removed && !p.closed {
		p.wakeNextLocked()
	}
}

// Run 执行一次 OCR/缩略图请求：优先走常驻槽位，握手降级后走单次 exec。
// 业务级错误响应（status=error）原样透传；超时返回 OCRCodeTimeout 结果且强杀该槽位进程。
func (p *Pool) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Op == "" {
		req.Op = OCROpOCR
	}
	if p.fallback.Load() {
		return p.fallbackRun(ctx, req)
	}
	res, cls := p.attempt(ctx, req, false)
	switch cls {
	case attemptFallback:
		return p.fallbackRun(ctx, req)
	case attemptTimeout:
		return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), nil
	case attemptIO:
		// 子进程崩溃等 IO 失败：换新进程重试一次，仍失败才如实返回 IO 结果（不吞错）。
		if ctx.Err() == nil && !p.isClosed() && !p.fallback.Load() {
			res2, cls2 := p.attempt(ctx, req, true)
			switch cls2 {
			case attemptFallback:
				return p.fallbackRun(ctx, req)
			case attemptTimeout:
				return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), nil
			case attemptOK:
				return res2, nil
			default:
				return res2, nil
			}
		}
		return res, nil
	default:
		return res, nil
	}
}

func (p *Pool) timeoutMessage(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.Canceled) {
		return "OCR Helper 调用已被取消，子进程已终止"
	}
	return "OCR Helper 调用超时，子进程已终止"
}

func (p *Pool) fallbackRun(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	req.ID = 0 // 单次模式不带关联 ID，保持旧 JSON 契约。
	binaryPath, err := p.resolveBinary()
	if err != nil {
		return errResult(OCRCodeIO, fmt.Sprintf("未找到 OCR Helper，无法识别：%v", err)), nil
	}
	return SwiftOCRHelperClient{BinaryPath: binaryPath}.Run(ctx, req)
}

func (p *Pool) activateFallback(reason string) {
	p.fallback.Store(true)
	p.mu.Lock()
	already := p.fallbackNotified
	p.fallbackNotified = true
	p.mu.Unlock()
	if already {
		return
	}
	log.Printf("assetry/ocrhelper: 常驻 Helper 不可用，已降级为单次调用模式：%s", reason)
	if p.opts.OnFallback != nil {
		p.opts.OnFallback(reason)
	}
}

func (p *Pool) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

type attemptOutcome int

const (
	attemptOK attemptOutcome = iota
	attemptTimeout
	attemptIO
	attemptFallback
)

// attempt 占用一个槽位执行一次请求（retried 标记第二次尝试不再触发外层重试）。
func (p *Pool) attempt(ctx context.Context, req OCRRequest, retried bool) (OCRHelperResult, attemptOutcome) {
	w, err := p.acquire(ctx)
	if err != nil {
		if p.isClosed() {
			return errResult(OCRCodeIO, "OCR Helper 进程池已关闭，请求未执行"), attemptIO
		}
		if ctx.Err() != nil {
			return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), attemptTimeout
		}
		return errResult(OCRCodeIO, fmt.Sprintf("等待 OCR Helper 槽位失败：%v", err)), attemptIO
	}

	req.ID = p.nextID.Add(1)
	res, outcome := p.doRequest(ctx, w, req)
	healthy := outcome == attemptOK
	if outcome == attemptFallback {
		p.release(w, false)
		return res, outcome
	}
	if healthy {
		w.mu.Lock()
		w.reqCount++
		w.mu.Unlock()
	}
	p.release(w, healthy)
	return res, outcome
}

func (p *Pool) acquire(ctx context.Context) (*poolWorker, error) {
	high := IsHighPriority(ctx)
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, errors.New("进程池已关闭")
		}
		if high || len(p.highWaiters) == 0 {
			for _, w := range p.workers {
				if !w.inUse && !w.retiredFlag.Load() {
					w.inUse = true
					p.mu.Unlock()
					return w, nil
				}
			}
			if len(p.workers) < p.opts.Size {
				w := &poolWorker{}
				w.inUse = true
				p.workers = append(p.workers, w)
				p.mu.Unlock()
				return w, nil
			}
		} else {
			// 普通请求礼让高优等待者：若此刻已有空槽，立刻唤醒高优队首防空转。
			p.wakeNextLocked()
		}
		waitCh := make(chan struct{}, 1)
		if high {
			p.highWaiters = append(p.highWaiters, waitCh)
		} else {
			p.normalWaiters = append(p.normalWaiters, waitCh)
		}
		p.mu.Unlock()
		select {
		case <-waitCh:
		case <-ctx.Done():
			p.cancelWaiter(waitCh, high)
			return nil, ctx.Err()
		case <-p.done:
			p.cancelWaiter(waitCh, high)
			return nil, errors.New("进程池已关闭")
		}
	}
}

// release 归还槽位；不健康、达轮换上限、池已关闭或进程已死时退休该 worker。
func (p *Pool) release(w *poolWorker, healthy bool) {
	now := time.Now()
	w.mu.Lock()
	w.lastUsed = now
	count := w.reqCount
	w.mu.Unlock()

	retire := !healthy || p.isClosed()
	if p.opts.MaxRequests > 0 && count >= p.opts.MaxRequests {
		retire = true
	}
	if w.processExited() {
		retire = true
	}

	p.mu.Lock()
	w.inUse = false
	if retire {
		w.retiredFlag.Store(true)
		for i, other := range p.workers {
			if other == w {
				p.workers = append(p.workers[:i], p.workers[i+1:]...)
				break
			}
		}
	}
	if !retire && !p.closed {
		p.wakeNextLocked()
	}
	p.mu.Unlock()

	if retire {
		// 已死进程无需等优雅退出；存活进程关 stdin 等短宽限后强杀，避免轮换路径卡住调用方。
		if !w.processExited() {
			w.stop(poolRetireGrace)
		} else {
			w.stop(0)
		}
		p.signalAvail()
	}
}

func (p *Pool) reapIdleLoop() {
	interval := p.opts.IdleExit / 3
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	if interval > 2*time.Second {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case now := <-ticker.C:
			p.reapIdle(now)
		}
	}
}

func (p *Pool) reapIdle(now time.Time) {
	var stale []*poolWorker
	p.mu.Lock()
	kept := p.workers[:0]
	for _, w := range p.workers {
		w.mu.Lock()
		idle := !w.inUse && !w.lastUsed.IsZero() && now.Sub(w.lastUsed) >= p.opts.IdleExit
		w.mu.Unlock()
		if idle {
			w.retiredFlag.Store(true)
			stale = append(stale, w)
		} else {
			kept = append(kept, w)
		}
	}
	// 清尾：kept 复用底层数组时残留引用置 nil，避免退休 worker 被误留。
	for i := len(kept); i < len(p.workers); i++ {
		p.workers[i] = nil
	}
	p.workers = kept
	p.mu.Unlock()
	for _, w := range stale {
		if !w.processExited() {
			w.stop(poolRetireGrace)
		} else {
			w.stop(0)
		}
	}
	if len(stale) > 0 {
		p.signalAvail()
	}
}

type poolWorker struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       *os.File
	stdout      *os.File
	stderrR     *os.File
	reader      *bufio.Reader
	pid         int
	done        chan struct{}
	exited      atomic.Bool
	exitCod     atomic.Int32
	retiredFlag atomic.Bool
	inUse       bool
	reqCount    int
	lastUsed    time.Time

	stderrMu   sync.Mutex
	stderrTail []byte
}

func (w *poolWorker) processExited() bool { return w.exited.Load() }

func (w *poolWorker) stderrTailString() string {
	w.stderrMu.Lock()
	defer w.stderrMu.Unlock()
	return strings.TrimSpace(string(w.stderrTail))
}

func (w *poolWorker) drainStderr(r *os.File) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			w.stderrMu.Lock()
			w.stderrTail = append(w.stderrTail, buf[:n]...)
			if len(w.stderrTail) > poolStderrTailBytes {
				w.stderrTail = append([]byte(nil), w.stderrTail[len(w.stderrTail)-poolStderrTailBytes:]...)
			}
			w.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// doRequest 在已占用槽位上完成握手（如需）与一次请求，返回结果与处置类别。
func (p *Pool) doRequest(ctx context.Context, w *poolWorker, req OCRRequest) (OCRHelperResult, attemptOutcome) {
	if outcome := p.ensureStarted(ctx, w); outcome == attemptFallback {
		return OCRHelperResult{}, attemptFallback
	} else if outcome != attemptOK {
		return errResult(OCRCodeIO, p.workerFailureDetail(w, "OCR Helper 常驻进程启动失败")), attemptIO
	}

	deadline := p.requestDeadline(ctx)
	// ctx 取消（含无 deadline 的 cancel）时强杀进程，让阻塞读立即以 EOF 返回。
	stopWatch := context.AfterFunc(ctx, func() { w.killProcess() })
	defer stopWatch()

	if err := w.writeLine(deadline, req); err != nil {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), attemptTimeout
		}
		return errResult(OCRCodeIO, p.workerFailureDetail(w, fmt.Sprintf("写入 OCR Helper 请求失败：%v", err))), attemptIO
	}

	for {
		line, err := w.readLine(deadline, p.opts.MaxLineBytes)
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				return errResult(OCRCodeIO, p.workerFailureDetail(w, "OCR Helper 输出单行超过上限，连接已丢弃")), attemptIO
			}
			if ctx.Err() != nil || isTimeoutErr(err) || time.Now().After(deadline) {
				return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), attemptTimeout
			}
			return errResult(OCRCodeIO, p.workerFailureDetail(w, fmt.Sprintf("读取 OCR Helper 响应失败：%v", err))), attemptIO
		}
		var res OCRHelperResult
		if jsonErr := json.Unmarshal(line, &res); jsonErr != nil {
			continue // 残留非 JSON 行直接丢弃，继续等本请求响应至超时。
		}
		if res.ID != req.ID {
			continue // id 不匹配的迟到行/残留行直接丢弃。
		}
		if strings.TrimSpace(res.Status) == "" {
			return errResult(OCRCodeIO, p.workerFailureDetail(w, "OCR Helper 响应缺少 status 字段，连接已丢弃")), attemptIO
		}
		// 剥离协议字段（id/proto/pid），向上透传结果契约与 embed 向量三字段。
		return OCRHelperResult{Status: res.Status, Text: res.Text, Error: res.Error, Code: res.Code, Vector: res.Vector, Dim: res.Dim, ModelKey: res.ModelKey}, attemptOK
	}
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (p *Pool) requestDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(p.opts.RequestTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return deadline
}

// ensureStarted 拉起进程并验证握手；进程已存活时直接复用。
func (p *Pool) ensureStarted(ctx context.Context, w *poolWorker) attemptOutcome {
	w.mu.Lock()
	alive := w.cmd != nil && w.cmd.Process != nil && !w.exited.Load()
	w.mu.Unlock()
	if alive {
		return attemptOK
	}
	// 清理可能残留的已死进程状态后全新拉起。
	w.stop(0)

	binaryPath, err := p.resolveBinary()
	if err != nil {
		return attemptIO
	}
	args := p.opts.serveArgs
	if args == nil {
		args = []string{"--serve"}
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return attemptIO
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return attemptIO
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return attemptIO
	}
	cmd := exec.Command(binaryPath, args...)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if len(p.opts.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), p.opts.extraEnv...)
	}
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		log.Printf("assetry/ocrhelper: 启动常驻 OCR Helper 失败（%s）：%v", binaryPath, err)
		return attemptIO
	}
	// 父进程关闭子端，让管道 EOF 语义随子进程存活/退出正确传递。
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	done := make(chan struct{})
	w.mu.Lock()
	w.cmd = cmd
	w.stdin = stdinW
	w.stdout = stdoutR
	w.stderrR = stderrR
	w.reader = bufio.NewReaderSize(stdoutR, 64*1024)
	w.pid = cmd.Process.Pid
	w.done = done
	w.reqCount = 0
	w.mu.Unlock()
	w.exited.Store(false)
	w.exitCod.Store(0)
	go w.drainStderr(stderrR)
	go func() {
		_ = cmd.Wait()
		code := int32(-1)
		if cmd.ProcessState != nil {
			code = int32(cmd.ProcessState.ExitCode())
		}
		w.exitCod.Store(code)
		w.exited.Store(true)
		close(done)
	}()

	// 握手：首行必须是 proto=2、status=ready。
	handshakeTimeout := poolHandshakeTimeout
	if rt := p.opts.RequestTimeout; rt > handshakeTimeout {
		handshakeTimeout = rt
	}
	// 握手期限下限 2s，避免极小 RequestTimeout 在正常启动下误杀。
	if handshakeTimeout < 2*time.Second {
		handshakeTimeout = 2 * time.Second
	}
	line, readErr := w.readLine(time.Now().Add(handshakeTimeout), p.opts.MaxLineBytes)
	if readErr != nil {
		code := w.waitExitCode(300 * time.Millisecond)
		if code == 2 {
			p.activateFallback(fmt.Sprintf("OCR Helper 不认 --serve（退出码 2，stderr 尾：%s）", w.stderrTailString()))
			w.stop(0)
			return attemptFallback
		}
		return attemptIO
	}
	var hello OCRHelperResult
	if jsonErr := json.Unmarshal(line, &hello); jsonErr != nil || hello.Proto != poolProtoVersion || hello.Status != "ready" {
		code := w.waitExitCode(300 * time.Millisecond)
		reason := fmt.Sprintf("OCR Helper 握手非法（首行=%s，退出码=%d）", truncateRunes(strings.TrimSpace(string(line)), 200), code)
		p.activateFallback(reason)
		w.stop(0)
		return attemptFallback
	}
	if hello.PID > 0 {
		w.mu.Lock()
		w.pid = hello.PID
		w.mu.Unlock()
	}
	return attemptOK
}

func (w *poolWorker) waitExitCode(timeout time.Duration) int32 {
	if w.exited.Load() {
		return w.exitCod.Load()
	}
	w.mu.Lock()
	done := w.done
	w.mu.Unlock()
	if done == nil {
		return -1
	}
	select {
	case <-done:
		return w.exitCod.Load()
	case <-time.After(timeout):
		return -1
	}
}

// killProcess 只杀当前子进程（不关管道、不清状态），供取消看门狗与超时收尾调用。
func (w *poolWorker) killProcess() {
	w.mu.Lock()
	proc := (*os.Process)(nil)
	if w.cmd != nil {
		proc = w.cmd.Process
	}
	w.mu.Unlock()
	if proc != nil {
		_ = proc.Kill()
	}
}

// stop 优雅关 stdin 等待 grace 后强杀并回收全部管道与进程状态；可重复调用。
func (w *poolWorker) stop(grace time.Duration) {
	w.mu.Lock()
	cmd, stdin, stdout, stderrR, done := w.cmd, w.stdin, w.stdout, w.stderrR, w.done
	w.stdin = nil
	if stdin != nil {
		_ = stdin.Close()
	}
	w.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		w.mu.Lock()
		w.cmd, w.stdout, w.stderrR, w.reader, w.done = nil, nil, nil, nil, nil
		w.mu.Unlock()
		if stdout != nil {
			_ = stdout.Close()
		}
		if stderrR != nil {
			_ = stderrR.Close()
		}
		return
	}
	exited := false
	if done != nil {
		select {
		case <-done:
			exited = true
		case <-time.After(grace):
		}
	}
	if !exited {
		_ = cmd.Process.Kill()
		if done != nil {
			select {
			case <-done:
			case <-time.After(poolCloseGrace):
			}
		}
	}
	if stdout != nil {
		_ = stdout.Close()
	}
	if stderrR != nil {
		_ = stderrR.Close()
	}
	w.mu.Lock()
	// 仅当仍是同一进程时清状态，避免与新拉起的进程代次冲突。
	if w.cmd == cmd {
		w.cmd, w.stdout, w.stderrR, w.reader, w.done = nil, nil, nil, nil, nil
		w.pid = 0
	}
	w.mu.Unlock()
}

var errLineTooLong = errors.New("单行超过上限")

func (w *poolWorker) readLine(deadline time.Time, maxBytes int) ([]byte, error) {
	w.mu.Lock()
	stdout, reader := w.stdout, w.reader
	w.mu.Unlock()
	if stdout == nil || reader == nil {
		return nil, io.EOF
	}
	_ = stdout.SetReadDeadline(deadline)
	var out []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > 0 {
			out = append(out, frag...)
			if len(out) > maxBytes {
				return nil, errLineTooLong
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// 去行尾 \n 与可能的 \r。
		line := out
		for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
			line = line[:len(line)-1]
		}
		return line, nil
	}
}

func (w *poolWorker) writeLine(deadline time.Time, req OCRRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	w.mu.Lock()
	stdin := w.stdin
	w.mu.Unlock()
	if stdin == nil {
		return io.ErrClosedPipe
	}
	_ = stdin.SetWriteDeadline(deadline)
	for len(payload) > 0 {
		n, wErr := stdin.Write(payload)
		if n > 0 {
			payload = payload[n:]
		}
		if wErr != nil {
			return wErr
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	_ = stdin.SetWriteDeadline(time.Time{})
	return nil
}

func (p *Pool) workerFailureDetail(w *poolWorker, prefix string) string {
	code := int32(-1)
	if w.exited.Load() {
		code = w.exitCod.Load()
	}
	detail := prefix
	if code >= 0 && w.exited.Load() {
		detail = fmt.Sprintf("%s（退出码 %d）", prefix, code)
	}
	if tail := w.stderrTailString(); tail != "" {
		detail += "：" + truncateRunes(tail, 200)
	}
	return detail
}

// Close 关闭池内全部活跃子进程：先关 stdin 等 2s，超时强杀；幂等，绝不留孤儿进程。
func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		workers := append([]*poolWorker(nil), p.workers...)
		p.workers = nil
		p.mu.Unlock()
		close(p.done)
		p.signalAvail()

		// 先并行关 stdin 让各 worker 自行优雅退出，再统一等满宽限后逐个强杀收尾。
		for _, w := range workers {
			w.mu.Lock()
			if w.stdin != nil {
				_ = w.stdin.Close()
				w.stdin = nil
			}
			w.mu.Unlock()
		}
		deadline := time.Now().Add(poolCloseGrace)
		for _, w := range workers {
			w.mu.Lock()
			hasCmd := w.cmd != nil
			w.mu.Unlock()
			if w.processExited() || !hasCmd {
				continue
			}
			w.mu.Lock()
			done := w.done
			w.mu.Unlock()
			if done == nil {
				continue
			}
			remaining := time.Until(deadline)
			if remaining < 0 {
				remaining = 0
			}
			select {
			case <-done:
			case <-time.After(remaining):
			}
		}
		for _, w := range workers {
			w.retiredFlag.Store(true)
			// 全局 2s 宽限已在上一步等满，这里直接强杀收尾，不再逐个等宽限。
			w.stop(0)
		}
	})
	return nil
}
