package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/libfs"
)

// TestP1RealCleanupFailurePreservesErrIngestCleanupChain 验证 B2 真实路径：
// RemoveResidual 与 workWith 过期路径真实清理失败时，ErrIngestCleanup 与 ErrIngestCanceled 错误链均不断开。
func TestP1RealCleanupFailurePreservesErrIngestCleanupChain(t *testing.T) {
	// 1. 真实 RemoveResidual 路径：只读父目录下的文件无法删除
	roDir := t.TempDir()
	target := filepath.Join(roDir, "locked.tmp")
	if err := os.WriteFile(target, []byte("residual"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	cause := fmt.Errorf("%w: 模拟取消", ErrIngestCanceled)
	rmErr := libfs.RemoveResidual(target, cause)
	if !errors.Is(rmErr, libfs.ErrIngestCleanup) || !errors.Is(rmErr, ErrIngestCanceled) {
		t.Fatalf("RemoveResidual 必须同时保留 ErrIngestCleanup 与原始取消错误链，实际: %v", rmErr)
	}

	// 2. 真实 workWith 过期放弃 + discardFiles 清理失败路径
	loc := libfs.NewLibraryLocation(filepath.Join(t.TempDir(), "lib"))
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "cleanup-fail.bin")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := NewIngestRuntime()
	gate := NewIngestGate(2, 4)
	ticket := &IngestTicket{
		Loc:     loc,
		Gen:     1,
		Ctx:     rt.Ctx(),
		Now:     time.Now(),
		Runtime: rt,
		Gate:    gate,
	}
	batch := NewIngestBatchForTest(context.Background(), false, 1)
	job := NewIngestJob(ticket, batch, src, nil, "", false)

	filesDir := loc.FilesDirPath()
	placedPath := filepath.Join(filesDir, "orphan.bin")
	if err := os.WriteFile(placedPath, []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filesDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filesDir, 0o755) })

	// 预先将 job 标为 abandoned，确保 workWith 进入过期放弃分支
	job.abandon()
	runner := &ingestRunner{
		job:    job,
		ticket: ticket,
		ctx:    job.Ctx(),
		gate:   ticket.Gate,
		slot:   &ingestSlot{gate: ticket.Gate},
		ch:     make(chan ingestResult, 1),
	}
	runner.workWith(func(context.Context) (*PreparedIngest, error) {
		return &PreparedIngest{
			Ticket:       ticket,
			Job:          job,
			Storage:      "managed",
			RelativePath: "files/orphan.bin",
			TargetPath:   placedPath,
			Placed:       true,
		}, nil
	})
	res := <-runner.ch
	if !errors.Is(res.err, libfs.ErrIngestCleanup) || !errors.Is(res.err, ErrIngestCanceled) {
		t.Fatalf("workWith 过期清理失败必须同时保留 ErrIngestCleanup 与 ErrIngestCanceled 错误链，实际: %v", res.err)
	}
}
