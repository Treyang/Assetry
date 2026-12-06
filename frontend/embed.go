package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// DistFS 返回内嵌的 Vue 前端构建产物根目录文件系统（对应 frontend/dist）。
func DistFS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
