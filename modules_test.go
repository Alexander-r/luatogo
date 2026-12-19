package luatogo

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

type physicsWorld struct {
	Gravity float64
	calls   int
}

func (w *physicsWorld) Raycast(from, to float64) (float64, bool) {
	w.calls++
	return to - from, to > from
}

type audioSystem struct{ played []string }

func (a *audioSystem) Play(name string)        { a.played = append(a.played, name) }
func (a *audioSystem) PlaySound(name string)   { a.Play("sound:" + name) }
func (a *audioSystem) ID() int                 { return 7 }
func (a *audioSystem) HTTPGet(u string) string { return "got " + u }

func TestRegisterModuleMap(t *testing.T) {
	L := New()
	w := &physicsWorld{Gravity: 9.81}
	L.RegisterModule("physics", map[string]any{
		"raycast": w.Raycast,
		"gravity": &w.Gravity,
		"VERSION": "1.2",
		"sum": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.CheckInt(args, 1) + L.CheckInt(args, 2)}, nil
		},
	})
	run(t, L, `
		local physics = require("physics")
		assert(require("physics") == physics)          -- cached
		assert(package.loaded.physics == physics)
		local d, ok = physics.raycast(1, 4)
		assert(d == 3.0 and ok == true)
		assert(physics.gravity == 9.81 and physics.VERSION == "1.2")
		physics.gravity = 4.9                          -- live binding
		assert(physics.sum(2, 3) == 5)
	`)
	if w.Gravity != 4.9 || w.calls != 1 {
		t.Errorf("gravity=%v calls=%d", w.Gravity, w.calls)
	}
	w.Gravity = 1.5
	run(t, L, `assert(require("physics").gravity == 1.5)`)
}

func TestRegisterModuleMethods(t *testing.T) {
	L := New()
	a := &audioSystem{}
	L.RegisterModule("audio", MethodsOf(a))
	run(t, L, `
		local audio = require("audio")
		audio.play("boom.ogg")
		audio.playSound("hit")
		assert(audio.id() == 7)
		assert(audio.httpGet("x") == "got x")
		assert(audio.Play == nil)
	`)
	if strings.Join(a.played, ",") != "boom.ogg,sound:hit" {
		t.Errorf("played = %v", a.played)
	}
}

func TestPreloadIsLazy(t *testing.T) {
	L := New()
	built := 0
	L.Preload("pathfinding", func(L *State) (Value, error) {
		built++
		return ModuleOf(L, map[string]any{"find": func(n int) int { return n * 2 }})
	})
	L.Preload("broken", func(L *State) (Value, error) {
		return nil, errors.New("navmesh missing")
	})
	if built != 0 {
		t.Fatal("module built before require")
	}
	run(t, L, `
		local p = require("pathfinding")
		assert(p.find(21) == 42)
		assert(require("pathfinding") == p)
		local ok, err = pcall(require, "broken")
		assert(not ok and err:find("navmesh missing"))
	`)
	if built != 1 {
		t.Errorf("built %d times", built)
	}
}

func TestScriptSource(t *testing.T) {
	L := New()
	L.Set("package.path", "") // only the Go sources
	fsys := fstest.MapFS{
		"scripts/ai/enemy.lua":  {Data: []byte("local M = {}\nfunction M.speed() return 5 end\nreturn M\n")},
		"scripts/util/init.lua": {Data: []byte("return {name = ...}")},
		"scripts/bad.lua":       {Data: []byte("return +")},
		"scripts/err.lua":       {Data: []byte("local x = 1\nerror('boom')\n")},
		"scripts/shebang.lua":   {Data: []byte("#!/usr/bin/lua\nreturn 1")},
	}
	L.AddScriptSource(fsys, "scripts/?.lua;scripts/?/init.lua")
	run(t, L, `
		local enemy = require("ai.enemy")
		assert(enemy.speed() == 5)
		assert(require("util").name == "util")
		assert(require("shebang") == 1)
		local ok, err = pcall(require, "bad")
		assert(not ok and err:find("error loading module 'bad' from file 'scripts/bad.lua'"), err)
		ok, err = pcall(require, "err")
		assert(not ok and err:find("scripts/err.lua:2: boom"), err)
		ok, err = pcall(require, "missing")
		assert(not ok and err:find("no file 'scripts/missing.lua'") and
		       err:find("no file 'scripts/missing/init.lua'"), err)
	`)
}

func TestModuleNotFoundMessageUnchanged(t *testing.T) {
	L := New()
	_, err := L.DoString(`require("nothing.here")`)
	if err == nil || strings.Contains(err.Error(), "searcher") ||
		!strings.Contains(err.Error(), "no field package.preload['nothing.here']") {
		t.Errorf("error = %v", err)
	}
}

func TestLuaMethodName(t *testing.T) {
	for in, want := range map[string]string{
		"Play": "play", "PlaySound": "playSound", "ID": "id", "HTTPGet": "httpGet", "X": "x",
	} {
		if got := luaMethodName(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}
