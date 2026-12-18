package ocrhelper

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain 拦截 GO_WANT_HELPER_PROCESS=1 的替身子进程：同一测试二进制既当被测进程又当假 Helper。
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		os.Exit(runFakeHelperMain())
	}
	os.Exit(m.Run())
}

func fakeHelperHasServeArg() bool {
	for _, arg := range os.Args[1:] {
		if arg == "--serve" {
			return true
		}
	}
	return false
}

// runFakeHelperMain 是替身子进程入口：--serve 时先握手再逐行循环，单次模式读完 stdin 应答一次。
// 行为模式由 ASSETTRY_FAKE_HELPER_MODE 控制：old / hang / crash-after / mismatch。
func runFakeHelperMain() int {
	mode := os.Getenv("ASSETTRY_FAKE_HELPER_MODE")
	serve := fakeHelperHasServeArg()
	if mode == "old" && serve {
		fmt.Fprintln(os.Stdout, `{"status":"error","error":"不支持的命令行参数：--serve"}`)
		return 2
	}
	handle := func(req OCRRequest) (OCRHelperResult, bool) {
		if req.Op == OCROpPing {
			return OCRHelperResult{Status: "ready", Text: "pong", ID: req.ID}, false
		}
		if mode == "hang" && strings.Contains(req.Path, "hang") {
			time.Sleep(10 * time.Second)
		}
		if mode == "slow" && strings.Contains(req.Path, "slow") {
			time.Sleep(250 * time.Millisecond)
		}
		if mode == "mismatch" && strings.Contains(req.Path, "mismatch") {
			// 先回一条 id 不匹配的残留行，再回本请求正确响应。
			wrong, _ := json.Marshal(OCRHelperResult{Status: "ready", Text: "wrong-id-residual", ID: req.ID + 999999})
			fmt.Fprintln(os.Stdout, string(wrong))
		}
		if req.Op == OCROpThumb && req.Out != "" {
			_ = os.WriteFile(req.Out, []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o644)
		}
		res := OCRHelperResult{Status: "ready", Text: "fake:" + req.Op + ":" + req.Path, ID: req.ID}
		return res, mode == "crash-after" && strings.Contains(req.Path, "crash-after")
	}
	writeLine := func(res OCRHelperResult) {
		data, _ := json.Marshal(res)
		os.Stdout.Write(append(data, '\n'))
	}

	if !serve {
		data, _ := io.ReadAll(os.Stdin)
		var req OCRRequest
		if err := json.Unmarshal(data, &req); err != nil {
			writeLine(OCRHelperResult{Status: "error", Code: OCRCodeIO, Error: "替身 Helper 请求解析失败"})
			return 2
		}
		res, _ := handle(req)
		writeLine(res)
		if res.Status == "error" {
			return 1
		}
		return 0
	}

	writeLine(OCRHelperResult{Status: "ready", Proto: 2, PID: os.Getpid()})
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var req OCRRequest
			if jsonErr := json.Unmarshal([]byte(trimmed), &req); jsonErr != nil {
				writeLine(OCRHelperResult{Status: "error", Code: OCRCodeDecodeFailed, Error: "替身 Helper 请求不是合法 JSON"})
			} else {
				res, crashAfter := handle(req)
				writeLine(res)
				if crashAfter {
					return 3
				}
			}
		}
		if err != nil {
			return 0 // EOF：与真实 Helper 一致立即退出。
		}
	}
}

// newFakePool 构造以测试二进制自身为替身 Helper 的进程池。
func newFakePool(t *testing.T, mode string, mutate func(*PoolOptions)) *Pool {
	t.Helper()
	opts := PoolOptions{
		BinaryPath: os.Args[0],
		serveArgs:  []string{"-test.run=TestHelperProcess", "--serve"},
		extraEnv:   []string{"GO_WANT_HELPER_PROCESS=1", "ASSETTRY_FAKE_HELPER_MODE=" + mode},
	}
	if mutate != nil {
		mutate(&opts)
	}
	pool := NewPool(opts)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func poolWorkerPID(t *testing.T, pool *Pool) int {
	t.Helper()
	pool.mu.Lock()
	if len(pool.workers) == 0 {
		pool.mu.Unlock()
		t.Fatal("进程池当前无 worker")
	}
	w := pool.workers[0]
	pool.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pid
}

func runPoolReq(t *testing.T, pool *Pool, req OCRRequest) OCRHelperResult {
	t.Helper()
	res, err := pool.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Pool.Run 返回错误: %v", err)
	}
	return res
}

func TestPoolReusesSameProcessSequentially(t *testing.T) {
	pool := newFakePool(t, "", nil)
	out := filepath.Join(t.TempDir(), "thumb-out.jpg")

	res1 := runPoolReq(t, pool, OCRRequest{Op: OCROpPing})
	if res1.Status != "ready" || res1.Text != "pong" {
		t.Fatalf("ping 响应不符: %+v", res1)
	}
	pid1 := poolWorkerPID(t, pool)
	if pid1 <= 0 {
		t.Fatalf("握手 pid 未记录: %d", pid1)
	}
	res2 := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/pool-a.png"})
	if res2.Status != "ready" || !strings.Contains(res2.Text, "pool-a.png") {
		t.Fatalf("ocr 响应不符: %+v", res2)
	}
	res3 := runPoolReq(t, pool, OCRRequest{Op: OCROpThumb, Path: "/tmp/pool-a.png", Out: out})
	if res3.Status != "ready" {
		t.Fatalf("thumb 响应不符: %+v", res3)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("thumb 输出未写出: %v", err)
	}
	if pid2 := poolWorkerPID(t, pool); pid2 != pid1 {
		t.Fatalf("顺序请求应复用同一进程：%d != %d", pid1, pid2)
	}
}

func TestPoolConcurrentTwoSlots(t *testing.T) {
	pool := newFakePool(t, "", nil)
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			res, err := pool.Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: fmt.Sprintf("/tmp/concurrent-%d.png", n)})
			if err != nil || res.Status != "ready" {
				errs <- fmt.Sprintf("并发请求 %d 失败: res=%+v err=%v", n, res, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	pool.mu.Lock()
	workers := append([]*poolWorker(nil), pool.workers...)
	pool.mu.Unlock()
	if len(workers) != 2 {
		t.Fatalf("并发 6 请求应启用 2 槽位，实际 worker=%d", len(workers))
	}
	pids := map[int]bool{}
	for _, w := range workers {
		w.mu.Lock()
		pids[w.pid] = true
		w.mu.Unlock()
	}
	if len(pids) != 2 {
		t.Fatalf("两槽位应是不同进程，实际 pids=%v", pids)
	}
}

func TestPoolTimeoutKillsAndRestarts(t *testing.T) {
	pool := newFakePool(t, "hang", func(o *PoolOptions) { o.RequestTimeout = 150 * time.Millisecond })
	res := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/normal.png"})
	if res.Status != "ready" {
		t.Fatalf("首请求失败: %+v", res)
	}
	pid1 := poolWorkerPID(t, pool)

	start := time.Now()
	res = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/hang.png"})
	elapsed := time.Since(start)
	if res.Status != "error" || res.Code != OCRCodeTimeout {
		t.Fatalf("挂起请求应返回 timeout，结果: %+v", res)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("超时收尾过慢: %v", elapsed)
	}
	res = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/normal2.png"})
	if res.Status != "ready" {
		t.Fatalf("超时后应以新进程恢复，实际: %+v", res)
	}
	if pid2 := poolWorkerPID(t, pool); pid2 == pid1 {
		t.Fatalf("超时后应强杀旧进程并重启，pid 未变: %d", pid1)
	}
}

func TestPoolContextCancelKillsAndRestarts(t *testing.T) {
	pool := newFakePool(t, "hang", func(o *PoolOptions) { o.RequestTimeout = 10 * time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	res, err := pool.Run(ctx, OCRRequest{Op: OCROpOCR, Path: "/tmp/hang.png"})
	if err != nil {
		t.Fatalf("取消应返回结果而非 Go 错误: %v", err)
	}
	if res.Code != OCRCodeTimeout {
		t.Fatalf("取消应归类 timeout，结果: %+v", res)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("取消未prompt生效: %v", time.Since(start))
	}
	res = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/normal.png"})
	if res.Status != "ready" {
		t.Fatalf("取消后应恢复: %+v", res)
	}
}

func TestPoolCrashAfterResponseSelfHeals(t *testing.T) {
	pool := newFakePool(t, "crash-after", nil)
	res := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/crash-after.png"})
	if res.Status != "ready" {
		t.Fatalf("崩溃前请求应已收响应: %+v", res)
	}
	pid1 := poolWorkerPID(t, pool)
	// 等替身进程确实退出并被 Wait 收割，再发下一条验证自愈。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pool.mu.Lock()
		w := pool.workers[0]
		pool.mu.Unlock()
		if w.exited.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	res = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/normal.png"})
	if res.Status != "ready" {
		t.Fatalf("崩溃后下一请求应自愈成功: %+v", res)
	}
	if pid2 := poolWorkerPID(t, pool); pid2 == pid1 {
		t.Fatalf("崩溃后应是新进程，pid 未变: %d", pid1)
	}
}

func TestPoolDiscardsMismatchedIDLines(t *testing.T) {
	pool := newFakePool(t, "mismatch", nil)
	res := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/mismatch.png"})
	if res.Status != "ready" || strings.Contains(res.Text, "wrong-id-residual") || !strings.Contains(res.Text, "mismatch.png") {
		t.Fatalf("错位 id 残留行应被丢弃，实际: %+v", res)
	}
}

func TestPoolOldBinaryFallsBackToSingleExec(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("ASSETTRY_FAKE_HELPER_MODE", "old")
	var mu sync.Mutex
	var reasons []string
	pool := newFakePool(t, "old", func(o *PoolOptions) {
		o.OnFallback = func(reason string) {
			mu.Lock()
			reasons = append(reasons, reason)
			mu.Unlock()
		}
	})
	res := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/oldbin.png"})
	if res.Status != "ready" || !strings.Contains(res.Text, "fake:ocr:/tmp/oldbin.png") {
		t.Fatalf("旧二进制应降级单次 exec 并成功，实际: %+v", res)
	}
	res = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/oldbin2.png"})
	if res.Status != "ready" {
		t.Fatalf("降级后后续请求应继续走单次 exec: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 1 || reasons[0] == "" {
		t.Fatalf("OnFallback 应恰被通知一次且带原因，实际: %v", reasons)
	}
	if !pool.fallback.Load() {
		t.Fatal("降级标记未置位")
	}
}

func TestPoolMaxRequestsRotation(t *testing.T) {
	pool := newFakePool(t, "", func(o *PoolOptions) { o.MaxRequests = 2 })
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/rot1.png"})
	pid1 := poolWorkerPID(t, pool)
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/rot2.png"})
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/rot3.png"})
	if pid2 := poolWorkerPID(t, pool); pid2 == pid1 {
		t.Fatalf("达 MaxRequests 后应轮换新进程，pid 未变: %d", pid1)
	}
}

func TestPoolIdleExitRecyclesWorker(t *testing.T) {
	pool := newFakePool(t, "", func(o *PoolOptions) { o.IdleExit = 80 * time.Millisecond })
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/idle1.png"})
	pid1 := poolWorkerPID(t, pool)
	time.Sleep(400 * time.Millisecond)
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/idle2.png"})
	if pid2 := poolWorkerPID(t, pool); pid2 == pid1 {
		t.Fatalf("空闲超期应回收并重启，pid 未变: %d", pid1)
	}
}

func TestPoolCloseIsIdempotentAndLeavesNoOrphan(t *testing.T) {
	pool := newFakePool(t, "", nil)
	_ = runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/close.png"})
	pool.mu.Lock()
	w := pool.workers[0]
	pool.mu.Unlock()
	if err := pool.Close(); err != nil {
		t.Fatalf("首次 Close: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等无错: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !w.exited.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !w.exited.Load() {
		t.Fatal("Close 后子进程未退出，疑似孤儿进程")
	}
	res := runPoolReq(t, pool, OCRRequest{Op: OCROpOCR, Path: "/tmp/after-close.png"})
	if res.Status != "error" {
		t.Fatalf("关闭后请求应明确失败，实际: %+v", res)
	}
}

// BenchmarkHelperColdVsWarm 对比单次 exec 冷启与常驻 Pool 暖调用耗时（需真实 assetry-ocr-helper）。
// findRealOCRHelperForBenchmark 在 go test 下定位真实 Helper：
// 测试二进制位于临时构建目录、包目录也不是仓库根，故从当前目录与可执行文件位置逐级向上查找开发构建产物。
func findRealOCRHelperForBenchmark() (string, error) {
	if resolved, err := ResolveOCRHelperPath(); err == nil {
		return resolved, nil
	}
	var starts []string
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		for dir := start; ; dir = filepath.Dir(dir) {
			candidate := filepath.Join(dir, "ocr-helper", ".build", "debug", OCRHelperBinaryName)
			if info, err := os.Stat(candidate); err == nil && info.Mode()&0o111 != 0 {
				return candidate, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
	}
	return "", fmt.Errorf("向上逐级查找未找到开发构建产物 %s", OCRHelperBinaryName)
}

func BenchmarkHelperColdVsWarm(b *testing.B) {
	binaryPath, err := findRealOCRHelperForBenchmark()
	if err != nil {
		b.Skipf("未找到真实 OCR Helper，跳过冷热对比基准：%v", err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.White)
		}
	}
	var pngBuf strings.Builder
	pngPath := filepath.Join(b.TempDir(), "bench.png")
	f, err := os.Create(pngPath)
	if err != nil {
		b.Fatalf("建基准 PNG 失败: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		b.Fatalf("编码基准 PNG 失败: %v", err)
	}
	_ = f.Close()
	_ = pngBuf
	ctx := context.Background()
	req := OCRRequest{Op: OCROpOCR, Path: pngPath}

	b.Run("ColdSingleExec", func(b *testing.B) {
		client := SwiftOCRHelperClient{BinaryPath: binaryPath}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := client.Run(ctx, req)
			if err != nil || res.Status == "error" {
				b.Fatalf("冷启动调用失败: res=%+v err=%v", res, err)
			}
		}
	})

	pool := NewPool(PoolOptions{BinaryPath: binaryPath, Size: 2})
	defer func() { _ = pool.Close() }()
	// 预热拉起握手，确保测的是暖调用。
	if res, err := pool.Run(ctx, req); err != nil || res.Status == "error" {
		b.Fatalf("Pool 预热失败: res=%+v err=%v", res, err)
	}
	b.Run("WarmPool", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := pool.Run(ctx, req)
			if err != nil || res.Status == "error" {
				b.Fatalf("暖调用失败: res=%+v err=%v", res, err)
			}
		}
	})
}

func TestPoolHighPriorityPreemptsNormalWaiters(t *testing.T) {
	pool := NewPool(PoolOptions{
		BinaryPath: os.Args[0],
		Size:       1,
		IdleExit:   -1,
		serveArgs:  []string{"--serve"},
		extraEnv:   []string{"GO_WANT_HELPER_PROCESS=1", "ASSETTRY_FAKE_HELPER_MODE=slow"},
	})
	defer func() { _ = pool.Close() }()

	// 先预热建立 1 号槽位。
	if res, err := pool.Run(context.Background(), OCRRequest{Op: OCROpPing}); err != nil || res.Status != "ready" {
		t.Fatalf("预热失败: res=%+v err=%v", res, err)
	}

	var mu sync.Mutex
	var order []string
	record := func(name string) {
		mu.Lock()
		order = append(order, name)
		mu.Unlock()
	}

	// 1. 占用唯一槽位（250ms）。
	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		_, _ = pool.Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "slow-blocker"})
		record("blocker")
	}()
	time.Sleep(40 * time.Millisecond)

	// 2. 先排入 2 个普通后台请求。
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		name := fmt.Sprintf("normal-%d", i)
		go func(n string) {
			defer wg.Done()
			_, _ = pool.Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "slow-" + n})
			record(n)
		}(name)
	}
	time.Sleep(40 * time.Millisecond)

	// 3. 后到达的交互高优请求应插队在普通等待者之前拿到槽位。
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = pool.Run(WithHighPriority(context.Background()), OCRRequest{Op: OCROpEmbed, Mode: EmbedModeText, Text: "query"})
		record("high")
	}()

	<-blockerDone
	wg.Wait()

	if len(order) != 4 || order[0] != "blocker" || order[1] != "high" {
		t.Fatalf("高优请求未抢占普通等待者，实际完成顺序=%v", order)
	}
}

func TestPoolHighPriorityCancelDoesNotLeakSlot(t *testing.T) {
	pool := NewPool(PoolOptions{
		BinaryPath: os.Args[0],
		Size:       1,
		IdleExit:   -1,
		serveArgs:  []string{"--serve"},
		extraEnv:   []string{"GO_WANT_HELPER_PROCESS=1", "ASSETTRY_FAKE_HELPER_MODE=slow"},
	})
	defer func() { _ = pool.Close() }()

	if res, err := pool.Run(context.Background(), OCRRequest{Op: OCROpPing}); err != nil || res.Status != "ready" {
		t.Fatalf("预热失败: res=%+v err=%v", res, err)
	}

	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		_, _ = pool.Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "slow-blocker"})
	}()
	time.Sleep(40 * time.Millisecond)

	cancelCtx, cancel := context.WithTimeout(WithHighPriority(context.Background()), 30*time.Millisecond)
	defer cancel()
	res, err := pool.Run(cancelCtx, OCRRequest{Op: OCROpOCR, Path: "fast-canceled"})
	if err != nil || res.Code != OCRCodeTimeout {
		t.Fatalf("取消高优请求应返回超时错误码，实际 res=%+v err=%v", res, err)
	}

	<-blockerDone
	nextCtx, nextCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer nextCancel()
	res2, err2 := pool.Run(nextCtx, OCRRequest{Op: OCROpOCR, Path: "after-cancel"})
	if err2 != nil || res2.Status != "ready" {
		t.Fatalf("高优取消后后续请求未能正常拿到槽位: res=%+v err=%v", res2, err2)
	}
}
