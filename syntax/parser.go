package syntax

import (
	"fmt"
)

// Parse parses a Lua chunk. chunkName is the name given to load (e.g.
// "@file.lua" or "=stdin" or the source itself). The main function has a
// single upvalue, _ENV.
func Parse(src string, chunkName string) (proto *FuncProto, err error) {
	p := &parser{lx: lexer{src: src, line: 1, chunk: ChunkID(chunkName)}, source: chunkName}
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				proto = nil
				err = e
				return
			}
			panic(r)
		}
	}()
	p.advance()
	proto = p.mainFunc()
	return proto, nil
}

const maxLevels = 200

type varKind int

const (
	vkLocal varKind = iota
	vkGlobalName
	vkGlobalAll
)

type varEntry struct {
	kind   varKind
	name   string
	local  *LocalVar
	gconst bool
}

type pendingGoto struct {
	label   string
	line    int
	nactvar int // active variables at the goto (in its block level)
	stmt    int // statement index within its block
	block   *blockScope
}

type labelDesc struct {
	name    string
	line    int
	nactvar int
	stmt    int
}

type blockScope struct {
	parent    *blockScope
	nactvar   int // active vars at block start
	firstSlot int
	maxSlot   int
	isLoop    bool
	isRepeat  bool // repeat-until body: locals stay in scope in 'until'
	labels    []labelDesc
	gotos     []*pendingGoto
	block     *Block
}

type funcState struct {
	pendingLocals int
	scope         *Scope
	parent        *funcState
	proto         *FuncProto
	actvars       []varEntry
	bl            *blockScope
	freeSlot      int
	lines         map[int]bool
}

type parser struct {
	lx       lexer
	tok      Token
	ahead    Token
	hasAhead bool
	fs       *funcState
	source   string
	level    int
}

func (p *parser) advance() {
	p.lx.lastLine = p.lx.line
	if p.hasAhead {
		p.tok = p.ahead
		p.hasAhead = false
		return
	}
	p.lx.scan(&p.tok)
}

// currentScope returns a snapshot of the active local variables.
func (p *parser) currentScope() *Scope {
	fs := p.fs
	n := 0
	for _, v := range fs.actvars {
		if v.kind == vkLocal {
			n++
		}
	}
	if fs.scope != nil && len(fs.scope.Vars) == n {
		same := true
		i := 0
		for _, v := range fs.actvars {
			if v.kind == vkLocal {
				if fs.scope.Vars[i] != v.local {
					same = false
					break
				}
				i++
			}
		}
		if same {
			return fs.scope
		}
	}
	vars := make([]*LocalVar, 0, n)
	for _, v := range fs.actvars {
		if v.kind == vkLocal {
			vars = append(vars, v.local)
		}
	}
	fs.scope = &Scope{Vars: vars}
	return fs.scope
}

func (p *parser) lookahead() Token {
	if !p.hasAhead {
		save := p.tok
		p.lx.scan(&p.ahead)
		p.tok = save
		p.hasAhead = true
	}
	return p.ahead
}

func (p *parser) tokText(t Token) string {
	switch t.Kind {
	case TokName, TokString, TokInt, TokFloat:
		return "'" + t.Raw + "'"
	default:
		return tokenText(t.Kind, t.Char)
	}
}

func (p *parser) syntaxError(msg string) {
	msg = fmt.Sprintf("%s:%d: %s near %s", p.lx.chunk, p.lx.line, msg, p.tokText(p.tok))
	panic(&Error{Msg: msg, Line: p.lx.line, Incomplete: p.tok.Kind == TokEOF})
}

// semError reports a semantic error: like Lua, at the line of the last
// consumed token and without the "near" part.
func (p *parser) semError(format string, args ...any) {
	msg := fmt.Sprintf("%s:%d: %s", p.lx.chunk, p.lx.lastLine, fmt.Sprintf(format, args...))
	panic(&Error{Msg: msg, Line: p.lx.lastLine})
}

func (p *parser) isChar(c byte) bool { return p.tok.Kind == TokChar && p.tok.Char == c }

func (p *parser) testNextChar(c byte) bool {
	if p.isChar(c) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) testNext(k TokenKind) bool {
	if p.tok.Kind == k {
		p.advance()
		return true
	}
	return false
}

func (p *parser) errorExpected(what string) {
	p.syntaxError(what + " expected")
}

func (p *parser) checkChar(c byte) {
	if !p.isChar(c) {
		p.errorExpected(tokenText(TokChar, c))
	}
}

func (p *parser) checkNextChar(c byte) {
	p.checkChar(c)
	p.advance()
}

func (p *parser) check(k TokenKind) {
	if p.tok.Kind != k {
		p.errorExpected(tokenText(k, 0))
	}
}

func (p *parser) checkMatch(what TokenKind, whatCh byte, who TokenKind, whoCh byte, line int) {
	ok := false
	if what == TokChar {
		ok = p.isChar(whatCh)
	} else {
		ok = p.tok.Kind == what
	}
	if ok {
		p.advance()
		return
	}
	if line == p.lx.line {
		p.errorExpected(tokenText(what, whatCh))
	}
	p.syntaxError(fmt.Sprintf("%s expected (to close %s at line %d)",
		tokenText(what, whatCh), tokenText(who, whoCh), line))
}

func (p *parser) checkName() string {
	p.check(TokName)
	s := p.tok.Str
	p.advance()
	return s
}

func (p *parser) enterLevel() {
	p.level++
	if p.level > maxLevels {
		p.syntaxError("chunk has too many syntax levels")
	}
}

func (p *parser) leaveLevel() { p.level-- }

// ---------------------------------------------------------------------
// Function and block scopes

func (p *parser) openFunc(proto *FuncProto) *funcState {
	fs := &funcState{parent: p.fs, proto: proto, lines: map[int]bool{}}
	p.fs = fs
	return fs
}

func (p *parser) closeFunc() {
	fs := p.fs
	fs.proto.Lines = make([]int, 0, len(fs.lines))
	for l := range fs.lines {
		fs.proto.Lines = append(fs.proto.Lines, l)
	}
	p.fs = fs.parent
}

func (p *parser) enterBlock(b *Block, isLoop bool) *blockScope {
	fs := p.fs
	bs := &blockScope{parent: fs.bl, nactvar: len(fs.actvars), firstSlot: fs.freeSlot, maxSlot: fs.freeSlot, isLoop: isLoop, block: b}
	fs.bl = bs
	return bs
}

func (p *parser) leaveBlock() {
	fs := p.fs
	bs := fs.bl
	// resolve pending gotos against this block's labels
	var unresolved []*pendingGoto
	for _, g := range bs.gotos {
		if !p.solveGoto(bs, g) {
			unresolved = append(unresolved, g)
		}
	}
	fs.actvars = fs.actvars[:bs.nactvar]
	fs.freeSlot = bs.firstSlot
	fs.bl = bs.parent
	if bs.block != nil {
		bs.block.SlotFrom, bs.block.SlotTo = bs.firstSlot, bs.maxSlot
	}
	if bs.parent != nil {
		for _, g := range unresolved {
			// moving to the outer block: the goto now leaves the block
			g.nactvar = bs.nactvar
			g.stmt = len(bs.parent.block.Stats)
			g.block = bs.parent
			bs.parent.gotos = append(bs.parent.gotos, g)
		}
	} else if len(unresolved) > 0 {
		g := unresolved[0]
		p.semErrorAt(fmt.Sprintf("no visible label '%s' for <goto> at line %d", g.label, g.line))
	}
}

func (p *parser) semErrorAt(msg string) {
	p.semError("%s", msg)
}

func (p *parser) solveGoto(bs *blockScope, g *pendingGoto) bool {
	for _, lb := range bs.labels {
		if lb.name != g.label {
			continue
		}
		forward := lb.stmt > g.stmt
		nact := lb.nactvar
		atEnd := !bs.isRepeat
		for _, st := range bs.block.Stats[lb.stmt:] {
			if _, ok := st.(*LabelStmt); !ok {
				atEnd = false
				break
			}
		}
		if atEnd {
			nact = bs.nactvar
		}
		if forward && nact > g.nactvar {
			// jumps into the scope of a local, unless label is at the end
			// of the block (nactvar is then reset to block level).
			v := p.fs.actvars[g.nactvar]
			name := v.name
			if v.kind == vkGlobalAll {
				name = "*"
			}
			p.semErrorAt(fmt.Sprintf("<goto %s> at line %d jumps into the scope of '%s'",
				g.label, g.line, name))
		}
		return true
	}
	return false
}

func kindName(v varEntry) string {
	if v.kind == vkLocal {
		return "local"
	}
	return "global"
}

func (p *parser) errorLimit(fs *funcState, limit int, what string) {
	where := "main function"
	if !fs.proto.IsMain {
		where = fmt.Sprintf("function at line %d", fs.proto.Line)
	}
	p.syntaxError(fmt.Sprintf("too many %s (limit is %d) in %s", what, limit, where))
}

func (fs *funcState) numLocals() int {
	n := 0
	for _, v := range fs.actvars {
		if v.kind == vkLocal {
			n++
		}
	}
	return n
}

// newLocal registers a new local variable (not yet active).
func (p *parser) newLocal(name string, attrib int) *LocalVar {
	fs := p.fs
	fs.pendingLocals++
	if fs.numLocals()+fs.pendingLocals > 200 {
		p.errorLimit(fs, 200, "local variables")
	}
	lv := &LocalVar{Name: name, Slot: fs.freeSlot, Attrib: attrib}
	fs.freeSlot++
	for bl := fs.bl; bl != nil; bl = bl.parent {
		if fs.freeSlot > bl.maxSlot {
			bl.maxSlot = fs.freeSlot
		}
	}
	if fs.freeSlot > fs.proto.NumSlots {
		fs.proto.NumSlots = fs.freeSlot
	}
	return lv
}

// pseudoLocal declares and activates a hidden local of the reference
// implementation (e.g. "(for state)"). It has no slot; it only exists so
// that debug.getlocal numbers locals like the reference implementation.
func (p *parser) pseudoLocal(name string) {
	fs := p.fs
	if fs.numLocals()+fs.pendingLocals+1 > 200 {
		p.errorLimit(fs, 200, "local variables")
	}
	p.activate(&LocalVar{Name: name, Slot: -1})
}

func (p *parser) activate(lvs ...*LocalVar) {
	p.fs.pendingLocals -= len(lvs)
	for _, lv := range lvs {
		p.fs.actvars = append(p.fs.actvars, varEntry{kind: vkLocal, name: lv.Name, local: lv})
	}
}

// resolution result
type resolved struct {
	kind  int // 0 local, 1 upvalue, 2 global
	local *LocalVar
	upidx int
	// for globals
	collective int // -1: preamble active; -2: no collective; >=0 has collective
	gconst     bool
	isConst    bool
}

// searchVar looks for name among the active declarations of fs.
// state carries the collective-declaration status across functions.
func searchVar(fs *funcState, name string, coll *int, collConst *bool) (found bool, isGlobal bool, lv *LocalVar, gconst bool) {
	for i := len(fs.actvars) - 1; i >= 0; i-- {
		v := fs.actvars[i]
		switch v.kind {
		case vkGlobalAll:
			if *coll < 0 {
				*coll = 1
				*collConst = v.gconst
			}
		case vkGlobalName:
			if v.name == name {
				return true, true, nil, v.gconst
			}
			if *coll == -1 {
				*coll = -2
			}
		case vkLocal:
			if v.name == name {
				return true, false, v.local, false
			}
		}
	}
	return false, false, nil, false
}

// singleVarAux resolves name in fs. Returns kind: 0 local, 1 upvalue, 2 global.
func (p *parser) singleVarAux(fs *funcState, name string, base bool, coll *int, collConst *bool) (kind int, lv *LocalVar, upidx int, gconst bool, upConst bool) {
	found, isGlobal, local, gc := searchVar(fs, name, coll, collConst)
	if found {
		if isGlobal {
			return 2, nil, 0, gc, false
		}
		if !base {
			local.Captured = true
		}
		return 0, local, 0, false, false
	}
	// search existing upvalues
	for i, u := range fs.proto.Upvals {
		if u.Name == name {
			c := false
			if u.Var != nil {
				c = u.Var.Attrib != AttrNone
			}
			return 1, nil, i, false, c
		}
	}
	if fs.parent == nil {
		return 2, nil, 0, false, false
	}
	k, plv, pidx, pgc, pconst := p.singleVarAux(fs.parent, name, false, coll, collConst)
	if k != 2 && len(fs.proto.Upvals) >= 255 {
		p.errorLimit(fs, 255, "upvalues")
	}
	switch k {
	case 0:
		fs.proto.Upvals = append(fs.proto.Upvals, UpvalDesc{Name: name, FromLocal: true, Index: plv.Slot, Var: plv})
		return 1, nil, len(fs.proto.Upvals) - 1, false, plv.Attrib != AttrNone
	case 1:
		var v *LocalVar
		v = fs.parent.proto.Upvals[pidx].Var
		fs.proto.Upvals = append(fs.proto.Upvals, UpvalDesc{Name: name, FromLocal: false, Index: pidx, Var: v})
		return 1, nil, len(fs.proto.Upvals) - 1, false, pconst
	default:
		return 2, nil, 0, pgc, false
	}
}

// buildVar resolves a name used as an expression.
func (p *parser) buildVar(name string, line int) Expr {
	coll, collConst := -1, false
	k, lv, upidx, gconst, upConst := p.singleVarAux(p.fs, name, true, &coll, &collConst)
	switch k {
	case 0:
		return &LocalExpr{Var: lv}
	case 1:
		return &UpvalExpr{Index: upidx, Name: name, Const: upConst}
	}
	// global
	if coll == -2 && !p.namedGlobal(name) {
		p.semError("variable '%s' not declared", name)
	}
	g := p.buildGlobal(name, line)
	_ = gconst
	return g
}

// namedGlobal reports whether name was found as an explicitly declared
// global (the search in buildVar returns kind 2 in that case too).
func (p *parser) namedGlobal(name string) bool {
	for fs := p.fs; fs != nil; fs = fs.parent {
		for i := len(fs.actvars) - 1; i >= 0; i-- {
			v := fs.actvars[i]
			if v.name == name {
				return v.kind == vkGlobalName
			}
		}
	}
	return false
}

// globalConst reports whether assigning to the global name is forbidden.
func (p *parser) globalConst(name string) bool {
	coll := -1
	collConst := false
	for fs := p.fs; fs != nil; fs = fs.parent {
		for i := len(fs.actvars) - 1; i >= 0; i-- {
			v := fs.actvars[i]
			switch v.kind {
			case vkGlobalName:
				if v.name == name {
					return v.gconst
				}
			case vkGlobalAll:
				if coll < 0 {
					coll = 1
					collConst = v.gconst
				}
			case vkLocal:
				if v.name == name {
					return false
				}
			}
		}
	}
	return coll >= 0 && collConst
}

func (p *parser) buildGlobal(name string, line int) *GlobalExpr {
	coll, collConst := -1, false
	k, lv, upidx, _, _ := p.singleVarAux(p.fs, "_ENV", true, &coll, &collConst)
	var env Expr
	switch k {
	case 0:
		env = &LocalExpr{Var: lv}
	case 1:
		env = &UpvalExpr{Index: upidx, Name: "_ENV"}
	default:
		p.semError("_ENV is global when accessing variable '%s'", name)
	}
	return &GlobalExpr{Env: env, Name: name, Line: line}
}

// ---------------------------------------------------------------------
// Grammar

func (p *parser) mainFunc() *FuncProto {
	proto := &FuncProto{Source: p.source, IsVararg: true, IsMain: true, Name: "main chunk"}
	proto.Upvals = []UpvalDesc{{Name: "_ENV"}}
	p.openFunc(proto)
	b := &Block{}
	p.enterBlock(b, false)
	p.statList(b)
	proto.EndScope = p.currentScope()
	p.check(TokEOF)
	p.leaveBlock()
	proto.Body = b
	proto.LastLine = p.lx.lastLine
	p.closeFunc()
	return proto
}

// hookLine returns the line reported to line hooks when a statement starts
// (the line of its first instruction in the reference implementation), or
// 0 if the statement reports its lines itself or produces no code.
func hookLine(s Stmt, line int) int {
	switch x := s.(type) {
	case *IfStmt, *WhileStmt, *DoStmt, *LabelStmt, *RepeatStmt:
		return 0
	case *LocalFuncStmt:
		return x.Func.Proto.LastLine
	case *AssignStmt:
		if x.FuncStat {
			return x.Values[0].(*FunctionExpr).Proto.LastLine
		}
	case *GenForStmt:
		return x.Line
	}
	return line
}

func blockFollow(t Token, withUntil bool) bool {
	switch t.Kind {
	case TokElse, TokElseif, TokEnd, TokEOF:
		return true
	case TokUntil:
		return withUntil
	}
	return false
}

func (p *parser) statList(b *Block) {
	for !blockFollow(p.tok, true) {
		line := p.lx.line
		scope := p.currentScope()
		if p.tok.Kind == TokReturn {
			b.Stats = append(b.Stats, p.retStat())
			b.Lines = append(b.Lines, line)
			b.Scopes = append(b.Scopes, scope)
			return
		}
		s := p.statement(b)
		if s != nil {
			b.Stats = append(b.Stats, s)
			b.Lines = append(b.Lines, hookLine(s, line))
			b.Scopes = append(b.Scopes, scope)
		}
	}
}

func (p *parser) block(isLoop bool) *Block {
	b := &Block{}
	p.enterBlock(b, isLoop)
	p.statList(b)
	p.leaveBlock()
	return b
}

func (p *parser) statement(b *Block) Stmt {
	line := p.lx.line
	p.fs.lines[line] = true
	p.enterLevel()
	defer p.leaveLevel()
	switch p.tok.Kind {
	case TokChar:
		if p.tok.Char == ';' {
			p.advance()
			return nil
		}
	case TokIf:
		return p.ifStat(line)
	case TokWhile:
		p.advance()
		condLine := p.lx.line
		cond := p.expr()
		p.check(TokDo)
		p.advance()
		body := p.block(true)
		p.checkMatch(TokEnd, 0, TokWhile, 0, line)
		return &WhileStmt{Cond: cond, Body: body, Line: line, CondLine: condLine}
	case TokDo:
		p.advance()
		body := p.block(false)
		p.checkMatch(TokEnd, 0, TokDo, 0, line)
		return &DoStmt{Body: body}
	case TokFor:
		return p.forStat(line)
	case TokRepeat:
		return p.repeatStat(line)
	case TokFunction:
		return p.funcStat(line)
	case TokLocal:
		p.advance()
		if p.testNext(TokFunction) {
			return p.localFunc(line)
		}
		return p.localStat(line, b)
	case TokDbColon:
		p.advance()
		name := p.checkName()
		p.check(TokDbColon)
		p.advance()
		return p.labelStat(name, line, b)
	case TokReturn:
		// handled by statList
	case TokBreak:
		p.advance()
		bl := p.fs.bl
		for bl != nil && !bl.isLoop {
			bl = bl.parent
		}
		if bl == nil {
			p.syntaxError(fmt.Sprintf("break outside a loop at line %d", line))
		}
		return &BreakStmt{Line: line}
	case TokGoto:
		p.advance()
		name := p.checkName()
		bl := p.fs.bl
		bl.gotos = append(bl.gotos, &pendingGoto{label: name, line: line, nactvar: len(p.fs.actvars), stmt: len(b.Stats), block: bl})
		return &GotoStmt{Label: name, Line: line}
	case TokName:
		if p.tok.Str == "global" {
			la := p.lookahead()
			if (la.Kind == TokChar && (la.Char == '<' || la.Char == '*')) || la.Kind == TokName || la.Kind == TokFunction {
				p.advance()
				return p.globalStatFunc(line)
			}
		}
	}
	return p.exprStat(line)
}

// labelStat handles '::name::'.
func (p *parser) labelStat(name string, line int, b *Block) Stmt {
	fs := p.fs
	// check for repeated labels in visible blocks
	for bl := fs.bl; bl != nil; bl = bl.parent {
		for _, lb := range bl.labels {
			if lb.name == name {
				p.semError("label '%s' already defined on line %d", name, lb.line)
			}
		}
	}
	// skip other no-op statements
	for p.isChar(';') || p.tok.Kind == TokDbColon {
		if p.isChar(';') {
			p.advance()
			continue
		}
		break
	}
	nact := len(fs.actvars)
	if blockFollow(p.tok, false) {
		// label at end of block: considered outside the scope of locals
		nact = fs.bl.nactvar
	}
	if b.Labels == nil {
		b.Labels = map[string]int{}
	}
	b.Labels[name] = len(b.Stats)
	fs.bl.labels = append(fs.bl.labels, labelDesc{name: name, line: line, nactvar: nact, stmt: len(b.Stats)})
	// try to solve pending gotos of the current block (backward gotos are
	// solved immediately when the goto is found, see gotoStat)
	return &LabelStmt{Name: name}
}

func (p *parser) ifStat(line int) Stmt {
	s := &IfStmt{Line: line}
	p.advance()
	s.CondLines = append(s.CondLines, p.lx.line)
	s.Conds = append(s.Conds, p.expr())
	p.check(TokThen)
	p.advance()
	s.Blocks = append(s.Blocks, p.block(false))
	for p.tok.Kind == TokElseif {
		p.advance()
		s.CondLines = append(s.CondLines, p.lx.line)
		s.Conds = append(s.Conds, p.expr())
		p.check(TokThen)
		p.advance()
		s.Blocks = append(s.Blocks, p.block(false))
	}
	if p.testNext(TokElse) {
		s.Else = p.block(false)
	}
	p.checkMatch(TokEnd, 0, TokIf, 0, line)
	return s
}

func (p *parser) forStat(line int) Stmt {
	p.advance()
	name := p.checkName()
	var s Stmt
	switch {
	case p.isChar('='):
		p.advance()
		start := p.expr()
		p.checkNextChar(',')
		limit := p.expr()
		var step Expr
		if p.testNextChar(',') {
			step = p.expr()
		}
		p.check(TokDo)
		p.advance()
		b := &Block{}
		p.enterBlock(b, true)
		p.pseudoLocal("(for state)")
		p.pseudoLocal("(for state)")
		v := p.newLocal(name, AttrConst)
		p.activate(v)
		p.statList(b)
		p.leaveBlock()
		s = &NumForStmt{Var: v, Start: start, Limit: limit, Step: step, Body: b, Line: line}
	case p.isChar(',') || p.tok.Kind == TokIn:
		names := []string{name}
		for p.testNextChar(',') {
			names = append(names, p.checkName())
		}
		p.check(TokIn)
		p.advance()
		callLine := p.lx.line
		exprs := p.exprList()
		p.check(TokDo)
		p.advance()
		b := &Block{}
		p.enterBlock(b, true)
		state := make([]*LocalVar, 3)
		for i := range state {
			state[i] = p.newLocal("(for state)", AttrConst)
		}
		p.activate(state...)
		vars := make([]*LocalVar, len(names))
		for i, n := range names {
			attr := AttrNone
			if i == 0 {
				attr = AttrConst
			}
			vars[i] = p.newLocal(n, attr)
		}
		p.activate(vars...)
		p.statList(b)
		p.leaveBlock()
		s = &GenForStmt{State: state, Vars: vars, Exprs: exprs, Body: b, Line: callLine}
	default:
		p.syntaxError("'=' or 'in' expected")
	}
	p.checkMatch(TokEnd, 0, TokFor, 0, line)
	return s
}

func (p *parser) repeatStat(line int) Stmt {
	p.advance()
	b := &Block{}
	bs := p.enterBlock(b, true)
	bs.isRepeat = true
	p.statList(b)
	p.checkMatch(TokUntil, 0, TokRepeat, 0, line)
	condLine := p.lx.line
	cond := p.expr()
	p.leaveBlock()
	return &RepeatStmt{Body: b, Cond: cond, Line: line, CondLine: condLine}
}

func (p *parser) funcStat(line int) Stmt {
	p.advance()
	// funcname: Name {'.' Name} [':' Name]
	nameLine := p.lx.line
	n := p.checkName()
	fullName := n
	var target Expr = p.buildVar(n, nameLine)
	isMethod := false
	for p.isChar('.') || p.isChar(':') {
		sep := p.tok.Char
		kline := p.lx.line
		p.advance()
		key := p.checkName()
		fullName += string(sep) + key
		target = &IndexExpr{Obj: target, Key: &StringExpr{V: key}, Line: kline}
		if sep == ':' {
			isMethod = true
			break
		}
	}
	if _, ok := target.(*IndexExpr); !ok {
		p.checkConstAssign(target)
	}
	f := p.body(isMethod, line, fullName)
	return &AssignStmt{Targets: []Expr{target}, Values: []Expr{f}, Line: line, FuncStat: true}
}

func (p *parser) localFunc(line int) Stmt {
	name := p.checkName()
	v := p.newLocal(name, AttrNone)
	p.activate(v)
	f := p.body(false, line, name)
	return &LocalFuncStmt{Var: v, Func: f, Line: line}
}

func (p *parser) getAttrib(def int) int {
	if p.testNextChar('<') {
		a := p.checkName()
		p.checkNextChar('>')
		switch a {
		case "const":
			return AttrConst
		case "close":
			return AttrClose
		default:
			p.semError("unknown attribute '%s'", a)
		}
	}
	return def
}

func (p *parser) localStat(line int, b *Block) Stmt {
	def := p.getAttrib(AttrNone)
	var vars []*LocalVar
	closeCount := 0
	for {
		name := p.checkName()
		attr := p.getAttrib(def)
		if attr == AttrClose {
			closeCount++
			if closeCount > 1 {
				p.semError("multiple to-be-closed variables in local list")
			}
		}
		vars = append(vars, p.newLocal(name, attr))
		if !p.testNextChar(',') {
			break
		}
	}
	var values []Expr
	if p.testNextChar('=') {
		values = p.exprList()
	}
	p.activate(vars...)
	var scope *Scope
	if closeCount > 0 {
		b.HasClose = true
		scope = p.currentScope()
	}
	return &LocalStmt{Vars: vars, Values: values, Line: line, Scope: scope}
}

func (p *parser) getGlobalAttrib(def int) int {
	a := p.getAttrib(def)
	if a == AttrClose {
		p.semError("global variables cannot be to-be-closed")
	}
	return a
}

func (p *parser) globalStatFunc(line int) Stmt {
	if p.testNext(TokFunction) {
		name := p.checkName()
		p.fs.actvars = append(p.fs.actvars, varEntry{kind: vkGlobalName, name: name})
		g := p.buildGlobal(name, line)
		f := p.body(false, line, name)
		return &GlobalStmt{Targets: []*GlobalExpr{g}, Values: []Expr{f}, Line: line}
	}
	def := p.getGlobalAttrib(AttrNone)
	if p.testNextChar('*') {
		p.fs.actvars = append(p.fs.actvars, varEntry{kind: vkGlobalAll, gconst: def == AttrConst})
		return nil
	}
	var names []string
	var consts []bool
	for {
		names = append(names, p.checkName())
		consts = append(consts, p.getGlobalAttrib(def) == AttrConst)
		if !p.testNextChar(',') {
			break
		}
	}
	var stmt Stmt
	if p.testNextChar('=') {
		targets := make([]*GlobalExpr, len(names))
		for i, n := range names {
			targets[i] = p.buildGlobal(n, line)
		}
		values := p.exprList()
		stmt = &GlobalStmt{Targets: targets, Values: values, Line: line}
	}
	for i, n := range names {
		p.fs.actvars = append(p.fs.actvars, varEntry{kind: vkGlobalName, name: n, gconst: consts[i]})
	}
	return stmt
}

func (p *parser) retStat() Stmt {
	line := p.lx.line
	p.fs.lines[line] = true
	p.advance()
	var values []Expr
	if !blockFollow(p.tok, true) && !p.isChar(';') {
		values = p.exprList()
		if len(values)+1 > 255 {
			p.errorLimit(p.fs, 255, "returns")
		}
	}
	p.testNextChar(';')
	return &ReturnStmt{Values: values, Line: line, Scope: p.currentScope()}
}

func (p *parser) checkConstAssign(e Expr) {
	switch v := e.(type) {
	case *LocalExpr:
		if v.Var.Attrib != AttrNone || v.Var.VarargTable {
			p.semError("attempt to assign to const variable '%s'", v.Var.Name)
		}
	case *UpvalExpr:
		if v.Const {
			p.semError("attempt to assign to const variable '%s'", v.Name)
		}
	case *GlobalExpr:
		if p.globalConst(v.Name) {
			p.semError("attempt to assign to const variable '%s'", v.Name)
		}
	}
}

func (p *parser) exprStat(line int) Stmt {
	e := p.suffixedExpr()
	if p.isChar('=') || p.isChar(',') {
		targets := []Expr{e}
		for p.testNextChar(',') {
			targets = append(targets, p.suffixedExpr())
			if len(targets)+p.level > maxLevels {
				p.errorLimit(p.fs, maxLevels, "C levels")
			}
		}
		p.checkNextChar('=')
		for _, t := range targets {
			switch t.(type) {
			case *LocalExpr, *UpvalExpr, *GlobalExpr, *IndexExpr:
			default:
				p.syntaxError("syntax error")
			}
			p.checkConstAssign(t)
		}
		values := p.exprList()
		return &AssignStmt{Targets: targets, Values: values, Line: line}
	}
	switch e.(type) {
	case *CallExpr, *MethodCallExpr:
		return &CallStmt{Call: e, Line: line}
	}
	p.syntaxError("syntax error")
	return nil
}

func (p *parser) exprList() []Expr {
	list := []Expr{p.expr()}
	for p.testNextChar(',') {
		list = append(list, p.expr())
	}
	return list
}

// body parses a function body (parameters and block).
func (p *parser) body(isMethod bool, line int, name string) *FunctionExpr {
	proto := &FuncProto{Source: p.source, Line: line, Name: name}
	p.openFunc(proto)
	b := &Block{}
	p.enterBlock(b, false)
	if isMethod {
		v := p.newLocal("self", AttrNone)
		proto.Params = append(proto.Params, v)
		p.activate(v)
	}
	p.checkNextChar('(')
	if !p.isChar(')') {
		for {
			if p.tok.Kind == TokName {
				v := p.newLocal(p.checkName(), AttrNone)
				proto.Params = append(proto.Params, v)
				p.activate(v)
			} else if p.tok.Kind == TokDots {
				p.advance()
				proto.IsVararg = true
				if p.tok.Kind == TokName {
					v := p.newLocal(p.checkName(), AttrConst)
					v.VarargTable = true
					proto.VarargVar = v
					p.activate(v)
				} else {
					p.pseudoLocal("(vararg table)")
				}
				break
			} else {
				p.syntaxError("<name> or '...' expected")
			}
			if !p.testNextChar(',') {
				break
			}
		}
	}
	p.checkNextChar(')')
	p.statList(b)
	proto.EndScope = p.currentScope()
	proto.LastLine = p.lx.line
	p.checkMatch(TokEnd, 0, TokFunction, 0, line)
	p.leaveBlock()
	proto.Body = b
	p.closeFunc()
	return &FunctionExpr{Proto: proto}
}

// ---------------------------------------------------------------------
// Expressions

func (p *parser) primaryExpr() Expr {
	switch p.tok.Kind {
	case TokName:
		line := p.lx.line
		name := p.checkName()
		return p.buildVar(name, line)
	case TokChar:
		if p.tok.Char == '(' {
			line := p.lx.line
			p.advance()
			e := p.expr()
			p.checkMatch(TokChar, ')', TokChar, '(', line)
			switch e.(type) {
			case *CallExpr, *MethodCallExpr, *VarargExpr:
				return &ParenExpr{X: e}
			}
			return &ParenExpr{X: e}
		}
	}
	p.syntaxError("unexpected symbol")
	return nil
}

func (p *parser) suffixedExpr() Expr {
	e := p.primaryExpr()
	for {
		switch {
		case p.isChar('.'):
			kline := p.lx.line
			p.advance()
			name := p.checkName()
			e = &IndexExpr{Obj: e, Key: &StringExpr{V: name}, Line: kline}
		case p.isChar('['):
			kline := p.lx.line
			p.advance()
			k := p.expr()
			p.checkNextChar(']')
			e = &IndexExpr{Obj: e, Key: k, Line: kline}
		case p.isChar(':'):
			p.advance()
			name := p.checkName()
			cline := p.lx.line
			args := p.callArgs(cline)
			e = &MethodCallExpr{Obj: e, Name: name, Args: args, Line: cline, Scope: p.currentScope()}
		case p.isChar('(') || p.isChar('{') || p.tok.Kind == TokString:
			cline := p.lx.line
			args := p.callArgs(cline)
			e = &CallExpr{Fn: e, Args: args, Line: cline, Scope: p.currentScope()}
		default:
			return e
		}
	}
}

func (p *parser) callArgs(line int) []Expr {
	switch {
	case p.tok.Kind == TokString:
		s := p.tok.Str
		p.advance()
		return []Expr{&StringExpr{V: s}}
	case p.isChar('{'):
		return []Expr{p.tableCons()}
	case p.isChar('('):
		p.advance()
		var args []Expr
		if !p.isChar(')') {
			args = p.exprList()
			if len(args)+p.fs.numLocals() >= 250 {
				p.syntaxError("function or expression needs too many registers")
			}
		}
		p.checkMatch(TokChar, ')', TokChar, '(', line)
		return args
	}
	p.syntaxError("function arguments expected")
	return nil
}

func (p *parser) tableCons() Expr {
	line := p.lx.line
	p.checkNextChar('{')
	t := &TableExpr{Line: line}
	for !p.isChar('}') {
		switch {
		case p.tok.Kind == TokName && p.lookahead().Kind == TokChar && p.lookahead().Char == '=':
			name := p.checkName()
			p.advance() // '='
			t.Fields = append(t.Fields, TableField{Key: &StringExpr{V: name}, Val: p.expr()})
		case p.isChar('['):
			p.advance()
			k := p.expr()
			p.checkNextChar(']')
			p.checkNextChar('=')
			t.Fields = append(t.Fields, TableField{Key: k, Val: p.expr()})
		default:
			t.Fields = append(t.Fields, TableField{Val: p.expr()})
		}
		if !p.testNextChar(',') && !p.testNextChar(';') {
			break
		}
	}
	p.checkMatch(TokChar, '}', TokChar, '{', line)
	return t
}

func (p *parser) simpleExpr() Expr {
	switch p.tok.Kind {
	case TokFloat:
		v := p.tok.Float
		p.advance()
		return &FloatExpr{V: v}
	case TokInt:
		v := p.tok.Int
		p.advance()
		return &IntExpr{V: v}
	case TokString:
		v := p.tok.Str
		p.advance()
		return &StringExpr{V: v}
	case TokNil:
		p.advance()
		return &NilExpr{}
	case TokTrue:
		p.advance()
		return &TrueExpr{}
	case TokFalse:
		p.advance()
		return &FalseExpr{}
	case TokDots:
		if !p.fs.proto.IsVararg {
			p.syntaxError("cannot use '...' outside a vararg function")
		}
		line := p.lx.line
		p.advance()
		return &VarargExpr{Line: line}
	case TokFunction:
		line := p.lx.line
		p.advance()
		return p.body(false, line, "")
	case TokChar:
		if p.tok.Char == '{' {
			return p.tableCons()
		}
	}
	return p.suffixedExpr()
}

type binPrio struct{ left, right int }

func (p *parser) binOp() (int, binPrio, bool) {
	switch p.tok.Kind {
	case TokChar:
		switch p.tok.Char {
		case '+':
			return OpAdd, binPrio{10, 10}, true
		case '-':
			return OpSub, binPrio{10, 10}, true
		case '*':
			return OpMul, binPrio{11, 11}, true
		case '%':
			return OpMod, binPrio{11, 11}, true
		case '^':
			return OpPow, binPrio{14, 13}, true
		case '/':
			return OpDiv, binPrio{11, 11}, true
		case '&':
			return OpBAnd, binPrio{6, 6}, true
		case '|':
			return OpBOr, binPrio{4, 4}, true
		case '~':
			return OpBXor, binPrio{5, 5}, true
		case '<':
			return OpLt, binPrio{3, 3}, true
		case '>':
			return OpGt, binPrio{3, 3}, true
		}
	case TokIDiv:
		return OpIDiv, binPrio{11, 11}, true
	case TokShl:
		return OpShl, binPrio{7, 7}, true
	case TokShr:
		return OpShr, binPrio{7, 7}, true
	case TokConcat:
		return OpConcat, binPrio{9, 8}, true
	case TokNe:
		return OpNe, binPrio{3, 3}, true
	case TokEq:
		return OpEq, binPrio{3, 3}, true
	case TokLe:
		return OpLe, binPrio{3, 3}, true
	case TokGe:
		return OpGe, binPrio{3, 3}, true
	case TokAnd:
		return -1, binPrio{2, 2}, true
	case TokOr:
		return -2, binPrio{1, 1}, true
	}
	return 0, binPrio{}, false
}

const unaryPriority = 12

func (p *parser) expr() Expr { return p.subExpr(0) }

func (p *parser) subExpr(limit int) Expr {
	p.enterLevel()
	defer p.leaveLevel()
	var e Expr
	uop := -1
	switch {
	case p.tok.Kind == TokNot:
		uop = OpNot
	case p.isChar('-'):
		uop = OpNeg
	case p.isChar('#'):
		uop = OpLen
	case p.isChar('~'):
		uop = OpBNot
	}
	if uop >= 0 {
		line := p.lx.line
		p.advance()
		x := p.subExpr(unaryPriority)
		e = foldUnary(uop, x, line)
	} else {
		e = p.simpleExpr()
	}
	for {
		op, prio, ok := p.binOp()
		if !ok || prio.left <= limit {
			break
		}
		line := p.lx.line
		p.advance()
		r := p.subExpr(prio.right)
		switch op {
		case -1:
			e = &AndExpr{L: e, R: r}
		case -2:
			e = &OrExpr{L: e, R: r}
		default:
			e = &BinOpExpr{Op: op, L: e, R: r, Line: line}
		}
	}
	return e
}

func foldUnary(op int, x Expr, line int) Expr {
	if op == OpNeg {
		switch v := x.(type) {
		case *IntExpr:
			return &IntExpr{V: -v.V}
		case *FloatExpr:
			return &FloatExpr{V: -v.V}
		}
	}
	return &UnOpExpr{Op: op, X: x, Line: line}
}
