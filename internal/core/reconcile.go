package core

import (
	"errors"
	"fmt"
)

// errLibraryOffline 标记对账时库根目录不可达（如外接盘拔出）。
var errLibraryOffline = errors.New("库根目录不可达，已进入库离线只读态")

// ReconcileResult 汇总一次对账的变更计数，供 UI 横幅/日志展示。
type ReconcileResult struct {
	Added    int // 新发现的 in_place 文件
	Missing  int // 本次新标记为缺失的条目
	Restored int // 本次从缺失恢复为存在的条目
	Renamed  int // 识别为改名（同 inode，旧路径消失新路径出现）的条目
	Updated  int // size/mtime 变化需要重排 OCR/缩略图的条目
}

// Reconcile 对库根目录做一次基于 stat 的对账：不算哈希。
// 触发：库打开时后台执行一次 + UI「重新扫描」手动触发。
// 库根不可达时设置 s.IsLibraryDisconnected=true、保留现有记录不清表，并返回 errLibraryOffline；
// 根恢复可达时清除该标志。只在主线程调用（结果写库前的文件系统扫描可在后台 goroutine 做，
// 但落库复用既有 win.Update → 主线程写入模式，禁止跨线程直接改 baseItems）。
func (s *LibraryStore) Reconcile() (ReconcileResult, error) {
	return ReconcileResult{}, fmt.Errorf("Reconcile: 未实现（S5 槽位 E 待实现）")
}
