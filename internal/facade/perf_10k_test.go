package facade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"github.com/egoist/mygo/plugins/sqlite"
)

// setup10kBenchHub creates a real Hub SQLite database with N=10,000 image items
// (each with realistic OCR text in ocr_text + items_fts) in <1s for 10k benchmarks.
func setup10kBenchHub(tb testing.TB, count int, ocrTextLen int) (hubDir string, wsDir string, st *core.LibraryStore, svc *Service, runner *mainRunner) {
	tb.Helper()
	root := tb.TempDir()
	hubDir = filepath.Join(root, "hub")
	wsDir = filepath.Join(root, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		tb.Fatalf("mkdir workspace: %v", err)
	}
	for i := 0; i < 64 && i < count; i++ {
		p := filepath.Join(wsDir, fmt.Sprintf("img-%05d.png", i))
		if err := os.WriteFile(p, samplePNG, 0o644); err != nil {
			tb.Fatalf("write png: %v", err)
		}
	}

	st0 := core.NewLibraryStore()
	if err := st0.OpenHub(hubDir); err != nil {
		tb.Fatalf("OpenHub: %v", err)
	}
	m, err := st0.AddMount(wsDir, core.AddMountOptions{
		DisplayName: "10k压测库",
		Capability:  model.MountCapabilityReadWrite,
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateGallery,
	})
	if err != nil {
		tb.Fatalf("AddMount: %v", err)
	}
	mountID := m.ID
	dbPath := st0.CurrentLocation.HubDatabasePath()
	st0.Close()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{})
	if err != nil {
		tb.Fatalf("open sqlite: %v", err)
	}
	nowMs := time.Now().UnixMilli()
	ocrPayload := ""
	if ocrTextLen > 0 {
		chunk := "建筑节能热工负荷预测数据指标 "
		ocrPayload = strings.Repeat(chunk, max(1, ocrTextLen/len(chunk)))
	}

	stmts := make([]sqlite.Statement, 0, count)
	for i := 0; i < count; i++ {
		uid := identity.NewULID(time.Now())
		rel := fmt.Sprintf("img-%05d.png", i)
		name := fmt.Sprintf("素材图 %05d alpha%d", i, i%50)
		ts := nowMs - int64(count-i)*1000
		ocrStatus := string(model.OCRStatusPending)
		if i >= 64 && ocrTextLen > 0 {
			ocrStatus = string(model.OCRStatusReady)
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  "INSERT INTO items(kind, storage, rel_path, name, ext, size, created_at, updated_at, missing, ocr_status, ocr_attempts, thumb_status, uid, mount_id, space, asset_tier) VALUES ('image', 'in_place', ?, ?, '.png', 4096, ?, ?, 0, ?, 0, 'pending', ?, ?, 'mount', 'asset')",
			Args: []any{rel, name, ts, ts, ocrStatus, uid, mountID},
		})
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		db.Close()
		tb.Fatalf("bulk insert items: %v", err)
	}

	rows, err := db.Query(ctx, "SELECT id, name FROM items ORDER BY id ASC")
	if err != nil {
		db.Close()
		tb.Fatalf("query inserted ids: %v", err)
	}
	ftsStmts := make([]sqlite.Statement, 0, len(rows.Values)*2)
	for idx, r := range rows.Values {
		id := r[0].(int64)
		name := r[1].(string)
		body := name
		if idx >= 64 && ocrTextLen > 0 {
			txt := fmt.Sprintf("%s item%05d", ocrPayload, idx)
			ftsStmts = append(ftsStmts, sqlite.Statement{
				SQL:  "INSERT INTO ocr_text(item_id, text) VALUES (?, ?)",
				Args: []any{id, txt},
			})
			body = name + "\n" + txt
		}
		ftsStmts = append(ftsStmts, sqlite.Statement{
			SQL:  "INSERT INTO items_fts(rowid, body) VALUES (?, ?)",
			Args: []any{id, body},
		})
	}
	if _, err := db.Transaction(ctx, ftsStmts); err != nil {
		db.Close()
		tb.Fatalf("bulk insert fts/ocr: %v", err)
	}
	db.Close()

	st = core.NewLibraryStore()
	if err := st.OpenHub(hubDir); err != nil {
		tb.Fatalf("reopen OpenHub: %v", err)
	}
	if got := st.ItemCount(); got < count {
		tb.Fatalf("expected >=%d items, got %d", count, got)
	}
	runner = newMainRunner()
	svc = NewService(Options{
		Store:     st,
		RunOnMain: runner.runOnMain,
	})
	return hubDir, wsDir, st, svc, runner
}

func BenchmarkCompleteThumb10k(b *testing.B) {
	_, _, st, _, _ := setup10kBenchHub(b, 10000, 0)
	defer st.Close()
	_ = st.ReadGroupsView()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		job, ok, err := st.NextThumbJob()
		if err != nil || !ok {
			b.Fatalf("NextThumbJob exhausted/err: ok=%v err=%v", ok, err)
		}
		if err := os.MkdirAll(filepath.Dir(job.OutPath), 0o755); err != nil {
			b.Fatalf("mkdir thumb dir: %v", err)
		}
		if err := os.WriteFile(job.OutPath, samplePNG, 0o644); err != nil {
			b.Fatalf("write staging thumb: %v", err)
		}
		if err := st.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
			b.Fatalf("CompleteThumb: %v", err)
		}
	}
}

func BenchmarkCompleteOCR10k(b *testing.B) {
	_, _, st, _, _ := setup10kBenchHub(b, 10000, 0)
	defer st.Close()
	_ = st.ReadGroupsView()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		job, ok, err := st.NextOCRJob()
		if err != nil || !ok {
			b.Fatalf("NextOCRJob exhausted/err: ok=%v err=%v", ok, err)
		}
		res := ocrhelper.OCRHelperResult{Status: "ready", Text: fmt.Sprintf("识别正文测试数据 %d 关键词", i)}
		if err := st.CompleteOCR(job, res, nil); err != nil {
			b.Fatalf("CompleteOCR: %v", err)
		}
	}
}

func BenchmarkSearch10k(b *testing.B) {
	_, _, st, svc, _ := setup10kBenchHub(b, 10000, 1024)
	defer st.Close()
	ctx := context.Background()

	b.Run("BrowseFirstPage", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := svc.Search(ctx, SearchRequest{Limit: 60}); err != nil {
				b.Fatalf("Search browse: %v", err)
			}
		}
	})
	b.Run("KeywordFTS", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := svc.Search(ctx, SearchRequest{Query: "alpha7", Limit: 60}); err != nil {
				b.Fatalf("Search keyword: %v", err)
			}
		}
	})
	b.Run("FilterItemsView_UncachedKeyword", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			q := model.ItemQuery{Text: fmt.Sprintf("item%05d", 100+(i%500))}
			hits := st.FilterItemsView(q)
			if len(hits) == 0 {
				b.Fatalf("expected OCR FTS hit for %q", q.Text)
			}
		}
	})
}

func BenchmarkGetItem10k(b *testing.B) {
	_, _, st, svc, _ := setup10kBenchHub(b, 10000, 2048)
	defer st.Close()
	ctx := context.Background()
	_ = st.ReadGroupsView()
	view := st.ReadItemsView()
	targetUID := view[len(view)/2].UID

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		detail, err := svc.GetItem(ctx, targetUID)
		if err != nil || detail.UID != targetUID {
			b.Fatalf("GetItem failed: err=%v uid=%s", err, detail.UID)
		}
		if detail.OCRText == "" {
			b.Fatalf("expected OCRText to be hydrated on GetItem")
		}
	}
}

func TestOpenHub10kHeapReport(t *testing.T) {
	hubDir, _, st, _, _ := setup10kBenchHub(t, 10000, 2048)
	st.Close()

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	reopened := core.NewLibraryStore()
	if err := reopened.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer reopened.Close()
	_ = reopened.ReadGroupsView()

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	liveDiff := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("10k items (2KB OCR each) OpenHub+Groups live HeapAlloc delta: %.2f MB (before=%.2f MB after=%.2f MB)",
		float64(liveDiff)/(1024*1024), float64(before.HeapAlloc)/(1024*1024), float64(after.HeapAlloc)/(1024*1024))
}

func BenchmarkCompleteThumbThenSearch10k(b *testing.B) {
	_, _, st, svc, _ := setup10kBenchHub(b, 10000, 0)
	defer st.Close()
	ctx := context.Background()
	if _, err := svc.Search(ctx, SearchRequest{Limit: 60}); err != nil {
		b.Fatalf("warmup Search: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		job, ok, err := st.NextThumbJob()
		if err != nil || !ok {
			b.Fatalf("NextThumbJob: ok=%v err=%v", ok, err)
		}
		if err := os.MkdirAll(filepath.Dir(job.OutPath), 0o755); err != nil {
			b.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(job.OutPath, samplePNG, 0o644); err != nil {
			b.Fatalf("write: %v", err)
		}
		if err := st.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
			b.Fatalf("CompleteThumb: %v", err)
		}
		if _, err := svc.Search(ctx, SearchRequest{Limit: 60}); err != nil {
			b.Fatalf("Search after CompleteThumb: %v", err)
		}
	}
}

func BenchmarkDiscover10k(b *testing.B) {
	_, _, st, svc, _ := setup10kBenchHub(b, 10000, 1024)
	defer st.Close()
	ctx := context.Background()

	b.Run("UncachedKeyword", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			q := fmt.Sprintf("item%05d", 100+(i%500))
			resp, err := svc.Search(ctx, SearchRequest{Query: q, Limit: 60})
			if err != nil || resp.Total == 0 {
				b.Fatalf("Search %q: total=%d err=%v", q, resp.Total, err)
			}
		}
	})
	b.Run("AttributeOnly", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			resp, err := svc.Search(ctx, SearchRequest{Query: "图片", Limit: 60})
			if err != nil || resp.Total == 0 {
				b.Fatalf("Search attribute: total=%d err=%v", resp.Total, err)
			}
		}
	})
}
