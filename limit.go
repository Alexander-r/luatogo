package luatogo

import (
	"fmt"
	"sync"
	"time"
)

// Stopping Lua code: a time limit for calls from Go (MaxRunTime) and
// Interrupt. Both set a flag that is polled at function calls, loop
// iterations and in library functions that can run for long. The running
// code is then unwound by a coKill panic, which pcall, coroutines and
// to-be-closed variables do not catch, up to the API call that ran it.

// runClock measures the running time of the current call from Go.
type runClock struct {
	mu       sync.Mutex
	timer    *time.Timer // reused by all the calls
	deadline time.Time   // zero when no limited call is running
}

// WithMaxRunTime calls f with MaxRunTime set to d, and then restores its
// value, for calls that need more (or less) time than the others:
//
//	err := L.WithMaxRunTime(2*time.Second, func() error {
//		_, err := L.Call("generate_level", seed)
//		return err
//	})
//
// Each call that f makes into Lua may run for d; 0 means no limit. It
// returns the error of f.
func (L *State) WithMaxRunTime(d time.Duration, f func() error) error {
	old := L.MaxRunTime
	L.MaxRunTime = d
	defer func() { L.MaxRunTime = old }()
	return f()
}

// Interrupt stops the running Lua code at the next function call or loop
// iteration: the API call that ran it returns an *Error with Interrupted
// set. Scripts cannot catch it, and their to-be-closed variables are not
// closed (but see InterruptAsError). If no Lua code is running, the next
// call is stopped. It is safe to call from another goroutine (e.g. a signal
// handler).
func (L *State) Interrupt() {
	L.interrupted.Store(true)
	L.finPending.Store(1)
}

// fromHost reports whether the running Go code was not called by Lua.
func (L *State) fromHost() bool {
	return L.cur == L.main && L.main.ci.parent == nil
}

// beginRun is called when Go calls into Lua, and endRun, with its result,
// when that call ends. Only calls from the host start the clock: those of
// Go functions called by Lua are part of the call that runs them.
func (L *State) beginRun() (host bool) {
	if !L.fromHost() {
		return false
	}
	if d := L.MaxRunTime; d > 0 {
		c := &L.clock
		c.mu.Lock()
		c.deadline = time.Now().Add(d)
		if c.timer == nil {
			c.timer = time.AfterFunc(d, L.clockFired)
		} else {
			c.timer.Reset(d)
		}
		c.mu.Unlock()
	}
	return true
}

func (L *State) endRun(host bool) {
	if !host {
		return
	}
	c := &L.clock
	if c.timer != nil {
		c.mu.Lock()
		c.timer.Stop()
		c.deadline = time.Time{}
		L.timedOut.Store(false)
		c.mu.Unlock()
	}
	if L.interrupted.Load() {
		L.interrupted.Store(false)
	}
}

// clockFired runs on the timer's goroutine. The call it was set for may
// have ended, and another one started, in the meantime.
func (L *State) clockFired() {
	c := &L.clock
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
		L.timedOut.Store(true)
		L.finPending.Store(1)
	}
}

// stopRequested reports whether the running code has to stop. The request
// stays until the call from the host ends (see endRun), so that code that
// gets past one stop meets the next.
func (L *State) stopRequested() bool {
	return L.timedOut.Load() || L.interrupted.Load()
}

// poll stops the running code if that was requested. Library functions
// that can run for long without calling Lua functions must call it. (With
// InterruptAsError they are not interrupted, like those of C Lua.)
func (L *State) poll() {
	if L.finPending.Load() != 0 && (L.timedOut.Load() || L.interrupted.Load() && !L.InterruptAsError) {
		L.stop()
	}
}

func (L *State) stop() {
	e := &Error{}
	if L.timedOut.Load() {
		e.TimedOut = true
		e.Value = "time limit exceeded"
	} else {
		e.Interrupted = true
		e.Value = "interrupted!"
	}
	// the position is that of the innermost Lua function
	level := 0
	for ci := L.cur.ci; ci != nil; ci = ci.parent {
		if ci.fn != nil && ci.fn.code != nil {
			e.Value = fmt.Sprint(L.where(level), e.Value)
			break
		}
		level++
	}
	if e.Interrupted && L.InterruptAsError {
		L.interrupted.Store(false)
		panic(e)
	}
	e.Traceback = L.traceback(L.cur, "", 0)
	panic(&coKill{silent: true, stop: e})
}
