package facade

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/model"
)

func TestCopyRefAssetLocalFileAndFallbacks(t *testing.T) {
	f := newFixture(t)
	shot := f.itemByRel(f.shelfUID, "prompt-shot.png")
	shotAbs := f.store.ItemAbsPath(shot)

	linkItem, err := f.store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       "https://example.com/asset",
		Title:     "官网链接",
		SourceURL: "https://example.com/asset",
	})
	if err != nil {
		t.Fatalf("IngestExternalClip link: %v", err)
	}

	var copiedFiles []struct {
		path string
		kind model.AssetKind
	}
	var fileErr error
	f.svc.sys.ClipboardFileWriter = func(path string, kind model.AssetKind) error {
		if fileErr != nil {
			return fileErr
		}
		copiedFiles = append(copiedFiles, struct {
			path string
			kind model.AssetKind
		}{path: path, kind: kind})
		return nil
	}

	// 1. 本地文件走 ClipboardFileWriter，不覆写纯文本剪贴板
	resp, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: shot.ID, Kind: "asset"})
	if err != nil {
		t.Fatalf("CopyRef local asset failed: %v", err)
	}
	if resp.Text != shotAbs {
		t.Fatalf("resp.Text = %q, want %q", resp.Text, shotAbs)
	}
	if len(copiedFiles) != 1 || copiedFiles[0].path != shotAbs || copiedFiles[0].kind != model.AssetKindImage {
		t.Fatalf("unexpected copiedFiles: %+v", copiedFiles)
	}
	if len(f.copied) != 0 {
		t.Fatalf("local asset copy should not invoke text ClipboardWriter, got %+v", f.copied)
	}

	// 2. 纯链接条目（无本地文件）回退走 ClipboardWriter
	linkResp, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: linkItem.ID, Kind: "asset"})
	if err != nil {
		t.Fatalf("CopyRef web link asset failed: %v", err)
	}
	if linkResp.Text != linkItem.SourceURL || len(f.copied) != 1 || f.copied[0] != linkItem.SourceURL {
		t.Fatalf("expected fallback text %q, resp=%q copied=%+v", linkItem.SourceURL, linkResp.Text, f.copied)
	}

	// 3. ClipboardFileWriter 报错透传
	fileErr = errors.New("模拟剪贴板异常")
	if _, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: shot.ID, Kind: "asset"}); err == nil || !strings.Contains(err.Error(), "模拟剪贴板异常") {
		t.Fatalf("expected wrapped file clipboard error, got %v", err)
	}

	// 4. WriteAssetToClipboard 对空路径、不存在文件与目录返回清晰错误
	if err := WriteAssetToClipboard("", model.AssetKindImage); err == nil {
		t.Fatal("empty path should fail")
	}
	if err := WriteAssetToClipboard(filepath.Join(t.TempDir(), "missing.png"), model.AssetKindImage); err == nil {
		t.Fatal("missing file should fail")
	}
	if err := WriteAssetToClipboard(t.TempDir(), model.AssetKindImage); err == nil {
		t.Fatal("directory path should fail")
	}
}

func TestReadImageAsPNG(t *testing.T) {
	dir := t.TempDir()
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.Set(1, 1, color.RGBA{R: 200, G: 80, B: 40, A: 255})

	pngPath := filepath.Join(dir, "direct.png")
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	gotPNG, err := readImageAsPNG(pngPath)
	if err != nil || !bytes.Equal(gotPNG, pngBuf.Bytes()) {
		t.Fatalf("direct png mismatch: err=%v len=%d", err, len(gotPNG))
	}

	jpgPath := filepath.Join(dir, "photo.jpg")
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, jpgBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	converted, err := readImageAsPNG(jpgPath)
	if err != nil {
		t.Fatalf("jpeg to png failed: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(converted))
	if err != nil || decoded.Bounds() != src.Bounds() {
		t.Fatalf("decoded converted png mismatch: err=%v bounds=%v", err, decoded.Bounds())
	}
}
