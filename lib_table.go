package luatogo

import (
	"math"
	"strings"
)

const (
	tabR = 1
	tabW = 2
	tabL = 4
)

func (L *State) openTable() {
	lib := newLib(map[string]GoFunc{
		"concat": tabConcat,
		"create": func(L *State, args []Value) ([]Value, error) {
			nseq := uint64(L.CheckInt(args, 1))
			nrest := uint64(L.OptInt(args, 2, 0))
			if nseq > math.MaxInt32 {
				L.ArgError(1, "out of range")
			}
			if nrest > math.MaxInt32 {
				L.ArgError(2, "out of range")
			}
			if nrest > 1<<30 {
				L.errorf("table overflow")
			}
			return []Value{NewTable(min(int(nseq), 1<<24), min(int(nrest), 1<<24))}, nil
		},
		"insert": tabInsert,
		"move":   tabMove,
		"pack":   tabPack,
		"remove": tabRemove,
		"sort":   tabSort,
		"unpack": tabUnpack,
	})
	L.setLoaded("table", lib)
}

// checkTab checks that argument n is a table or behaves like one.
func (L *State) checkTab(args []Value, n int, what int) {
	v := arg(args, n)
	if _, ok := v.(*Table); ok {
		return
	}
	if mt := L.getMeta(v); mt != nil {
		if (what&tabR == 0 || mt.GetStr("__index") != nil) &&
			(what&tabW == 0 || mt.GetStr("__newindex") != nil) &&
			(what&tabL == 0 || isString(v) || mt.GetStr("__len") != nil) {
			return
		}
	}
	L.TypeError(args, n, "table")
}

func (L *State) auxGetN(args []Value, n int, what int) int64 {
	L.checkTab(args, n, what|tabL)
	return L.lenInt(args[n-1])
}

// geti/seti respect metamethods. All the loops over huge ranges use geti.
func (L *State) geti(t Value, i int64) Value {
	L.poll()
	if tt, ok := t.(*Table); ok {
		v := tt.GetInt(i)
		if v != nil || tt.meta == nil {
			return v
		}
	}
	return L.index(t, i, nil)
}

func (L *State) seti(t Value, i int64, v Value) {
	if tt, ok := t.(*Table); ok && tt.meta == nil {
		tt.SetInt(i, v)
		return
	}
	L.setIndex(t, i, v, nil)
}

func tabInsert(L *State, args []Value) ([]Value, error) {
	t := arg(args, 1)
	e := L.auxGetN(args, 1, tabR|tabW) + 1
	var pos int64
	switch len(args) {
	case 2:
		pos = e
	case 3:
		pos = L.CheckInt(args, 2)
		if uint64(pos)-1 >= uint64(e) {
			L.ArgError(2, "position out of bounds")
		}
		for i := e; i > pos; i-- {
			L.seti(t, i, L.geti(t, i-1))
		}
	default:
		L.errorf("wrong number of arguments to 'insert'")
	}
	L.seti(t, pos, args[len(args)-1])
	return nil, nil
}

func tabRemove(L *State, args []Value) ([]Value, error) {
	t := arg(args, 1)
	size := L.auxGetN(args, 1, tabR|tabW)
	pos := L.OptInt(args, 2, size)
	if len(args) >= 2 && pos != size {
		if uint64(pos)-1 > uint64(size) {
			L.ArgError(2, "position out of bounds")
		}
	}
	res := L.geti(t, pos)
	for ; pos < size; pos++ {
		L.seti(t, pos, L.geti(t, pos+1))
	}
	L.seti(t, pos, nil)
	return []Value{res}, nil
}

func tabMove(L *State, args []Value) ([]Value, error) {
	f := L.CheckInt(args, 2)
	e := L.CheckInt(args, 3)
	t := L.CheckInt(args, 4)
	tt := 1
	if arg(args, 5) != nil {
		tt = 5
	}
	L.checkTab(args, 1, tabR)
	L.checkTab(args, tt, tabW)
	src, dst := args[0], args[tt-1]
	if e >= f {
		if !(f > 0 || e < math.MaxInt64+f) {
			L.ArgError(3, "too many elements to move")
		}
		n := e - f + 1
		if t > math.MaxInt64-n+1 {
			L.ArgError(4, "destination wrap around")
		}
		if t > e || t <= f || (tt != 1 && !L.equals(src, dst)) {
			for i := int64(0); i < n; i++ {
				L.seti(dst, t+i, L.geti(src, f+i))
			}
		} else {
			for i := n - 1; i >= 0; i-- {
				L.seti(dst, t+i, L.geti(src, f+i))
			}
		}
	}
	return []Value{dst}, nil
}

func tabConcat(L *State, args []Value) ([]Value, error) {
	last := L.auxGetN(args, 1, tabR)
	sep := L.OptString(args, 2, "")
	i := L.OptInt(args, 3, 1)
	last = L.OptInt(args, 4, last)
	t := args[0]
	var b strings.Builder
	add := func(i int64) {
		v := L.geti(t, i)
		s, ok := toStringCoerce(v)
		if !ok {
			L.errorf("invalid value (%s) at index %d in table for 'concat'", TypeName(v), i)
		}
		b.WriteString(s)
	}
	for ; i < last; i++ {
		add(i)
		b.WriteString(sep)
	}
	if i == last {
		add(i)
	}
	return []Value{b.String()}, nil
}

func tabPack(L *State, args []Value) ([]Value, error) {
	t := NewTable(len(args), 1)
	t.setArray(append(make([]Value, 0, len(args)), args...))
	t.RawSet("n", int64(len(args)))
	return []Value{t}, nil
}

func tabUnpack(L *State, args []Value) ([]Value, error) {
	var e int64
	i := L.OptInt(args, 2, 1)
	if arg(args, 3) == nil {
		e = L.auxGetN(args, 1, tabR)
	} else {
		e = L.CheckInt(args, 3)
	}
	if i > e {
		return nil, nil
	}
	n := uint64(e) - uint64(i)
	if n >= math.MaxInt32 || n >= 1000000-200 {
		L.errorf("too many results to unpack")
	}
	t := args[0]
	out := make([]Value, n+1)
	if tt, ok := t.(*Table); ok && tt.meta == nil {
		for k := uint64(0); k <= n; k++ {
			out[k] = tt.GetInt(i + int64(k))
		}
		return out, nil
	}
	for k := uint64(0); k <= n; k++ {
		out[k] = L.geti(t, i+int64(k))
	}
	return out, nil
}

// ---------------------------------------------------------------------
// sort (port of the reference quicksort, so that invalid order functions
// are detected the same way)

type sorter struct {
	L    *State
	t    Value
	comp Value
	fast *Table
}

func (s *sorter) get(i uint) Value {
	if s.fast != nil {
		return s.fast.GetInt(int64(i))
	}
	return s.L.geti(s.t, int64(i))
}

func (s *sorter) set(i uint, v Value) {
	if s.fast != nil {
		s.fast.SetInt(int64(i), v)
		return
	}
	s.L.seti(s.t, int64(i), v)
}

func (s *sorter) less(a, b Value) bool {
	s.L.poll()
	if s.comp == nil {
		if x, ok := a.(int64); ok {
			if y, ok := b.(int64); ok {
				return x < y
			}
		}
		if x, ok := a.(string); ok {
			if y, ok := b.(string); ok {
				return x < y
			}
		}
		return s.L.lessThan(a, b, nil)
	}
	return truthy(s.L.call1(s.comp, a, b))
}

func (s *sorter) partition(lo, up uint, pivot Value) uint {
	i := lo
	j := up - 1
	for {
		var ai, aj Value
		for {
			i++
			ai = s.get(i)
			if !s.less(ai, pivot) {
				break
			}
			if i == up-1 {
				s.L.errorf("invalid order function for sorting")
			}
		}
		for {
			j--
			aj = s.get(j)
			if !s.less(pivot, aj) {
				break
			}
			if j < i {
				s.L.errorf("invalid order function for sorting")
			}
		}
		if j < i {
			s.set(up-1, ai)
			s.set(i, pivot)
			return i
		}
		s.set(i, aj)
		s.set(j, ai)
	}
}

func choosePivot(lo, up uint, rnd uint) uint {
	r4 := (up - lo) / 4
	return (rnd^lo^up)%(r4*2) + (lo + r4)
}

func (s *sorter) auxsort(lo, up uint, rnd uint) {
	for lo < up {
		alo, aup := s.get(lo), s.get(up)
		if s.less(aup, alo) {
			s.set(lo, aup)
			s.set(up, alo)
		}
		if up-lo == 1 {
			return
		}
		var p uint
		if up-lo < 100 || rnd == 0 {
			p = (lo + up) / 2
		} else {
			p = choosePivot(lo, up, rnd)
		}
		ap, alo := s.get(p), s.get(lo)
		if s.less(ap, alo) {
			s.set(p, alo)
			s.set(lo, ap)
		} else {
			aup := s.get(up)
			if s.less(aup, ap) {
				s.set(p, aup)
				s.set(up, ap)
			}
		}
		if up-lo == 2 {
			return
		}
		pivot := s.get(p)
		s.set(p, s.get(up-1))
		s.set(up-1, pivot)
		p = s.partition(lo, up, pivot)
		var n uint
		if p-lo < up-p {
			s.auxsort(lo, p-1, rnd)
			n = p - lo
			lo = p + 1
		} else {
			s.auxsort(p+1, up, rnd)
			n = up - p
			up = p - 1
		}
		if (up-lo)/128 > n {
			rnd = uint(randomSeed())
		}
	}
}

func tabSort(L *State, args []Value) ([]Value, error) {
	n := L.auxGetN(args, 1, tabR|tabW)
	if n > 1 {
		if n >= math.MaxInt32 {
			L.ArgError(1, "array too big")
		}
		var comp Value
		if arg(args, 2) != nil {
			if _, ok := args[1].(*Function); !ok {
				L.TypeError(args, 2, "function")
			}
			comp = args[1]
		}
		s := &sorter{L: L, t: args[0], comp: comp}
		if t, ok := args[0].(*Table); ok && t.meta == nil {
			s.fast = t
		}
		L.cur.nny++
		defer func() { L.cur.nny-- }()
		s.auxsort(1, uint(n), 0)
	}
	return nil, nil
}

func isString(v Value) bool {
	_, ok := v.(string)
	return ok
}
