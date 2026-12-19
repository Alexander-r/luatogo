// Command luatogo is a standalone Lua 5.5 interpreter. It accepts the same
// options as the reference 'lua' program:
//
//	luatogo [options] [script [args]]
//
//	-e stat   execute string 'stat'
//	-i        enter interactive mode after executing 'script'
//	-l mod    require library 'mod' into global 'mod'
//	-l g=mod  require library 'mod' into global 'g'
//	-v        show version information
//	-E        ignore environment variables
//	-W        turn warnings on
//	--        stop handling options
//	-         stop handling options and execute stdin
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/Alexander-r/luatogo"
)

const copyright = "Lua 5.5.1  Copyright (C) 1994-2026 Lua.org, PUC-Rio"

var progname = "lua"

const (
	hasError = 1
	hasI     = 2
	hasV     = 4
	hasE     = 8
	hasEnvE  = 16
)

func message(pname, msg string) {
	if pname != "" {
		fmt.Fprintf(os.Stderr, "%s: ", pname)
	}
	fmt.Fprintf(os.Stderr, "%s\n", msg)
}

// msghandler adds a traceback to error messages.
func msghandler(L *luatogo.State) *luatogo.Function {
	return luatogo.NewFunction("msghandler", func(L *luatogo.State, args []luatogo.Value) ([]luatogo.Value, error) {
		var v luatogo.Value
		if len(args) > 0 {
			v = args[0]
		}
		var msg string
		switch x := v.(type) {
		case string:
			msg = x
		case int64, float64:
			msg = L.ToString(x)
		default:
			if mt := L.GetMetafield(v, "__tostring"); mt != nil {
				if s, ok := L.CallValue(mt, v)[0].(string); ok {
					return []luatogo.Value{s}, nil
				}
			}
			msg = fmt.Sprintf("(error object is a %s value)", luatogo.TypeName(v))
		}
		return []luatogo.Value{L.Traceback(msg, 1)}, nil
	})
}

// docall runs f with a traceback message handler and reports errors. A
// first Ctrl-C interrupts the Lua code; a second one kills the program.
func docall(L *luatogo.State, f luatogo.Value, args ...any) ([]luatogo.Value, bool) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	done := make(chan struct{})
	go func() {
		select {
		case <-sig:
			signal.Reset(os.Interrupt)
			L.Interrupt()
		case <-done:
		}
	}()
	rets, err := L.XPCall(f, msghandler(L), args...)
	close(done)
	signal.Stop(sig)
	if err != nil {
		report(err)
		return nil, false
	}
	return rets, true
}

func report(err error) {
	msg := "(error message not a string)"
	if e, ok := err.(*luatogo.Error); ok {
		switch v := e.Value.(type) {
		case string:
			msg = v
		case int64, float64:
			msg = fmt.Sprint(v)
		}
	} else {
		msg = err.Error()
	}
	message(progname, msg)
}

func dochunk(L *luatogo.State, fn *luatogo.Function, err error) bool {
	if err != nil {
		report(err)
		return false
	}
	_, ok := docall(L, fn)
	return ok
}

func dostring(L *luatogo.State, s, name string) bool {
	fn, err := L.LoadText(s, name)
	return dochunk(L, fn, err)
}

func dofile(L *luatogo.State, name string) bool {
	fn, err := L.LoadFile(name)
	return dochunk(L, fn, err)
}

func dolibrary(L *luatogo.State, globname string) bool {
	modname := globname
	if i := strings.IndexByte(globname, '='); i >= 0 {
		modname = globname[i+1:]
		globname = globname[:i]
	} else if i := strings.IndexByte(globname, '-'); i >= 0 {
		globname = globname[:i] // drop the version suffix
	}
	rets, ok := docall(L, L.Get("require"), modname)
	if !ok {
		return false
	}
	L.Globals().RawSet(globname, first(rets))
	return true
}

func first(v []luatogo.Value) luatogo.Value {
	if len(v) == 0 {
		return nil
	}
	return v[0]
}

// collectargs scans the options; first is the index of the script name
// (0 if none) or of the bad option.
func collectargs(argv []string) (args int, first int) {
	if len(argv) > 0 && argv[0] != "" {
		progname = argv[0]
	}
	for i := 1; i < len(argv); i++ {
		first = i
		a := argv[i]
		if !strings.HasPrefix(a, "-") {
			return args, i
		}
		switch {
		case a == "--":
			if i+1 < len(argv) {
				return args, i + 1
			}
			return args, 0
		case a == "-":
			return args, i
		case a == "-E":
			args |= hasEnvE
		case a == "-W":
		case a == "-i":
			args |= hasI | hasV
		case a == "-v":
			args |= hasV
		case strings.HasPrefix(a, "-e") || strings.HasPrefix(a, "-l"):
			if a[1] == 'e' {
				args |= hasE
			}
			if len(a) == 2 {
				i++
				if i >= len(argv) || strings.HasPrefix(argv[i], "-") {
					return hasError, first
				}
			}
		default:
			return hasError, first
		}
	}
	return args, 0
}

func printUsage(bad string) {
	fmt.Fprintf(os.Stderr, "%s: ", progname)
	if len(bad) > 1 && (bad[1] == 'e' || bad[1] == 'l') {
		fmt.Fprintf(os.Stderr, "'%s' needs argument\n", bad)
	} else {
		fmt.Fprintf(os.Stderr, "unrecognized option '%s'\n", bad)
	}
	fmt.Fprintf(os.Stderr, "usage: %s [options] [script [args]]\n"+
		"Available options are:\n"+
		"  -e stat   execute string 'stat'\n"+
		"  -i        enter interactive mode after executing 'script'\n"+
		"  -l mod    require library 'mod' into global 'mod'\n"+
		"  -l g=mod  require library 'mod' into global 'g'\n"+
		"  -v        show version information\n"+
		"  -E        ignore environment variables\n"+
		"  -W        turn warnings on\n"+
		"  --        stop handling options\n"+
		"  -         stop handling options and execute stdin\n", progname)
}

// runargs executes the -e, -l and -W options.
func runargs(L *luatogo.State, argv []string, n int) bool {
	for i := 1; i < n; i++ {
		a := argv[i]
		switch a[1] {
		case 'e', 'l':
			extra := a[2:]
			if extra == "" {
				i++
				extra = argv[i]
			}
			var ok bool
			if a[1] == 'e' {
				ok = dostring(L, extra, "=(command line)")
			} else {
				ok = dolibrary(L, extra)
			}
			if !ok {
				return false
			}
		case 'W':
			L.SetWarnings(true)
		}
	}
	return true
}

func handleLuaInit(L *luatogo.State, noenv bool) bool {
	if noenv {
		return true
	}
	name := "=LUA_INIT_5_5"
	init, ok := os.LookupEnv("LUA_INIT_5_5")
	if !ok {
		name = "=LUA_INIT"
		init, ok = os.LookupEnv("LUA_INIT")
	}
	if !ok {
		return true
	}
	if strings.HasPrefix(init, "@") {
		return dofile(L, init[1:])
	}
	return dostring(L, init, name)
}

func handleScript(L *luatogo.State, argv []string, script int) bool {
	fname := argv[script]
	if fname == "-" && argv[script-1] != "--" {
		fname = ""
	}
	fn, err := L.LoadFile(fname)
	if err != nil {
		report(err)
		return false
	}
	var args []any
	if t, ok := L.Get("arg").(*luatogo.Table); ok {
		for i := int64(1); i <= t.Len(); i++ {
			args = append(args, t.GetInt(i))
		}
	} else {
		L.CallValue(luatogo.NewFunction("", func(L *luatogo.State, _ []luatogo.Value) ([]luatogo.Value, error) {
			return nil, fmt.Errorf("'arg' is not a table")
		}))
	}
	_, ok := docall(L, fn, args...)
	return ok
}

func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// ---------------------------------------------------------------------
// REPL

func prompt(L *luatogo.State, firstline bool) string {
	name := "_PROMPT"
	def := "> "
	if !firstline {
		name = "_PROMPT2"
		def = ">> "
	}
	if v := L.Globals().RawGet(name); v != nil {
		return L.ToString(v)
	}
	return def
}

func incomplete(err error) bool {
	if e, ok := err.(*luatogo.Error); ok {
		if s, ok := e.Value.(string); ok {
			return strings.HasSuffix(s, "<eof>")
		}
	}
	return false
}

func doREPL(L *luatogo.State) {
	old := progname
	progname = ""
	in := bufio.NewReader(os.Stdin)
	readline := func(firstline bool) (string, bool) {
		fmt.Fprint(os.Stdout, prompt(L, firstline))
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return "", false
		}
		return strings.TrimSuffix(line, "\n"), true
	}
	for {
		line, ok := readline(true)
		if !ok {
			break
		}
		fn, err := L.LoadText("return "+line+";", "=stdin")
		if err != nil {
			trimmed := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(trimmed, "local") && len(trimmed) > 5 && strings.ContainsRune(" \t", rune(trimmed[5])) {
				fmt.Fprintln(os.Stderr, "warning: locals do not survive across lines in interactive mode")
			}
			for {
				fn, err = L.LoadText(line, "=stdin")
				if !incomplete(err) {
					break
				}
				more, ok := readline(false)
				if !ok {
					break
				}
				line += "\n" + more
			}
		}
		if err != nil {
			report(err)
			continue
		}
		rets, ok := docall(L, fn)
		if ok && len(rets) > 0 {
			args := make([]any, len(rets))
			for i, r := range rets {
				args[i] = r
			}
			if _, err := L.PCall(L.Get("print"), args...); err != nil {
				message(progname, fmt.Sprintf("error calling 'print' (%s)", err))
			}
		}
	}
	fmt.Fprintln(os.Stdout)
	progname = old
}

func main() {
	argv := os.Args
	args, script := collectargs(argv)
	L := luatogo.NewBare()
	L.ExitProcess = true
	L.InterruptAsError = true
	if args == hasError {
		printUsage(argv[script])
		os.Exit(1)
	}
	if args&hasV != 0 {
		fmt.Println(copyright)
	}
	L.IgnoreEnv = args&hasEnvE != 0
	L.OpenLibs()
	// create the 'arg' table: the script name at index 0, its arguments at
	// positive indices, the interpreter and options at negative ones (with
	// no script, the interpreter's name is at index 0)
	argt := luatogo.NewTable(len(argv), 0)
	for i, a := range argv {
		argt.RawSet(int64(i-script), a)
	}
	L.Globals().RawSet("arg", argt)
	ok := func() bool {
		if !handleLuaInit(L, L.IgnoreEnv) {
			return false
		}
		optlim := len(argv)
		if script > 0 {
			optlim = script
		}
		if !runargs(L, argv, optlim) {
			return false
		}
		if script > 0 {
			if !handleScript(L, argv, script) {
				return false
			}
		}
		if args&hasI != 0 {
			doREPL(L)
		} else if script < 1 && args&(hasE|hasV) == 0 {
			if stdinIsTTY() {
				fmt.Println(copyright)
				doREPL(L)
			} else {
				dofile(L, "")
			}
		}
		return true
	}()
	L.Close()
	if !ok {
		os.Exit(1)
	}
}
