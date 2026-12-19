package luatogo

import (
	"errors"
	"strings"
	"testing"
)

// Errors of the calls that access variables from Go: a script's mistake
// must come back as an error, never as a panic.

func wantLuaError(t *testing.T, what string, err error, msg string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Errorf("%s: got %v, want an *Error", what, err)
	} else if !strings.Contains(e.Error(), msg) {
		t.Errorf("%s: got %q, want it to contain %q", what, e.Error(), msg)
	}
}

func TestSetDeleteErrors(t *testing.T) {
	L := New()
	if err := L.Set("config.window.width", 800); err != nil {
		t.Fatal(err)
	}
	if err := L.Delete("config.window.width"); err != nil {
		t.Fatal(err)
	}
	if err := L.Delete("missing.path.x"); err != nil {
		t.Errorf("deleting a missing path: %v", err)
	}
	if L.Set("", 1) == nil || L.Delete("") == nil {
		t.Error("empty path: no error")
	}

	// the script replaces tables on the path
	run(t, L, "config.window = true")
	wantLuaError(t, "Set", L.Set("config.window.width", 1), "index a boolean value (field 'config.window')")
	run(t, L, "config = 5")
	wantLuaError(t, "Set", L.Set("config.width", 1), "index a number value (global 'config')")
	wantLuaError(t, "Set nested", L.Set("config.window.width", 1), "(global 'config')")
	wantLuaError(t, "Delete", L.Delete("config.width"), "(global 'config')")
	wantLuaError(t, "Register", L.Register("config.f", func() {}), "(global 'config')")
	n := 0
	if err := L.Bind("config.n", &n); err == nil {
		t.Error("Bind under a number: no error")
	}

	// metamethods that fail, in Lua or in Go
	L.Register("gopanic", func() { var p *struct{ X int }; p.X = 1 })
	run(t, L, `
		bad = setmetatable({}, {__index = function() error("idx") end, __newindex = function() error("nidx") end})
		worse = setmetatable({}, {__index = gopanic, __newindex = gopanic})
		quit = setmetatable({}, {__newindex = function() os.exit(3) end})`)
	wantLuaError(t, "__newindex", L.Set("bad.x", 1), "nidx")
	wantLuaError(t, "__index", L.Set("bad.x.y", 1), "idx")
	wantLuaError(t, "Delete __newindex", L.Delete("bad.x"), "nidx")
	wantLuaError(t, "Go panic", L.Set("worse.x", 1), "nil pointer")
	if v := L.Get("worse.x"); v != nil {
		t.Errorf("Get = %v", v)
	}
	var e *Error
	if err := L.Set("quit.x", 1); !errors.As(err, &e) || !e.Exited || e.ExitCode != 3 {
		t.Errorf("os.exit in __newindex: %v", err)
	}

	// a bound variable that cannot hold the value keeps its own
	p := &struct{ HP int }{7}
	L.Bind("p", p)
	wantLuaError(t, "bound field", L.Set("p.HP", "abc"), "cannot assign to field 'HP'")
	if err := L.Set("p.HP", 9); err != nil || p.HP != 9 {
		t.Errorf("HP = %d, %v", p.HP, err)
	}
}

// Failed accesses must not leave the state with a deeper call stack, or
// after enough of them (one per frame of a game) every script would fail.
func TestFailedAccessKeepsState(t *testing.T) {
	L := New()
	run(t, L, `bad = setmetatable({}, {__index = function() error("i") end, __newindex = function() error("n") end})`)
	for range 1000 {
		L.Get("bad.x")
		L.Set("bad.x", 1)
		L.Delete("bad.x")
	}
	th := L.main
	if th.depth != 0 || th.cdepth != 0 || th.nny != 0 || th.ci.parent != nil {
		t.Errorf("state not restored: depth %d, cdepth %d, nny %d", th.depth, th.cdepth, th.nny)
	}
	run(t, L, `assert(pcall(string.rep, "x", 2))`)
}

// Inside a Go function called by Lua, the error can be returned to the
// script, which can catch it.
func TestSetErrorInGoFunction(t *testing.T) {
	L := New()
	L.Register("setwidth", func(w int) error { return L.Set("config.width", w) })
	run(t, L, `
		config = 5
		local ok, msg = pcall(setwidth, 1)
		assert(not ok and msg:find("global 'config'", 1, true), msg)
		config = {}
		setwidth(2)
		assert(config.width == 2)`)
}
