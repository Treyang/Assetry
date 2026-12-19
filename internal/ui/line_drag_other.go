//go:build !darwin || ios

package appui

import "github.com/egoist/mygo"

func beginTendederoDragActive() bool { return false }

// 非 macOS 平台返回 false，自动回落至 mygo 跨平台 transfer.Data 拖拽。
func beginTendederoFileDrag(w *mygo.Window, filePath, previewImgPath string, cardW, cardH float32, onEnd func(op uint)) bool {
	return false
}
