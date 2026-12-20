package bridge

import "sync"

type CallPhase int

const (
	PhaseMainThread CallPhase = iota
	PhaseStorage
)

type Call struct {
	mu                sync.Mutex
	started, canceled bool
	phase             CallPhase
}

func NewCall() *Call                 { return &Call{} }
func (c *Call) SetPhase(p CallPhase) { c.mu.Lock(); c.phase = p; c.mu.Unlock() }
func (c *Call) Phase() CallPhase     { c.mu.Lock(); defer c.mu.Unlock(); return c.phase }
func (c *Call) Canceled() bool       { c.mu.Lock(); defer c.mu.Unlock(); return c.canceled }
func (c *Call) Started() bool        { c.mu.Lock(); defer c.mu.Unlock(); return c.started }
func (c *Call) Guard(fn func()) {
	if c.MarkStarted() {
		fn()
	}
}
func (c *Call) MarkStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return false
	}
	c.started = true
	return true
}
func (c *Call) Cancel() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return false
	}
	c.canceled = true
	return true
}
