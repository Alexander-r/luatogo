package luatogo

import (
	"github.com/Alexander-r/luatogo/syntax"
)

// callParts is a compiled call expression (f(args) or obj:name(args)).
type callParts struct {
	fn     evalFn // function (plain calls)
	obj    evalFn // receiver (method calls)
	method string
	methV  Value // method as a Value (for the metamethod path)
	info   *opInfo
	args   []evalFn // arguments except a multi-valued last one
	last   multiFn  // multi-valued last argument (call or ...), or nil
	site   *callSite
	line   int
	scope  *syntax.Scope
}

func (c *compiler) callParts(e syntax.Expr) *callParts {
	p := &callParts{}
	var args []syntax.Expr
	switch x := e.(type) {
	case *syntax.CallExpr:
		p.fn = c.expr(x.Fn)
		p.site = siteOf(x.Fn)
		p.line, p.scope = x.Line, x.Scope
		args = x.Args
	case *syntax.MethodCallExpr:
		p.obj = c.expr(x.Obj)
		p.method = x.Name
		p.methV = x.Name
		p.info = &opInfo{line: x.Line, d1: describe(x.Obj)}
		p.site = &callSite{name: x.Name, namewhat: "method"}
		p.line, p.scope = x.Line, x.Scope
		args = x.Args
	}
	for i, a := range args {
		if i == len(args)-1 && isMulti(a) {
			p.last = c.multi(a)
		} else {
			p.args = append(p.args, c.expr(a))
		}
	}
	return p
}

// prepareCall evaluates the function and arguments of a call. For Lua
// functions without varargs, the arguments are evaluated directly into the
// parameters of a new frame (nf); otherwise they are returned in args.
func (fr *frame) prepareCall(p *callParts) (f Value, nf *frame, args []Value) {
	th := fr.th
	var self Value
	if p.obj != nil {
		self = p.obj(fr)
		f = th.L.indexStr(self, p.method, p.methV, p.info)
	} else {
		f = p.fn(fr)
	}
	if cl, ok := f.(*Function); ok && cl.code != nil && !cl.code.isVararg && p.last == nil && th.hook == nil {
		code := cl.code
		nf = th.newFrame(cl)
		params := code.params
		i := 0
		if p.obj != nil {
			if len(params) > 0 {
				nf.slots[params[0].Slot] = self
			}
			i = 1
		}
		for _, a := range p.args {
			v := a(fr)
			if i < len(params) {
				nf.slots[params[i].Slot] = v
			}
			i++
		}
		if code.captured {
			for _, prm := range params {
				if prm.Captured {
					nf.slots[prm.Slot] = &cell{v: nf.slots[prm.Slot]}
				}
			}
		}
		return f, nf, nil
	}
	n := len(p.args)
	if p.obj != nil {
		n++
	}
	args = make([]Value, 0, n+2)
	if p.obj != nil {
		args = append(args, self)
	}
	for _, a := range p.args {
		args = append(args, a(fr))
	}
	if p.last != nil {
		args = append(args, p.last(fr)...)
	}
	return f, nil, args
}

// call performs the call with the given result mode.
func (fr *frame) call(p *callParts, mode int) ([]Value, Value) {
	f, nf, args := fr.prepareCall(p)
	fr.ci.line, fr.ci.scope = p.line, p.scope
	if nf != nil {
		return fr.th.callPrepared(nf, p.site, mode, false)
	}
	return fr.th.callMode(f, args, p.site, mode, false)
}

// callAll compiles a call returning all its results.
func (c *compiler) callAll(e syntax.Expr) multiFn {
	p := c.callParts(e)
	return func(fr *frame) []Value {
		rets, _ := fr.call(p, retAll)
		return rets
	}
}

// callOne compiles a call used for its first result.
func (c *compiler) callOne(e syntax.Expr) evalFn {
	p := c.callParts(e)
	return func(fr *frame) Value {
		_, v := fr.call(p, retOne)
		return v
	}
}

// callStmt compiles a call used as a statement.
func (c *compiler) callStmt(e syntax.Expr) execFn {
	p := c.callParts(e)
	return func(fr *frame) int {
		fr.call(p, retNone)
		return ctrlNone
	}
}
