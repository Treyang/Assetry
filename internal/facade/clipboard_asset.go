package facade

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

const maxClipboardImageBytes = 64 << 20 // 64 MiB

var pngMagicHeader = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

// WriteAssetToClipboard 将本地资产文件写入系统剪贴板：
// 同时提供原生文件引用（FileList/URIList），图片类资产额外附带 PNG 图像数据，
// 以兼顾访达粘贴文件与聊天/文档/设计软件直接 ⌘V 粘贴图片。
func WriteAssetToClipboard(path string, kind model.AssetKind) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("资产路径为空")
	}
	cleanPath, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("解析资产路径失败: %w", err)
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("读取资产文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("资产路径不是普通文件: %s", cleanPath)
	}

	slashPath := filepath.ToSlash(cleanPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	fileURL := (&url.URL{Scheme: "file", Path: slashPath}).String()
	reps := []transfer.Representation{
		transfer.Bytes(transfer.FileList, []byte(fileURL)),
		transfer.Bytes(transfer.URIList, []byte(fileURL)),
	}
	if isClipboardImageAsset(cleanPath, kind) && info.Size() > 0 && info.Size() <= maxClipboardImageBytes {
		if pngData, err := readImageAsPNG(cleanPath); err == nil && len(pngData) > 0 {
			reps = append(reps, transfer.Bytes(transfer.PNG, pngData))
		}
	}
	return mygo.Clipboard.Write(transfer.New(transfer.NewItem(reps...)))
}

func isClipboardImageAsset(path string, kind model.AssetKind) bool {
	if kind == model.AssetKindImage {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

func readImageAsPNG(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) >= len(pngMagicHeader) && bytes.Equal(raw[:len(pngMagicHeader)], pngMagicHeader) {
		return raw, nil
	}
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		var out bytes.Buffer
		if err := png.Encode(&out, img); err == nil {
			return out.Bytes(), nil
		}
	}
	if runtime.GOOS == "darwin" {
		return convertImageToPNGWithSips(path)
	}
	return nil, image.ErrFormat
}

func convertImageToPNGWithSips(path string) ([]byte, error) {
	tmp, err := os.CreateTemp("", "assetry-clip-*.png")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sips", "-s", "format", "png", path, "--out", tmpPath)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	converted, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}
	if len(converted) < len(pngMagicHeader) || !bytes.Equal(converted[:len(pngMagicHeader)], pngMagicHeader) {
		return nil, errors.New("sips 输出非有效 PNG")
	}
	return converted, nil
}
