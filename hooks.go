package luatogo

import (
	"strings"

	"github.com/Alexander-r/luatogo/syntax"
)

type hookState struct {
	fn      Value
	mask    string
	count   int
	counter int
}

var hookSite = &callSite{name: "?", namewhat: "hook"}

func (th *thread) runHook(event string, line int, hasLine bool) {
	h := th.hook
	if h == nil || th.inHook {
		return
	}
	th.inHook = true
	defer func() { th.inHook = false }()
	args := []Value{event, nil}
	if hasLine {
		args[1] = int64(line)
	}
	ci, depth := th.ci, th.depth
	th.call(h.fn, args, hookSite)
	th.ci, th.depth = ci, depth
}

func (th *thread) lineHookScope(fr *frame, line int, scope *syntax.Scope) {
	if scope != nil {
		fr.ci.scope = scope
	}
	th.lineHook(fr, line)
}

// countTick counts n extra "instructions" for count hooks.
func (th *thread) countTick(n int) {
	h := th.hook
	if h == nil || th.inHook || h.count <= 0 {
		return
	}
	for ; n > 0; n-- {
		h.counter--
		if h.counter <= 0 {
			h.counter = h.count
			th.runHook("count", 0, false)
		}
	}
}

func (th *thread) lineHook(fr *frame, line int) {
	h := th.hook
	if h == nil || th.inHook {
		return
	}
	fr.ci.line = line
	if h.count > 0 {
		h.counter--
		if h.counter <= 0 {
			h.counter = h.count
			th.runHook("count", 0, false)
		}
	}
	if strings.IndexByte(h.mask, 'l') >= 0 && line != fr.hookLine {
		if fr.cl.code.stripped {
			// no line information: report once, without a line
			if fr.hookLine == 0 {
				fr.hookLine = -1
				th.runHook("line", 0, false)
			}
			return
		}
		fr.hookLine = line
		th.runHook("line", line, true)
	}
}

func (th *thread) hookCall(fr *frame, tail bool) {
	h := th.hook
	if h == nil || th.inHook || strings.IndexByte(h.mask, 'c') < 0 {
		return
	}
	fr.ci.xfer = &transfer{ftransfer: 1, ntransfer: len(fr.cl.code.params)}
	defer func() { fr.ci.xfer = nil }()
	if tail {
		th.runHook("tail call", 0, false)
	} else {
		th.runHook("call", 0, false)
	}
}

func (th *thread) hookReturn(fr *frame) {
	h := th.hook
	if h == nil || th.inHook || strings.IndexByte(h.mask, 'r') < 0 {
		return
	}
	nlocals := 0
	if fr.ci.scope != nil {
		nlocals = len(fr.ci.scope.Vars)
	} else {
		nlocals = len(fr.cl.code.params)
	}
	fr.ci.xfer = &transfer{retvals: fr.ret, ftransfer: nlocals + 1, ntransfer: len(fr.ret)}
	defer func() { fr.ci.xfer = nil }()
	th.runHook("return", 0, false)
}

func (th *thread) hookCallGo(ci *callInfo) {
	h := th.hook
	if h == nil || th.inHook || strings.IndexByte(h.mask, 'c') < 0 {
		return
	}
	ci.xfer = &transfer{ftransfer: 1, ntransfer: len(ci.args)}
	defer func() { ci.xfer = nil }()
	if ci.tailcall {
		th.runHook("tail call", 0, false)
	} else {
		th.runHook("call", 0, false)
	}
}

func (th *thread) hookReturnGo(ci *callInfo, rets []Value) {
	h := th.hook
	if h == nil || th.inHook || strings.IndexByte(h.mask, 'r') < 0 {
		return
	}
	ci.xfer = &transfer{retvals: rets, ftransfer: len(ci.args) + 1, ntransfer: len(rets)}
	defer func() { ci.xfer = nil }()
	th.runHook("return", 0, false)
}
