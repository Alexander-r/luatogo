package luatogo

import (
	"github.com/Alexander-r/luatogo/syntax"
)

// The compiler turns the AST into a tree of Go closures. Each expression
// becomes an evalFn (single value) and, for calls and varargs, a multiFn
// (all values). Each statement becomes an execFn returning a control code.

type evalFn func(fr *frame) Value
type multiFn func(fr *frame) []Value
type execFn func(fr *frame) int

const (
	ctrlNone = iota
	ctrlBreak
	ctrlReturn
	ctrlGoto
	ctrlUntil // repeat-until condition became true
)

// frame holds the state of an active Lua function call.
type frame struct {
	slots     []Value
	cl        *Function
	varargs   []Value
	ret       []Value
	th        *thread
	ci        callInfo
	tailFn    Value
	isTail    bool
	tailArgs  []Value
	tailFrame *frame // prepared frame of a tail call to a Lua function
	tailSite  *callSite
	label     string
	tbc       []tbcEntry
	hookLine  int
	inline    [6]Value              // storage for the slots of small functions
	ints      [maxIntCounters]int64 // unboxed integer loop counters
	ret1      [1]Value              // storage for a single return value
	big       []Value               // storage for the slots of larger functions (kept when pooled)
}

// tbcEntry is a pending to-be-closed value.
type tbcEntry struct {
	v     Value
	scope *syntax.Scope
}

// funcCode is a compiled function prototype.
type funcCode struct {
	proto     *syntax.FuncProto
	chunkID   string
	body      execFn
	nslots    int
	params    []*syntax.LocalVar
	isVararg  bool
	varargVar *syntax.LocalVar
	captured  bool        // some parameter is captured
	source    string      // full chunk source (for string.dump)
	chunkName string      // chunk name as given to load
	children  []*funcCode // nested functions, in compilation order
	stripped  bool        // loaded from a stripped dump: no debug info
	parent    *funcCode
}

// maxIntCounters is the number of nested integer for loops per function
// whose counters are kept unboxed.
const maxIntCounters = 4

type compiler struct {
	proto      *syntax.FuncProto
	chunkID    string
	closeDepth int
	intDepth   int // integer loop counters in use
	code       *funcCode
}

func compileChunk(src, name string) (*funcCode, error) {
	proto, err := syntax.Parse(src, name)
	if err != nil {
		return nil, &Error{Value: err.Error()}
	}
	return compileProto(proto, syntax.ChunkID(name), src, name, nil), nil
}

func compileProto(p *syntax.FuncProto, chunkID string, src, chunkName string, parent *funcCode) *funcCode {
	code := &funcCode{
		proto:     p,
		chunkID:   chunkID,
		nslots:    p.NumSlots,
		params:    p.Params,
		isVararg:  p.IsVararg,
		varargVar: p.VarargVar,
		source:    src,
		chunkName: chunkName,
		parent:    parent,
	}
	c := &compiler{proto: p, chunkID: chunkID, code: code}
	for _, v := range p.Params {
		if v.Captured {
			code.captured = true
		}
	}
	code.body = c.block(p.Body)
	return code
}

// ---------------------------------------------------------------------
// Descriptions for error messages

func isEnvExpr(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.LocalExpr:
		return x.Var.Name == "_ENV"
	case *syntax.UpvalExpr:
		return x.Name == "_ENV"
	}
	return false
}

func describe(e syntax.Expr) string {
	switch x := e.(type) {
	case *syntax.LocalExpr:
		return "local '" + x.Var.Name + "'"
	case *syntax.UpvalExpr:
		return "upvalue '" + x.Name + "'"
	case *syntax.GlobalExpr:
		return "global '" + x.Name + "'"
	case *syntax.StringExpr:
		return "constant '" + x.V + "'"
	case *syntax.IndexExpr:
		kind := "field"
		if isEnvExpr(x.Obj) {
			kind = "global"
		}
		switch k := x.Key.(type) {
		case *syntax.StringExpr:
			return kind + " '" + k.V + "'"
		case *syntax.IntExpr:
			if k.V >= 0 && k.V <= 255 {
				return "field 'integer index'"
			}
		}
		return kind + " '?'"
	case *syntax.MethodCallExpr:
		return ""
	}
	return ""
}

func siteOf(e syntax.Expr) *callSite {
	switch x := e.(type) {
	case *syntax.LocalExpr:
		return &callSite{name: x.Var.Name, namewhat: "local"}
	case *syntax.UpvalExpr:
		return &callSite{name: x.Name, namewhat: "upvalue"}
	case *syntax.GlobalExpr:
		return &callSite{name: x.Name, namewhat: "global"}
	case *syntax.IndexExpr:
		if k, ok := x.Key.(*syntax.StringExpr); ok {
			if isEnvExpr(x.Obj) {
				return &callSite{name: k.V, namewhat: "global"}
			}
			return &callSite{name: k.V, namewhat: "field"}
		}
		if k, ok := x.Key.(*syntax.IntExpr); ok && k.V >= 0 && k.V <= 255 {
			return &callSite{name: "integer index", namewhat: "field"}
		}
		return &callSite{name: "?", namewhat: "field"}
	case *syntax.StringExpr:
		return &callSite{name: x.V, namewhat: "constant"}
	}
	return &callSite{}
}

// ---------------------------------------------------------------------
// Blocks and statements

func (c *compiler) block(b *syntax.Block) execFn {
	return c.blockWith(b, nil)
}

// blockWith compiles a block; tail, if given, runs at the end of the block
// inside its scope (used for the condition of repeat-until). tail returns
// true to signal ctrlUntil.
func (c *compiler) blockWith(b *syntax.Block, tail func(*frame) bool) execFn {
	if b.HasClose {
		c.closeDepth++
	}
	stmts := make([]execFn, 0, len(b.Stats))
	for _, s := range b.Stats {
		stmts = append(stmts, c.stmt(s))
	}
	if b.HasClose {
		c.closeDepth--
	}
	var run execFn
	labels := b.Labels
	lines := b.Lines
	scopes := b.Scopes
	if labels == nil {
		switch len(stmts) {
		case 0:
			run = func(fr *frame) int { return ctrlNone }
		case 1:
			s0, l0, sc0 := stmts[0], lines[0], scopes[0]
			run = func(fr *frame) int {
				if fr.th.hook != nil && l0 > 0 {
					fr.th.lineHookScope(fr, l0, sc0)
				}
				return s0(fr)
			}
		case 2:
			s0, s1 := stmts[0], stmts[1]
			l0, l1 := lines[0], lines[1]
			sc0, sc1 := scopes[0], scopes[1]
			run = func(fr *frame) int {
				if fr.th.hook != nil && l0 > 0 {
					fr.th.lineHookScope(fr, l0, sc0)
				}
				if ctl := s0(fr); ctl != ctrlNone {
					return ctl
				}
				if fr.th.hook != nil && l1 > 0 {
					fr.th.lineHookScope(fr, l1, sc1)
				}
				return s1(fr)
			}
		default:
			run = func(fr *frame) int {
				for i, s := range stmts {
					if fr.th.hook != nil && lines[i] > 0 {
						fr.th.lineHookScope(fr, lines[i], scopes[i])
					}
					if ctl := s(fr); ctl != ctrlNone {
						return ctl
					}
				}
				return ctrlNone
			}
		}
	} else {
		run = func(fr *frame) int {
			i := 0
			for i < len(stmts) {
				if fr.th.hook != nil && lines[i] > 0 {
					fr.th.lineHookScope(fr, lines[i], scopes[i])
				}
				ctl := stmts[i](fr)
				if ctl != ctrlNone {
					if ctl == ctrlGoto {
						if j, ok := labels[fr.label]; ok {
							if j <= i { // a loop
								fr.safePoint(lines[i])
							}
							i = j
							continue
						}
					}
					return ctl
				}
				i++
			}
			return ctrlNone
		}
	}
	if tail != nil {
		inner := run
		run = func(fr *frame) int {
			if ctl := inner(fr); ctl != ctrlNone {
				return ctl
			}
			if tail(fr) {
				return ctrlUntil
			}
			return ctrlNone
		}
	}
	if b.HasClose {
		run = withClose(run)
	}
	return run
}

// withClose wraps a block that declares to-be-closed variables so that
// they are closed on any exit, including errors.
func withClose(run execFn) execFn {
	return func(fr *frame) (ctl int) {
		mark := len(fr.tbc)
		th := fr.th
		depth := th.depth
		done := false
		defer func() {
			if done {
				return
			}
			r := recover()
			if k, ok := r.(*coKill); ok && k.silent {
				panic(r)
			}
			// on errors the stack is unwound to the protected call
			// before closing (closing methods see it as their caller)
			if th.errCI == nil {
				th.errCI = th.ci
			}
			th.ci = &fr.ci
			if _, isKill := r.(*coKill); !isKill && th.protCI != nil {
				th.ci = th.protCI
			}
			th.depth = depth
			hasErr, errv := panicErrValue(r)
			r = fr.closeTBC(mark, hasErr, errv, r)
			panic(r)
		}()
		ctl = run(fr)
		done = true
		if r := fr.closeTBC(mark, false, nil, nil); r != nil {
			panic(r)
		}
		return ctl
	}
}

// safePoint runs pending finalizers and stops the code if requested (at
// loop back edges). line is the loop's line, the position reported for a
// stop.
func (fr *frame) safePoint(line int) {
	L := fr.th.L
	if L.finPending.Load() != 0 {
		fr.ci.line = line
		L.runPendingFinalizers()
	}
	L.tick()
}

// panicErrValue extracts the Lua error value from a recovered panic.
func panicErrValue(r any) (bool, Value) {
	switch e := r.(type) {
	case *Error:
		return true, e.Value
	case *coKill:
		return false, nil
	case error:
		return true, e.Error()
	}
	return true, r
}

var closeSite = &callSite{name: "close", namewhat: "metamethod"}

// closeTBC closes pending to-be-closed values above mark. It returns the
// panic value to propagate (nil if none).
func (fr *frame) closeTBC(mark int, hasErr bool, errv Value, perr any) any {
	L := fr.th.L
	for len(fr.tbc) > mark {
		n := len(fr.tbc) - 1
		v := fr.tbc[n].v
		if sc := fr.tbc[n].scope; sc != nil {
			fr.ci.scope = sc
		}
		fr.tbc = fr.tbc[:n]
		if v == nil || v == false {
			continue
		}
		func() {
			ci, depth := fr.th.ci, fr.th.depth
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(*coKill); ok {
						panic(r)
					}
					fr.th.errCI = fr.th.ci
					fr.th.ci, fr.th.depth = ci, depth
					perr = r
					hasErr, errv = panicErrValue(r)
				}
			}()
			tm := L.metafield(v, "__close")
			args := []Value{v}
			if hasErr {
				args = append(args, errv)
			}
			fr.th.call(tm, args, closeSite)
		}()
	}
	return perr
}

// clearAfter wraps a statement owning block b so that the block's local
// slots are cleared when it finishes (so finished loops do not keep
// values alive for the garbage collector).
func clearAfter(run execFn, b *syntax.Block) execFn {
	from, to := b.SlotFrom, b.SlotTo
	if to <= from {
		return run
	}
	return func(fr *frame) int {
		ctl := run(fr)
		clear(fr.slots[from:to])
		return ctl
	}
}

func (c *compiler) stmt(s syntax.Stmt) execFn {
	switch x := s.(type) {
	case *syntax.WhileStmt:
		return clearAfter(c.stmt0(s), x.Body)
	case *syntax.RepeatStmt:
		return clearAfter(c.stmt0(s), x.Body)
	case *syntax.NumForStmt:
		return clearAfter(c.stmt0(s), x.Body)
	case *syntax.GenForStmt:
		return clearAfter(c.stmt0(s), x.Body)
	case *syntax.DoStmt:
		return clearAfter(c.stmt0(s), x.Body)
	}
	return c.stmt0(s)
}

func (c *compiler) stmt0(s syntax.Stmt) execFn {
	switch x := s.(type) {
	case *syntax.LocalStmt:
		return c.localStmt(x)
	case *syntax.AssignStmt:
		return c.assignStmt(x)
	case *syntax.CallStmt:
		return c.callStmt(x.Call)
	case *syntax.DoStmt:
		return c.block(x.Body)
	case *syntax.IfStmt:
		return c.ifStmt(x)
	case *syntax.WhileStmt:
		cond0 := c.cond(x.Cond)
		condLine := x.CondLine
		body := c.block(x.Body)
		cond := func(fr *frame) bool {
			if fr.th.hook != nil {
				fr.th.lineHook(fr, condLine)
			}
			return cond0(fr)
		}
		return func(fr *frame) int {
			for first := true; ; first = false {
				if !first {
					fr.hookLine = 0 // backward jump
					fr.safePoint(condLine)
				}
				if !cond(fr) {
					break
				}
				if ctl := body(fr); ctl != ctrlNone {
					if ctl == ctrlBreak {
						break
					}
					return ctl
				}
			}
			return ctrlNone
		}
	case *syntax.RepeatStmt:
		cond0 := c.cond(x.Cond)
		condLine := x.CondLine
		cond := func(fr *frame) bool {
			if fr.th.hook != nil {
				fr.th.lineHook(fr, condLine)
			}
			return cond0(fr)
		}
		body := c.blockWith(x.Body, cond)
		return func(fr *frame) int {
			for first := true; ; first = false {
				if !first {
					fr.hookLine = 0 // backward jump
					fr.safePoint(condLine)
				}
				if ctl := body(fr); ctl != ctrlNone {
					if ctl == ctrlBreak || ctl == ctrlUntil {
						break
					}
					return ctl
				}
			}
			return ctrlNone
		}
	case *syntax.NumForStmt:
		return c.numFor(x)
	case *syntax.GenForStmt:
		return c.genFor(x)
	case *syntax.LocalFuncStmt:
		slot := x.Var.Slot
		mk := c.function(x.Func.Proto)
		if x.Var.Captured {
			return func(fr *frame) int {
				cl := &cell{}
				fr.slots[slot] = cl
				cl.v = mk(fr)
				return ctrlNone
			}
		}
		return func(fr *frame) int {
			fr.slots[slot] = mk(fr)
			return ctrlNone
		}
	case *syntax.GlobalStmt:
		return c.globalStmt(x)
	case *syntax.ReturnStmt:
		return c.returnStmt(x)
	case *syntax.BreakStmt:
		return func(fr *frame) int { return ctrlBreak }
	case *syntax.GotoStmt:
		label := x.Label
		return func(fr *frame) int {
			fr.label = label
			return ctrlGoto
		}
	case *syntax.LabelStmt:
		return func(fr *frame) int { return ctrlNone }
	}
	panic("luatogo: unknown statement")
}

func (c *compiler) ifStmt(x *syntax.IfStmt) execFn {
	conds := make([]func(*frame) bool, len(x.Conds))
	blocks := make([]execFn, len(x.Blocks))
	for i := range x.Conds {
		cnd, cl := c.cond(x.Conds[i]), x.CondLines[i]
		conds[i] = func(fr *frame) bool {
			if fr.th.hook != nil {
				fr.th.lineHook(fr, cl)
			}
			return cnd(fr)
		}
		blocks[i] = c.block(x.Blocks[i])
	}
	var els execFn
	if x.Else != nil {
		els = c.block(x.Else)
	}
	if len(conds) == 1 {
		c0, b0 := conds[0], blocks[0]
		if els == nil {
			return func(fr *frame) int {
				if c0(fr) {
					return b0(fr)
				}
				return ctrlNone
			}
		}
		return func(fr *frame) int {
			if c0(fr) {
				return b0(fr)
			}
			return els(fr)
		}
	}
	return func(fr *frame) int {
		for i, cnd := range conds {
			if cnd(fr) {
				return blocks[i](fr)
			}
		}
		if els != nil {
			return els(fr)
		}
		return ctrlNone
	}
}

// setLocal returns a function storing a value into a local variable.
func setLocalFn(v *syntax.LocalVar) func(fr *frame, val Value) {
	slot := v.Slot
	if v.Captured {
		return func(fr *frame, val Value) { fr.slots[slot] = &cell{v: val} }
	}
	return func(fr *frame, val Value) { fr.slots[slot] = val }
}

func (c *compiler) localStmt(x *syntax.LocalStmt) execFn {
	vars := x.Vars
	line := x.Line
	closeIdx := -1
	for i, v := range vars {
		if v.Attrib == syntax.AttrClose {
			closeIdx = i
		}
	}
	var assign execFn
	if len(vars) == 1 && len(x.Values) == 1 && !isMulti(x.Values[0]) {
		ev := c.expr(x.Values[0])
		slot := vars[0].Slot
		if vars[0].Captured {
			assign = func(fr *frame) int {
				fr.slots[slot] = &cell{v: ev(fr)}
				return ctrlNone
			}
		} else {
			assign = func(fr *frame) int {
				fr.slots[slot] = ev(fr)
				return ctrlNone
			}
		}
	} else if len(x.Values) == 0 {
		setters := make([]func(*frame, Value), len(vars))
		for i, v := range vars {
			setters[i] = setLocalFn(v)
		}
		assign = func(fr *frame) int {
			for _, s := range setters {
				s(fr, nil)
			}
			return ctrlNone
		}
	} else {
		vals := c.exprListN(x.Values, len(vars))
		setters := make([]func(*frame, Value), len(vars))
		for i, v := range vars {
			setters[i] = setLocalFn(v)
		}
		assign = func(fr *frame) int {
			vs := vals(fr)
			for i, s := range setters {
				s(fr, vs[i])
			}
			return ctrlNone
		}
	}
	if closeIdx < 0 {
		return assign
	}
	cv := vars[closeIdx]
	get := c.localGetter(cv)
	name := cv.Name
	scope := x.Scope
	return func(fr *frame) int {
		assign(fr)
		v := get(fr)
		if v != nil && v != false {
			if fr.th.L.metafield(v, "__close") == nil {
				fr.rtError(line, "variable '%s' got a non-closable value", name)
			}
		}
		fr.tbc = append(fr.tbc, tbcEntry{v: v, scope: scope})
		return ctrlNone
	}
}

func (c *compiler) localGetter(v *syntax.LocalVar) evalFn {
	if v.IntSlot > 0 {
		k := v.IntSlot - 1
		return func(fr *frame) Value { return boxInt(fr.ints[k]) }
	}
	slot := v.Slot
	if v.Captured {
		return func(fr *frame) Value { return fr.slots[slot].(*cell).v }
	}
	return func(fr *frame) Value { return fr.slots[slot] }
}

// fusedAssign compiles 'local = a op b' (arithmetic) into one closure.
func (c *compiler) fusedAssign(target, value syntax.Expr) execFn {
	if ix, ok := target.(*syntax.IndexExpr); ok {
		return c.fusedIndexAssign(ix, value)
	}
	lv, ok := target.(*syntax.LocalExpr)
	if !ok || lv.Var.Captured || lv.Var.Slot < 0 {
		return nil
	}
	b, ok := value.(*syntax.BinOpExpr)
	if !ok {
		return nil
	}
	op, ok := binOpMap[b.Op]
	if !ok {
		return nil
	}
	info := &opInfo{line: b.Line, d1: describe(b.L), d2: describe(b.R)}
	return c.arithAssign(op, lv.Var.Slot, b, info)
}

// fusedIndexAssign compiles 't[k] = v' and 't.name = v' where t is a
// local variable (not captured) and k a local or a constant. Such operands
// cannot be changed by evaluating v, so v can be evaluated first.
func (c *compiler) fusedIndexAssign(x *syntax.IndexExpr, value syntax.Expr) execFn {
	ob := c.operand(x.Obj)
	if ob.kind != opndL {
		return nil
	}
	kp := c.operand(x.Key)
	if kp.kind == opndE {
		return nil
	}
	os := ob.slot
	info := &opInfo{line: x.Line, d1: describe(x.Obj)}
	ev := c.expr(value)
	if kp.kind == opndI {
		k := kp.slot
		return func(fr *frame) int {
			v := ev(fr)
			fr.th.L.storeInt(fr.slots[os], fr.ints[k], v, info)
			return ctrlNone
		}
	}
	if str, ok := kp.k.(string); ok && kp.kind == opndK {
		ks := kp.k // already a Value: no conversion per store
		return func(fr *frame) int {
			v := ev(fr)
			fr.th.L.storeStr(fr.slots[os], str, ks, v, info)
			return ctrlNone
		}
	}
	key := c.operandEval(kp)
	return func(fr *frame) int {
		v := ev(fr)
		fr.th.L.store(fr.slots[os], key(fr), v, info)
		return ctrlNone
	}
}

// isSimpleExpr reports whether evaluating e has no side effects that could
// interfere with evaluation order.
func isSimpleExpr(e syntax.Expr) bool {
	switch e.(type) {
	case *syntax.LocalExpr, *syntax.UpvalExpr, *syntax.StringExpr, *syntax.IntExpr,
		*syntax.FloatExpr, *syntax.NilExpr, *syntax.TrueExpr, *syntax.FalseExpr:
		return true
	}
	return false
}

func (c *compiler) globalStmt(x *syntax.GlobalStmt) execFn {
	n := len(x.Targets)
	vals := c.exprListN(x.Values, n)
	envs := make([]evalFn, n)
	infos := make([]*opInfo, n)
	for i, t := range x.Targets {
		envs[i] = c.expr(t.Env)
		infos[i] = &opInfo{line: x.Line, d1: describe(t.Env)}
	}
	line := x.Line
	targets := x.Targets
	return func(fr *frame) int {
		vs := vals(fr)
		L := fr.th.L
		for i := n - 1; i >= 0; i-- {
			e := envs[i](fr)
			info := infos[i]
			if L.index(e, targets[i].Name, info) != nil {
				fr.rtError(line, "global '%s' already defined", targets[i].Name)
			}
			L.setIndex(e, targets[i].Name, vs[i], info)
		}
		return ctrlNone
	}
}

func (c *compiler) returnStmt(x *syntax.ReturnStmt) execFn {
	run := c.returnStmt0(x)
	scope := x.Scope
	return func(fr *frame) int {
		fr.ci.scope = scope
		return run(fr)
	}
}

func (c *compiler) returnStmt0(x *syntax.ReturnStmt) execFn {
	switch len(x.Values) {
	case 0:
		return func(fr *frame) int {
			fr.ret = nil
			return ctrlReturn
		}
	case 1:
		e := x.Values[0]
		if c.closeDepth == 0 {
			switch e.(type) {
			case *syntax.CallExpr, *syntax.MethodCallExpr:
				p := c.callParts(e)
				return func(fr *frame) int {
					f, nf, args := fr.prepareCall(p)
					fr.ci.line, fr.ci.scope = p.line, p.scope
					if nf == nil {
						// Only Lua functions replace the calling frame. As in
						// C Lua, a Go function runs as an ordinary call from
						// this frame, and calling a value that cannot be
						// called fails here: either way, errors get this
						// frame's position.
						switch g := f.(type) {
						case *Function:
							if g.gofn != nil {
								fr.ret, _ = fr.th.callMode(f, args, p.site, retAll, false)
								return ctrlReturn
							}
						default:
							if fr.th.L.metafield(f, "__call") == nil {
								fr.th.callError(f, p.site)
							}
						}
					}
					fr.tailFn, fr.tailArgs, fr.tailFrame, fr.tailSite, fr.isTail = f, args, nf, p.site, true
					return ctrlReturn
				}
			}
		}
		if isMulti(e) {
			m := c.multi(e)
			return func(fr *frame) int {
				fr.ret = m(fr)
				return ctrlReturn
			}
		}
		ev := c.expr(e)
		return func(fr *frame) int {
			fr.ret1[0] = ev(fr)
			fr.ret = fr.ret1[:]
			return ctrlReturn
		}
	}
	vals := c.exprList(x.Values)
	return func(fr *frame) int {
		fr.ret = vals(fr)
		return ctrlReturn
	}
}

func (c *compiler) numFor(x *syntax.NumForStmt) execFn {
	start := c.expr(x.Start)
	limit := c.expr(x.Limit)
	var step evalFn
	if x.Step != nil {
		step = c.expr(x.Step)
	}
	// A loop whose start and step are integer constants is always an
	// integer loop; its (read-only) counter can then stay unboxed.
	_, startInt := x.Start.(*syntax.IntExpr)
	_, stepInt := x.Step.(*syntax.IntExpr)
	islot := -1
	if !x.Var.Captured && startInt && (x.Step == nil || stepInt) && c.intDepth < maxIntCounters {
		islot = c.intDepth
		x.Var.IntSlot = islot + 1
		c.intDepth++
	}
	body := c.block(x.Body)
	if islot >= 0 {
		c.intDepth--
	}
	slot := x.Var.Slot
	captured := x.Var.Captured
	line := x.Line
	return func(fr *frame) int {
		v0 := start(fr)
		lv := limit(fr)
		var sv Value = int64(1)
		if step != nil {
			sv = step(fr)
		}
		L := fr.th.L
		if fr.th.hook != nil {
			fr.th.countTick(3) // loading the loop values and FORPREP
		}
		i0, iok := v0.(int64)
		st, sok := sv.(int64)
		if iok && sok {
			if st == 0 {
				fr.rtError(line, "'for' step is zero")
			}
			lim, skip := forLimit(fr, line, i0, lv, st)
			if skip {
				return ctrlNone
			}
			var count uint64
			if st > 0 {
				count = uint64(lim) - uint64(i0)
				if st != 1 {
					count /= uint64(st)
				}
			} else {
				count = uint64(i0) - uint64(lim)
				count /= uint64(-(st + 1)) + 1
			}
			i := i0
			for {
				switch {
				case islot >= 0:
					fr.ints[islot] = i
				case captured:
					fr.slots[slot] = &cell{v: boxInt(i)}
				default:
					fr.slots[slot] = boxInt(i)
				}
				if ctl := body(fr); ctl != ctrlNone {
					if ctl == ctrlBreak {
						break
					}
					return ctl
				}
				if fr.th.hook != nil {
					fr.th.lineHook(fr, line) // FORLOOP
					if count > 0 {
						fr.hookLine = 0 // backward jump
					}
				}
				if count == 0 {
					break
				}
				count--
				i += st
				fr.safePoint(line)
			}
			return ctrlNone
		}
		_ = L
		flim, ok := toFloat(lv)
		if !ok {
			fr.forError(line, lv, "limit")
		}
		fst, ok := toFloat(sv)
		if !ok {
			fr.forError(line, sv, "step")
		}
		fi, ok := toFloat(v0)
		if !ok {
			fr.forError(line, v0, "initial value")
		}
		if fst == 0 {
			fr.rtError(line, "'for' step is zero")
		}
		for {
			if fst > 0 {
				if !(fi <= flim) {
					break
				}
			} else if !(fi >= flim) {
				break
			}
			if captured {
				fr.slots[slot] = &cell{v: fi}
			} else {
				fr.slots[slot] = fi
			}
			if ctl := body(fr); ctl != ctrlNone {
				if ctl == ctrlBreak {
					break
				}
				return ctl
			}
			fi += fst
			fr.safePoint(line)
			if fr.th.hook != nil {
				fr.th.lineHook(fr, line)
				if (fst > 0 && fi <= flim) || (fst < 0 && fi >= flim) {
					fr.hookLine = 0
				}
			}
		}
		return ctrlNone
	}
}

func (fr *frame) forError(line int, v Value, what string) {
	fr.rtError(line, "bad 'for' %s (number expected, got %s)", what, fr.th.L.typeNameMeta(v))
}

// forLimit converts the limit of an integer loop. skip is true if the
// loop must not run.
func forLimit(fr *frame, line int, init int64, lim Value, step int64) (int64, bool) {
	var p int64
	ok := false
	switch l := lim.(type) {
	case int64:
		p, ok = l, true
	case float64:
		p, ok = floatToIntRound(l, step < 0)
	case string:
		if n, isnum := toNumber(l); isnum {
			switch nn := n.(type) {
			case int64:
				p, ok = nn, true
			case float64:
				p, ok = floatToIntRound(nn, step < 0)
				lim = nn
			}
		}
	}
	if !ok {
		flim, isnum := toFloat(lim)
		if !isnum {
			fr.forError(line, lim, "limit")
		}
		if flim > 0 {
			if step < 0 {
				return 0, true
			}
			p = 1<<63 - 1
		} else {
			if step > 0 {
				return 0, true
			}
			p = -1 << 63
		}
	}
	if step > 0 {
		return p, init > p
	}
	return p, init < p
}

// floatToIntRound converts f to an integer with floor (or ceil) rounding;
// ok is false if out of range or NaN.
func floatToIntRound(f float64, ceil bool) (int64, bool) {
	var g float64
	if ceil {
		g = mathCeil(f)
	} else {
		g = mathFloor(f)
	}
	return floatToInt(g)
}

var forIterSite = &callSite{name: "for iterator", namewhat: "for iterator"}

func (c *compiler) genFor(x *syntax.GenForStmt) execFn {
	exprs := c.exprListN(x.Exprs, 4)
	c.closeDepth++
	body := c.block(x.Body)
	c.closeDepth--
	nv := len(x.Vars)
	setters := make([]func(*frame, Value), nv)
	for i, v := range x.Vars {
		setters[i] = setLocalFn(v)
	}
	line := x.Line
	loop := func(fr *frame, f, s, ctl Value) int {
		th := fr.th
		L := th.L
		// fast path for next (pairs)
		if fn, ok := f.(*Function); ok && fn == L.nextFn {
			if t, ok := s.(*Table); ok {
				for {
					k, v, valid := t.Next(ctl)
					if !valid {
						fr.ci.line = line
						L.runError(nil, "invalid key to 'next'")
					}
					if k == nil {
						return ctrlNone
					}
					ctl = k
					if th.hook != nil {
						fr.hookLine = 0
					}
					setters[0](fr, k)
					if nv > 1 {
						setters[1](fr, v)
						for i := 2; i < nv; i++ {
							setters[i](fr, nil)
						}
					}
					if r := body(fr); r != ctrlNone {
						if r == ctrlBreak {
							return ctrlNone
						}
						return r
					}
					if th.hook != nil {
						th.lineHook(fr, line)
					}
					fr.safePoint(line)
				}
			}
		}
		args := make([]Value, 2)
		for {
			args[0], args[1] = s, ctl
			fr.ci.line = line
			rets := th.call(f, []Value{s, ctl}, forIterSite)
			var first Value
			if len(rets) > 0 {
				first = rets[0]
			}
			if first == nil {
				return ctrlNone
			}
			ctl = first
			if th.hook != nil {
				fr.hookLine = 0
			}
			for i, set := range setters {
				if i < len(rets) {
					set(fr, rets[i])
				} else {
					set(fr, nil)
				}
			}
			if r := body(fr); r != ctrlNone {
				if r == ctrlBreak {
					return ctrlNone
				}
				return r
			}
			if th.hook != nil {
				th.lineHook(fr, line)
			}
			fr.safePoint(line)
		}
	}
	stateSet := make([]func(*frame, Value), 3)
	for i, v := range x.State {
		stateSet[i] = setLocalFn(v)
	}
	return func(fr *frame) int {
		vs := exprs(fr)
		f, s, ctl, closing := vs[0], vs[1], vs[2], vs[3]
		stateSet[0](fr, f)
		stateSet[1](fr, s)
		stateSet[2](fr, closing)
		if closing == nil || closing == false {
			return loop(fr, f, s, ctl)
		}
		if fr.th.L.metafield(closing, "__close") == nil {
			fr.rtError(line, "variable '(for state)' got a non-closable value")
		}
		run := withClose(func(fr *frame) int {
			fr.tbc = append(fr.tbc, tbcEntry{v: closing})
			return loop(fr, f, s, ctl)
		})
		return run(fr)
	}
}
