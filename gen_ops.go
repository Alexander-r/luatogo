//go:build ignore

// gen_ops generates ops_gen.go: specialized closures for arithmetic,
// bitwise and comparison operators. Each operator gets one closure per
// operand shape:
//
//	E  any expression (evaluated through its closure)
//	L  a local variable not captured by a closure, read from its slot
//	K  a constant
//	I  an integer loop counter kept unboxed in the frame (fr.ints)
//
// The common number cases are done inline; everything else (strings,
// metamethods, errors) goes to the general functions in meta.go.
//
// Run with: go generate
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"strings"
)

type arith struct {
	name    string // opAdd...
	intCase string // code for x, y int64 (returns, or falls through to the general case)
	flt     string // float expression of x, y (float64); "" = integers only
}

var ariths = []arith{
	{"opAdd", "return boxInt(x + y)", "x + y"},
	{"opSub", "return boxInt(x - y)", "x - y"},
	{"opMul", "return boxInt(x * y)", "x * y"},
	{"opDiv", "return float64(x) / float64(y)", "x / y"},
	{"opMod", "if y != 0 { return boxInt(intMod(x, y)) }", "floatMod(x, y)"},
	{"opIDiv", "if y != 0 { return boxInt(intIDiv(x, y)) }", "math.Floor(x / y)"},
	{"opPow", "return powFloat(float64(x), float64(y))", "powFloat(x, y)"},
	{"opBAnd", "return boxInt(x & y)", ""},
	{"opBOr", "return boxInt(x | y)", ""},
	{"opBXor", "return boxInt(x ^ y)", ""},
	{"opShl", "return boxInt(shiftLeft(x, y))", ""},
	{"opShr", "if y != math.MinInt64 { return boxInt(shiftLeft(x, -y)) }", ""},
}

type cmp struct {
	name            string // syntax.OpLt...
	ii, ff, if_, fi string // expressions on x, y
	ss              string // string comparison
	slow            string // general case
}

var cmps = []cmp{
	{"syntax.OpLt", "x < y", "x < y", "ltIntFloat(x, y)", "ltFloatInt(x, y)", "x < y", "fr.th.L.lessThan(a, b, info)"},
	{"syntax.OpLe", "x <= y", "x <= y", "leIntFloat(x, y)", "leFloatInt(x, y)", "x <= y", "fr.th.L.lessEqual(a, b, info)"},
	{"syntax.OpGt", "x > y", "x > y", "ltFloatInt(y, x)", "ltIntFloat(y, x)", "x > y", "fr.th.L.lessThan(b, a, info)"},
	{"syntax.OpGe", "x >= y", "x >= y", "leFloatInt(y, x)", "leIntFloat(y, x)", "x >= y", "fr.th.L.lessEqual(b, a, info)"},
}

var shapes = []string{"E", "L", "K", "I"}

// fetch returns code loading the operand of a side ("l" or "r") as a Value.
func fetch(side, shape string) string {
	switch shape {
	case "E":
		return side + "E(fr)"
	case "L":
		return "fr.slots[" + side + "Slot]"
	case "K":
		return side + "K"
	}
	return "boxInt(fr.ints[" + side + "Slot])"
}

// prologue loads the operands: an I operand into x or y (int64), others
// into a or b (Value).
func prologue(ls, rs string) string {
	var s string
	if ls == "I" {
		s += "x := fr.ints[lSlot]\n"
	} else {
		s += "a := " + fetch("l", ls) + "\n"
	}
	if rs == "I" {
		s += "y := fr.ints[rSlot]\n"
	} else {
		s += "b := " + fetch("r", rs) + "\n"
	}
	return s
}

// general returns the operand expressions for the general (slow) case.
func general(ls, rs string) (string, string) {
	a, b := "a", "b"
	if ls == "I" {
		a = "boxInt(x)"
	}
	if rs == "I" {
		b = "boxInt(y)"
	}
	return a, b
}

func arithBody(a arith, ls, rs string) string {
	s := prologue(ls, rs)
	ga, gb := general(ls, rs)
	switch {
	case ls == "I" && rs == "I":
		s += a.intCase + "\n"
		if strings.HasPrefix(a.intCase, "return") {
			return s // always returns: no general case
		}
	case ls == "I":
		s += "if y, ok := b.(int64); ok {\n" + a.intCase + "\n}\n"
		if a.flt != "" {
			s += "if y, ok := b.(float64); ok {\nx := float64(x)\nreturn " + a.flt + "\n}\n"
		}
	case rs == "I":
		s += "if x, ok := a.(int64); ok {\n" + a.intCase + "\n}\n"
		if a.flt != "" {
			s += "if x, ok := a.(float64); ok {\ny := float64(y)\nreturn " + a.flt + "\n}\n"
		}
	default:
		s += "if x, ok := a.(int64); ok {\nif y, ok := b.(int64); ok {\n" + a.intCase + "\n}\n"
		if a.flt != "" {
			s += "if y, ok := b.(float64); ok {\nx := float64(x)\nreturn " + a.flt + "\n}\n"
			s += "} else if x, ok := a.(float64); ok {\n"
			s += "if y, ok := b.(float64); ok {\nreturn " + a.flt + "\n}\n"
			s += "if y, ok := b.(int64); ok {\ny := float64(y)\nreturn " + a.flt + "\n}\n"
		}
		s += "}\n"
	}
	s += fmt.Sprintf("return fr.th.L.arith(%s, %s, %s, info)\n", a.name, ga, gb)
	return s
}

func cmpBody(c cmp, ls, rs string) string {
	s := prologue(ls, rs)
	switch {
	case ls == "I" && rs == "I":
		return s + "return " + c.ii + "\n"
	case ls == "I":
		s += "switch y := b.(type) {\ncase int64:\nreturn " + c.ii + "\ncase float64:\nreturn " + c.if_ + "\n}\n"
		s += "a := boxInt(x)\n"
	case rs == "I":
		s += "switch x := a.(type) {\ncase int64:\nreturn " + c.ii + "\ncase float64:\nreturn " + c.fi + "\n}\n"
		s += "b := boxInt(y)\n"
	default:
		s += "switch x := a.(type) {\n"
		s += "case int64:\nswitch y := b.(type) {\ncase int64:\nreturn " + c.ii + "\ncase float64:\nreturn " + c.if_ + "\n}\n"
		s += "case float64:\nswitch y := b.(type) {\ncase float64:\nreturn " + c.ff + "\ncase int64:\nreturn " + c.fi + "\n}\n"
		s += "case string:\nif y, ok := b.(string); ok {\nreturn " + c.ss + "\n}\n"
		s += "}\n"
	}
	return s + "return " + c.slow + "\n"
}

func eqBody(neg bool, ls, rs string) string {
	not := ""
	if neg {
		not = "!"
	}
	s := prologue(ls, rs)
	switch {
	case ls == "I" && rs == "I":
		return s + "return " + not + "(x == y)\n"
	case ls == "I":
		return s + "if y, ok := b.(int64); ok {\nreturn " + not + "(x == y)\n}\nreturn " + not + "equalFast(fr, boxInt(x), b)\n"
	case rs == "I":
		return s + "if x, ok := a.(int64); ok {\nreturn " + not + "(x == y)\n}\nreturn " + not + "equalFast(fr, a, boxInt(y))\n"
	}
	return s + "return " + not + "equalFast(fr, a, b)\n"
}

// emit writes a function switching on the operand shapes; body returns the
// closure for a pair of shapes.
func emit(b *bytes.Buffer, header string, cases []string, body func(c int, ls, rs string) string) {
	b.WriteString(header + " {\n")
	b.WriteString("l, r := c.operands(x.L, x.R)\n")
	b.WriteString("lE, lSlot, lK := l.ev, l.slot, l.k\nrE, rSlot, rK := r.ev, r.slot, r.k\n")
	b.WriteString("_, _, _, _, _, _ = lE, lSlot, lK, rE, rSlot, rK\n")
	b.WriteString("switch op {\n")
	for ci, c := range cases {
		fmt.Fprintf(b, "case %s:\nswitch {\n", c)
		for _, ls := range shapes {
			for _, rs := range shapes {
				if ls == "K" && rs == "K" {
					continue
				}
				fmt.Fprintf(b, "case l.kind == opnd%s && r.kind == opnd%s:\n", ls, rs)
				b.WriteString(body(ci, ls, rs))
			}
		}
		b.WriteString("}\n")
	}
	b.WriteString("}\nreturn nil\n}\n\n")
}

func main() {
	var b bytes.Buffer
	b.WriteString(`// Code generated by gen_ops.go; DO NOT EDIT.

package luatogo

import (
	"math"

	"github.com/Alexander-r/luatogo/syntax"
)

`)
	var arithNames []string
	for _, a := range ariths {
		arithNames = append(arithNames, a.name)
	}
	emit(&b, "func (c *compiler) arithOp(op int, x *syntax.BinOpExpr, info *opInfo) evalFn", arithNames,
		func(i int, ls, rs string) string {
			return "return func(fr *frame) Value {\n" + arithBody(ariths[i], ls, rs) + "}\n"
		})
	emit(&b, "func (c *compiler) arithAssign(op int, dst int, x *syntax.BinOpExpr, info *opInfo) execFn", arithNames,
		func(i int, ls, rs string) string {
			return "return func(fr *frame) int {\nfr.slots[dst] = func() Value {\n" + arithBody(ariths[i], ls, rs) +
				"}()\nreturn ctrlNone\n}\n"
		})
	cmpNames := []string{"syntax.OpLt", "syntax.OpLe", "syntax.OpGt", "syntax.OpGe", "syntax.OpEq", "syntax.OpNe"}
	emit(&b, "func (c *compiler) compareOp(op int, x *syntax.BinOpExpr, info *opInfo) func(*frame) bool", cmpNames,
		func(i int, ls, rs string) string {
			if i >= 4 {
				return "return func(fr *frame) bool {\n" + eqBody(i == 5, ls, rs) + "}\n"
			}
			return "return func(fr *frame) bool {\n" + cmpBody(cmps[i], ls, rs) + "}\n"
		})

	src, err := format.Source(b.Bytes())
	if err != nil {
		os.WriteFile("ops_gen.go", b.Bytes(), 0644)
		panic(err)
	}
	if err := os.WriteFile("ops_gen.go", src, 0644); err != nil {
		panic(err)
	}
}
