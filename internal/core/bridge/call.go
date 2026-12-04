package bridge

import "sync"

// CallPhase 标识一次桥接调用当前所处的执行阶段，用于在超时时返回精准的错误码。
type CallPhase int

const (
	// PhaseMainThread 表示调用正在等待或执行主线程提交（默认，超时返回 main_thread_timeout）。
	PhaseMainThread CallPhase = iota
	// PhaseStorage 表示调用正在后台或 handler 协程执行写盘准备（超时返回 storage_write_timeout）。
	PhaseStorage
)

// Call 标记一次「投递到主线程执行」的业务调用状态。
//
// 派发层（UI 层）必须在闭包真正开始执行前调用 Guard 或 MarkStarted：
// 调用方超时后置上取消标记，闭包就什么都不做，保证「handler 报失败」与「库里没写入」
// 始终一致，不会出现超时返回 500 之后主线程空下来又把整批写进库的情况。
type Call struct {
	mu       sync.Mutex
	started  bool
	canceled bool
	phase    CallPhase
}

// NewCall 创建一次调用状态。
func NewCall() *Call { return &Call{} }

// SetPhase 更新当前调用所处的阶段；已开始或已取消后仍可记录阶段，供外层超时判定。
func (c *Call) SetPhase(phase CallPhase) {
	c.mu.Lock()
	c.phase = phase
	c.mu.Unlock()
}

// Phase 返回当前调用所处的阶段。
func (c *Call) Phase() CallPhase {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.phase
}

// Guard 包裹闭包：已被取消则直接返回，否则标记开始执行并调用 fn。
// 派发层应写成 mygo.RunOnMain(func() { call.Guard(fn) }) 这种形式。
func (c *Call) Guard(fn func()) {
	if !c.MarkStarted() {
		return
	}
	fn()
}

// MarkStarted 标记闭包开始执行；已被取消时返回 false，调用方必须立刻返回、什么都不做。
func (c *Call) MarkStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return false
	}
	c.started = true
	return true
}

// Cancel 置取消标记；返回 true 表示成功取消，闭包绝不会再执行。
// 返回 false 表示闭包已开始执行、无法撤销，调用方应等它跑完再返回真实结果。
func (c *Call) Cancel() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return false
	}
	c.canceled = true
	return true
}

// Canceled 报告是否已被取消（闭包内部可选自查）。
func (c *Call) Canceled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.canceled
}

// Started 报告闭包是否已开始执行。
func (c *Call) Started() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.started
}
