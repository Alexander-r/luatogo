package luatogo

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// Sandboxing: choosing the libraries a state opens, and where its scripts
// can reach files.

// Option configures a state created by New.
type Option func(*config)

type config struct {
	full  map[string]bool // libraries opened in full
	safe  bool            // SafeLibs
	files *fileAccess     // nil: the files of the OS, unrestricted
}

// libOrder is the order in which libraries are opened.
var libOrder = []string{"base", "package", "coroutine", "table", "io", "os", "string", "math", "utf8", "debug"}

// Libs opens the named standard libraries in full: "base", "package",
// "coroutine", "table", "io", "os", "string", "math", "utf8" and "debug".
// With Libs or SafeLibs, New opens only the libraries they name; without
// either, it opens all of them. An unknown name panics.
func Libs(names ...string) Option {
	for _, n := range names {
		if !isLibName(n) {
			panic(fmt.Sprintf("luatogo: unknown library %q", n))
		}
	}
	return func(c *config) {
		if c.full == nil {
			c.full = map[string]bool{}
		}
		for _, n := range names {
			c.full[n] = true
		}
	}
}

// SafeLibs opens the parts of the standard libraries that cannot reach
// outside the state, for scripts that should not be trusted with the
// process or the machine:
//
//   - base, without dofile and loadfile, and collectgarbage refuses "stop"
//     (it would pause Go's garbage collector for the whole process);
//   - coroutine, table, string, math and utf8;
//   - os with only clock, date, difftime and time;
//   - debug with only traceback;
//   - package and require, loading modules registered from Go
//     (RegisterModule, Preload) and Lua scripts from AddScriptSource.
//
// Scripts get no file access, unless Files is also given: then dofile,
// loadfile, require, the io library (without popen and tmpfile) and
// os.remove and os.rename work within the given directory.
//
// A library also named by Libs is opened in full.
var SafeLibs Option = func(c *config) { c.safe = true }

// FileMode is the access Files grants.
type FileMode int

const (
	ReadOnly  FileMode = iota // files can be read, not changed
	ReadWrite                 // files can be read, created, changed and removed
)

// Files confines the files that scripts can reach to the directory root:
// io.open, io.lines, io.input, io.output, dofile, loadfile, require,
// package.searchpath, os.remove and os.rename resolve names inside it, and
// names that lead outside it (through "..", an absolute path or a symbolic
// link) fail. Functions that would escape it are removed: io.popen,
// io.tmpfile, os.execute and os.tmpname. With ReadOnly, opening a file for
// writing, os.remove and os.rename fail with "Permission denied".
//
// The state does not close root. Host calls such as DoFile and LoadFile
// are not restricted.
func Files(root *os.Root, mode FileMode) Option {
	if root == nil {
		panic("luatogo: Files needs a root")
	}
	return func(c *config) {
		c.files = &fileAccess{root: root, readOnly: mode == ReadOnly}
	}
}

// New creates a new Lua state. With no options it opens all the standard
// libraries, with unrestricted file access; options choose the libraries
// (Libs, SafeLibs) and restrict files (Files).
func New(opts ...Option) *State {
	L := NewBare()
	if len(opts) == 0 {
		L.OpenLibs()
		return L
	}
	var c config
	for _, o := range opts {
		o(&c)
	}
	if c.files == nil && c.safe {
		c.files = &fileAccess{none: true}
	}
	L.files = c.files
	all := c.full == nil && !c.safe
	for _, name := range libOrder {
		switch {
		case all || c.full[name]:
			libOpeners[name](L)
		case c.safe:
			L.openSafe(name)
		}
	}
	if L.files != nil {
		L.removeEscapes()
	}
	return L
}

var libOpeners = map[string]func(*State){
	"base":      (*State).openBase,
	"package":   (*State).openPackage,
	"coroutine": (*State).openCoroutine,
	"table":     (*State).openTable,
	"io":        (*State).openIO,
	"os":        (*State).openOS,
	"string":    (*State).openString,
	"math":      (*State).openMath,
	"utf8":      (*State).openUTF8,
	"debug":     (*State).openDebug,
}

func isLibName(n string) bool {
	_, ok := libOpeners[n]
	return ok
}

// openSafe opens the SafeLibs part of a library.
func (L *State) openSafe(name string) {
	hasFiles := !L.files.none
	switch name {
	case "base":
		L.openBase()
		if !hasFiles {
			L.globals.RawSet("dofile", nil)
			L.globals.RawSet("loadfile", nil)
		}
		gc := L.globals.RawGet("collectgarbage").(*Function)
		L.globals.RawSet("collectgarbage", NewFunction("collectgarbage", func(L *State, args []Value) ([]Value, error) {
			if s, ok := arg(args, 1).(string); ok && s == "stop" {
				L.ArgError(1, "option 'stop' is not allowed")
			}
			return gc.gofn(L, args)
		}))
	case "package":
		L.openPackage()
		pkg := L.loaded.RawGet("package").(*Table)
		pkg.RawSet("loadlib", nil)
		pkg.RawSet("cpath", "")
		if hasFiles {
			pkg.RawSet("path", "?.lua;?/init.lua")
		} else {
			pkg.RawSet("path", "")
		}
		// no C searchers
		s := pkg.RawGet("searchers").(*Table)
		s.RawSet(int64(6), nil)
		s.RawSet(int64(5), nil)
	case "coroutine", "table", "string", "math", "utf8":
		libOpeners[name](L)
	case "io":
		if hasFiles {
			L.openIO()
		}
	case "os":
		L.openOS()
		keep := map[string]bool{"clock": true, "date": true, "difftime": true, "time": true}
		if hasFiles {
			keep["remove"], keep["rename"] = true, true
		}
		keepOnly(L.loaded.RawGet("os").(*Table), keep)
	case "debug":
		L.openDebug()
		keepOnly(L.loaded.RawGet("debug").(*Table), map[string]bool{"traceback": true})
	}
}

// keepOnly removes the fields of lib not in keep.
func keepOnly(lib *Table, keep map[string]bool) {
	var drop []string
	lib.ForEach(func(k, _ Value) bool {
		if s, ok := k.(string); ok && !keep[s] {
			drop = append(drop, s)
		}
		return true
	})
	for _, s := range drop {
		lib.RawSet(s, nil)
	}
}

// removeEscapes removes the functions that would reach files outside the
// allowed directory: running programs and temporary files.
func (L *State) removeEscapes() {
	if lib, ok := L.loaded.RawGet("io").(*Table); ok {
		lib.RawSet("popen", nil)
		lib.RawSet("tmpfile", nil)
	}
	if lib, ok := L.loaded.RawGet("os").(*Table); ok {
		lib.RawSet("execute", nil)
		lib.RawSet("tmpname", nil)
	}
}

// fileAccess restricts the files scripts can reach. A nil *fileAccess
// means the files of the OS, unrestricted.
type fileAccess struct {
	none     bool     // no file access at all
	root     *os.Root // names resolve inside root
	readOnly bool
}

var errNotAllowed = fs.ErrPermission // reported as "Permission denied"

const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_CREATE | os.O_TRUNC | os.O_APPEND

// fsOpen opens a file for a script.
func (L *State) fsOpen(name string, flag int, perm fs.FileMode) (*os.File, error) {
	fa := L.files
	switch {
	case fa == nil:
		return os.OpenFile(name, flag, perm)
	case fa.none || fa.readOnly && flag&writeFlags != 0:
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotAllowed}
	}
	return fa.root.OpenFile(name, flag, perm)
}

// fsReadFile reads a whole file for a script.
func (L *State) fsReadFile(name string) ([]byte, error) {
	if L.files == nil {
		return os.ReadFile(name)
	}
	f, err := L.fsOpen(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// fsReadable reports whether a script can open name for reading.
func (L *State) fsReadable(name string) bool {
	f, err := L.fsOpen(name, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// fsRemove removes a file or an empty directory for a script.
func (L *State) fsRemove(name string) error {
	fa := L.files
	switch {
	case fa == nil:
		err := syscall.Unlink(name)
		if err == syscall.EISDIR || err == syscall.EPERM {
			err = syscall.Rmdir(name)
		}
		return err
	case fa.none || fa.readOnly:
		return &fs.PathError{Op: "remove", Path: name, Err: errNotAllowed}
	}
	return fa.root.Remove(name)
}

// fsRename renames a file for a script.
func (L *State) fsRename(from, to string) error {
	fa := L.files
	switch {
	case fa == nil:
		return os.Rename(from, to)
	case fa.none || fa.readOnly:
		return &fs.PathError{Op: "rename", Path: from, Err: errNotAllowed}
	}
	return fa.root.Rename(from, to)
}

// trimPathError returns the error inside a *fs.PathError or
// *os.LinkError, so that messages do not repeat the file name.
func trimPathError(err error) error {
	switch e := err.(type) {
	case *fs.PathError:
		return e.Err
	case *os.LinkError:
		return e.Err
	}
	return err
}
