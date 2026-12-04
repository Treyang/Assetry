package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
	"fmt"
	"strings"
)

// ClipboardPayload 描述一次剪贴板（或拖放）读取到的全部可用内容。
type ClipboardPayload struct {
	// Text 是纯文本或网页链接。
	Text string
	// FilePaths 是剪贴板里的本地文件路径（Finder 复制文件时给出）。
	FilePaths []string
	// ImageBytes 是只有图片字节、没有本地路径时的原始数据（截图粘贴）。
	ImageBytes []byte
	// ImageExt 是 ImageBytes 的扩展名（如 ".png"；为空时按文件头嗅探）。
	ImageExt string
}

// IngestClipboard 按「文件路径 → 图片字节 → 文本/链接」的优先级收容剪贴板内容。
func (s *LibraryStore) IngestClipboard(payload ClipboardPayload, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	if len(payload.FilePaths) > 0 {
		if created := s.IngestFiles(payload.FilePaths, fromNotch); len(created) > 0 {
			cp := created[0]
			return &cp
		}
		if len(payload.ImageBytes) == 0 && strings.TrimSpace(payload.Text) == "" {
			return nil
		}
	}
	if len(payload.ImageBytes) > 0 {
		return s.IngestImageBytes(payload.ImageBytes, payload.ImageExt, fromNotch)
	}
	if strings.TrimSpace(payload.Text) != "" {
		return s.IngestTextOrURL(payload.Text, fromNotch)
	}

	msg := "剪贴板里现在没有可收容的图片、文字或链接"
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, msg)
	} else {
		s.notifyMain(model.NoticeInfo, msg)
	}
	return nil
}

// IngestImageBytes 把剪贴板/拖放的图片字节直接写入库内 files/（不落系统临时目录）。
// 文件名用毫秒时间戳，同一毫秒多次粘贴靠冲突后缀全部保留。
// 这是「在当前协程顺序执行三段式」的兼容组合入口：生产 UI 必须改用 BeginImageBytesIngest + RunIngestJob。
func (s *LibraryStore) IngestImageBytes(data []byte, ext string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	notifyInfo := func(msg string) {
		if fromNotch {
			s.notifyNotch(model.NoticeInfo, msg)
		} else {
			s.notifyMain(model.NoticeInfo, msg)
		}
	}
	if len(data) == 0 {
		notifyInfo("剪贴板图片内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		notifyInfo("剪贴板图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
		return nil
	}
	_, job, err := s.BeginImageBytesIngest(data, normalizedExt, fromNotch)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	item, created, err := s.runIngestJobSync(job)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	if !created {
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, "已收容："+item.Title)
	}
	return &item
}
