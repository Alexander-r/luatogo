package luatogo

import (
	"fmt"
	"os"
	"strings"
)

const (
	luaPathDefault = "/usr/local/share/lua/5.5/?.lua;/usr/local/share/lua/5.5/?/init.lua;" +
		"/usr/local/lib/lua/5.5/?.lua;/usr/local/lib/lua/5.5/?/init.lua;" +
		"./?.lua;./?/init.lua"
	luaCPathDefault = "/usr/local/lib/lua/5.5/?.so;/usr/local/lib/lua/5.5/loadall.so;./?.so"
)

func envPath(envname, dft string) string {
	path, ok := os.LookupEnv(envname + "_5_5")
	if !ok {
		path, ok = os.LookupEnv(envname)
	}
	if !ok {
		return dft
	}
	i := strings.Index(path, ";;")
	if i < 0 {
		return path
	}
	var b strings.Builder
	if i > 0 {
		b.WriteString(path[:i])
		b.WriteByte(';')
	}
	b.WriteString(dft)
	if i < len(path)-2 {
		b.WriteByte(';')
		b.WriteString(path[i+2:])
	}
	return b.String()
}

// searchPath looks for name in path, returning the file name or an error
// message listing the files tried.
func (L *State) searchPath(name, path, sep, dirsep string) (string, string) {
	if sep != "" && strings.Contains(name, sep) {
		name = strings.ReplaceAll(name, sep, dirsep)
	}
	path = strings.ReplaceAll(path, "?", name)
	for _, fname := range strings.Split(path, ";") {
		if fname == "" {
			continue
		}
		if L.fsReadable(fname) {
			return fname, ""
		}
	}
	return "", "no file '" + strings.ReplaceAll(path, ";", "'\n\tno file '") + "'"
}

func (L *State) openPackage() {
	pkg := NewTable(0, 8)
	preload := NewTable(0, 0)
	L.registry.RawSet("_PRELOAD", preload)
	pkg.RawSet("loaded", L.loaded)
	pkg.RawSet("preload", preload)
	if L.IgnoreEnv {
		pkg.RawSet("path", luaPathDefault)
		pkg.RawSet("cpath", luaCPathDefault)
		L.registry.RawSet("LUA_NOENV", true)
	} else {
		pkg.RawSet("path", envPath("LUA_PATH", luaPathDefault))
		pkg.RawSet("cpath", envPath("LUA_CPATH", luaCPathDefault))
	}
	pkg.RawSet("config", "/\n;\n?\n!\n-\n")
	pkg.RawSet("searchpath", NewFunction("searchpath", func(L *State, args []Value) ([]Value, error) {
		f, msg := L.searchPath(L.CheckString(args, 1), L.CheckString(args, 2),
			L.OptString(args, 3, "."), L.OptString(args, 4, "/"))
		if f == "" {
			return []Value{nil, msg}, nil
		}
		return []Value{f}, nil
	}))
	pkg.RawSet("loadlib", NewFunction("loadlib", func(L *State, args []Value) ([]Value, error) {
		L.CheckString(args, 1)
		L.CheckString(args, 2)
		return []Value{nil, "dynamic libraries not enabled; check your Lua installation", "absent"}, nil
	}))
	findFile := func(L *State, name, pname string) (string, string) {
		p, ok := pkg.RawGet(pname).(string)
		if !ok {
			L.errorf("'package.%s' must be a string", pname)
		}
		return L.searchPath(name, p, ".", "/")
	}
	searchers := NewTable(6, 0)
	searchers.RawSet(int64(1), NewFunction("searcher_preload", func(L *State, args []Value) ([]Value, error) {
		name := L.CheckString(args, 1)
		if v := preload.RawGet(name); v != nil {
			return []Value{v, ":preload:"}, nil
		}
		return []Value{fmt.Sprintf("no field package.preload['%s']", name)}, nil
	}))
	// modules registered from Go, then Lua scripts from Go file systems
	searchers.RawSet(int64(2), NewFunction("searcher_Go", searcherGo))
	searchers.RawSet(int64(3), NewFunction("searcher_FS", searcherFS))
	searchers.RawSet(int64(4), NewFunction("searcher_Lua", func(L *State, args []Value) ([]Value, error) {
		name := L.CheckString(args, 1)
		fname, msg := findFile(L, name, "path")
		if fname == "" {
			return []Value{msg}, nil
		}
		fn, err := L.loadFile(fname, "bt", L.globals)
		if err != nil {
			L.errorf("error loading module '%s' from file '%s':\n\t%s", name, fname, L.ToString(err.Value))
		}
		return []Value{fn, fname}, nil
	}))
	searchers.RawSet(int64(5), NewFunction("searcher_C", func(L *State, args []Value) ([]Value, error) {
		name := L.CheckString(args, 1)
		_, msg := findFile(L, name, "cpath")
		return []Value{msg}, nil
	}))
	searchers.RawSet(int64(6), NewFunction("searcher_Croot", func(L *State, args []Value) ([]Value, error) {
		name := L.CheckString(args, 1)
		root := name
		if i := strings.IndexByte(name, '.'); i >= 0 {
			root = name[:i]
		} else {
			return nil, nil
		}
		_, msg := findFile(L, root, "cpath")
		return []Value{msg}, nil
	}))
	pkg.RawSet("searchers", searchers)
	L.setLoaded("package", pkg)

	L.globals.RawSet("require", NewFunction("require", func(L *State, args []Value) ([]Value, error) {
		name := L.CheckString(args, 1)
		if v := L.loaded.RawGet(name); truthy(v) {
			return []Value{v}, nil
		}
		ss, ok := pkg.RawGet("searchers").(*Table)
		if !ok {
			L.errorf("'package.searchers' must be a table")
		}
		var msg strings.Builder
		var loader, data Value
		for i := int64(1); ; i++ {
			s := ss.RawGet(i)
			if s == nil {
				L.errorf("module '%s' not found:%s", name, msg.String())
			}
			r := L.cur.call(s, []Value{name}, nil)
			if _, isf := first(r).(*Function); isf {
				loader = r[0]
				if len(r) > 1 {
					data = r[1]
				}
				break
			}
			if str, ok := toStringCoerce(first(r)); ok {
				msg.WriteString("\n\t")
				msg.WriteString(str)
			}
		}
		res := first(L.cur.call(loader, []Value{name, data}, nil))
		if res != nil {
			L.loaded.RawSet(name, res)
		}
		if L.loaded.RawGet(name) == nil {
			L.loaded.RawSet(name, true)
		}
		return []Value{L.loaded.RawGet(name), data}, nil
	}))
}
