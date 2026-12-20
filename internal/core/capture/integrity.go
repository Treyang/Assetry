package capture

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	pngIENDTrailer     = []byte{0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82}
	waitStableDeadline = 30 * time.Second
	waitStableBackoffs = []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond, 2400 * time.Millisecond, 5 * time.Second}
)

func VerifyFileComplete(path string) (bool, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("读取文件状态失败: %w", err)
	}
	ext, size := strings.ToLower(filepath.Ext(path)), info.Size()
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
		return size > 0, cmp.Or(strings.TrimPrefix(ext, "."), "other"), nil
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
	buf := make([]byte, len(trailer))
	_, err = f.ReadAt(buf, size-int64(len(trailer)))
	return err == nil && bytes.Equal(buf, trailer)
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
	var hdr [12]byte
	_, err = io.ReadFull(f, hdr[:])
	return err == nil && string(hdr[:4]) == "RIFF" && string(hdr[8:12]) == "WEBP" && int64(binary.LittleEndian.Uint32(hdr[4:8]))+8 == size
}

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
	var hdr [8]byte
	hasMoov := false
	for offset < size {
		if _, err := f.ReadAt(hdr[:], offset); err != nil {
			return false
		}
		boxLen, boxType := int64(binary.BigEndian.Uint32(hdr[:4])), string(hdr[4:8])
		if boxLen == 1 {
			var large [8]byte
			if size-offset < 16 || func() error { _, e := f.ReadAt(large[:], offset+8); return e }() != nil {
				return false
			}
			boxLen = int64(binary.BigEndian.Uint64(large[:]))
			if boxLen < 16 {
				return false
			}
		} else if boxLen == 0 {
			boxLen = size - offset
		}
		if boxLen < 8 || offset+boxLen > size {
			return false
		}
		hasMoov = hasMoov || boxType == "moov"
		offset += boxLen
	}
	return offset == size && (!requireMoov || hasMoov)
}

func WaitFileStable(ctx context.Context, path string, stableWindow time.Duration) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stableWindow <= 0 {
		stableWindow = 300 * time.Millisecond
	}
	deadline, idx, lastFmt := time.Now().Add(waitStableDeadline), 0, ""
	for {
		complete, format, err := checkStableOnce(ctx, path, stableWindow)
		if format != "" {
			lastFmt = format
		}
		if err != nil || complete {
			return complete, lastFmt, err
		}
		delay := min(waitStableBackoffs[min(idx, len(waitStableBackoffs)-1)], time.Until(deadline))
		idx++
		if delay <= 0 {
			return false, lastFmt, nil
		}
		select {
		case <-ctx.Done():
			return false, lastFmt, ctx.Err()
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
	return complete && first.Size() == second.Size() && first.ModTime().Equal(second.ModTime()), format, verr
}
