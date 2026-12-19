# Official Lua 5.5.1 test suite (patched copy)

`lua-5.5.1-tests/` is a copy of `reference/lua-5.5.1-tests` (the C helper
libraries `libs/` and `ltests/` are not included). A few assertions check
details of the C implementation that a Go implementation cannot reproduce;
those lines are commented out with a `-- luatogo:` note. Every deviation is
listed below.

| File | Line(s) | Reason |
|------|---------|--------|
| vararg.lua | 249 | checks that a call allocates no memory at all (C-specific optimization) |
| closure.lua | 261 | C functions (string.gmatch iterator) have upvalues in C Lua; Go functions have none |
| errors.lua | 331 | depends on the C compiler's 255-constant limit for the SELF opcode |
| attrib.lua | 334-352 | loads the C module lib2-v2 (C modules cannot be loaded) |
| db.lua | 207 | expects expression-level line events of the C code generator |
| db.lua | 328 | inspects the C debug library's private hook table in the registry |
| db.lua | 416-418 | reads/writes a Lua temporary register via debug.getlocal (no registers in a closure compiler) |
| db.lua | 424 | depends on the temporary register modified above |
| db.lua | 597 | C functions have upvalues in C Lua; Go functions have none |
| db.lua | 701 | expects a line event while the closure sits in an unnamed temporary register |
| db.lua | 740 | C closures have upvalues in C Lua; Go functions have none |
| files.lua | 801 | fails with the reference C Lua too when /bin/sh is bash (it execs the last command) |
| files.lua | 905 | dates before 1901 use different historical zone offsets in Go's time package than in glibc (local-time-zone dependent) |
| gc.lua | 477 | exact memory accounting (within 1 KB) after collection |
| gc.lua | 544 | a suspended coroutine that references itself keeps its goroutine (a GC root) alive |
| main.lua | 201-213 | loads the C readline library dynamically (LUA_READLINELIB) |
| main.lua | 251-253 | loads the C module lib2-v2 |
