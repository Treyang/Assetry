package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// DistFS 返回内嵌的 Vue 前端构建产物根目录文件系统（对应 frontend/dist）。
func DistFS() (fs.FS, error) { return fs.Sub(distFS, "dist") }

// PondFS 仅向内置扩展提供主窗共用的颜色、排版令牌和离线字体。
//
//go:embed src/styles/ds/colors.css src/styles/ds/tokens.css src/styles/ds/fonts.css src/assets/fonts/*.woff2
var PondFS embed.FS
