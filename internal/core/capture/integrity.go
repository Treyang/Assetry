package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 文件尾字节完整性校验（纯函数思路）：截屏/录屏落盘是分块写入，尾标记齐全才算写完。
// 未完整时由 WaitFileStable 退避重试，超时仍未完整由调用方按普通文件入库并标待重建缩略图，不静默吞错。

var pngIENDTrailer = []byte{0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82}

// VerifyFileComplete 按扩展名校验文件尾部完整性；返回 (完整?, 格式名, 错误)。
// 其他普通格式非空即视为完整；空文件恒不完整。
func VerifyFileComplete(path string) (bool, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("读取文件状态失败: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	size := info.Size()
	switch ext {
	case ".png":
		return verifyTail(path, size, pngIENDTrailer), "png", nil
	case ".jpg", ".jpeg":
		return verifyTail(path, size, []byte{0xFF, 0xD9}), "jpeg", nil
	case ".gif":
		return verifyTail(path, size, []byte{0x3B}), "gif", nil
	case ".webp":
		return verifyWebP(path, size), "webp", nil
	case ".heic", ".heif":
		return verifyISOBoxFile(path, size, false), "heic", nil
	case ".mov":
		return verifyISOBoxFile(path, size, true), "mov", nil
	case ".mp4", ".m4v":
		return verifyISOBoxFile(path, size, true), "mp4", nil
	default:
		format := strings.TrimPrefix(ext, ".")
		if format == "" {
			format = "other"
		}
		return size > 0, format, nil
	}
}

func verifyTail(path string, size int64, trailer []byte) bool {
	if size < int64(len(trailer)) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := f.Seek(size-int64(len(trailer)), io.SeekStart); err != nil {
		return false
	}
	buf := make([]byte, len(trailer))
	if _, err := io.ReadFull(f, buf); err != nil {
		return false
	}
	return bytes.Equal(buf, trailer)
}

func verifyWebP(path string, size int64) bool {
	if size < 12 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, 12)
	if _, err := io.ReadFull(f, header); err != nil {
		return false
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WEBP" {
		return false
	}
	declared := int64(binary.LittleEndian.Uint32(header[4:8]))
	return declared+8 == size
}

// verifyISOBoxFile 遍历 ISO BMFF 顶层 box，总和须精确等于文件大小；
// 视频类（requireMoov）必须包含 moov box。支持 32 位长度、64 位 largesize 与 0 长（至文件末，须在末尾）。
func verifyISOBoxFile(path string, size int64, requireMoov bool) bool {
	if size <= 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var offset int64
	hasMoov := false
	for offset < size {
		header := make([]byte, 8)
		if _, err := f.ReadAt(header, offset); err != nil {
			return false
		}
		boxLen32 := int64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		var boxLen int64
		switch boxLen32 {
		case 1: // 64 位 largesize 紧随其后
			if size-offset < 16 {
				return false
			}
			large := make([]byte, 8)
			if _, err := f.ReadAt(large, offset+8); err != nil {
				return false
			}
			boxLen = int64(binary.BigEndian.Uint64(large))
			if boxLen < 16 {
				return false
			}
		case 0: // 长度 0 表示延伸到文件末尾，仅当本框即末框时合法
			boxLen = size - offset
			if boxLen < 8 {
				return false
			}
		default:
			boxLen = boxLen32
			if boxLen < 8 {
				return false
			}
		}
		if offset+boxLen > size {
			return false
		}
		if boxType == "moov" {
			hasMoov = true
		}
		offset += boxLen
	}
	if offset != size {
		return false
	}
	if requireMoov && !hasMoov {
		return false
	}
	return true
}

// 稳定窗口与退避参数（包变量便于同包单测缩短等待，生产保持规格值）。
var (
	waitStableDeadline = 30 * time.Second
	waitStableBackoffs = []time.Duration{
		300 * time.Millisecond,
		600 * time.Millisecond,
		1200 * time.Millisecond,
		2400 * time.Millisecond,
		5 * time.Second,
	}
)

// WaitFileStable 先双 stat（间隔 stableWindow）确认大小与修改时间不再变化，再跑尾字节校验；
// 未通过时按 300ms/600ms/1.2s/2.4s/5s 退避重试，总上限 30s。超时返回 (false, 格式, nil)，
// 由调用方按普通文件入库并标待重建缩略图；上下文取消或文件不可读返回错误。
func WaitFileStable(ctx context.Context, path string, stableWindow time.Duration) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stableWindow <= 0 {
		stableWindow = 300 * time.Millisecond
	}
	deadline := time.Now().Add(waitStableDeadline)
	backoffIdx := 0
	var lastFormat string
	for {
		complete, format, err := checkStableOnce(ctx, path, stableWindow)
		if format != "" {
			lastFormat = format
		}
		if err != nil {
			return false, lastFormat, err
		}
		if complete {
			return true, format, nil
		}
		now := time.Now()
		if !now.Before(deadline) {
			return false, lastFormat, nil
		}
		delay := waitStableBackoffs[min(backoffIdx, len(waitStableBackoffs)-1)]
		backoffIdx++
		if remain := time.Until(deadline); delay > remain {
			delay = remain
		}
		if delay <= 0 {
			return false, lastFormat, nil
		}
		select {
		case <-ctx.Done():
			return false, lastFormat, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func checkStableOnce(ctx context.Context, path string, stableWindow time.Duration) (bool, string, error) {
	first, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("等待文件稳定时读取状态失败: %w", err)
	}
	select {
	case <-ctx.Done():
		return false, "", ctx.Err()
	case <-time.After(stableWindow):
	}
	second, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("等待文件稳定时读取状态失败: %w", err)
	}
	complete, format, verr := VerifyFileComplete(path)
	if verr != nil {
		return false, format, verr
	}
	stable := first.Size() == second.Size() && first.ModTime().Equal(second.ModTime())
	return stable && complete, format, nil
}
