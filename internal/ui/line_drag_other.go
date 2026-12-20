//go:build !darwin || ios

package appui

import "github.com/egoist/mygo"

func beginTendederoDragActive() bool { return false }
func beginTendederoFileDrag(*mygo.Window, string, string, float32, float32, func(uint)) bool {
	return false
}
