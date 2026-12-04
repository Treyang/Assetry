package core

import "assetry/internal/core/model"

// SetNotifier 注入通知接收者；传 nil 恢复空实现。
func (s *LibraryStore) SetNotifier(n model.Notifier) {
	if s == nil {
		return
	}
	if n == nil {
		s.notifier = model.NoopNotifier{}
		return
	}
	s.notifier = n
}

// notify 安全地发出一条通知；未初始化或未注入时静默丢弃。
func (s *LibraryStore) notify(channel model.NoticeChannel, kind model.NoticeKind, text string) {
	if s == nil || s.notifier == nil {
		return
	}
	s.notifier.Notice(model.Notice{Channel: channel, Kind: kind, Text: text})
}

// notifyMain 向主窗提示条发送通知。
func (s *LibraryStore) notifyMain(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelMain, kind, text)
}

// notifyNotch 向顶部悬浮操作盘发送通知。
func (s *LibraryStore) notifyNotch(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelNotch, kind, text)
}
