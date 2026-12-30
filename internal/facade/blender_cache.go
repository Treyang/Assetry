package facade

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const blendLimit = 64 << 20

// 使用文件身份、实际修改时间和导出参数，避免应用重启后复用相同的内存版本号。
func blendCachePath(source string) (string, error) {
	fi, err := os.Lstat(source)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 512<<20 {
		return "", errors.New("模型原件不可用或超过 512 MiB")
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", nil
	}
	var dev, ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		dev, ino = uint64(st.Dev), st.Ino
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d:%d:%d", exportScene, source, dev, ino, fi.Size(), fi.ModTime().UnixNano())))
	return filepath.Join(dir, "assetry", "blend", fmt.Sprintf("%x.glb", key)), nil
}

func readGLB(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > blendLimit {
		return nil, errors.New("未生成模型或预览超过 64 MiB")
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) < 20 || string(data[:4]) != "glTF" || binary.LittleEndian.Uint32(data[4:8]) != 2 || int(binary.LittleEndian.Uint32(data[8:12])) != len(data) {
		return nil, errors.New("模型预览数据不完整")
	}
	return data, nil
}

// 仅管理自己生成的派生文件，按近期访问保留至多 256 MiB。
func saveBlendCache(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(data)
	if err = errors.Join(werr, tmp.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	for _, e := range entries {
		if len(e.Name()) != 68 || !strings.HasSuffix(e.Name(), ".glb") || strings.Trim(e.Name()[:64], "0123456789abcdef") != "" {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			files = append(files, fi)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	var total int64
	for _, fi := range files {
		total += fi.Size()
		if total > 256<<20 {
			if err := os.Remove(filepath.Join(dir, fi.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func cachedBlend(ctx context.Context, source string) ([]byte, error) {
	file, err := blendCachePath(source)
	if err != nil {
		return nil, err
	}
	if file != "" {
		if data, err := readGLB(file); err == nil {
			now := time.Now()
			if err := os.Chtimes(file, now, now); err != nil {
				log.Print("无法更新模型预览缓存时间")
			}
			return data, nil
		}
	}
	select {
	case blenderSlot <- struct{}{}:
		defer func() { <-blenderSlot }()
	case <-ctx.Done():
		return nil, errors.New("模型等待超时")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// 可能在排队期间已有另一个视图完成转换。
	if file != "" {
		if data, err := readGLB(file); err == nil {
			return data, nil
		}
	}
	data, err := renderBlend(ctx, source)
	if err != nil {
		return nil, err
	}
	if current, err := blendCachePath(source); err != nil || file != current {
		return nil, errors.New("模型在加载期间发生变动，请重新打开")
	}
	if file != "" && ctx.Err() == nil {
		if err := saveBlendCache(file, data); err != nil {
			log.Print("模型缓存不可写，仍可查看本次结果")
		}
	}
	return data, nil
}
