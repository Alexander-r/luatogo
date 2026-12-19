package luatogo

import (
	"fmt"
	"github.com/Alexander-r/luatogo/syntax"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// State is a Lua state: the global environment, the registry and the
// running thread. A State is not safe for concurrent use by multiple
// goroutines.
type State struct {
	globals    *Table
	registry   *Table
	loaded     *Table
	stringMeta *Table
	typeMeta   map[string]*Table // metatables for non-table types (debug.setmetatable)
	main       *thread
	cur        *thread
	Stdout     io.Writer
	Stderr     io.Writer
	Stdin      io.Reader

	// MaxCallDepth limits the depth of nested Lua calls; deeper calls
	// raise a "stack overflow" error.
	MaxCallDepth int

	// MaxRunTime limits how long each call from Go into Lua (DoString,
	// Call, PCall, Resume, Get...) may run; 0, the default, means no
	// limit. Code that runs longer is stopped, even inside pcall or a
	// coroutine, and without closing its to-be-closed variables; the call
	// returns an *Error with TimedOut set. Calls made by Go functions that
	// Lua called share the limit of the outer call, and changes of
	// MaxRunTime apply to the next call from outside. Go functions are not
	// stopped while they run. See also WithMaxRunTime.
	MaxRunTime time.Duration

	// IgnoreEnv makes OpenLibs ignore environment variables such as
	// LUA_PATH (like the -E option of the standalone interpreter).
	IgnoreEnv bool

	// ExitProcess lets os.exit end the process, as in the standalone
	// interpreter. When it is false (the default), os.exit stops the
	// script instead: the Lua code unwinds (closing its to-be-closed
	// variables) and the API call that ran it returns an *Error with
	// Exited set and the exit code. os.exit(code, true) also closes the
	// state.
	ExitProcess bool

	// InterruptAsError makes Interrupt raise an ordinary Lua error, once,
	// as Ctrl-C does in the standalone interpreter: scripts can catch it
	// with pcall and go on running, and library functions (such as a slow
	// string.find) end before it is raised. When it is false (the default), the
	// code is stopped for good.
	InterruptAsError bool

	files *fileAccess // nil: unrestricted (see Files)

	clock       runClock
	timedOut    atomic.Bool // the running call exceeded MaxRunTime
	interrupted atomic.Bool // Interrupt was called

	warnOn     bool
	warnBuf    strings.Builder
	proxyMetas map[any]*Table
	shortStrs  map[string]*byte
	stdio      *ioState
	gcState
	moduleState
}

// callSite describes how a function was called (for error messages).
type callSite struct {
	name     string // e.g. "print"
	namewhat string // "global", "local", "method", "field", "upvalue", ""
}

// callInfo records an active function call.
type callInfo struct {
	parent   *callInfo
	fn       *Function
	fr       *frame    // for Lua functions
	args     []Value   // arguments of Go functions (debug.getlocal)
	xfer     *transfer // values transferred, during call/return hooks
	line     int       // current line (Lua functions)
	extra    int       // extra arguments added by __call metamethods
	site     *callSite
	scope    *syntax.Scope // active locals at the current call
	tailcall bool
}

// transfer describes the values passed to or returned from a function,
// during call and return hooks (debug.getinfo 'r').
type transfer struct {
	retvals              []Value
	ftransfer, ntransfer int
}

func (ci *callInfo) retvals() []Value {
	if ci.xfer == nil {
		return nil
	}
	return ci.xfer.retvals
}

// thread is an execution stack (the main one or a coroutine's).
type thread struct {
	L           *State
	co          *coState
	ci          *callInfo
	protCI      *callInfo // call info of the innermost protected call
	errCI       *callInfo // call info where the propagating error was raised
	depth       int
	cdepth      int  // nested Go-level calls (pcall, metamethods...)
	nny         int  // non-yieldable sections
	overflowing bool // handling a stack overflow
	inHook      bool // running a hook (hooks are disabled)
	hook        *hookState
	pool        []*frame    // frames available for reuse
	ciPool      []*callInfo // call infos of Go calls available for reuse
}

const defaultMaxCallDepth = 200000

// hostFunction represents the Go program calling into Lua.
var hostFunction = &Function{gofn: func(*State, []Value) ([]Value, error) { return nil, nil }}

const maxCCalls = 200

// NewBare creates a new Lua state without any library.
func NewBare() *State {
	L := &State{
		globals:      &Table{},
		registry:     &Table{},
		loaded:       &Table{},
		typeMeta:     map[string]*Table{},
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		Stdin:        os.Stdin,
		MaxCallDepth: defaultMaxCallDepth,
	}
	L.main = &thread{L: L}
	L.main.ci = &callInfo{}
	L.cur = L.main
	L.registry.RawSet("_LOADED", L.loaded)
	L.registry.RawSet(int64(2), L.globals)
	L.globals.RawSet("_G", L.globals)
	return L
}

// Globals returns the global environment table.
func (L *State) Globals() *Table { return L.globals }

// Registry returns the registry table.
func (L *State) Registry() *Table { return L.registry }

// ---------------------------------------------------------------------
// Errors

// Error is a Lua error. Value is the Lua error value (often a string with
// position information); Traceback is a stack traceback at the point of
// the error, when available.
type Error struct {
	Value     Value
	Traceback string

	// Exited reports that the script called os.exit (see
	// State.ExitProcess); ExitCode is the code it gave.
	Exited   bool
	ExitCode int

	// TimedOut reports that the code ran longer than State.MaxRunTime,
	// and Interrupted that it was stopped by State.Interrupt.
	TimedOut    bool
	Interrupted bool
}

func (e *Error) Error() string {
	switch v := e.Value.(type) {
	case string:
		return v
	case int64, float64:
		s, _ := toStringCoerce(v)
		return s
	case nil:
		return "nil"
	case *Table:
		if e.Value != nil {
			return fmt.Sprintf("(error object is a %s value)", TypeName(v))
		}
	}
	return fmt.Sprintf("(error object is a %s value)", TypeName(e.Value))
}

func newErrorf(format string, args ...any) *Error {
	return &Error{Value: fmt.Sprintf(format, args...)}
}

// errorf raises a Lua error with position information of the current
// Lua function at level 1 (like luaL_error).
func (L *State) errorf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	panic(&Error{Value: L.where(1) + msg})
}

// where returns "chunk:line: " for the function at the given level
// (0 = current function).
func (L *State) where(level int) string {
	ci := L.cur.ci
	for ; level > 0 && ci != nil; level-- {
		ci = ci.parent
	}
	if ci == nil || ci.fn == nil || ci.fn.code == nil {
		return ""
	}
	if ci.fn.code.stripped {
		return "?:?: "
	}
	return fmt.Sprintf("%s:%d: ", ci.fn.code.chunkID, ci.line)
}

// rtError raises a runtime error from Lua code at the given line.
func (fr *frame) rtError(line int, format string, args ...any) {
	fr.ci.line = line
	msg := fmt.Sprintf(format, args...)
	if fr.cl.code.stripped {
		panic(&Error{Value: "?:?: " + msg})
	}
	panic(&Error{Value: fmt.Sprintf("%s:%d: %s", fr.cl.code.chunkID, line, msg)})
}

// typeNameMeta returns the type name of v for error messages, using the
// __name metafield when present.
func (L *State) typeNameMeta(v Value) string {
	if p, ok := v.(*goProxy); ok {
		return p.v.Type().String()
	}
	var mt *Table
	switch x := v.(type) {
	case *Table:
		mt = x.meta
	case *Userdata:
		mt = x.meta
	}
	if mt != nil {
		if s, ok := mt.GetStr("__name").(string); ok {
			return s
		}
	}
	return TypeName(v)
}

// ---------------------------------------------------------------------
// Running code

// Load compiles a chunk of Lua source and returns it as a function. name
// is the chunk name used in messages; if empty the source itself is used.
func (L *State) Load(src string, name string) (*Function, error) {
	if name == "" {
		name = src
	}
	return L.load(src, name, L.globals)
}

func (L *State) load(src string, name string, env Value) (*Function, error) {
	code, err := compileChunk(src, name)
	if err != nil {
		return nil, err
	}
	fn := &Function{code: code, upvals: []*cell{{v: env}}}
	return fn, nil
}

// DoString runs a chunk of Lua code in the state and returns its results.
func (L *State) DoString(src string) ([]Value, error) {
	return L.DoChunk(src, src)
}

// DoChunk runs a chunk of Lua code with the given chunk name.
func (L *State) DoChunk(src string, name string) ([]Value, error) {
	fn, err := L.Load(src, name)
	if err != nil {
		return nil, err
	}
	return L.PCall(fn)
}

// DoFile runs a Lua file.
func (L *State) DoFile(path string) ([]Value, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fn, err := L.Load(skipShebang(string(b)), "@"+path)
	if err != nil {
		return nil, err
	}
	return L.PCall(fn)
}

func skipShebang(s string) string {
	if strings.HasPrefix(s, "#") {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		return "--" + s[i:]
	}
	return s
}

// PCall calls f (a function or any callable value) in protected mode.
// Arguments are converted from Go values as with Set.
func (L *State) PCall(f Value, args ...any) (rets []Value, err error) {
	err = L.protect(func() {
		vals := make([]Value, len(args))
		for i, a := range args {
			vals[i] = ToValue(a)
		}
		rets = L.cur.call(f, vals, nil)
	})
	return rets, err
}

// protect runs f, which may run Lua code, for an API call. It returns an
// error raised by f as an *Error, with the running thread restored to its
// state before the call.
func (L *State) protect(f func()) (err error) {
	th := L.cur
	ci, depth, cdepth, nny, prot := th.ci, th.depth, th.cdepth, th.nny, th.protCI
	th.protCI = th.ci
	host := L.beginRun()
	defer func() {
		L.endRun(host)
		th.protCI = prot
		if r := recover(); r != nil {
			if _, ok := r.(*coKill); ok {
				th.ci, th.depth, th.cdepth, th.nny = ci, depth, cdepth, nny
				th.errCI = nil
				th.overflowing = false
				if e := L.killError(r); e != nil {
					err = e
					return
				}
			}
			e := toLuaError(L, r)
			th.errCI = nil
			if e.Value == nil {
				e = &Error{Value: "<no error object>"}
			}
			if e.Traceback == "" {
				e.Traceback = L.traceback(th, "", 0)
			}
			th.ci, th.depth, th.cdepth, th.nny = ci, depth, cdepth, nny
			th.overflowing = false
			err = e
		}
	}()
	// the host (Go) caller appears as a C function in tracebacks
	th.ci = &callInfo{parent: th.ci, fn: hostFunction}
	f()
	th.ci = ci
	return nil
}

// killError returns the error an API call reports for code unwound by a
// stop or by os.exit. For os.exit, it first closes the state if asked to
// and, with ExitProcess, ends the process. It returns nil if r is neither.
func (L *State) killError(r any) *Error {
	k, ok := r.(*coKill)
	if ok && k.stop != nil {
		return k.stop
	}
	if !ok || !k.exit {
		return nil
	}
	if k.close {
		L.Close()
	}
	if L.ExitProcess {
		L.flushStdio()
		os.Exit(k.code)
	}
	return &Error{Value: fmt.Sprintf("exit status %d", k.code), Exited: true, ExitCode: k.code}
}

// toLuaError converts a recovered panic value into an *Error. Unknown
// panics (Go runtime errors in Go functions) become Lua errors too.
func toLuaError(L *State, r any) *Error {
	switch e := r.(type) {
	case *Error:
		return e
	case *coKill:
		panic(e)
	case error:
		return &Error{Value: e.Error()}
	}
	return &Error{Value: fmt.Sprint(r)}
}
