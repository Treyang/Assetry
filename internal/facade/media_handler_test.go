package facade

import (
	"assetry/internal/core/libfs"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMediaCacheLRUEvictionByEntriesAndBytes 验证有界 LRU 缓存按条目数和总字节数淘汰最久未用项，
// 绝不整表清空，且最近访问的热点条目始终保留。
func TestMediaCacheLRUEvictionByEntriesAndBytes(t *testing.T) {
	c := newMediaFileCacheWithLimits(3, 100, 50, 16)
	mk := func(sz int, v int64) *mediaCacheEntry {
		return &mediaCacheEntry{
			dev: 1, ino: uint64(v), size: int64(sz), mtimeNs: v,
			modTime: time.Unix(v, 0), contentType: "image/jpeg",
			data: bytes.Repeat([]byte("a"), sz), version: v, allowedRoot: "/thumbs",
		}
	}

	// 写入 3 条（30+30+30 = 90 <= 100），再访问 k1 让 k1 成为最新热点。
	c.put("k1", mk(30, 1))
	c.put("k2", mk(30, 2))
	c.put("k3", mk(30, 3))
	if _, ok := c.getByVersion("k1", 1, "/thumbs"); !ok {
		t.Fatal("k1 应命中")
	}

	// 写入 k4（30B）：超出条目数(3)与字节上限(100)，应只淘汰最旧的 k2，保留 k1/k3/k4。
	c.put("k4", mk(30, 4))
	entries, total := c.stats()
	if entries != 3 || total != 90 {
		t.Fatalf("LRU 淘汰后统计异常: entries=%d total=%d", entries, total)
	}
	if _, ok := c.getByVersion("k2", 2, "/thumbs"); ok {
		t.Fatal("最久未访问的 k2 应被淘汰")
	}
	if _, ok := c.getByVersion("k1", 1, "/thumbs"); !ok {
		t.Fatal("热点 k1 不应被淘汰（严禁整表清空）")
	}
	if _, ok := c.getByVersion("k3", 3, "/thumbs"); !ok {
		t.Fatal("k3 应保留")
	}
	if _, ok := c.getByVersion("k4", 4, "/thumbs"); !ok {
		t.Fatal("新写入的 k4 应保留")
	}

	// 超出单文件上限(50B)的条目不入缓存，且不影响既有条目。
	c.put("too-big", mk(51, 5))
	if _, ok := c.getByVersion("too-big", 5, "/thumbs"); ok {
		t.Fatal("超过单文件上限的条目不应入缓存")
	}
	if entries, _ := c.stats(); entries != 3 {
		t.Fatalf("拒绝超大条目后已有条目数应保持 3，实际 %d", entries)
	}
}

// TestMediaCachePathValidationAndSecurityBoundary 验证路径校验 LRU 缓存命中与符号链接逃逸拦截。
func TestMediaCachePathValidationAndSecurityBoundary(t *testing.T) {
	c := newMediaFileCacheWithLimits(16, 1<<20, 256<<10, 8)
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		t.Fatal(err)
	}

	insideFile := filepath.Join(rootDir, "ok.jpg")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.jpg")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	info, err := os.Lstat(insideFile)
	if err != nil {
		t.Fatal(err)
	}
	if !c.withinRootCached(realRoot, insideFile, info) {
		t.Fatal("根目录内常规文件应校验通过")
	}
	// 第二次应直接命中路径校验缓存。
	if !c.withinRootCached(realRoot, insideFile, info) {
		t.Fatal("缓存命中时根目录内常规文件应继续通过")
	}

	// 根目录外文件应拒绝。
	outInfo, err := os.Lstat(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.withinRootCached(realRoot, outsideFile, outInfo) {
		t.Fatal("根目录外文件必须被拒绝")
	}

	// 符号链接逃逸必须拒绝（既在 Lstat 阶段不是常规文件，在 EvalSymlinks 阶段也越界）。
	escapeLink := filepath.Join(rootDir, "escape.jpg")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Skipf("当前系统不支持符号链接: %v", err)
	}
	linkInfo, err := os.Lstat(escapeLink)
	if err != nil {
		t.Fatal(err)
	}
	if linkInfo.Mode().IsRegular() {
		t.Fatal("Lstat 下的符号链接不应被视为普通文件")
	}
	if c.withinRootCached(realRoot, escapeLink, linkInfo) {
		t.Fatal("符号链接逃逸必须被判为越界")
	}

	// 路径校验缓存有界淘汰：写入超过容量(8)个路径后条目数不超上限。
	for i := 0; i < 16; i++ {
		p := filepath.Join(rootDir, fmt.Sprintf("f-%02d.jpg", i))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !c.withinRootCached(realRoot, p, fi) {
			t.Fatalf("文件 %s 应通过校验", p)
		}
	}
	c.pathMu.Lock()
	gotPathEntries := len(c.pathEntries)
	c.pathMu.Unlock()
	if gotPathEntries > 8 {
		t.Fatalf("路径校验 LRU 超过容量上限: got=%d max=8", gotPathEntries)
	}
}

// TestMediaThumbNoLargeOriginalFallback 验证大原图（> 256 KiB）在缩略图未就绪时：
// 1. thumb 路由绝不回退返回完整大图，而是返回 404 + Cache-Control: no-store；
// 2. item 路由仍正常返回完整原图（供预览/灯箱使用）；
// 3. 缩略图生成就绪后，thumb 路由带 ?v= 返回真缩略图字节与 immutable 长缓存，并命中零系统调用快路径。
func TestMediaThumbNoLargeOriginalFallback(t *testing.T) {
	f := newFixture(t)
	largePayload := make([]byte, thumbFallbackMaxOrigBytes+4096)
	copy(largePayload, samplePNG)
	largePath := filepath.Join(f.shelfDir, "large_photo.png")
	if err := os.WriteFile(largePath, largePayload, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReconcileMount(f.shelfUID); err != nil {
		t.Fatalf("扫描大原图失败: %v", err)
	}
	largeItem := f.itemByRel(f.shelfUID, "large_photo.png")
	handler := NewMediaHandler(f.svc)
	serve := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. 缩略图未就绪时，大原图走 thumb 路由必须 404 + no-store，绝不吐出数百 KB/数 MB 原图。
	for _, suffix := range []string{"", "?v=1"} {
		rec := serve("assetry-media://thumb/" + largeItem.UID + suffix)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("大原图无缩略图时 thumb 路由应 404（suffix=%q），实际 %d（len=%d）", suffix, rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("thumb 404 响应应带 no-store，实际 %q", got)
		}
	}

	// 2. item 路由仍正常服务完整大原图。
	rec := serve("assetry-media://item/" + largeItem.UID + "?v=1")
	if rec.Code != http.StatusOK || rec.Body.Len() != len(largePayload) {
		t.Fatalf("item 路由应返回完整大原图: code=%d got=%d want=%d", rec.Code, rec.Body.Len(), len(largePayload))
	}

	// 3. 跑完缩略图任务后，thumb 路由带 ?v= 返回真缩略图 + immutable 长缓存。
	thumbBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 'L', 'A', 'R', 'G', 'E', '5', '1', '2'}
	f.store.SetThumbClient(mediaThumbCacheFakeClient{data: thumbBytes})
	completed := false
	for attempt := 0; attempt < 16 && !completed; attempt++ {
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
		if err := f.store.CompleteThumb(job, res, runErr); err != nil {
			t.Fatalf("完成缩略图任务失败: %v", err)
		}
		if job.ItemID == largeItem.ID {
			completed = true
		}
	}
	if !completed {
		t.Fatalf("未能为大原图生成缩略图")
	}

	// 首次请求读盘并写入 LRU 缓存。
	rec = serve("assetry-media://thumb/" + largeItem.UID + "?v=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("缩略图就绪后应 200，实际 %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("带 ?v= 的就绪缩略图应带 immutable 长缓存，实际 %q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), thumbBytes) {
		t.Fatalf("返回缩略图内容不匹配")
	}

	// 验证零系统调用快路径：直接删掉磁盘上的临时缩略图文件，同一快照版本带 ?v= 仍由内存 LRU 零 syscall 命中。
	ready := f.itemByRel(f.shelfUID, "large_photo.png")
	if ready.ThumbPath == "" {
		t.Fatal("就绪后 ThumbPath 不应为空")
	}
	if err := os.Remove(ready.ThumbPath); err != nil {
		t.Fatalf("删除缩略图测试文件失败: %v", err)
	}
	recFast := serve("assetry-media://thumb/" + largeItem.UID + "?v=2")
	if recFast.Code != http.StatusOK || !bytes.Equal(recFast.Body.Bytes(), thumbBytes) {
		t.Fatalf("带 ?v= 的缓存命中应走零系统调用内存快路径: code=%d len=%d", recFast.Code, recFast.Body.Len())
	}
	// 无 ?v= 请求仍走 Lstat 校验，能立刻感知文件已被删除并返回 404（且大原图不回退）。
	recUnversioned := serve("assetry-media://thumb/" + largeItem.UID)
	if recUnversioned.Code != http.StatusNotFound {
		t.Fatalf("无 ?v= 请求删除文件后应返回 404，实际 %d", recUnversioned.Code)
	}
}

// BenchmarkMediaCache10kThumbScroll 对比 10,000 张 512px 缩略图滚动访问下，
// 新版有界 LRU（24MiB / 2048 项）与旧版整表清空缓存（16MiB / 256 项）的命中率与吞吐。
func BenchmarkMediaCache10kThumbScroll(b *testing.B) {
	const (
		totalThumbs = 10000
		thumbSize   = 24 << 10 // 512px JPEG 约 24 KiB
		windowSize  = 600      // 视口上下回滚热点窗口（约 14 MiB，恰好落在 24 MiB LRU 内）
	)
	payload := bytes.Repeat([]byte{0xAB}, thumbSize)
	keys := make([]string, totalThumbs)
	for i := range keys {
		keys[i] = fmt.Sprintf("/thumbs/%05d.jpg", i)
	}

	b.Run("LRU_24MiB_2048", func(b *testing.B) {
		c := newMediaFileCache()
		var hits, misses int64
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			// 模拟用户滚动：每 4000 次请求向前推进视口基址，在 600 张窗口内高频往返滚动。
			base := ((i / 4000) * 100) % (totalThumbs - windowSize)
			idx := base + (i % windowSize)
			k := keys[idx]
			if _, ok := c.getByVersion(k, int64(idx+1), "/thumbs"); ok {
				hits++
				continue
			}
			misses++
			c.put(k, &mediaCacheEntry{
				dev: 1, ino: uint64(idx + 1), size: thumbSize, mtimeNs: int64(idx + 1),
				modTime: time.Unix(1700000000, 0), contentType: "image/jpeg",
				data: payload, version: int64(idx + 1), allowedRoot: "/thumbs",
			})
		}
		if total := hits + misses; total > 0 {
			b.ReportMetric(float64(hits)*100/float64(total), "hit_%")
		}
	})

	b.Run("LegacyFullWipe_16MiB_256", func(b *testing.B) {
		entries := make(map[string]*mediaCacheEntry, 64)
		var totalBytes int64
		var hits, misses int64
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			base := ((i / 4000) * 100) % (totalThumbs - windowSize)
			idx := base + (i % windowSize)
			k := keys[idx]
			if _, ok := entries[k]; ok {
				hits++
				continue
			}
			misses++
			if len(entries) >= 256 || totalBytes+thumbSize > (16<<20) {
				entries = make(map[string]*mediaCacheEntry, 64)
				totalBytes = 0
			}
			entries[k] = &mediaCacheEntry{data: payload}
			totalBytes += thumbSize
		}
		if total := hits + misses; total > 0 {
			b.ReportMetric(float64(hits)*100/float64(total), "hit_%")
		}
	})
}

// BenchmarkServeMediaVersionedThumbHit 测量热路径带 ?v= 缩略图 HTTP 响应耗时（零文件系统 syscall）。
func BenchmarkServeMediaVersionedThumbHit(b *testing.B) {
	f := newFixture(&testing.T{})
	cover := f.itemByRel(f.shelfUID, "cover.png")
	thumbBytes := bytes.Repeat([]byte{0xFF, 0xD8}, 12<<10) // 24 KiB 模拟 512px JPEG
	f.store.SetThumbClient(mediaThumbCacheFakeClient{data: thumbBytes})
	for attempt := 0; attempt < 8; attempt++ {
		job, ok, err := f.store.NextThumbJob()
		if err != nil || !ok {
			break
		}
		ctx, cancel := f.store.ThumbContext()
		res, runErr := f.store.RunThumbJob(ctx, job)
		cancel()
		_ = f.store.CompleteThumb(job, res, runErr)
	}
	handler := NewMediaHandler(f.svc)
	target := "assetry-media://thumb/" + cover.UID + "?v=2"
	// 预热 LRU 缓存。
	warmRec := httptest.NewRecorder()
	handler.ServeHTTP(warmRec, httptest.NewRequest(http.MethodGet, target, nil))
	if warmRec.Code != http.StatusOK || !strings.Contains(warmRec.Header().Get("Cache-Control"), "immutable") {
		b.Fatalf("预热失败: code=%d cc=%q", warmRec.Code, warmRec.Header().Get("Cache-Control"))
	}

	req := httptest.NewRequest(http.MethodGet, target, nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status: %d", rec.Code)
		}
	}
	_ = context.Background()
}

// TestMediaHandlerSnapshotRouteSecurityAndImmutableCache 验证 assetry-media://snapshot/<sha>
// 的内容读取、immutable 长缓存、非法 SHA 拒绝与符号链接逃逸拦截。
func TestMediaHandlerSnapshotRouteSecurityAndImmutableCache(t *testing.T) {
	f := newFixture(t)
	loc := *f.store.CurrentLocation
	payload := []byte("snapshot-v1-immutable-bytes")
	sha, _, err := libfs.WriteSnapshotBytes(loc, payload)
	if err != nil {
		t.Fatalf("写入快照失败: %v", err)
	}
	handler := NewMediaHandler(f.svc)

	// 1. 合法快照返回 200、精确字节与 immutable 长缓存头。
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "assetry-media://snapshot/"+sha, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("合法快照应返回 200，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("快照响应应带 immutable 缓存头，实际 %q", rec.Header().Get("Cache-Control"))
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("快照正文不一致: got=%q want=%q", rec.Body.Bytes(), payload)
	}

	// 缓存过的同长内容被替换后仍应拒绝，重复提交不得复用坏对象。
	target, _ := libfs.SnapshotFilePath(loc, sha)
	if err := os.WriteFile(target, bytes.Repeat([]byte("x"), len(payload)), 0600); err != nil {
		t.Fatal(err)
	}
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "assetry-media://snapshot/"+sha, nil))
	if badRec.Code != http.StatusNotFound {
		t.Error("损坏后仍返回快照")
	}
	if _, _, err := libfs.WriteSnapshotBytes(loc, payload); err == nil {
		t.Error("重复提交复用了损坏的快照")
	}

	// 2. 非法 SHA / 大写 hex / 路径穿越必须返回 404。
	for _, bad := range []string{
		"not-a-sha",
		strings.ToUpper(sha),
		"../secret",
		strings.Repeat("0", 64),
	} {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "assetry-media://snapshot/"+bad, nil))
		if r.Code != http.StatusNotFound {
			t.Fatalf("非法/缺失快照 %q 应返回 404，实际 %d", bad, r.Code)
		}
	}

	// 3. 快照目录内的符号链接（指向库外文件）必须被拒绝。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeSHA := strings.Repeat("a", 64)
	fakePath, ok := libfs.SnapshotFilePath(loc, fakeSHA)
	if !ok {
		t.Fatal("生成测试快照路径失败")
	}
	if err := os.MkdirAll(filepath.Dir(fakePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, fakePath); err != nil {
		t.Skipf("当前系统不支持符号链接: %v", err)
	}
	symRec := httptest.NewRecorder()
	handler.ServeHTTP(symRec, httptest.NewRequest(http.MethodGet, "assetry-media://snapshot/"+fakeSHA, nil))
	if symRec.Code != http.StatusNotFound {
		t.Fatalf("符号链接快照必须返回 404，实际 %d", symRec.Code)
	}
}
