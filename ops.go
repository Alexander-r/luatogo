package luatogo

//go:generate go run gen_ops.go

import (
	"math"

	"github.com/Alexander-r/luatogo/syntax"
)

// Operand shapes for the specialized operator closures of ops_gen.go.
const (
	opndE = iota // any expression (evaluated through its closure)
	opndL        // local variable not captured by a closure: read from its slot
	opndK        // constant
	opndI        // integer loop counter, unboxed in fr.ints[slot]
)

type operand struct {
	kind int
	ev   evalFn // opndE
	slot int    // opndL
	k    Value  // opndK
}

func (c *compiler) operand(e syntax.Expr) operand {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok || isMulti(p.X) {
			break
		}
		e = p.X
	}
	switch x := e.(type) {
	case *syntax.LocalExpr:
		if x.Var.IntSlot > 0 {
			return operand{kind: opndI, slot: x.Var.IntSlot - 1}
		}
		if !x.Var.Captured && x.Var.Slot >= 0 {
			return operand{kind: opndL, slot: x.Var.Slot}
		}
	case *syntax.IntExpr:
		return operand{kind: opndK, k: boxInt(x.V)}
	case *syntax.FloatExpr:
		return operand{kind: opndK, k: x.V}
	case *syntax.StringExpr:
		return operand{kind: opndK, k: x.V}
	}
	return operand{kind: opndE, ev: c.expr(e)}
}

func powFloat(x, y float64) float64 {
	switch y {
	case 2:
		return x * x
	case 0.5:
		return math.Sqrt(x)
	}
	return math.Pow(x, y)
}

// equalFast implements == for the compiled operators.
func equalFast(fr *frame, a, b Value) bool {
	if a == b {
		return true // (NaN floats never compare equal as interfaces)
	}
	switch a.(type) {
	case int64, float64, *Table, *Userdata, *goProxy:
		return fr.th.L.equals(a, b)
	}
	return false
}

// operands classifies both operands of a binary operator (two constants
// are not specialized: the left one is evaluated as an expression).
func (c *compiler) operands(l, r syntax.Expr) (operand, operand) {
	lo, ro := c.operand(l), c.operand(r)
	if lo.kind == opndK && ro.kind == opndK {
		k := lo.k
		lo = operand{kind: opndE, ev: func(*frame) Value { return k }}
	}
	return lo, ro
}

// operandEval returns an evaluation closure for an operand.
func (c *compiler) operandEval(o operand) evalFn {
	switch o.kind {
	case opndL:
		slot := o.slot
		return func(fr *frame) Value { return fr.slots[slot] }
	case opndK:
		k := o.k
		return func(*frame) Value { return k }
	case opndI:
		slot := o.slot
		return func(fr *frame) Value { return boxInt(fr.ints[slot]) }
	}
	return o.ev
}
