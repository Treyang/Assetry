package core

// NoticeChannel 区分提示投放的目标界面。
type NoticeChannel int

const (
	// NoticeChannelMain 表示主窗口底部提示条。
	NoticeChannelMain NoticeChannel = iota
	// NoticeChannelNotch 表示顶部悬浮操作盘的状态提示。
	NoticeChannelNotch
)

// NoticeKind 描述一条通知的语义，界面据此决定自动关闭、撤回按钮绑定与面板状态迁移。
type NoticeKind int

const (
	// NoticeInfo 普通信息：替换提示文本，不自动关闭，不影响撤回按钮绑定。
	NoticeInfo NoticeKind = iota
	// NoticeInfoClearingUndo 普通信息，同时解除提示条与删除/撤回流程的绑定。
	NoticeInfoClearingUndo
	// NoticeInfoIfEmpty 普通信息，仅在目标界面当前没有提示文本时展示。
	NoticeInfoIfEmpty
	// NoticeError 错误：替换提示文本，不自动关闭，不改变撤回按钮绑定；
	// 刘海通道收到该通知时若正处于拖入目标态，界面回到展开态。
	NoticeError
	// NoticeErrorClearingUndo 错误，同时解除提示条与删除/撤回流程的绑定。
	NoticeErrorClearingUndo
	// NoticeDeleteSucceeded 删除成功且可撤回：绑定撤回按钮，主窗提示 3 秒后自动关闭。
	NoticeDeleteSucceeded
	// NoticeUndoFailed 撤回结果（失败，快照保留可重试）：保留撤回按钮绑定，不自动关闭。
	NoticeUndoFailed
	// NoticeUndoDone 撤回结果（成功）：解除撤回按钮绑定，不自动关闭。
	NoticeUndoDone
	// NoticeClear 清空目标界面的提示文本。
	NoticeClear
	// NoticeClearUndoBinding 仅解除主窗提示条的撤回按钮绑定，不改变提示文本。
	NoticeClearUndoBinding
	// NoticeOnboardingRequired 顶部悬浮操作盘在尚未绑定资产库时收到：展示提示并收起面板。
	NoticeOnboardingRequired
)

// Notice 是 core 发往界面的一条通知；core 不保存任何提示文案。
type Notice struct {
	Channel NoticeChannel
	Kind    NoticeKind
	Text    string
}

// Notifier 接收 core 发出的用户可见通知；未注入时使用空实现，调用方不得 panic。
type Notifier interface {
	Notice(Notice)
}

// noopNotifier 是未注入 Notifier 时的空实现。
type noopNotifier struct{}

func (noopNotifier) Notice(Notice) {}

// SetNotifier 注入通知接收者；传 nil 恢复空实现。
func (s *LibraryStore) SetNotifier(n Notifier) {
	if s == nil {
		return
	}
	if n == nil {
		s.notifier = noopNotifier{}
		return
	}
	s.notifier = n
}

// notify 安全地发出一条通知；未初始化或未注入时静默丢弃。
func (s *LibraryStore) notify(channel NoticeChannel, kind NoticeKind, text string) {
	if s == nil || s.notifier == nil {
		return
	}
	s.notifier.Notice(Notice{Channel: channel, Kind: kind, Text: text})
}

// notifyMain 向主窗提示条发送通知。
func (s *LibraryStore) notifyMain(kind NoticeKind, text string) {
	s.notify(NoticeChannelMain, kind, text)
}

// notifyNotch 向顶部悬浮操作盘发送通知。
func (s *LibraryStore) notifyNotch(kind NoticeKind, text string) {
	s.notify(NoticeChannelNotch, kind, text)
}
