package facade

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	blendLimit     = 64 << 20
	blenderProfile = `(version 1)
(allow default)
(deny network-outbound network-inbound (remote ip "*:*"))
(deny file-write*)
(allow file-write* (subpath (param "TEMP")) (literal "/dev/null"))
(deny file-read-data (subpath "/Users") (subpath "/Volumes") (subpath "/private/var/folders") (subpath "/private/tmp"))
(allow file-read-data (subpath (param "TEMP")) (literal (param "SOURCE")))`
	exportScene = `import bpy, os
result=bpy.ops.export_scene.gltf(filepath=os.path.join(os.environ['HOME'],'preview.glb'), export_format='GLB',use_visible=True,export_animations=False,export_skins=False,export_morph=False,export_extras=False,export_apply=True,export_materials='EXPORT',export_image_format='JPEG',export_jpeg_quality=80)
if 'FINISHED' not in result: raise RuntimeError('场景导出失败')
os._exit(0)`
)

var blenderSlot = make(chan struct{}, 1)

func renderBlend(ctx context.Context, source string) ([]byte, error) {
	const blender = "/Applications/Blender.app/Contents/MacOS/Blender"
	if runtime.GOOS != "darwin" {
		return nil, errors.New("当前仅支持 macOS 上的 Blender")
	}
	if _, err := os.Stat(blender); err != nil {
		return nil, errors.New("未找到应用程序目录中的 Blender")
	}
	info, err := os.Stat(source)
	if err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(source), ".blend") {
		return nil, errors.New("无法读取 Blender 文件")
	}
	if info.Size() > 512<<20 {
		return nil, errors.New("Blender 文件超过 512 MiB 预览上限")
	}
	dir, err := os.MkdirTemp("", "assetry-model-")
	if err != nil {
		return nil, errors.New("无法创建模型预览目录")
	}
	defer os.RemoveAll(dir)
	tmp, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, errors.New("无法解析模型预览目录")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "TEMP="+tmp, "-D", "SOURCE="+source, "-p", blenderProfile, blender, "--background", "--factory-startup", "--disable-autoexec", "--offline-mode", "--threads", "4", source, "--python-exit-code", "1", "--python-expr", exportScene)
	cmd.Dir, cmd.Env = tmp, []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	if err = cmd.Run(); err != nil {
		return nil, errors.New(pick(ctx.Err() != nil, "模型预览取消或超时", "Blender 无法导出场景，请检查版本或文件"))
	}
	return readGLB(filepath.Join(tmp, "preview.glb"))
}
func serveBlend(w http.ResponseWriter, r *http.Request, source string) {
	if !strings.EqualFold(filepath.Ext(source), ".blend") || r.Method != http.MethodGet {
		writeMediaNotFound(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	data, err := cachedBlend(ctx, source)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "model/gltf-binary")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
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
		if len(e.Name()) == 68 && strings.HasSuffix(e.Name(), ".glb") && strings.Trim(e.Name()[:64], "0123456789abcdef") == "" {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				files = append(files, fi)
			}
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	var total int64
	for _, fi := range files {
		if total += fi.Size(); total > 256<<20 {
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
			when(os.Chtimes(file, now, now) != nil, func() { log.Print("无法更新模型预览缓存时间") })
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
	when(file != "" && ctx.Err() == nil && saveBlendCache(file, data) != nil, func() { log.Print("模型缓存不可写，仍可查看本次结果") })
	return data, nil
}
