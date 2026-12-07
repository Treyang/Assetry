package facade

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

// setupSyntheticHub 构造含 N 条真实图片/笔记文件的临时 Hub，用于对比改造前后核心热路径耗时。
func setupSyntheticHub(tb testing.TB, count int) (hubDir string, st *core.LibraryStore, svc *Service, runner *mainRunner, sampleUIDs []string) {
	tb.Helper()
	root := tb.TempDir()
	hubDir = filepath.Join(root, "hub")
	wsDir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		tb.Fatalf("mkdir workspace: %v", err)
	}
	for i := 0; i < count; i++ {
		if i%5 == 0 {
			p := filepath.Join(wsDir, fmt.Sprintf("note-%05d.md", i))
			body := fmt.Sprintf("# 架构笔记 %d\n\n性能分析与素材管理关键词 alpha%d\n", i, i%20)
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				tb.Fatalf("write note: %v", err)
			}
		} else {
			p := filepath.Join(wsDir, fmt.Sprintf("img-%05d.png", i))
			if err := os.WriteFile(p, samplePNG, 0o644); err != nil {
				tb.Fatalf("write png: %v", err)
			}
		}
	}

	st = core.NewLibraryStore()
	if err := st.OpenHub(hubDir); err != nil {
		tb.Fatalf("OpenHub: %v", err)
	}
	m, err := st.AddMount(wsDir, core.AddMountOptions{
		DisplayName: "合成压测库",
		Capability:  model.MountCapabilityReadWrite,
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateGallery,
	})
	if err != nil {
		tb.Fatalf("AddMount: %v", err)
	}
	if _, err := st.ReconcileMount(m.UID); err != nil {
		tb.Fatalf("ReconcileMount: %v", err)
	}
	if got := len(st.Items()); got < count {
		tb.Fatalf("expected >=%d indexed items, got %d", count, got)
	}
	runner = newMainRunner()
	svc = NewService(Options{
		Store:     st,
		RunOnMain: runner.runOnMain,
	})
	items := st.Items()
	for i := 0; i < len(items) && len(sampleUIDs) < 50; i++ {
		if items[i].Kind == model.AssetKindImage && items[i].UID != "" {
			sampleUIDs = append(sampleUIDs, items[i].UID)
		}
	}
	return hubDir, st, svc, runner, sampleUIDs
}

func BenchmarkPerfBaseline(b *testing.B) {
	for _, n := range []int{300, 1000, 3000} {
		hubDir, st, svc, runner, uids := setupSyntheticHub(b, n)
		ctx := context.Background()

		b.Run(fmt.Sprintf("OpenHub_N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s2 := core.NewLibraryStore()
				if err := s2.OpenHub(hubDir); err != nil {
					b.Fatalf("OpenHub: %v", err)
				}
				s2.Close()
			}
		})

		b.Run(fmt.Sprintf("GetBootstrap_N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := svc.GetBootstrap(ctx); err != nil {
					b.Fatalf("GetBootstrap: %v", err)
				}
			}
		})

		b.Run(fmt.Sprintf("SearchBrowse_N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			req := SearchRequest{Scope: "assets", Limit: 200}
			for i := 0; i < b.N; i++ {
				if _, err := svc.Search(ctx, req); err != nil {
					b.Fatalf("Search: %v", err)
				}
			}
		})

		b.Run(fmt.Sprintf("SearchKeyword_N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			req := SearchRequest{Scope: "assets", Query: "架构笔记", Limit: 200}
			for i := 0; i < b.N; i++ {
				if _, err := svc.Search(ctx, req); err != nil {
					b.Fatalf("Search keyword: %v", err)
				}
			}
		})

		b.Run(fmt.Sprintf("ItemByUID_100x_N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			target := uids[len(uids)-1]
			for i := 0; i < b.N; i++ {
				for j := 0; j < 100; j++ {
					if _, ok := st.ItemByUID(target); !ok {
						b.Fatalf("missing uid")
					}
				}
			}
		})

		b.Run(fmt.Sprintf("MediaConcurrent50_N%d", n), func(b *testing.B) {
			handler := NewMediaHandler(svc)
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				var wg sync.WaitGroup
				for _, uid := range uids {
					wg.Add(1)
					go func(u string) {
						defer wg.Done()
						req := httptest.NewRequest(http.MethodGet, "http://thumb/"+u, nil)
						req.URL.Host = "thumb"
						req.URL.Path = "/" + u
						rec := httptest.NewRecorder()
						handler.ServeHTTP(rec, req)
						if rec.Code != http.StatusOK {
							b.Errorf("media %s status=%d", u, rec.Code)
						}
					}(uid)
				}
				wg.Wait()
			}
		})

		st.Close()
		close(runner.jobs)
	}
}
