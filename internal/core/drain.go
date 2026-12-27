package core

import "sync"

type DrainStatus struct {
	Draining bool `json:"draining"`
	Active   int  `json:"active"`
	Drained  bool `json:"drained"`
}

// DrainGate shares admission across all workers in one daemon. Its zero
// value accepts work. Never hold the mutex across I/O or agent callbacks.
type DrainGate struct {
	mu       sync.Mutex
	draining bool
	active   int
	resumed  chan struct{}
}

// UseDrainGate attaches the daemon gate before the store starts serving.
func (s *Store) UseDrainGate(g *DrainGate) {
	s.gate = g
}

func (g *DrainGate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining {
		return false
	}
	g.active++
	return true
}

func (g *DrainGate) leave() {
	g.mu.Lock()
	g.active--
	g.mu.Unlock()
}

func (g *DrainGate) statusLocked() DrainStatus {
	return DrainStatus{Draining: g.draining, Active: g.active, Drained: g.draining && g.active == 0}
}

func (g *DrainGate) Status() DrainStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statusLocked()
}

func (g *DrainGate) SetDraining(on bool) DrainStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining && !on && g.resumed != nil {
		close(g.resumed)
		g.resumed = nil
	}
	g.draining = on
	return g.statusLocked()
}

// Broadcast a rescan to both queues of every store, including stores
// created while drained. The periodic scan still covers missed signals.
func (g *DrainGate) resumeSignal() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.resumed == nil {
		g.resumed = make(chan struct{})
	}
	return g.resumed
}
