package luatogo

import (
	"github.com/Alexander-r/luatogo/syntax"
)

// Assignment targets. Lua evaluates the table and key of every target,
// then the values, then assigns; prepare evaluates the target's table and
// key (into plain values, so nothing is allocated) and store assigns.

const (
	tgtLocal = iota
	tgtUpval
	tgtGlobal
	tgtIndex
)

type target struct {
	kind     int
	slot     int  // tgtLocal
	captured bool // tgtLocal
	upidx    int  // tgtUpval
	env      evalFn
	obj, key evalFn // tgtIndex (key is nil for a constant string key)
	str      string // constant string key or global name
	strV     Value  // str as a Value (converted once)
	info     *opInfo
}

func (c *compiler) target(e syntax.Expr) *target {
	switch x := e.(type) {
	case *syntax.LocalExpr:
		return &target{kind: tgtLocal, slot: x.Var.Slot, captured: x.Var.Captured}
	case *syntax.UpvalExpr:
		return &target{kind: tgtUpval, upidx: x.Index}
	case *syntax.GlobalExpr:
		return &target{kind: tgtGlobal, env: c.expr(x.Env), str: x.Name, strV: x.Name,
			info: &opInfo{line: x.Line, d1: describe(x.Env)}}
	case *syntax.IndexExpr:
		t := &target{kind: tgtIndex, obj: c.expr(x.Obj), info: &opInfo{line: x.Line, d1: describe(x.Obj)}}
		if ks, ok := x.Key.(*syntax.StringExpr); ok {
			t.str, t.strV = ks.V, ks.V
		} else {
			t.key = c.expr(x.Key)
		}
		return t
	}
	panic("luatogo: bad assignment target")
}

// prepare evaluates the table and key of the target.
func (t *target) prepare(fr *frame) (o, k Value) {
	switch t.kind {
	case tgtGlobal:
		return t.env(fr), nil
	case tgtIndex:
		o = t.obj(fr)
		if t.key != nil {
			k = t.key(fr)
		}
		return o, k
	}
	return nil, nil
}

// store assigns v to the target, given what prepare returned.
func (t *target) store(fr *frame, o, k, v Value) {
	switch t.kind {
	case tgtLocal:
		if t.captured {
			fr.slots[t.slot].(*cell).v = v
		} else {
			fr.slots[t.slot] = v
		}
	case tgtUpval:
		fr.cl.upvals[t.upidx].v = v
	default:
		if t.key == nil {
			fr.th.L.storeStr(o, t.str, t.strV, v, t.info)
		} else {
			fr.th.L.store(o, k, v, t.info)
		}
	}
}

// set evaluates the target and assigns v (when the order of evaluation
// does not matter).
func (t *target) set(fr *frame, v Value) {
	o, k := t.prepare(fr)
	t.store(fr, o, k, v)
}

func (c *compiler) assignStmt(x *syntax.AssignStmt) execFn {
	if x.FuncStat {
		t := c.target(x.Targets[0])
		ev := c.expr(x.Values[0])
		line := x.Line
		return func(fr *frame) int {
			o, k := t.prepare(fr)
			v := ev(fr)
			if fr.th.hook != nil {
				fr.th.lineHook(fr, line)
			}
			t.store(fr, o, k, v)
			return ctrlNone
		}
	}
	if len(x.Targets) == 1 && len(x.Values) == 1 {
		if fused := c.fusedAssign(x.Targets[0], x.Values[0]); fused != nil {
			return fused
		}
		t := c.target(x.Targets[0])
		ev := c.expr(x.Values[0])
		switch t.kind {
		case tgtLocal:
			slot := t.slot
			if t.captured {
				return func(fr *frame) int {
					fr.slots[slot].(*cell).v = ev(fr)
					return ctrlNone
				}
			}
			return func(fr *frame) int {
				fr.slots[slot] = ev(fr)
				return ctrlNone
			}
		case tgtUpval:
			idx := t.upidx
			return func(fr *frame) int {
				fr.cl.upvals[idx].v = ev(fr)
				return ctrlNone
			}
		}
		return func(fr *frame) int {
			o, k := t.prepare(fr)
			t.store(fr, o, k, ev(fr))
			return ctrlNone
		}
	}
	return c.multiAssign(x)
}

// multiAssign compiles assignments with several targets. With up to four
// targets and as many single values (e.g. a swap 'a[i], a[j] = a[j], a[i]'),
// nothing is allocated.
func (c *compiler) multiAssign(x *syntax.AssignStmt) execFn {
	n := len(x.Targets)
	targets := make([]*target, n)
	for i, t := range x.Targets {
		targets[i] = c.target(t)
	}
	simple := n <= 4 && len(x.Values) >= n
	for _, v := range x.Values {
		if isMulti(v) {
			simple = false
		}
	}
	if simple {
		evs := make([]evalFn, len(x.Values))
		for i, v := range x.Values {
			evs[i] = c.expr(v)
		}
		return func(fr *frame) int {
			var os, ks, vs [4]Value
			for i, t := range targets {
				os[i], ks[i] = t.prepare(fr)
			}
			for i, ev := range evs {
				v := ev(fr) // extra values are evaluated and dropped
				if i < n {
					vs[i] = v
				}
			}
			for i := n - 1; i >= 0; i-- {
				targets[i].store(fr, os[i], ks[i], vs[i])
			}
			return ctrlNone
		}
	}
	vals := c.exprListN(x.Values, n)
	return func(fr *frame) int {
		os := make([]Value, n)
		ks := make([]Value, n)
		for i, t := range targets {
			os[i], ks[i] = t.prepare(fr)
		}
		vs := vals(fr)
		for i := n - 1; i >= 0; i-- {
			targets[i].store(fr, os[i], ks[i], vs[i])
		}
		return ctrlNone
	}
}
