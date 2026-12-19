package luatogo

import (
	"math"

	"github.com/Alexander-r/luatogo/syntax"
)

func mathFloor(f float64) float64 { return math.Floor(f) }
func mathCeil(f float64) float64  { return math.Ceil(f) }

// boxed small integers, to avoid allocating common arithmetic results
const smallIntMin, smallIntMax = -256, 4096

var smallInts = func() []Value {
	v := make([]Value, smallIntMax-smallIntMin+1)
	for i := range v {
		v[i] = int64(i + smallIntMin)
	}
	return v
}()

// boxInt converts an integer to a Value, reusing preallocated boxes for
// small values.
func boxInt(i int64) Value {
	if uint64(i-smallIntMin) <= smallIntMax-smallIntMin {
		return smallInts[i-smallIntMin]
	}
	return i
}

func isMulti(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr, *syntax.VarargExpr:
		return true
	}
	return false
}

// exprList compiles a list of expressions producing all values (the last
// expression is expanded).
func (c *compiler) exprList(exprs []syntax.Expr) multiFn {
	n := len(exprs)
	if n == 0 {
		return func(fr *frame) []Value { return nil }
	}
	last := exprs[n-1]
	if !isMulti(last) {
		evs := make([]evalFn, n)
		for i, e := range exprs {
			evs[i] = c.expr(e)
		}
		switch n {
		case 1:
			e0 := evs[0]
			return func(fr *frame) []Value { return []Value{e0(fr)} }
		case 2:
			e0, e1 := evs[0], evs[1]
			return func(fr *frame) []Value {
				a := e0(fr)
				return []Value{a, e1(fr)}
			}
		case 3:
			e0, e1, e2 := evs[0], evs[1], evs[2]
			return func(fr *frame) []Value {
				a := e0(fr)
				b := e1(fr)
				return []Value{a, b, e2(fr)}
			}
		}
		return func(fr *frame) []Value {
			vals := make([]Value, n)
			for i, e := range evs {
				vals[i] = e(fr)
			}
			return vals
		}
	}
	m := c.multi(last)
	if n == 1 {
		return m
	}
	evs := make([]evalFn, n-1)
	for i, e := range exprs[:n-1] {
		evs[i] = c.expr(e)
	}
	return func(fr *frame) []Value {
		vals := make([]Value, n-1, n+3)
		for i, e := range evs {
			vals[i] = e(fr)
		}
		return append(vals, m(fr)...)
	}
}

// exprListN compiles a list of expressions adjusted to exactly n values.
func (c *compiler) exprListN(exprs []syntax.Expr, n int) multiFn {
	if len(exprs) == 0 {
		return func(fr *frame) []Value { return make([]Value, n) }
	}
	if !isMulti(exprs[len(exprs)-1]) {
		evs := make([]evalFn, len(exprs))
		for i, e := range exprs {
			evs[i] = c.expr(e)
		}
		return func(fr *frame) []Value {
			vals := make([]Value, max(n, len(evs)))
			for i, e := range evs {
				vals[i] = e(fr)
			}
			return vals[:n]
		}
	}
	all := c.exprList(exprs)
	return func(fr *frame) []Value {
		vals := all(fr)
		if len(vals) == n {
			return vals
		}
		out := make([]Value, n)
		copy(out, vals)
		return out
	}
}

// args compiles call arguments.
func (c *compiler) args(exprs []syntax.Expr) multiFn {
	return c.exprList(exprs)
}

// cond compiles an expression used as a condition.
func (c *compiler) cond(e syntax.Expr) func(fr *frame) bool {
	switch x := e.(type) {
	case *syntax.TrueExpr:
		return func(fr *frame) bool { return true }
	case *syntax.FalseExpr, *syntax.NilExpr:
		return func(fr *frame) bool { return false }
	case *syntax.BinOpExpr:
		switch x.Op {
		case syntax.OpLt, syntax.OpLe, syntax.OpGt, syntax.OpGe, syntax.OpEq, syntax.OpNe:
			return c.compare(x)
		}
	case *syntax.UnOpExpr:
		if x.Op == syntax.OpNot {
			inner := c.cond(x.X)
			return func(fr *frame) bool { return !inner(fr) }
		}
	case *syntax.AndExpr:
		l, r := c.cond(x.L), c.cond(x.R)
		return func(fr *frame) bool { return l(fr) && r(fr) }
	case *syntax.OrExpr:
		l, r := c.cond(x.L), c.cond(x.R)
		return func(fr *frame) bool { return l(fr) || r(fr) }
	}
	ev := c.expr(e)
	return func(fr *frame) bool {
		v := ev(fr)
		if b, ok := v.(bool); ok {
			return b
		}
		return v != nil
	}
}

// multi compiles a multi-valued expression (call or vararg).
func (c *compiler) multi(e syntax.Expr) multiFn {
	switch x := e.(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr:
		return c.callAll(x)
	case *syntax.VarargExpr:
		if c.proto.VarargVar != nil {
			get := c.localGetter(c.proto.VarargVar)
			line := x.Line
			return func(fr *frame) []Value {
				return fr.varargsFromTable(get(fr), line)
			}
		}
		return func(fr *frame) []Value {
			if len(fr.varargs) == 0 {
				return nil
			}
			out := make([]Value, len(fr.varargs))
			copy(out, fr.varargs)
			return out
		}
	}
	panic("luatogo: not a multi-valued expression")
}

func (fr *frame) varargsFromTable(tv Value, line int) []Value {
	t, ok := tv.(*Table)
	if !ok {
		fr.rtError(line, "vararg table is not a table")
	}
	n, ok := t.RawGet("n").(int64)
	if !ok || uint64(n) > (1<<31-1)/2 {
		fr.rtError(line, "vararg table has no proper 'n'")
	}
	if n > 1000000 {
		fr.rtError(line, "stack overflow")
	}
	out := make([]Value, n)
	for i := int64(0); i < n; i++ {
		out[i] = t.GetInt(i + 1)
	}
	return out
}

func first(vals []Value) Value {
	if len(vals) == 0 {
		return nil
	}
	return vals[0]
}

// expr compiles an expression producing a single value.
func (c *compiler) expr(e syntax.Expr) evalFn {
	switch x := e.(type) {
	case *syntax.NilExpr:
		return func(fr *frame) Value { return nil }
	case *syntax.TrueExpr:
		return func(fr *frame) Value { return true }
	case *syntax.FalseExpr:
		return func(fr *frame) Value { return false }
	case *syntax.IntExpr:
		var v Value = x.V
		return func(fr *frame) Value { return v }
	case *syntax.FloatExpr:
		var v Value = x.V
		return func(fr *frame) Value { return v }
	case *syntax.StringExpr:
		var v Value = x.V
		return func(fr *frame) Value { return v }
	case *syntax.VarargExpr:
		if c.proto.VarargVar != nil {
			m := c.multi(x)
			return func(fr *frame) Value { return first(m(fr)) }
		}
		return func(fr *frame) Value {
			if len(fr.varargs) == 0 {
				return nil
			}
			return fr.varargs[0]
		}
	case *syntax.LocalExpr:
		return c.localGetter(x.Var)
	case *syntax.UpvalExpr:
		idx := x.Index
		return func(fr *frame) Value { return fr.cl.upvals[idx].v }
	case *syntax.GlobalExpr:
		env := c.expr(x.Env)
		name := x.Name
		var nameV Value = name // for the metamethod path (converted once)
		info := &opInfo{line: x.Line, d1: describe(x.Env)}
		if up, ok := x.Env.(*syntax.UpvalExpr); ok {
			idx := up.Index
			return func(fr *frame) Value {
				e := fr.cl.upvals[idx].v
				if t, ok := e.(*Table); ok {
					v := t.GetStr(name)
					if v != nil || t.meta == nil {
						return v
					}
				}
				return fr.th.L.index(e, nameV, info)
			}
		}
		return func(fr *frame) Value {
			e := env(fr)
			if t, ok := e.(*Table); ok {
				v := t.GetStr(name)
				if v != nil || t.meta == nil {
					return v
				}
			}
			return fr.th.L.index(e, nameV, info)
		}
	case *syntax.IndexExpr:
		return c.indexExpr(x)
	case *syntax.CallExpr, *syntax.MethodCallExpr:
		return c.callOne(x)
	case *syntax.ParenExpr:
		return c.expr(x.X)
	case *syntax.FunctionExpr:
		return c.function(x.Proto)
	case *syntax.AndExpr:
		l, r := c.expr(x.L), c.expr(x.R)
		return func(fr *frame) Value {
			v := l(fr)
			if !truthy(v) {
				return v
			}
			return r(fr)
		}
	case *syntax.OrExpr:
		l, r := c.expr(x.L), c.expr(x.R)
		return func(fr *frame) Value {
			v := l(fr)
			if truthy(v) {
				return v
			}
			return r(fr)
		}
	case *syntax.UnOpExpr:
		return c.unop(x)
	case *syntax.BinOpExpr:
		return c.binop(x)
	case *syntax.TableExpr:
		return c.tableExpr(x)
	}
	panic("luatogo: unknown expression")
}

func (c *compiler) indexExpr(x *syntax.IndexExpr) evalFn {
	info := &opInfo{line: x.Line, d1: describe(x.Obj)}
	ob := c.operand(x.Obj)
	if ob.kind == opndK {
		ob = operand{kind: opndE, ev: c.expr(x.Obj)}
	}
	switch k := x.Key.(type) {
	case *syntax.StringExpr:
		key := k.V
		var keyV Value = key // for the metamethod path (converted once)
		if ob.kind == opndL {
			slot := ob.slot
			return func(fr *frame) Value {
				o := fr.slots[slot]
				if t, ok := o.(*Table); ok {
					v := t.GetStr(key)
					if v != nil || t.meta == nil {
						return v
					}
				}
				return fr.th.L.indexStr(o, key, keyV, info)
			}
		}
		obj := ob.ev
		return func(fr *frame) Value {
			o := obj(fr)
			if t, ok := o.(*Table); ok {
				v := t.GetStr(key)
				if v != nil || t.meta == nil {
					return v
				}
			}
			return fr.th.L.indexStr(o, key, keyV, info)
		}
	case *syntax.IntExpr:
		key := k.V
		keyV := boxInt(key) // for the metamethod path (boxed once)
		obj := c.operandEval(ob)
		return func(fr *frame) Value {
			o := obj(fr)
			if t, ok := o.(*Table); ok {
				v := t.GetInt(key)
				if v != nil || t.meta == nil {
					return v
				}
			}
			return fr.th.L.index(o, keyV, info)
		}
	}
	kp := c.operand(x.Key)
	if kp.kind == opndI {
		// t[i] with an unboxed integer loop counter
		k := kp.slot
		obj := c.operandEval(ob)
		if ob.kind == opndL {
			os := ob.slot
			obj = func(fr *frame) Value { return fr.slots[os] }
		}
		return func(fr *frame) Value {
			o := obj(fr)
			i := fr.ints[k]
			if t, ok := o.(*Table); ok {
				v := t.GetInt(i)
				if v != nil || t.meta == nil {
					return v
				}
			}
			return fr.th.L.index(o, boxInt(i), info)
		}
	}
	if ob.kind == opndL && kp.kind == opndL {
		os, ks := ob.slot, kp.slot
		return func(fr *frame) Value {
			o, k := fr.slots[os], fr.slots[ks]
			if t, ok := o.(*Table); ok {
				var v Value
				if i, ok := k.(int64); ok {
					v = t.GetInt(i)
				} else {
					v = t.RawGet(k)
				}
				if v != nil || t.meta == nil {
					return v
				}
			}
			return fr.th.L.index(o, k, info)
		}
	}
	obj, key := c.operandEval(ob), c.operandEval(kp)
	return func(fr *frame) Value {
		o := obj(fr)
		k := key(fr)
		if t, ok := o.(*Table); ok {
			var v Value
			if i, ok := k.(int64); ok {
				v = t.GetInt(i)
			} else {
				v = t.RawGet(k)
			}
			if v != nil || t.meta == nil {
				return v
			}
		}
		return fr.th.L.index(o, k, info)
	}
}

// function compiles a function expression into a closure constructor.
func (c *compiler) function(p *syntax.FuncProto) evalFn {
	code := compileProto(p, c.chunkID, c.code.source, c.code.chunkName, c.code)
	c.code.children = append(c.code.children, code)
	ups := p.Upvals
	return func(fr *frame) Value {
		f := newClosure(code, len(ups))
		for i, u := range ups {
			if u.FromLocal {
				f.upvals[i] = fr.slots[u.Index].(*cell)
			} else {
				f.upvals[i] = fr.cl.upvals[u.Index]
			}
		}
		return f
	}
}

// newClosure allocates a Lua function with room for n upvalues. Functions
// with few upvalues are allocated together with their upvalue list.
func newClosure(code *funcCode, n int) *Function {
	var f *Function
	switch {
	case n == 0:
		f = &Function{}
	case n <= 2:
		fu := &struct {
			f Function
			u [2]*cell
		}{}
		f = &fu.f
		f.upvals = fu.u[:n:n]
	case n <= 4:
		fu := &struct {
			f Function
			u [4]*cell
		}{}
		f = &fu.f
		f.upvals = fu.u[:n:n]
	default:
		f = &Function{upvals: make([]*cell, n)}
	}
	f.code = code
	return f
}

func (c *compiler) tableExpr(x *syntax.TableExpr) evalFn {
	type keyed struct {
		k, v evalFn
		info *opInfo
	}
	var items []func(fr *frame, t *Table, pos *[]Value)
	npos := 0
	nhash := 0
	for i, f := range x.Fields {
		if f.Key == nil {
			npos++
			if i == len(x.Fields)-1 && isMulti(f.Val) {
				m := c.multi(f.Val)
				items = append(items, func(fr *frame, t *Table, pos *[]Value) {
					*pos = append(*pos, m(fr)...)
				})
				continue
			}
			ev := c.expr(f.Val)
			items = append(items, func(fr *frame, t *Table, pos *[]Value) {
				*pos = append(*pos, ev(fr))
			})
			continue
		}
		nhash++
		if ks, ok := f.Key.(*syntax.StringExpr); ok {
			var key Value = ks.V // converted once, not for every table built
			ev := c.expr(f.Val)
			items = append(items, func(fr *frame, t *Table, pos *[]Value) {
				t.setHash(key, ev(fr))
			})
			continue
		}
		kf := c.expr(f.Key)
		vf := c.expr(f.Val)
		info := &opInfo{line: x.Line}
		items = append(items, func(fr *frame, t *Table, pos *[]Value) {
			k := kf(fr)
			v := vf(fr)
			fr.th.L.rawSetChecked(t, k, v, info)
		})
	}
	if npos == 0 {
		return func(fr *frame) Value {
			t := NewTable(0, nhash)
			for _, it := range items {
				it(fr, t, nil)
			}
			return t
		}
	}
	return func(fr *frame) Value {
		t := NewTable(0, nhash)
		pos := make([]Value, 0, npos)
		for _, it := range items {
			it(fr, t, &pos)
		}
		t.setArray(pos)
		return t
	}
}

// setArray installs vals as the positional part of a table being built.
func (t *Table) setArray(vals []Value) {
	if len(t.entries) > 0 {
		// positional fields override keyed ones with the same index
		n := int64(len(vals))
		for i := range t.entries {
			e := &t.entries[i]
			if k, ok := e.key.(int64); ok && k >= 1 && k <= n && e.val != nil {
				e.val = nil
				t.deleted++
			}
		}
	}
	t.arr = vals
	t.trimArray()
	t.migrate()
	t.arrMax = len(t.arr)
}

func (c *compiler) unop(x *syntax.UnOpExpr) evalFn {
	a := c.expr(x.X)
	info := &opInfo{line: x.Line, d1: describe(x.X)}
	switch x.Op {
	case syntax.OpNeg:
		return func(fr *frame) Value {
			v := a(fr)
			switch n := v.(type) {
			case int64:
				return -n
			case float64:
				return -n
			}
			return fr.th.L.unm(v, info)
		}
	case syntax.OpNot:
		return func(fr *frame) Value { return !truthy(a(fr)) }
	case syntax.OpLen:
		return func(fr *frame) Value {
			v := a(fr)
			switch s := v.(type) {
			case string:
				return int64(len(s))
			case *Table:
				if s.meta == nil {
					return s.Len()
				}
			}
			return fr.th.L.length(v, info)
		}
	case syntax.OpBNot:
		return func(fr *frame) Value {
			v := a(fr)
			if n, ok := v.(int64); ok {
				return ^n
			}
			return fr.th.L.bnot(v, info)
		}
	}
	panic("luatogo: bad unary operator")
}

var binOpMap = map[int]int{
	syntax.OpAdd: opAdd, syntax.OpSub: opSub, syntax.OpMul: opMul,
	syntax.OpMod: opMod, syntax.OpPow: opPow, syntax.OpDiv: opDiv,
	syntax.OpIDiv: opIDiv, syntax.OpBAnd: opBAnd, syntax.OpBOr: opBOr,
	syntax.OpBXor: opBXor, syntax.OpShl: opShl, syntax.OpShr: opShr,
}

func (c *compiler) binop(x *syntax.BinOpExpr) evalFn {
	switch x.Op {
	case syntax.OpConcat:
		return c.concatExpr(x)
	case syntax.OpLt, syntax.OpLe, syntax.OpGt, syntax.OpGe, syntax.OpEq, syntax.OpNe:
		cmp := c.compare(x)
		return func(fr *frame) Value { return cmp(fr) }
	}
	info := &opInfo{line: x.Line, d1: describe(x.L), d2: describe(x.R)}
	return c.arithOp(binOpMap[x.Op], x, info)
}

func (c *compiler) compare(x *syntax.BinOpExpr) func(fr *frame) bool {
	return c.compareOp(x.Op, x, &opInfo{line: x.Line})
}

func (c *compiler) concatExpr(x *syntax.BinOpExpr) evalFn {
	// flatten the right-associative chain a .. (b .. (c .. d))
	var operands []syntax.Expr
	var lines []int
	var e syntax.Expr = x
	for {
		b, ok := e.(*syntax.BinOpExpr)
		if !ok || b.Op != syntax.OpConcat {
			operands = append(operands, e)
			break
		}
		operands = append(operands, b.L)
		lines = append(lines, b.Line)
		e = b.R
	}
	evs := make([]evalFn, len(operands))
	infos := make([]*opInfo, len(operands))
	for i, o := range operands {
		evs[i] = c.expr(o)
		if i < len(lines) {
			infos[i] = &opInfo{line: lines[i], d1: describe(o), d2: describe(operands[i+1])}
		}
	}
	if len(evs) == 2 {
		e0, e1 := evs[0], evs[1]
		return func(fr *frame) Value {
			a := e0(fr)
			b := e1(fr)
			if s1, ok := a.(string); ok {
				if s2, ok := b.(string); ok {
					return s1 + s2
				}
			}
			return fr.th.L.concat([]Value{a, b}, infos)
		}
	}
	return func(fr *frame) Value {
		vals := make([]Value, len(evs))
		for i, ev := range evs {
			vals[i] = ev(fr)
		}
		return fr.th.L.concat(vals, infos)
	}
}
