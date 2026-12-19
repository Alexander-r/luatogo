package luatogo

import (
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"unicode"
)

// Go-native modules for require.
//
// Modules registered from Go are found by require through a searcher
// placed right after package.preload; Lua scripts can also be loaded from
// any fs.FS (embedded files, archives...) through a second searcher placed
// before the one that reads package.path. Modules are built the first time
// they are required and cached in package.loaded, as for any module.

// ModuleLoader builds a module the first time it is required. The returned
// value (usually a table) is what require returns.
type ModuleLoader func(L *State) (Value, error)

// Methods describes the exported methods of a Go value, to be used as the
// members of a module (see MethodsOf).
type Methods struct {
	v reflect.Value
}

// MethodsOf returns the exported methods of obj (usually a pointer to a
// struct) for RegisterModule or ModuleOf. In Lua, method names start with
// a lowercase letter: Play becomes play, PlaySound playSound, ID id.
func MethodsOf(obj any) Methods {
	return Methods{v: reflect.ValueOf(obj)}
}

type scriptSource struct {
	fsys     fs.FS
	patterns []string
}

type moduleState struct {
	goModules     map[string]ModuleLoader
	scriptSources []scriptSource
}

// Preload registers a module built by loader the first time a script
// requires it.
func (L *State) Preload(name string, loader ModuleLoader) {
	if L.goModules == nil {
		L.goModules = map[string]ModuleLoader{}
	}
	L.goModules[name] = loader
}

// RegisterModule registers a module whose members are given by members:
// either a map[string]any or Methods (see MethodsOf). In a map, Go
// functions are wrapped as with Register, pointers are bound live as with
// Bind (Lua reads and writes the Go variable), and other values are
// converted with ToValue. The module table is built the first time a
// script requires it.
func (L *State) RegisterModule(name string, members any) {
	L.Preload(name, func(L *State) (Value, error) {
		return ModuleOf(L, members)
	})
}

// ModuleOf builds a module table from members (see RegisterModule).
func ModuleOf(L *State, members any) (*Table, error) {
	t := &Table{}
	switch m := members.(type) {
	case Methods:
		addMethods(L, t, m)
	case map[string]any:
		// sorted, so that bindings are installed in a stable order
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := addMember(L, t, name, m[name]); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("luatogo: module members must be a map[string]any or Methods, got %T", members)
	}
	return t, nil
}

func addMember(L *State, t *Table, name string, v any) error {
	switch x := v.(type) {
	case Methods:
		sub := &Table{}
		addMethods(L, sub, x)
		t.RawSet(name, sub)
		return nil
	case nil, bool, int64, float64, string, *Table, *Function, *Coroutine, *Userdata, LightUserdata, *goProxy:
		t.RawSet(name, x)
		return nil
	case GoFunc:
		t.RawSet(name, NewFunction(name, x))
		return nil
	case func(*State, []Value) ([]Value, error):
		t.RawSet(name, NewFunction(name, x))
		return nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Func:
		if rv.IsNil() {
			return nil
		}
		t.RawSet(name, L.wrapFunc(name, rv))
	case reflect.Pointer:
		if rv.IsNil() {
			return fmt.Errorf("luatogo: module member %q is a nil pointer", name)
		}
		L.bindVar(t, name, rv.Elem()) // live variable
	default:
		t.RawSet(name, ToValue(v))
	}
	return nil
}

func addMethods(L *State, t *Table, m Methods) {
	v := m.v
	if !v.IsValid() {
		return
	}
	tp := v.Type()
	for i := 0; i < tp.NumMethod(); i++ {
		meth := tp.Method(i)
		if !meth.IsExported() {
			continue
		}
		name := luaMethodName(meth.Name)
		t.RawSet(name, L.wrapFunc(name, v.Method(i)))
	}
}

// luaMethodName lowercases the leading uppercase letters of a Go name:
// Play -> play, PlaySound -> playSound, ID -> id, HTTPGet -> httpGet.
func luaMethodName(name string) string {
	runes := []rune(name)
	n := 0
	for n < len(runes) && unicode.IsUpper(runes[n]) {
		n++
	}
	switch {
	case n == 0:
		return name
	case n == 1 || n == len(runes):
		// Play -> play, ID -> id
	default:
		n-- // HTTPGet: keep the G of Get uppercase
	}
	for i := 0; i < n; i++ {
		runes[i] = unicode.ToLower(runes[i])
	}
	return string(runes)
}

// AddScriptSource makes require load Lua modules from fsys (for example
// files embedded with go:embed, or an archive). pattern is like
// package.path: '?' is replaced by the module name with dots turned into
// '/', and several patterns can be separated by ';'. For example
// "scripts/?.lua;scripts/?/init.lua" loads require("ai.enemy") from
// scripts/ai/enemy.lua. Sources are searched in the order they were added,
// before package.path.
func (L *State) AddScriptSource(fsys fs.FS, pattern string) {
	var pats []string
	for _, p := range strings.Split(pattern, ";") {
		if p != "" {
			pats = append(pats, p)
		}
	}
	L.scriptSources = append(L.scriptSources, scriptSource{fsys: fsys, patterns: pats})
}

// searcherGo finds modules registered from Go.
func searcherGo(L *State, args []Value) ([]Value, error) {
	name := L.CheckString(args, 1)
	loader, ok := L.goModules[name]
	if !ok {
		return nil, nil // no message: nothing was registered under this name
	}
	fn := NewFunction(name, func(L *State, args []Value) ([]Value, error) {
		v, err := loader(L)
		if err != nil {
			return nil, err
		}
		return []Value{v}, nil
	})
	return []Value{fn, ":go:"}, nil
}

// searcherFS finds Lua modules in the script sources.
func searcherFS(L *State, args []Value) ([]Value, error) {
	name := L.CheckString(args, 1)
	if len(L.scriptSources) == 0 {
		return nil, nil
	}
	file := strings.ReplaceAll(name, ".", "/")
	var tried strings.Builder
	for _, src := range L.scriptSources {
		for _, p := range src.patterns {
			path := strings.ReplaceAll(p, "?", file)
			data, err := fs.ReadFile(src.fsys, path)
			if err != nil {
				if tried.Len() > 0 {
					tried.WriteString("\n\t")
				}
				fmt.Fprintf(&tried, "no file '%s'", path)
				continue
			}
			text := string(data)
			if strings.HasPrefix(text, "\xEF\xBB\xBF") {
				text = text[3:]
			}
			text = skipShebang(text)
			fn, lerr := L.loadChunk(text, "@"+path, "bt", L.globals)
			if lerr != nil {
				L.errorf("error loading module '%s' from file '%s':\n\t%s", name, path, L.ToString(lerr.Value))
			}
			return []Value{fn, path}, nil
		}
	}
	return []Value{tried.String()}, nil
}
