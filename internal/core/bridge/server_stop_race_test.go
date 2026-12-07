package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

// TestP1StopBeforeStartPreventsPortLeak 回归验证 P1 #8：
// Stop 先于 Start 调用时，Start 必须立刻拒绝且不写出 runtime port 文件。
func TestP1StopBeforeStartPreventsPortLeak(t *testing.T) {
	dir := t.TempDir()
	rtPath := filepath.Join(dir, "bridge-runtime.json")
	srv, err := New(Options{
		Port:            -1,
		PairingPath:     filepath.Join(dir, "pairings.json"),
		RuntimePortPath: rtPath,
		Backend:         &fakeBackend{},
		Approver:        &fakeApprover{},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Stop()
	if err := srv.Start(); err == nil {
		t.Fatal("Stop 之后 Start 必须返回错误")
	}
	if _, statErr := os.Stat(rtPath); !os.IsNotExist(statErr) {
		t.Fatalf("Stop 后不应写出 runtime port 文件: %v", statErr)
	}
}

// TestP1SniffImageExtWebPAndRejectHTML 回归验证 P1 #9：
// 合法 WebP 魔数被准确识别，HTML 错误页即使伪装成 image/png 也被拒绝。
func TestP1SniffImageExtWebPAndRejectHTML(t *testing.T) {
	webp := []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00")
	if got := sniffImageExt(webp); got != ".webp" {
		t.Fatalf("WebP 魔数识别失败: got %q", got)
	}
	html := []byte("<!doctype html><html><body>403 Forbidden</body></html>")
	if sniffImageExt(html) != "" || !looksLikeTextOrHTML(html) {
		t.Fatalf("HTML 错误页未被拦截")
	}
}
