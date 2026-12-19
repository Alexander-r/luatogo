# luatogo

A Lua 5.5 interpreter written in pure Go (no cgo, no dependencies outside
the standard library), meant to be embedded as a scripting engine (for
example in games) or used standalone to run `.lua` files.

```go
import "github.com/Alexander-r/luatogo"

L := luatogo.New()                           // state with the standard libraries
L.DoString(`print("hello from Lua")`)
```

## Standalone use

```sh
go build -o luatogo ./cmd/luatogo
./luatogo script.lua arg1 arg2
./luatogo -e 'print(1 + 2)'
./luatogo                                  # interactive prompt
```

`cmd/luatogo` accepts the same options as the reference `lua` program
(`-e`, `-l`, `-i`, `-v`, `-E`, `-W`, `--`, `-`), honors `LUA_INIT`, sets
the `arg` table, and reports errors with a traceback. Ctrl-C interrupts
the running script.

## Embedding

Runnable programs in [`examples/`](examples) show each part of the API;
`go test ./examples/...` checks their output:

| Example | Shows |
|---|---|
| [`embed`](examples/embed/main.go) | running code, dotted-path variables, calling Lua from Go, errors |
| [`extend`](examples/extend/main.go) | Go functions (raw and plain), Lua callbacks, Go errors |
| [`bind`](examples/bind/main.go) | live binding of Go structs, methods, `Proxy` |
| [`modules`](examples/modules/main.go) | `require`: Go modules, methods, lazy modules, embedded scripts |
| [`sandbox`](examples/sandbox/main.go) | `SafeLibs`, `Files`, `os.exit`, time limits |
| [`game`](examples/game/main.go) | a game loop: per-frame behaviours, coroutine sequences, reloading |

Run one with `go run ./examples/game`.

### Running code

```go
L := luatogo.New()
rets, err := L.DoString(`return 1 + 2`)  // rets[0] == int64(3)
_, err = L.DoFile("game.lua")
fn, err := L.Load(src, "=chunkname")    // compile only
rets, err = L.PCall(fn, args...)
```

The calls that run Lua code from Go (`DoString`, `DoFile`, `Call`,
`PCall`...) and those that change variables (`Set`, `Delete`, `Register`,
`Bind`) return a Go `error`, so a broken script cannot crash the program.
Lua errors are `*luatogo.Error`, with the Lua error value in `Value` and a
stack traceback in `Traceback`. A Go panic in a function called by Lua
becomes a Lua error too.

The exception is the group of functions meant for Go functions that Lua
calls: `CallValue`, `Index`, `SetIndex`, `Len`, `Equal`, `LessThan`,
`Arith`, `ToString`, `ArgError`, `TypeError` and the `Check*`/`Opt*`
helpers. They raise Lua errors as Go panics, which the calling script
receives. Don't call them from elsewhere, such as a game loop, where
nothing catches the panic.

Two things need more care: a script that never ends, which only stops if you
set a [time limit](#time-limits), and one that uses up all the memory, which
makes Go end the process.

A script that calls `os.exit` does not end your program: it stops, its
to-be-closed variables are closed, and the call that ran it returns an
`*luatogo.Error` with `Exited` set and the code in `ExitCode`
(`os.exit(code, true)` also closes the state). Set `L.ExitProcess = true`
to let `os.exit` end the process, as the `luatogo` command does.

### Lua values in Go

Lua values are plain Go values:

| Lua      | Go                   |
|----------|----------------------|
| nil      | `nil`                |
| boolean  | `bool`               |
| integer  | `int64`              |
| float    | `float64`            |
| string   | `string`             |
| table    | `*luatogo.Table`     |
| function | `*luatogo.Function`  |
| thread   | `*luatogo.Coroutine` |
| userdata | `*luatogo.Userdata`  |

### Variables (properties-style access)

Variables are read and written with dotted paths starting at the globals.
Go and Lua see the same tables, so changes on either side are visible
immediately.

```go
err := L.Set("config.window.width", 800)   // creates config and config.window
w := L.MustInt("config.window.width")      // 800
title, err := L.GetString("config.title")  // ErrNotFound / ErrWrongType
err = L.Delete("config.title")
t := L.Globals()                           // *Table: RawGet, RawSet, GetInt, GetStr, Len, Next, ForEach...
```

`Set` converts Go values with `ToValue`: all integer types become
`int64`, slices, maps and structs are copied into new tables. `ToGo`
converts back (tables become `[]any` or `map[string]any`).

`Set` and `Delete` fail if a script has replaced a table on the path: after
`config = 5`, setting `config.window.width` returns "attempt to index a
number value (global 'config')". They also fail if a bound Go variable
cannot hold the value or a metamethod raises an error. `Get` returns nil in
such cases, and `GetInt`, `GetString`... return `ErrNotFound`. Inside a Go
function called by Lua, return the error to raise it in the script.

### Binding Go variables

`Bind` shares a Go variable with Lua. The binding is live in both
directions: Lua reads the current Go value, and Lua assignments write the
Go variable (with type conversion; a value that cannot be converted raises
a Lua error).

```go
type Player struct {
    Name  string
    HP    int
    Pos   struct{ X, Y float64 }
    Items []string
    Alias string `lua:"nick"`   // renamed in Lua; `lua:"-"` hides a field
}
func (p *Player) Heal(n int) int { p.HP += n; return p.HP }

player := &Player{Name: "hero", HP: 10}
score := 0
L.Bind("player", player)
L.Bind("game.score", &score)

L.DoString(`
    player.HP = player.HP - 3          -- writes player.HP in Go
    player.Pos.X = 1.5                 -- nested structs are live too
    player.Items[#player.Items+1] = "sword"   -- appends to the Go slice
    player:Heal(5)                     -- calls the Go method
    game.score = game.score + 100      -- writes the Go int
`)
```

Pointers to structs, slices, arrays and maps appear in Lua as proxies
(userdata) supporting indexing, assignment, `#`, `pairs` and method
calls. Pointers to scalars bind the Lua variable itself. `Unbind`
removes a binding.

### Go functions

```go
// Raw form: fastest; args are Lua values, results are Lua values.
L.Register("sum", func(L *luatogo.State, args []luatogo.Value) ([]luatogo.Value, error) {
    var s int64
    for i := range args {
        s += L.CheckInt(args, i+1)     // raises "bad argument #i to 'sum'"
    }
    return []luatogo.Value{s}, nil
})

// Any Go function: arguments and results are converted with reflection.
// A trailing error result is raised as a Lua error; a first *luatogo.State
// parameter receives the state; variadic functions are supported.
L.Register("scale", func(v []float64, k float64) []float64 { ... })
```

Lua functions passed to Go functions taking a `func` parameter are
converted to Go functions that call back into Lua.

### Calling Lua from Go

```go
rets, err := L.Call("game.update", 0.016)   // global function by path
f, _ := L.GetFunction("onHit")
rets, err = L.PCall(f, L.Proxy(player), 10)   // live view of *Player
```

Arguments are converted with `ToValue` (Go structs and slices are copied
into tables); use `L.Proxy(ptr)` to pass a live view instead.

Coroutines can be driven from Go with `NewCoroutine`, `Resume` and
`Status`.

### Modules for `require`

Go code can provide modules that scripts load with `require`. Modules are
built the first time they are required and cached in `package.loaded`.

```go
// A module from a map: Go functions are wrapped (as with Register),
// pointers are bound live (as with Bind), other values are copied.
L.RegisterModule("physics", map[string]any{
    "raycast": world.Raycast,
    "gravity": &world.Gravity,     // Lua reads and writes world.Gravity
    "VERSION": "1.2",
})

// A module from the exported methods of a Go value. In Lua, names start
// with a lowercase letter: Play -> play, PlaySound -> playSound, ID -> id.
L.RegisterModule("audio", luatogo.MethodsOf(audioSystem))

// A module built lazily by Go code, on first require.
L.Preload("pathfinding", func(L *luatogo.State) (luatogo.Value, error) {
    nav := buildNavMesh(level)
    return luatogo.ModuleOf(L, map[string]any{"find": nav.Find})
})

// Lua modules from any fs.FS (embedded files, archives, asset systems).
// '?' is replaced by the module name with dots turned into '/'.
//go:embed scripts
var scripts embed.FS
L.AddScriptSource(scripts, "scripts/?.lua;scripts/?/init.lua")
```

```lua
local physics = require("physics")
physics.gravity = 4.9                -- changes world.Gravity
local enemy = require("ai.enemy")    -- scripts/ai/enemy.lua from the FS
```

`require` searches, in order: `package.preload`, the modules registered
from Go, the script sources (in the order they were added), then
`package.path` on disk. To load scripts only from your own sources, clear
the disk path with `L.Set("package.path", "")`.

### Sandboxing

`New` takes options that choose the libraries and restrict files, for
scripts you do not fully trust (mods, user content):

```go
// only what cannot reach outside the state: no files, no programs, no
// environment, no os.exit, debug.traceback only
L := luatogo.New(luatogo.SafeLibs)

// the same, with files confined to a directory
root, err := os.OpenRoot("mods/mymod/data")
L := luatogo.New(luatogo.SafeLibs, luatogo.Files(root, luatogo.ReadWrite))

// exactly these libraries, in full
L := luatogo.New(luatogo.Libs("base", "string", "table", "math"))
```

- `SafeLibs` opens base (without `dofile` and `loadfile`;
  `collectgarbage("stop")`, which would pause Go's collector for the whole
  process, is refused), coroutine, table, string, math, utf8, `os.clock`,
  `os.date`, `os.difftime`, `os.time`, `debug.traceback`, and `require` for
  modules registered from Go and scripts from `AddScriptSource`. A library
  also given to `Libs` is opened in full.
- `Files(root, mode)` makes every file a script reaches resolve inside
  `root` (an `*os.Root`): `io.open`, `io.lines`, `io.input`/`io.output`,
  `dofile`, `loadfile`, `require`, `package.searchpath`, `os.remove`,
  `os.rename`. Names that lead outside (`..`, absolute paths, symbolic
  links) fail. `io.popen`, `io.tmpfile`, `os.execute` and `os.tmpname` are
  removed. With `ReadOnly`, writing, removing and renaming fail with
  "Permission denied". With `SafeLibs`, `Files` adds `dofile`, `loadfile`,
  the io library (without `popen` and `tmpfile`), `os.remove` and
  `os.rename`. The state does not close `root`.
- Without options, `New()` opens everything with unrestricted file access.
  Host calls (`DoFile`, `LoadFile`) are never restricted.
- Set a [time limit](#time-limits) too. Memory use is not limited yet.

### Time limits

`MaxRunTime` limits how long each call from Go into Lua may run, so that an
endless loop cannot hang the program. It is off (0) by default.

```go
L.MaxRunTime = 50 * time.Millisecond
_, err := L.Call("update", dt)
var lerr *luatogo.Error
if errors.As(err, &lerr) && lerr.TimedOut {
    // stopped: "game.lua:12: time limit exceeded"; lerr.Traceback tells more
}

// another limit for the calls that need it (0: none)
err = L.WithMaxRunTime(2*time.Second, func() error {
    _, err := L.Call("generate_level", seed)
    return err
})
```

- Each call from Go has the whole limit for itself, also inside
  `WithMaxRunTime`. Calls made by a Go function that Lua called are part of
  the outer call and share its limit.
- Scripts cannot catch the stop: it goes through `pcall` and coroutines, and
  `__close` metamethods do not run. The state stays usable, but the script's
  own data may be half-updated, so it is best not to call that script again.
- The program waits until the limit is over. For long work in a game, run a
  coroutine that yields regularly and `Resume` it once per frame: each
  `Resume` has its own limit.
- Go functions are not stopped while they run. This includes library
  functions that wait, such as `os.execute` or reading from a pipe or the
  terminal (`SafeLibs` has none of these), and `load` compiling a huge source.
- `L.Interrupt()` stops the running code in the same way, from any goroutine
  (`Interrupted` is set in the error), e.g. for a "stop" button. With
  `L.InterruptAsError = true` it raises an ordinary Lua error instead, which
  scripts can catch, as Ctrl-C does in the `luatogo` command.

### Other

- `L.Stdout`, `L.Stderr`, `L.Stdin` redirect the standard streams.
- `L.MaxCallDepth` limits recursion (default 200000).
- `L.Close()` runs pending finalizers and flushes output.
- A `State` must not be used from several goroutines at the same time;
  independent states can run in parallel.

## Design

- `syntax/`: lexer and parser producing an AST. Variable
  scopes are resolved while parsing (locals, upvalues, globals and the
  5.5 `global` declarations).
- The AST is compiled once into a tree of Go closures (no bytecode, no
  virtual machine, no value stack). Locals live in a per-call slot slice;
  captured locals are boxed in cells shared with closures. Calls are
  plain Go calls; tail calls use a trampoline.
- Operators are compiled into closures specialized by operand shape
  (local variable, constant, other expression), generated by
  `gen_ops.go` (`go generate` writes `ops_gen.go`). Common statements
  (`local = a op b`, `t[k] = v`) are fused into single closures.
- Call frames are reused from a per-coroutine pool when their results do
  not escape, and arguments of calls to Lua functions are written directly
  into the callee's frame.
- Time limits and `Interrupt` set a flag that is polled at calls, loop
  iterations and in long-running library functions; the code is then unwound
  like by `os.exit`, which `pcall` does not stop.
- Errors are Go panics carrying `*luatogo.Error`, recovered by `pcall` and
  at the API boundary.
- Tables (`table.go`) have a slice for keys 1..n and an insertion-ordered
  hash part, so `next` is stable while fields are modified.
- Coroutines run on goroutines, handing control back and forth over
  channels (only one runs at a time).
- Garbage collection is Go's. Weak tables hold weak pointers; weak-keyed
  tables store values on the key objects (giving ephemeron semantics);
  `__gc` uses `runtime.SetFinalizer` and runs at safe points, never
  concurrently with Lua code.
- Lua patterns are implemented by a dedicated matcher (not `regexp`);
  `string.format` follows C's `printf`.

## Compatibility

The official Lua 5.5.1 test suite passes (`go test` runs it from
`testdata/`). A few assertions that check internals of the C
implementation are disabled; `testdata/README.md` lists each one with the
reason. Known differences:

- No C API and no C modules (`package.loadlib` always fails).
- `string.dump` produces a chunk containing the function's source code
  (re-compiled by `load`), not bytecode.
- Garbage collection: `collectgarbage("stop")` pauses Go's collector for
  the whole process; incremental/generational parameters are accepted but
  have no effect; `count` reports Go heap usage. A suspended coroutine
  whose own stack refers to itself is never collected.
- Go's collector runs concurrently, and reading a weak reference during a
  cycle keeps the object alive for that cycle. So that code polling a weak
  table still sees its entries cleared, once weak tables exist the
  interpreter runs a synchronous collection about every million calls or
  loop iterations.
- Line hooks report statements and loop iterations, close to (but not
  exactly) the reference implementation's per-instruction lines; count
  hooks count statements and loop iterations.
- Deep recursion uses about 1.3 KB of Go stack per Lua call.
- Coroutines can yield where C Lua raises "attempt to yield across a C-call
  boundary": inside a debug hook and inside an `xpcall` message handler.
- The order of `pairs`, and of assignments in a multiple assignment whose
  targets interact, can differ from C Lua's (the manual leaves both
  undefined).

## Performance

`cmd/luatogo/default.pgo` is a CPU profile of the benchmark programs. Go
uses it automatically for profile-guided optimization when building or
installing `cmd/luatogo` (2-13% faster). A program embedding luatogo can use
it too: copy it to the directory of its `main` package as `default.pgo`
(or merge it with a profile of the program, e.g. with
`go tool pprof -proto a.pprof b.pprof > default.pgo`), or pass
`-pgo=path` to `go build`. Regenerate it after significant changes:

```sh
go test -run XXX -bench . -benchtime 3x -pgo=off -cpuprofile cmd/luatogo/default.pgo
```

`go test -run XXX -bench . -benchmem` runs the programs in
`testdata/bench`. Compared with the reference C implementation (luatogo
built with the PGO profile): string processing runs at the same speed,
tables are about 1.6x slower, calls, closures and objects 2.5-3x, and
numeric loops 3.5-5.5x (numbers are boxed in Go interfaces, which
allocates for values outside a small cached range; the counters of
integer `for` loops are kept unboxed).
