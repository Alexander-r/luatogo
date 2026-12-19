// Sandbox runs a script that should not be trusted, such as a game mod:
// it gets only the safe parts of the standard libraries, can reach files
// only inside its own folder, cannot end the program with os.exit, and is
// stopped if it runs too long.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Alexander-r/luatogo"
)

const mod = `
-- what the mod can use
print("io.popen:", io.popen, "os.execute:", os.execute, "os.getenv:", os.getenv)

-- files inside its folder work
local f = assert(io.open("save.txt", "w"))
f:write("level=3")
f:close()
print("saved:", io.open("save.txt"):read("a"))

-- files outside it do not
print("escape:", io.open("../game-config.txt"))
print("absolute:", io.open("/etc/passwd") ~= nil)
`

func main() {
	// A game folder with a config file, and a folder for the mod's data
	// inside it (a real game would use its own directories).
	game, err := os.MkdirTemp("", "game")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer os.RemoveAll(game)
	os.WriteFile(filepath.Join(game, "game-config.txt"), []byte("secret"), 0o644)
	dir := filepath.Join(game, "mod-data")
	os.Mkdir(dir, 0o755)

	root, err := os.OpenRoot(dir)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer root.Close()

	// SafeLibs: no programs, no environment, no os.exit, no debug library
	// except traceback; Files: io and friends work only inside root.
	L := luatogo.New(luatogo.SafeLibs, luatogo.Files(root, luatogo.ReadWrite))

	if _, err := L.DoString(mod); err != nil {
		fmt.Println("error:", err)
	}

	// With every library loaded, os.exit still does not end the program:
	// the script stops and Go gets an error with the exit code.
	full := luatogo.New()
	_, err = full.DoString(`print("quitting") os.exit(3) print("not reached")`)
	var lerr *luatogo.Error
	if errors.As(err, &lerr) && lerr.Exited {
		fmt.Println("script exited with code", lerr.ExitCode)
	}

	// A script stuck in a loop is stopped, and cannot prevent it.
	L.MaxRunTime = 50 * time.Millisecond
	_, err = L.DoString(`while true do pcall(function() while true do end end) end`)
	if errors.As(err, &lerr) && lerr.TimedOut {
		fmt.Println("runaway script:", lerr.Value)
	}

	// Calls that need longer get their own limit.
	err = L.WithMaxRunTime(5*time.Second, func() error {
		_, err := L.DoString(`for i = 1, 1e5 do end print("long call done")`)
		return err
	})
	if err != nil {
		fmt.Println("error:", err)
	}
}
