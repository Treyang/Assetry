package facade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/ocrhelper"
)

// 020：本地 HTML 悬停实时预览的网页路由与 SVG 图片服务回归。
// web 路由只放行 HTML 文件、带禁网 CSP 与沙箱头；item 路由对 HTML 仍按纯文本服务（防直接打开执行）。
func TestMediaWebRouteServesHTMLForSandboxOnly(t *testing.T) {
	f := newFixture(t)
	htmlPath := filepath.Join(f.shelfDir, "anim.html")
	if err := os.WriteFile(htmlPath, []byte("<!doctype html><style>@keyframes x{}</style><script>void 0</script>hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	svgPath := filepath.Join(f.shelfDir, "dot.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle r="4"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReconcileMount(f.shelfUID); err != nil {
		t.Fatalf("扫描新增文件失败: %v", err)
	}
	page := f.itemByRel(f.shelfUID, "anim.html")
	icon := f.itemByRel(f.shelfUID, "dot.svg")
	handler := NewMediaHandler(f.svc)
	serve := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// DTO：网页条目给悬停预览地址，图片条目不给。
	detail, err := f.svc.GetItem(context.Background(), page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(detail.HoverHTMLURL, "assetry-media://web/"+page.UID) {
		t.Fatalf("网页条目应带 hoverHtmlUrl，实际 %q", detail.HoverHTMLURL)
	}
	imgDetail, err := f.svc.GetItem(context.Background(), f.itemByRel(f.shelfUID, "cover.png").ID)
	if err != nil {
		t.Fatal(err)
	}
	if imgDetail.HoverHTMLURL != "" {
		t.Fatalf("非网页条目不应带 hoverHtmlUrl，实际 %q", imgDetail.HoverHTMLURL)
	}

	// web 路由：HTML 类型 + 禁网 CSP + sandbox，且 PUT/POST 仍为 405。
	rec := serve(http.MethodGet, "assetry-media://web/"+page.UID)
	if rec.Code != http.StatusOK {
		t.Fatalf("web 路由读 HTML 应 200，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("web 路由类型应为 text/html，实际 %q", got)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "connect-src 'none'") {
		t.Fatalf("web 路由 CSP 不正确: %q", csp)
	}
	// 非 HTML 条目走 web 路由必须 404；网页条目走 item 路由仍按纯文本（防绕过沙箱直接打开）。
	if rec := serve(http.MethodGet, "assetry-media://web/"+f.itemByRel(f.shelfUID, "cover.png").UID); rec.Code != http.StatusNotFound {
		t.Fatalf("图片走 web 路由应 404，实际 %d", rec.Code)
	}
	if rec := serve(http.MethodGet, "assetry-media://item/"+page.UID); rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("HTML 走 item 路由应仍为纯文本，实际 %q", rec.Header().Get("Content-Type"))
	}
	if rec := serve(http.MethodPost, "assetry-media://web/"+page.UID); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("web 路由 POST 应 405，实际 %d", rec.Code)
	}

	// SVG：按图片类型服务并带 sandbox CSP（脚本在 <img> 与直接打开时都不执行）。
	rec = serve(http.MethodGet, "assetry-media://item/"+icon.UID)
	if rec.Code != http.StatusOK {
		t.Fatalf("SVG 应 200，实际 %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "image/svg+xml") {
		t.Fatalf("SVG 类型应为 image/svg+xml，实际 %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
		t.Fatalf("SVG 应带 sandbox CSP，实际 %q", got)
	}
}

// mediaThumbCacheFakeClient 是 021 缓存毒化回归测试用的缩略图 Helper 替身：
// 把固定的伪 JPEG 写进 req.Out，不起真实 Swift 子进程。
type mediaThumbCacheFakeClient struct{ data []byte }

func (c mediaThumbCacheFakeClient) Run(_ context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	if err := os.WriteFile(req.Out, c.data, 0o644); err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.OCRHelperResult{Status: "ready"}, nil
}

// TestMediaThumbFallbackNotCachedImmutable 覆盖 021 方案 3A 的缓存毒化修复：
// 图片缩略图未就绪时 thumb 路由回落原图，带 ?v= 也必须 no-store（绝不能 immutable，
// 否则数 MB 原图会被永久锁进浏览器缓存，真缩略图永远切不过来）；
// 真缩略图生成后同一路由带 ?v= 应恢复长缓存；item 路由的长缓存不受影响。
func TestMediaThumbFallbackNotCachedImmutable(t *testing.T) {
	f := newFixture(t)
	cover := f.itemByRel(f.shelfUID, "cover.png")
	if cover.ThumbPath != "" {
		t.Fatalf("测试前提不成立：cover.png 不应自带缩略图，实际 %q", cover.ThumbPath)
	}
	handler := NewMediaHandler(f.svc)
	serve := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 未就绪回落原图：200 + 原图内容 + no-store（无 ?v= 也一样）。
	for _, suffix := range []string{"?v=1", ""} {
		rec := serve("assetry-media://thumb/" + cover.UID + suffix)
		if rec.Code != http.StatusOK {
			t.Fatalf("缩略图未就绪回落原图应 200，实际 %d（%s）", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("回落原图必须强制 no-store（suffix=%q），实际 %q", suffix, got)
		}
		if cc := rec.Header().Get("Cache-Control"); strings.Contains(cc, "immutable") || strings.Contains(cc, "31536000") {
			t.Fatalf("回落原图绝不能带 immutable 长缓存头: %q", cc)
		}
		if rec.Body.Len() != len(samplePNG) {
			t.Fatalf("回落内容应为原图，字节数 got=%d want=%d", rec.Body.Len(), len(samplePNG))
		}
	}

	// item 路由带 ?v= 仍走长缓存（本次修复不扩大影响面）。
	rec := serve("assetry-media://item/" + cover.UID + "?v=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("item 路由应 200，实际 %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("item 路由带 ?v= 应保持长缓存，实际 %q", got)
	}

	// 真实走一遍缩略图队列把 cover.png 的缩略图生成出来（夹具里另一张图可能先被领走，一并跑完）。
	thumbBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 'T', 'H', 'U', 'M', 'B'}
	f.store.SetThumbClient(mediaThumbCacheFakeClient{data: thumbBytes})
	completed := false
	for attempt := 0; attempt < 8 && !completed; attempt++ {
		job, ok, err := f.store.NextThumbJob()
		if err != nil {
			t.Fatalf("领取缩略图任务失败: %v", err)
		}
		if !ok {
			break
		}
		ctx, cancel := f.store.ThumbContext()
		res, runErr := f.store.RunThumbJob(ctx, job)
		cancel()
		if runErr != nil {
			t.Fatalf("生成缩略图失败: %v", runErr)
		}
		if err := f.store.CompleteThumb(job, res, runErr); err != nil {
			t.Fatalf("回写缩略图失败: %v", err)
		}
		if job.ItemID == cover.ID {
			completed = true
		}
	}
	if !completed {
		t.Fatalf("未能为 cover.png 生成缩略图（条目 %s）", cover.ID)
	}
	ready := f.itemByRel(f.shelfUID, "cover.png")
	if ready.ThumbPath == "" {
		t.Fatalf("生成后应有正式缩略图路径，实际为空")
	}
	if _, err := os.Stat(ready.ThumbPath); err != nil {
		t.Fatalf("正式缩略图文件不存在: %v", err)
	}

	// 就绪后：返回真缩略图字节且恢复长缓存。
	rec = serve("assetry-media://thumb/" + cover.UID + "?v=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("真缩略图应 200，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("真缩略图带 ?v= 应走长缓存，实际 %q", got)
	}
	if rec.Body.String() != string(thumbBytes) {
		t.Fatalf("应返回真缩略图内容，实际 %q", rec.Body.String())
	}
}
