package luatogo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exitOf(t *testing.T, err error) int {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || !e.Exited {
		t.Fatalf("want an exit, got %v", err)
	}
	return e.ExitCode
}

func TestExitDoesNotEndHost(t *testing.T) {
	L := New()
	_, err := L.DoString(`
		closed = false
		local x <close> = setmetatable({}, {__close = function() closed = true end})
		os.exit(3)
		error("not reached")
	`)
	if code := exitOf(t, err); code != 3 {
		t.Errorf("code = %d", code)
	}
	if L.Get("closed") != true {
		t.Error("to-be-closed variable not closed")
	}
	// the state is still usable
	if r, err := L.DoString(`return 1 + 1`); err != nil || r[0] != int64(2) {
		t.Errorf("after exit: %v %v", r, err)
	}
	_, err = L.DoString(`os.exit(false)`)
	if code := exitOf(t, err); code != 1 {
		t.Errorf("os.exit(false): code %d", code)
	}
	_, err = L.DoString(`os.exit(true)`)
	if code := exitOf(t, err); code != 0 {
		t.Errorf("os.exit(true): code %d", code)
	}
	// through pcall and from a coroutine
	_, err = L.DoString(`
		print(pcall(os.exit, 4))
		error("not reached")
	`)
	if code := exitOf(t, err); code != 4 {
		t.Errorf("through pcall: code %d", code)
	}
	_, err = L.DoString(`coroutine.wrap(function() os.exit(5) end)()`)
	if code := exitOf(t, err); code != 5 {
		t.Errorf("from a coroutine: code %d", code)
	}
	// from a coroutine resumed by the host
	r, _ := L.DoString(`return coroutine.create(function() coroutine.yield(1) os.exit(6) end)`)
	co := r[0].(*Coroutine)
	if rets, ok := L.Resume(co); !ok || rets[0] != int64(1) {
		t.Fatalf("first resume: %v %v", rets, ok)
	}
	if rets, ok := L.Resume(co); ok || rets[0] != "exit status 6" || co.Status() != "dead" {
		t.Errorf("second resume: %v %v %s", rets, ok, co.Status())
	}
	// XPCall and Call report it too
	L.DoString(`function quit(n) os.exit(n) end`)
	if _, err := L.Call("quit", 7); exitOf(t, err) != 7 {
		t.Error("Call")
	}
	f, _ := L.Get("quit").(*Function)
	if _, err := L.XPCall(f, L.Get("print"), 8); exitOf(t, err) != 8 {
		t.Error("XPCall")
	}
}

func TestExitClosesState(t *testing.T) {
	L := New()
	_, err := L.DoString(`
		finalized = false
		setmetatable({}, {__gc = function() finalized = true end})
		os.exit(2, true)
	`)
	if code := exitOf(t, err); code != 2 {
		t.Errorf("code = %d", code)
	}
	if L.Get("finalized") != true {
		t.Error("os.exit(code, true) did not close the state")
	}
	// an os.exit in a finalizer while the host closes the state
	L = New()
	L.DoString(`setmetatable({}, {__gc = function() os.exit(1) end})`)
	L.Close()
}

func globalsOf(L *State, lib string) string {
	r, err := L.DoString(`
		local t, names = ` + lib + `, {}
		if type(t) ~= "table" then return tostring(t) end
		for k in pairs(t) do names[#names + 1] = k end
		table.sort(names)
		return table.concat(names, " ")
	`)
	if err != nil {
		return err.Error()
	}
	return r[0].(string)
}

func TestSafeLibs(t *testing.T) {
	L := New(SafeLibs)
	for lib, want := range map[string]string{
		"os":      "clock date difftime time",
		"debug":   "traceback",
		"io":      "nil",
		"package": "config cpath loaded path preload searchers searchpath",
	} {
		if got := globalsOf(L, lib); got != want {
			t.Errorf("%s: got %q, want %q", lib, got, want)
		}
	}
	run(t, L, `
		assert(dofile == nil and loadfile == nil)
		assert(string and table and math and utf8 and coroutine)
		assert(load("return 1")() == 1)
		assert(not pcall(collectgarbage, "stop"))
		assert(collectgarbage("count") > 0)
		assert(collectgarbage("isrunning"))
		assert(#package.searchers == 4 and package.path == "" and package.cpath == "")
		-- changing package.path does not reach the disk
		package.path = "/etc/?;./?.lua"
		local ok, err = pcall(require, "passwd")
		assert(not ok and err:find("module 'passwd' not found"))
		assert(package.searchpath("passwd", "/etc/?") == nil)
		assert(xpcall(error, debug.traceback) == false)
	`)
	L.RegisterModule("game", map[string]any{"answer": int64(42)})
	run(t, L, `assert(require("game").answer == 42)`)

	// a library named by Libs is opened in full
	L = New(SafeLibs, Libs("debug"))
	run(t, L, `assert(debug.getinfo and debug.sethook and os.getenv == nil)`)
}

func TestLibs(t *testing.T) {
	L := New(Libs("base", "string"))
	run(t, L, `
		assert(string.format("%d", 5) == "5" and ("x"):rep(2) == "xx")
		assert(table == nil and os == nil and io == nil and require == nil)
		assert(dofile and loadfile)
	`)
	defer func() {
		if recover() == nil {
			t.Error("unknown library did not panic")
		}
	}()
	Libs("network")
}

// sandboxDir makes a directory to grant, a file outside it, and a symbolic
// link inside it that points outside.
func sandboxDir(t *testing.T) (dir, outside string) {
	base := t.TempDir()
	dir = filepath.Join(base, "mod")
	outside = filepath.Join(base, "secret.txt")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir, 0o755))
	must(os.Mkdir(filepath.Join(dir, "lib"), 0o755))
	must(os.WriteFile(outside, []byte("secret"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "data.txt"), []byte("hello\nworld\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "lib", "util.lua"), []byte("return {twice = function(x) return 2 * x end}"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "run.lua"), []byte("return 'ran'"), 0o644))
	must(os.Symlink(outside, filepath.Join(dir, "link.txt")))
	return dir, outside
}

func TestFilesReadOnly(t *testing.T) {
	dir, outside := sandboxDir(t)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	L := New(SafeLibs, Files(root, ReadOnly))
	L.Set("outside", outside)
	run(t, L, `
		local f = assert(io.open("data.txt"))
		assert(f:read("l") == "hello")
		f:close()
		local n = 0
		for l in io.lines("data.txt") do n = n + 1 end
		assert(n == 2)
		assert(dofile("run.lua") == "ran")
		assert(loadfile("run.lua")() == "ran")
		assert(require("lib.util").twice(4) == 8)
		assert(package.searchpath("lib.util", package.path) == "lib/util.lua")

		-- writing is refused
		local f, err, code = io.open("new.txt", "w")
		assert(f == nil and err == "new.txt: Permission denied" and code == 13, err)
		assert(select(2, os.remove("data.txt")) == "data.txt: Permission denied")
		assert(select(2, os.rename("data.txt", "x.txt")) == "Permission denied")

		-- nothing outside the directory
		for _, name in ipairs({"../secret.txt", outside, "link.txt", "lib/../../secret.txt"}) do
			local f, err = io.open(name)
			assert(f == nil, name)
			assert(not pcall(dofile, name), name)
		end
		assert(io.popen == nil and io.tmpfile == nil and os.execute == nil and os.tmpname == nil)
	`)
}

func TestFilesReadWrite(t *testing.T) {
	dir, outside := sandboxDir(t)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// without Libs or SafeLibs, all libraries are opened
	L := New(Files(root, ReadWrite))
	L.Set("outside", outside)
	run(t, L, `
		local f = assert(io.open("save.txt", "w"))
		f:write("level 3")
		f:close()
		assert(os.rename("save.txt", "save2.txt"))
		assert(io.open("save2.txt"):read("a") == "level 3")
		io.output("log.txt")
		io.write("logged")
		io.close()
		io.output(io.stdout)
		assert(os.remove("log.txt"))
		assert(os.remove("data.txt"))
		-- escapes still fail
		assert(io.open("../evil.txt", "w") == nil)
		assert(io.open(outside, "a") == nil)
		assert(io.open("link.txt", "w") == nil)
		assert(os.remove("../secret.txt") == nil)
		assert(os.rename("save2.txt", "../moved.txt") == nil)
		assert(io.popen == nil and os.execute == nil and os.getenv)
	`)
	if b, err := os.ReadFile(filepath.Join(dir, "save2.txt")); err != nil || string(b) != "level 3" {
		t.Errorf("save2.txt: %q %v", b, err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "secret" {
		t.Error("the file outside was changed")
	}
	for _, name := range []string{"evil.txt", "moved.txt"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(dir), name)); err == nil {
			t.Errorf("%s was created outside the directory", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "log.txt")); err == nil {
		t.Error("log.txt not removed")
	}
	if !strings.HasSuffix(dir, "mod") {
		t.Fatal(dir)
	}
}

func TestNewDefaultUnrestricted(t *testing.T) {
	L := New()
	run(t, L, `assert(io.popen and os.execute and dofile and debug.sethook)`)
}
