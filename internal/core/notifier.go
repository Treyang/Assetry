package core

import "assetry/internal/core/model"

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

func (s *LibraryStore) notify(channel model.NoticeChannel, kind model.NoticeKind, text string) {
	if s != nil && s.notifier != nil {
		s.notifier.Notice(model.Notice{Channel: channel, Kind: kind, Text: text})
	}
}
func (s *LibraryStore) notifyMain(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelMain, kind, text)
}
func (s *LibraryStore) notifyNotch(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelNotch, kind, text)
}
