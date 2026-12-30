package facade

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestBlenderPreview(t *testing.T) {
	w := httptest.NewRecorder()
	serveBlend(w, httptest.NewRequest("GET", "/item/x?preview=blend", nil), "unrelated.txt")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	if source := os.Getenv("ASSETRY_TEST_BLEND"); source != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		t.Setenv("HOME", t.TempDir())
		started := time.Now()
		data, err := cachedBlend(ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		if string(data[:4]) != "glTF" {
			t.Fatal("缺少 GLB 文件头")
		}
		t.Logf("首次导出 %d 字节，耗时 %s", len(data), time.Since(started))
		started = time.Now()
		hit, err := cachedBlend(ctx, source)
		if err != nil || !bytes.Equal(hit, data) {
			t.Fatal("再次读取模型与原始转换结果不一致", err)
		}
		t.Logf("再次读取并校验 %s", time.Since(started))
	}
}

func TestBlendCacheIdentity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	source := home + "/model.blend"
	if err := os.WriteFile(source, []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := blendCachePath(source)
	if err != nil || file == "" {
		t.Fatal(file, err)
	}
	glb := []byte("glTF\x02\x00\x00\x00\x14\x00\x00\x00abcdefgh")
	if err = saveBlendCache(file, glb); err != nil {
		t.Fatal(err)
	}
	if got, err := cachedBlend(context.Background(), source); err != nil || string(got) != string(glb) {
		t.Fatal(err)
	}
	if err = os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if next, err := blendCachePath(source); err != nil || next == file {
		t.Fatal("文件变动未失效")
	}
	if err = os.WriteFile(file, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readGLB(file); err == nil {
		t.Fatal("不应读取损坏的缓存")
	}
}
