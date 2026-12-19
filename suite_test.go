package luatogo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOfficialSuite runs the official Lua 5.5.1 test files (testdata/,
// see testdata/README.md) with the standalone interpreter. It is skipped
// with -short.
func TestOfficialSuite(t *testing.T) {
	if testing.Short() {
		t.Skip("official test suite skipped in -short mode")
	}
	bin := filepath.Join(t.TempDir(), "luatogo")
	build := exec.Command("go", "build", "-o", bin, "./cmd/luatogo")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	dir, _ := filepath.Abs("testdata/lua-5.5.1-tests")
	files := []string{"strings", "math", "sort", "nextvar", "tpack", "utf8", "vararg",
		"closure", "constructs", "literals", "goto", "locals", "bitwise", "events",
		"calls", "errors", "pm", "attrib", "coroutine", "db", "gc", "files", "cstack",
		"verybig", "gengc", "tracegc", "main", "api", "code"}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			runLua(t, bin, dir, f+".lua")
		})
	}
	t.Run("big", func(t *testing.T) {
		runLua(t, bin, dir, "-e",
			"local f = coroutine.wrap(assert(loadfile('big.lua'))); assert(f() == 'b'); assert(f() == 'a')")
	})
}

func runLua(t *testing.T, bin, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	// standard input must not be seekable (files.lua checks a failed seek)
	cmd.Stdin = strings.NewReader("\n")
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "LUA_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, lastLines(string(out), 15))
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
