package ocrhelper

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultPoolSize, maxPoolSize, defaultPoolMaxRequests, defaultPoolMaxLineBytes, poolStderrTailBytes, poolProtoVersion = 2, 4, 500, 4 << 20, 4096, 2
	defaultPoolIdleExit, defaultPoolTimeout, poolHandshakeTimeout, poolCloseGrace, poolRetireGrace                       = 60 * time.Second, 30 * time.Second, 5 * time.Second, 2 * time.Second, 500 * time.Millisecond
)

type PoolOptions struct {
	BinaryPath               string
	Size, MaxRequests        int
	IdleExit, RequestTimeout time.Duration
	MaxLineBytes             int
	OnFallback               func(reason string)
	serveArgs, extraEnv      []string
}
type Pool struct {
	opts                                     PoolOptions
	mu                                       sync.Mutex
	workers                                  []*poolWorker
	closed, binaryResolved, fallbackNotified bool
	binaryPath                               string
	binaryErr                                error
	fallback                                 atomic.Bool
	nextID                                   atomic.Uint64
	highWaiters, normalWaiters               []chan struct{}
	done                                     chan struct{}
	closeOnce                                sync.Once
}
type attemptOutcome int

const (
	attemptOK attemptOutcome = iota
	attemptTimeout
	attemptIO
	attemptFallback
)

var (
	_              OCRClient = (*Pool)(nil)
	errLineTooLong           = errors.New("单行超过上限")
)

func NewPool(opts PoolOptions) *Pool {
	opts.Size = min(maxPoolSize, pick(opts.Size <= 0, defaultPoolSize, opts.Size))
	opts.IdleExit, opts.MaxRequests = cmp.Or(opts.IdleExit, defaultPoolIdleExit), pick(opts.MaxRequests <= 0, defaultPoolMaxRequests, opts.MaxRequests)
	opts.RequestTimeout, opts.MaxLineBytes = pick(opts.RequestTimeout <= 0, defaultPoolTimeout, opts.RequestTimeout), pick(opts.MaxLineBytes <= 0, defaultPoolMaxLineBytes, opts.MaxLineBytes)
	p := &Pool{opts: opts, done: make(chan struct{})}
	if opts.IdleExit > 0 {
		go p.reapIdleLoop()
	}
	return p
}
func (p *Pool) isClosed() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.closed }
func (p *Pool) timeoutMessage(ctx context.Context) string {
	return pick(errors.Is(ctx.Err(), context.Canceled), "OCR Helper 调用已被取消，子进程已终止", "OCR Helper 调用超时，子进程已终止")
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
func (p *Pool) wakeNextLocked() {
	for _, q := range []*[]chan struct{}{&p.highWaiters, &p.normalWaiters} {
		for len(*q) > 0 {
			ch := (*q)[0]
			(*q)[0], *q = nil, (*q)[1:]
			select {
			case ch <- struct{}{}:
				return
			default:
			}
		}
	}
}
func (p *Pool) cancelWaiter(target chan struct{}, high bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := pick(high, &p.highWaiters, &p.normalWaiters)
	if idx := slices.Index(*q, target); idx >= 0 {
		*q = slices.Delete(*q, idx, idx+1)
	} else if !p.closed {
		p.wakeNextLocked()
	}
}
func (p *Pool) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.Op = cmp.Or(req.Op, OCROpOCR)
	for retry := range 2 {
		if p.fallback.Load() {
			return p.fallbackRun(ctx, req)
		}
		res, cls := p.attempt(ctx, req)
		if cls == attemptFallback {
			return p.fallbackRun(ctx, req)
		}
		if cls == attemptTimeout {
			return errResult(OCRCodeTimeout, p.timeoutMessage(ctx)), nil
		}
		if cls == attemptIO && retry == 0 && ctx.Err() == nil && !p.isClosed() && !p.fallback.Load() {
			continue
		}
		return res, nil
	}
	return errResult(OCRCodeIO, "OCR Helper 请求失败"), nil
}
func (p *Pool) fallbackRun(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	req.ID = 0
	bp, err := p.resolveBinary()
	if err != nil {
		return errResult(OCRCodeIO, fmt.Sprintf("未找到 OCR Helper，无法识别：%v", err)), nil
	}
	return SwiftOCRHelperClient{BinaryPath: bp}.Run(ctx, req)
}
func (p *Pool) activateFallback(reason string) {
	p.fallback.Store(true)
	p.mu.Lock()
	already := p.fallbackNotified
	p.fallbackNotified = true
	p.mu.Unlock()
	if !already {
		log.Printf("assetry/ocrhelper: 常驻 Helper 不可用，已降级为单次调用模式：%s", reason)
		if p.opts.OnFallback != nil {
			p.opts.OnFallback(reason)
		}
	}
}
func (p *Pool) attempt(ctx context.Context, req OCRRequest) (OCRHelperResult, attemptOutcome) {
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
	if outcome == attemptOK {
		w.mu.Lock()
		w.reqCount++
		w.mu.Unlock()
	}
	p.release(w, outcome == attemptOK)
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
				w := &poolWorker{inUse: true}
				p.workers = append(p.workers, w)
				p.mu.Unlock()
				return w, nil
			}
		} else {
			p.wakeNextLocked()
		}
		waitCh := make(chan struct{}, 1)
		q := pick(high, &p.highWaiters, &p.normalWaiters)
		*q = append(*q, waitCh)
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
func (p *Pool) release(w *poolWorker, healthy bool) {
	w.mu.Lock()
	w.lastUsed = time.Now()
	count := w.reqCount
	w.mu.Unlock()
	retire := !healthy || p.isClosed() || (p.opts.MaxRequests > 0 && count >= p.opts.MaxRequests) || w.exited.Load()
	p.mu.Lock()
	w.inUse = false
	if retire {
		w.retiredFlag.Store(true)
		if idx := slices.Index(p.workers, w); idx >= 0 {
			p.workers = slices.Delete(p.workers, idx, idx+1)
		}
	} else if !p.closed {
		p.wakeNextLocked()
	}
	p.mu.Unlock()
	if retire {
		w.stop(pick(w.exited.Load(), time.Duration(0), poolRetireGrace))
		p.signalAvail()
	}
}
func (p *Pool) reapIdleLoop() {
	ticker := time.NewTicker(max(10*time.Millisecond, min(2*time.Second, p.opts.IdleExit/3)))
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
	p.workers = slices.DeleteFunc(p.workers, func(w *poolWorker) bool {
		w.mu.Lock()
		idle := !w.inUse && !w.lastUsed.IsZero() && now.Sub(w.lastUsed) >= p.opts.IdleExit
		w.mu.Unlock()
		if idle {
			w.retiredFlag.Store(true)
			stale = append(stale, w)
		}
		return idle
	})
	p.mu.Unlock()
	for _, w := range stale {
		w.stop(pick(w.exited.Load(), time.Duration(0), poolRetireGrace))
	}
	if len(stale) > 0 {
		p.signalAvail()
	}
}

type poolWorker struct {
	mu, stderrMu           sync.Mutex
	cmd                    *exec.Cmd
	stdin, stdout, stderrR *os.File
	reader                 *bufio.Reader
	pid, reqCount          int
	done                   chan struct{}
	exited, retiredFlag    atomic.Bool
	exitCod                atomic.Int32
	inUse                  bool
	lastUsed               time.Time
	stderrTail             []byte
}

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
				w.stderrTail = slices.Clone(w.stderrTail[len(w.stderrTail)-poolStderrTailBytes:])
			}
			w.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}
func (p *Pool) doRequest(ctx context.Context, w *poolWorker, req OCRRequest) (OCRHelperResult, attemptOutcome) {
	if o := p.ensureStarted(w); o == attemptFallback {
		return OCRHelperResult{}, attemptFallback
	} else if o != attemptOK {
		return errResult(OCRCodeIO, p.workerFailureDetail(w, "OCR Helper 常驻进程启动失败")), attemptIO
	}
	deadline := time.Now().Add(p.opts.RequestTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	defer context.AfterFunc(ctx, w.killProcess)()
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
		if json.Unmarshal(line, &res) != nil || res.ID != req.ID {
			continue
		}
		if strings.TrimSpace(res.Status) == "" {
			return errResult(OCRCodeIO, p.workerFailureDetail(w, "OCR Helper 响应缺少 status 字段，连接已丢弃")), attemptIO
		}
		return OCRHelperResult{Status: res.Status, Text: res.Text, Error: res.Error, Code: res.Code, Vector: res.Vector, Dim: res.Dim, ModelKey: res.ModelKey}, attemptOK
	}
}
func isTimeoutErr(err error) bool {
	var netErr interface{ Timeout() bool }
	return errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}
func closeFiles(fs ...*os.File) {
	for _, f := range fs {
		if f != nil {
			_ = f.Close()
		}
	}
}
func (p *Pool) ensureStarted(w *poolWorker) attemptOutcome {
	w.mu.Lock()
	alive := w.cmd != nil && w.cmd.Process != nil && !w.exited.Load()
	w.mu.Unlock()
	if alive {
		return attemptOK
	}
	w.stop(0)
	bp, err := p.resolveBinary()
	if err != nil {
		return attemptIO
	}
	args := p.opts.serveArgs
	if args == nil {
		args = []string{"--serve"}
	}
	inR, inW, e1 := os.Pipe()
	outR, outW, e2 := os.Pipe()
	errR, errW, e3 := os.Pipe()
	if e1 != nil || e2 != nil || e3 != nil {
		closeFiles(inR, inW, outR, outW, errR, errW)
		return attemptIO
	}
	cmd := exec.Command(bp, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if len(p.opts.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), p.opts.extraEnv...)
	}
	if err := cmd.Start(); err != nil {
		closeFiles(inR, inW, outR, outW, errR, errW)
		log.Printf("assetry/ocrhelper: 启动常驻 OCR Helper 失败（%s）：%v", bp, err)
		return attemptIO
	}
	closeFiles(inR, outW, errW)
	done := make(chan struct{})
	w.mu.Lock()
	w.cmd, w.stdin, w.stdout, w.stderrR, w.reader, w.pid, w.done, w.reqCount = cmd, inW, outR, errR, bufio.NewReaderSize(outR, 64*1024), cmd.Process.Pid, done, 0
	w.mu.Unlock()
	w.exited.Store(false)
	w.exitCod.Store(0)
	go w.drainStderr(errR)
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
	line, readErr := w.readLine(time.Now().Add(max(2*time.Second, max(poolHandshakeTimeout, p.opts.RequestTimeout))), p.opts.MaxLineBytes)
	if readErr != nil {
		if w.waitExitCode(300*time.Millisecond) == 2 {
			p.activateFallback(fmt.Sprintf("OCR Helper 不认 --serve（退出码 2，stderr 尾：%s）", w.stderrTailString()))
			w.stop(0)
			return attemptFallback
		}
		return attemptIO
	}
	var hello OCRHelperResult
	if json.Unmarshal(line, &hello) != nil || hello.Proto != poolProtoVersion || hello.Status != "ready" {
		p.activateFallback(fmt.Sprintf("OCR Helper 握手非法（首行=%s，退出码=%d）", truncateRunes(strings.TrimSpace(string(line)), 200), w.waitExitCode(300*time.Millisecond)))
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
func (w *poolWorker) killProcess() {
	w.mu.Lock()
	var proc *os.Process
	if w.cmd != nil {
		proc = w.cmd.Process
	}
	w.mu.Unlock()
	if proc != nil {
		_ = proc.Kill()
	}
}
func (w *poolWorker) stop(grace time.Duration) {
	w.mu.Lock()
	cmd, stdin, stdout, stderrR, done := w.cmd, w.stdin, w.stdout, w.stderrR, w.done
	w.stdin = nil
	closeFiles(stdin)
	w.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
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
	}
	closeFiles(stdout, stderrR)
	w.mu.Lock()
	if w.cmd == cmd {
		w.cmd, w.stdout, w.stderrR, w.reader, w.done, w.pid = nil, nil, nil, nil, nil, 0
	}
	w.mu.Unlock()
}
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
		if out = append(out, frag...); len(out) > maxBytes {
			return nil, errLineTooLong
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return bytesTrimCRLF(out), nil
	}
}
func bytesTrimCRLF(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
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
		payload = payload[n:]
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
	detail := prefix
	if w.exited.Load() {
		if code := w.exitCod.Load(); code >= 0 {
			detail = fmt.Sprintf("%s（退出码 %d）", prefix, code)
		}
	}
	if tail := w.stderrTailString(); tail != "" {
		detail += "：" + truncateRunes(tail, 200)
	}
	return detail
}
func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		workers := p.workers
		p.workers = nil
		p.mu.Unlock()
		close(p.done)
		for _, w := range workers {
			w.retiredFlag.Store(true)
			w.stop(poolCloseGrace)
		}
	})
	return nil
}
