package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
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
func (s *LibraryStore) IngestClipboard(payload ClipboardPayload, fromNotch bool) *AssetItem {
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
		s.NotchStatusHint = msg
	} else {
		s.MainBannerToast = msg
	}
	return nil
}

// IngestImageBytes 把剪贴板/拖放的图片字节直接写入库内 files/（不落系统临时目录）。
// 文件名用毫秒时间戳，同一毫秒多次粘贴靠冲突后缀全部保留。
func (s *LibraryStore) IngestImageBytes(data []byte, ext string, fromNotch bool) *AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	if len(data) == 0 {
		msg := "剪贴板图片内容为空，未创建空白卡片"
		if fromNotch {
			s.NotchStatusHint = msg
		} else {
			s.MainBannerToast = msg
		}
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新图片（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	normalizedExt, ok := normalizeImageExt(ext, data)
	if !ok {
		msg := "剪贴板图片格式无法识别（仅支持 PNG / JPEG / GIF / TIFF 数据），未创建卡片"
		if fromNotch {
			s.NotchStatusHint = msg
		} else {
			s.MainBannerToast = msg
		}
		return nil
	}

	loc := *s.CurrentLocation
	rawName := fmt.Sprintf("剪贴板-%s%s", s.nowFn().Format("20060102-150405.000"), normalizedExt)
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("paste-%d.tmp", s.nowFn().UnixNano()))
	if err := writeBytesToTemp(data, tmpPath); err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	targetName, err := placeStagedFile(loc, tmpPath, rawName)
	if err != nil {
		s.reportStoreError(removeResidual(tmpPath, err), fromNotch)
		return nil
	}
	targetPath := filepath.Join(loc.FilesDirPath(), targetName)

	info, err := os.Stat(targetPath)
	if err != nil {
		s.reportStoreError(removeResidual(targetPath, fmt.Errorf("读取刚写入的图片失败: %w", err)), fromNotch)
		return nil
	}
	title := strings.TrimSuffix(targetName, filepath.Ext(targetName))
	item, err := s.buildFileItemForDB(targetPath, targetName, normalizedExt, AssetKindImage, title, info)
	if err != nil {
		s.reportStoreError(removeResidual(targetPath, err), fromNotch)
		return nil
	}
	sum := sha256.Sum256(data)
	rec := itemRecordFor(item, "managed", filepath.ToSlash(filepath.Join("files", targetName)), title, normalizedExt, info, "", "", "")
	rec.sha256 = hex.EncodeToString(sum[:])

	saved, err := s.insertItemRecord(rec)
	if err != nil {
		// 数据库写入失败：清理刚落盘的图片副本，不留孤儿文件，也绝不伪造成功
		s.reportStoreError(removeResidual(targetPath, err), fromNotch)
		return nil
	}

	if s.AnomalyMode == AnomalyEmptyLibrary {
		s.AnomalyMode = AnomalyNone
	}
	s.SelectedItemID = saved.ID
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}
	if fromNotch {
		s.IsNotchQuickTextOpen = false
		s.NotchStatusHint = ""
		s.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: saved.ID}
	} else {
		s.MainBannerToast = "已收容：" + saved.Title
	}
	return &saved
}

// normalizeImageExt 按文件头嗅探图片扩展名；无法识别时返回 false，绝不凭空造卡片。
func normalizeImageExt(providedExt string, data []byte) (string, bool) {
	switch {
	case len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return ".png", true
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg", true
	case len(data) >= 4 && string(data[0:4]) == "GIF8":
		return ".gif", true
	case len(data) >= 4 && (string(data[0:4]) == "II\x2a\x00" || string(data[0:4]) == "MM\x00\x2a"):
		return ".tiff", true
	}
	clean := strings.ToLower(strings.TrimSpace(providedExt))
	if !strings.HasPrefix(clean, ".") {
		clean = "." + clean
	}
	if AssetKindFromFileExt(clean) == AssetKindImage {
		return clean, true
	}
	return "", false
}
