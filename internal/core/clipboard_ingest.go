package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
	"fmt"
	"strings"
)

type ClipboardPayload struct {
	Text       string
	FilePaths  []string
	ImageBytes []byte
	ImageExt   string
}

// IngestClipboard 按「文件路径 → 图片字节 → 文本/链接」优先级收容剪贴板内容。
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
	s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板里现在没有可收容的图片、文字或链接")
	return nil
}

// IngestImageBytes 同步兼容入口（生产 UI 请走 BeginImageBytesIngest + RunIngestJob 异步三段式）。
func (s *LibraryStore) IngestImageBytes(data []byte, ext string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	if len(data) == 0 {
		s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板图片内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	normalizedExt, ok := ingest.NormalizeImageExt(ext, data)
	if !ok {
		s.notifyChannel(fromNotch, model.NoticeInfo, "剪贴板图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片")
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
