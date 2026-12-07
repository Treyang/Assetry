package model

type NoticeChannel int

const (
	NoticeChannelMain NoticeChannel = iota
	NoticeChannelNotch
)

type NoticeKind int

const (
	NoticeInfo NoticeKind = iota
	NoticeInfoClearingUndo
	NoticeInfoIfEmpty
	NoticeError
	NoticeErrorClearingUndo
	NoticeDeleteSucceeded
	NoticeUndoFailed
	NoticeUndoDone
	NoticeClear
	NoticeClearUndoBinding
	NoticeOnboardingRequired
)

type Notice struct {
	Channel NoticeChannel
	Kind    NoticeKind
	Text    string
}

type Notifier interface{ Notice(Notice) }

type NoopNotifier struct{}

func (NoopNotifier) Notice(Notice) {}
