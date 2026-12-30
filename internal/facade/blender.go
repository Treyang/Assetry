package facade

import (
	"context"

	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 只读原文件与内嵌资源。工作目录、偏好和导出结果都在私有临时目录。
const blenderProfile = `(version 1)
(allow default)
(deny network-outbound network-inbound (remote ip "*:*"))
(deny file-write*)
(allow file-write* (subpath (param "TEMP")) (literal "/dev/null"))
(deny file-read-data (subpath "/Users") (subpath "/Volumes") (subpath "/private/var/folders") (subpath "/private/tmp"))
(allow file-read-data (subpath (param "TEMP")) (literal (param "SOURCE")))`

const exportScene = `import bpy, os
result=bpy.ops.export_scene.gltf(filepath=os.path.join(os.environ['HOME'],'preview.glb'), export_format='GLB',use_visible=True,export_animations=False,export_skins=False,export_morph=False,export_extras=False,export_apply=True,export_materials='EXPORT',export_image_format='JPEG',export_jpeg_quality=80)
if 'FINISHED' not in result: raise RuntimeError('场景导出失败')
# 导出器同步关闭文件后直接结束一次性进程，避免后台模式释放纹理时崩溃。
os._exit(0)`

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
	cmd.Dir = tmp
	cmd.Env = []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("模型预览取消或超时")
		}
		return nil, errors.New("Blender 无法导出场景，请检查版本或文件")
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
