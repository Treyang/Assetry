package facade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
