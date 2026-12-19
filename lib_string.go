package luatogo

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unsafe"
)

func (L *State) openString() {
	lib := newLib(map[string]GoFunc{
		"byte":     strByte,
		"char":     strChar,
		"dump":     strDump,
		"find":     strFind,
		"format":   strFormat,
		"gmatch":   strGmatch,
		"gsub":     strGsub,
		"len":      strLen,
		"lower":    strLower,
		"match":    strMatch,
		"rep":      strRep,
		"reverse":  strReverse,
		"sub":      strSub,
		"upper":    strUpper,
		"pack":     strPack,
		"packsize": strPacksize,
		"unpack":   strUnpack,
	})
	L.setLoaded("string", lib)
	meta := NewTable(0, 10)
	arith := func(name string, op int) {
		meta.RawSet(name, NewFunction(name, func(L *State, args []Value) ([]Value, error) {
			return []Value{L.stringArith(args, op, name)}, nil
		}))
	}
	arith("__add", opAdd)
	arith("__sub", opSub)
	arith("__mul", opMul)
	arith("__mod", opMod)
	arith("__pow", opPow)
	arith("__div", opDiv)
	arith("__idiv", opIDiv)
	arith("__unm", opUnm)
	meta.RawSet("__index", lib)
	L.stringMeta = meta
}

// stringArith implements arithmetic metamethods for strings.
func (L *State) stringArith(args []Value, op int, mtname string) Value {
	a, b := arg(args, 1), arg(args, 2)
	x, ok1 := toNumber(a)
	y, ok2 := toNumber(b)
	if ok1 && ok2 {
		if op == opUnm {
			return L.unm(x, nil)
		}
		return L.arith(op, x, y, nil)
	}
	// trymt
	if _, isStr := b.(string); isStr || L.metafield(b, mtname) == nil {
		L.errorf("attempt to %s a '%s' with a '%s'", mtname[2:], TypeName(a), TypeName(b))
	}
	return L.call1(L.metafield(b, mtname), a, b)
}

func pickBad(a, b Value, aok bool) Value {
	if !aok {
		return a
	}
	return b
}

func posRelatI(pos int64, l int) int64 {
	if pos > 0 {
		return pos
	} else if pos == 0 {
		return 1
	} else if pos < -int64(l) {
		return 1
	}
	return int64(l) + pos + 1
}

func getEndPos(L *State, args []Value, n int, def int64, l int) int64 {
	pos := L.OptInt(args, n, def)
	if pos > int64(l) {
		return int64(l)
	} else if pos >= 0 {
		return pos
	} else if pos < -int64(l) {
		return 0
	}
	return int64(l) + pos + 1
}

func strLen(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	return []Value{int64(len(s))}, nil
}

func strSub(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	start := posRelatI(L.CheckInt(args, 2), len(s))
	end := getEndPos(L, args, 3, -1, len(s))
	if start <= end {
		return []Value{s[start-1 : end]}, nil
	}
	return []Value{""}, nil
}

func strReverse(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		b[len(s)-1-i] = s[i]
	}
	return []Value{string(b)}, nil
}

func strLower(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return []Value{string(b)}, nil
}

func strUpper(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return []Value{string(b)}, nil
}

const maxStringSize = 1<<31 - 1

func strRep(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	n := L.CheckInt(args, 2)
	sep := L.OptString(args, 3, "")
	if n <= 0 || (len(s) == 0 && len(sep) == 0) {
		return []Value{""}, nil
	}
	if int64(len(s)+len(sep)) > maxStringSize/n {
		L.errorf("resulting string too large")
	}
	var sb strings.Builder
	sb.Grow(int(n)*(len(s)+len(sep)) - len(sep))
	for i := int64(0); i < n; i++ {
		if i > 0 {
			sb.WriteString(sep)
		}
		sb.WriteString(s)
	}
	return []Value{sb.String()}, nil
}

func strByte(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	pi := L.OptInt(args, 2, 1)
	posi := posRelatI(pi, len(s))
	pose := getEndPos(L, args, 3, pi, len(s))
	if posi > pose {
		return nil, nil
	}
	if pose-posi >= math.MaxInt32 {
		L.errorf("string slice too long")
	}
	out := make([]Value, pose-posi+1)
	for i := range out {
		out[i] = int64(s[posi+int64(i)-1])
	}
	return out, nil
}

func strChar(L *State, args []Value) ([]Value, error) {
	b := make([]byte, len(args))
	for i := range args {
		c := L.CheckInt(args, i+1)
		if uint64(c) > 255 {
			L.ArgError(i+1, "value out of range")
		}
		b[i] = byte(c)
	}
	return []Value{string(b)}, nil
}

func strFind(L *State, args []Value) ([]Value, error)  { return strFindAux(L, args, true) }
func strMatch(L *State, args []Value) ([]Value, error) { return strFindAux(L, args, false) }

func strFindAux(L *State, args []Value, find bool) ([]Value, error) {
	s := L.CheckString(args, 1)
	p := L.CheckString(args, 2)
	init := posRelatI(L.OptInt(args, 3, 1), len(s)) - 1
	if init > int64(len(s)) {
		return []Value{nil}, nil
	}
	if find && (truthy(arg(args, 4)) || noSpecials(p)) {
		idx := strings.Index(s[init:], p)
		if idx >= 0 {
			start := int64(idx) + init
			return []Value{start + 1, start + int64(len(p))}, nil
		}
		return []Value{nil}, nil
	}
	ms := &matchState{L: L, src: s}
	anchor := len(p) > 0 && p[0] == '^'
	if anchor {
		p = p[1:]
	}
	ms.pat = p
	s1 := int(init)
	for {
		ms.reset()
		if e := ms.match(s1, 0); e != -1 {
			if find {
				out := []Value{int64(s1 + 1), int64(e)}
				return append(out, ms.captures(-1, -1, false)...), nil
			}
			return ms.captures(s1, e, true), nil
		}
		s1++
		if s1 > len(s) || anchor {
			break
		}
	}
	return []Value{nil}, nil
}

func strGmatch(L *State, args []Value) ([]Value, error) {
	s := L.CheckString(args, 1)
	p := L.CheckString(args, 2)
	init := posRelatI(L.OptInt(args, 3, 1), len(s)) - 1
	if init > int64(len(s)) {
		init = int64(len(s)) + 1
	}
	src := int(init)
	lastMatch := -1
	ms := &matchState{L: L, src: s, pat: p}
	return []Value{NewFunction("gmatch_aux", func(L *State, _ []Value) ([]Value, error) {
		ms.L = L
		for ; src <= len(s); src++ {
			ms.reset()
			if e := ms.match(src, 0); e != -1 && e != lastMatch {
				start := src
				src = e
				lastMatch = e
				return ms.captures(start, e, true), nil
			}
		}
		return nil, nil
	})}, nil
}

func strGsub(L *State, args []Value) ([]Value, error) {
	src := L.CheckString(args, 1)
	p := L.CheckString(args, 2)
	repl := arg(args, 3)
	switch repl.(type) {
	case int64, float64, string, *Table, *Function:
	default:
		L.TypeError(args, 3, "string/function/table")
	}
	maxS := L.OptInt(args, 4, int64(len(src))+1)
	anchor := len(p) > 0 && p[0] == '^'
	if anchor {
		p = p[1:]
	}
	ms := &matchState{L: L, src: src, pat: p}
	var b strings.Builder
	changed := false
	n := int64(0)
	s := 0
	lastMatch := -1
	for n < maxS {
		ms.reset()
		e := ms.match(s, 0)
		if e != -1 && e != lastMatch {
			n++
			if L.gsubAddValue(ms, &b, s, e, repl) {
				changed = true
			}
			s = e
			lastMatch = e
		} else if s < len(src) {
			b.WriteByte(src[s])
			s++
		} else {
			break
		}
		if anchor {
			break
		}
	}
	if !changed {
		return []Value{src, n}, nil
	}
	b.WriteString(src[s:])
	return []Value{b.String(), n}, nil
}

func (L *State) gsubAddValue(ms *matchState, b *strings.Builder, s, e int, repl Value) bool {
	var r Value
	switch rp := repl.(type) {
	case *Function:
		caps := ms.captures(s, e, true)
		L.cur.nny++
		r = first(L.cur.call(rp, caps, nil))
		L.cur.nny--
	case *Table:
		L.cur.nny++
		r = L.index(rp, ms.getCapture(0, s, e), nil)
		L.cur.nny--
	default:
		news, _ := toStringCoerce(rp)
		for i := 0; i < len(news); i++ {
			c := news[i]
			if c != '%' {
				b.WriteByte(c)
				continue
			}
			i++
			if i >= len(news) {
				L.errorf("invalid use of '%%' in replacement string")
			}
			c = news[i]
			switch {
			case c == '%':
				b.WriteByte('%')
			case c == '0':
				b.WriteString(ms.src[s:e])
			case c >= '1' && c <= '9':
				v := ms.getCapture(int(c-'1'), s, e)
				str, _ := toStringCoerce(v)
				b.WriteString(str)
			default:
				L.errorf("invalid use of '%%' in replacement string")
			}
		}
		return true
	}
	if !truthy(r) {
		b.WriteString(ms.src[s:e])
		return false
	}
	str, ok := toStringCoerce(r)
	if !ok {
		L.errorf("invalid replacement value (a %s)", TypeName(r))
	}
	b.WriteString(str)
	return true
}

// ---------------------------------------------------------------------
// string.format

type fmtSpec struct {
	minus, plus, space, hash, zero bool
	width                          int
	prec                           int // -1 if none
	conv                           byte
}

func (L *State) parseFormat(f string, i int) (fmtSpec, string, int) {
	start := i
	// span flags, digits and '.'
	for i < len(f) && strings.IndexByte("-+#0 123456789.", f[i]) >= 0 {
		i++
	}
	if i-start+1 >= 32-10 {
		L.errorf("invalid format (too long)")
	}
	var spec fmtSpec
	spec.prec = -1
	if i >= len(f) {
		L.errorf("invalid conversion '%%%s' to 'format'", f[start:])
	}
	form := "%" + f[start:i+1]
	spec.conv = f[i]
	return spec, form, i + 1
}

// checkFormat validates a conversion specification and fills spec.
func (L *State) checkFormat(form string, flags string, precision bool, spec *fmtSpec) {
	p := 1
	for p < len(form) && strings.IndexByte(flags, form[p]) >= 0 {
		switch form[p] {
		case '-':
			spec.minus = true
		case '+':
			spec.plus = true
		case ' ':
			spec.space = true
		case '#':
			spec.hash = true
		case '0':
			spec.zero = true
		}
		p++
	}
	if form[p] != '0' {
		w := 0
		for k := 0; k < 2 && isdigitb(form[p]); k++ {
			w = w*10 + int(form[p]-'0')
			p++
		}
		spec.width = w
		if form[p] == '.' && precision {
			p++
			pr := 0
			for k := 0; k < 2 && isdigitb(form[p]); k++ {
				pr = pr*10 + int(form[p]-'0')
				p++
			}
			spec.prec = pr
		}
	}
	if !isalpha(form[p]) {
		L.errorf("invalid conversion specification: '%s'", form)
	}
}

func pad(s string, spec *fmtSpec, prefixLen int, allowZero bool) string {
	if len(s) >= spec.width {
		return s
	}
	n := spec.width - len(s)
	if spec.minus {
		return s + strings.Repeat(" ", n)
	}
	if spec.zero && allowZero {
		return s[:prefixLen] + strings.Repeat("0", n) + s[prefixLen:]
	}
	return strings.Repeat(" ", n) + s
}

func formatInt(n int64, spec *fmtSpec) string {
	var digits string
	sign := ""
	prefix := ""
	switch spec.conv {
	case 'd', 'i':
		u := uint64(n)
		if n < 0 {
			u = uint64(-n)
			sign = "-"
		} else if spec.plus {
			sign = "+"
		} else if spec.space {
			sign = " "
		}
		digits = strconv.FormatUint(u, 10)
	case 'u':
		digits = strconv.FormatUint(uint64(n), 10)
	case 'o':
		digits = strconv.FormatUint(uint64(n), 8)
	case 'x':
		digits = strconv.FormatUint(uint64(n), 16)
		if spec.hash && n != 0 {
			prefix = "0x"
		}
	case 'X':
		digits = strings.ToUpper(strconv.FormatUint(uint64(n), 16))
		if spec.hash && n != 0 {
			prefix = "0X"
		}
	}
	if spec.prec >= 0 {
		if spec.prec == 0 && n == 0 {
			digits = ""
		}
		for len(digits) < spec.prec {
			digits = "0" + digits
		}
	}
	if spec.conv == 'o' && spec.hash && !strings.HasPrefix(digits, "0") {
		digits = "0" + digits
	}
	s := sign + prefix + digits
	return pad(s, spec, len(sign)+len(prefix), spec.prec < 0)
}

func formatFloat(f float64, spec *fmtSpec) string {
	sign := ""
	if math.Signbit(f) && !math.IsNaN(f) {
		sign = "-"
		f = -f
	} else if math.IsNaN(f) && math.Signbit(f) {
		sign = "-"
	} else if spec.plus {
		sign = "+"
	} else if spec.space {
		sign = " "
	}
	upper := spec.conv == 'E' || spec.conv == 'G' || spec.conv == 'F' || spec.conv == 'A'
	if math.IsInf(f, 0) || math.IsNaN(f) {
		s := "inf"
		if math.IsNaN(f) {
			s = "nan"
		}
		if upper {
			s = strings.ToUpper(s)
		}
		return pad(sign+s, spec, len(sign), false)
	}
	prec := spec.prec
	var body string
	switch spec.conv {
	case 'f', 'F':
		if prec < 0 {
			prec = 6
		}
		body = strconv.FormatFloat(f, 'f', prec, 64)
		if spec.hash && prec == 0 {
			body += "."
		}
	case 'e', 'E':
		if prec < 0 {
			prec = 6
		}
		body = strconv.FormatFloat(f, 'e', prec, 64)
		if spec.hash && prec == 0 {
			i := strings.IndexByte(body, 'e')
			body = body[:i] + "." + body[i:]
		}
	case 'g', 'G':
		if prec < 0 {
			prec = 6
		}
		if prec == 0 {
			prec = 1
		}
		if f == 0 {
			body = "0"
			if spec.hash {
				body = "0." + strings.Repeat("0", prec-1)
			}
			break
		}
		es := strconv.FormatFloat(f, 'e', prec-1, 64)
		ei := strings.IndexByte(es, 'e')
		x, _ := strconv.Atoi(es[ei+1:])
		if prec > x && x >= -4 {
			body = strconv.FormatFloat(f, 'f', prec-1-x, 64)
		} else {
			body = es
		}
		if !spec.hash {
			// remove trailing zeros
			mant, exp := body, ""
			if i := strings.IndexByte(body, 'e'); i >= 0 {
				mant, exp = body[:i], body[i:]
			}
			if strings.IndexByte(mant, '.') >= 0 {
				mant = strings.TrimRight(mant, "0")
				mant = strings.TrimSuffix(mant, ".")
			}
			body = mant + exp
		} else if strings.IndexByte(body, '.') < 0 {
			if i := strings.IndexByte(body, 'e'); i >= 0 {
				body = body[:i] + "." + body[i:]
			} else {
				body += "."
			}
		}
	case 'a', 'A':
		body = hexFloat(f, prec)
	}
	if upper {
		body = strings.ToUpper(body)
	}
	return pad(sign+body, spec, len(sign), true)
}

// hexFloat formats a non-negative finite float like C's %a.
func hexFloat(f float64, prec int) string {
	if f == 0 {
		if prec > 0 {
			return "0x0." + strings.Repeat("0", prec) + "p+0"
		}
		return "0x0p+0"
	}
	s := strconv.FormatFloat(f, 'x', prec, 64)
	// Go: 0x1.8p+01 ; C: 0x1.8p+1
	i := strings.IndexByte(s, 'p')
	exp := s[i+2:]
	exp = strings.TrimLeft(exp, "0")
	if exp == "" {
		exp = "0"
	}
	return s[:i+2] + exp
}

func quoteString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\' || c == '\n':
			b.WriteByte('\\')
			b.WriteByte(c)
		case iscntrl(c):
			if i+1 < len(s) && isdigitb(s[i+1]) {
				fmt.Fprintf(&b, "\\%03d", c)
			} else {
				fmt.Fprintf(&b, "\\%d", c)
			}
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// valuePointer returns the address of a value for %p. Short strings
// (which Lua interns) get a stable address.
func (L *State) valuePointer(v Value) uintptr {
	if s, ok := v.(string); ok && len(s) <= 40 {
		if L.shortStrs == nil {
			L.shortStrs = map[string]*byte{}
		}
		p, found := L.shortStrs[s]
		if !found {
			p = new(byte)
			L.shortStrs[s] = p
		}
		return uintptr(unsafe.Pointer(p))
	}
	switch x := v.(type) {
	case *Table:
		return uintptr(unsafe.Pointer(x))
	case *Function:
		return uintptr(unsafe.Pointer(x))
	case *Coroutine:
		return uintptr(unsafe.Pointer(x))
	case *Userdata:
		return uintptr(unsafe.Pointer(x))
	case *goProxy:
		return uintptr(unsafe.Pointer(x))
	case string:
		if len(x) == 0 {
			return uintptr(unsafe.Pointer(&emptyStringMarker))
		}
		return uintptr(unsafe.Pointer(unsafe.StringData(x)))
	}
	return 0
}

var emptyStringMarker byte

func strFormat(L *State, args []Value) ([]Value, error) {
	f := L.CheckString(args, 1)
	var b strings.Builder
	argn := 1
	for i := 0; i < len(f); {
		c := f[i]
		if c != '%' {
			b.WriteByte(c)
			i++
			continue
		}
		i++
		if i < len(f) && f[i] == '%' {
			b.WriteByte('%')
			i++
			continue
		}
		argn++
		if argn > len(args) {
			L.ArgError(argn, "no value")
		}
		spec, form, next := L.parseFormat(f, i)
		i = next
		switch spec.conv {
		case 'c':
			n := L.CheckInt(args, argn)
			L.checkFormat(form, "-", false, &spec)
			b.WriteString(pad(string([]byte{byte(n)}), &spec, 0, false))
		case 'd', 'i':
			n := L.CheckInt(args, argn)
			L.checkFormat(form, "-+0 ", true, &spec)
			b.WriteString(formatInt(n, &spec))
		case 'u':
			n := L.CheckInt(args, argn)
			L.checkFormat(form, "-0", true, &spec)
			b.WriteString(formatInt(n, &spec))
		case 'o', 'x', 'X':
			n := L.CheckInt(args, argn)
			L.checkFormat(form, "-#0", true, &spec)
			b.WriteString(formatInt(n, &spec))
		case 'a', 'A', 'e', 'E', 'f', 'g', 'G':
			n := L.CheckFloat(args, argn)
			L.checkFormat(form, "-+#0 ", true, &spec)
			b.WriteString(formatFloat(n, &spec))
		case 'p':
			L.checkFormat(form, "-", false, &spec)
			p := L.valuePointer(args[argn-1])
			if p == 0 {
				b.WriteString(pad("(null)", &spec, 0, false))
			} else {
				b.WriteString(pad(fmt.Sprintf("0x%x", p), &spec, 0, false))
			}
		case 'q':
			if len(form) > 2 {
				L.errorf("specifier '%%q' cannot have modifiers")
			}
			switch v := args[argn-1].(type) {
			case string:
				b.WriteString(quoteString(v))
			case int64:
				if v == math.MinInt64 {
					b.WriteString("0x8000000000000000")
				} else {
					b.WriteString(strconv.FormatInt(v, 10))
				}
			case float64:
				switch {
				case math.IsInf(v, 1):
					b.WriteString("1e9999")
				case math.IsInf(v, -1):
					b.WriteString("-1e9999")
				case math.IsNaN(v):
					b.WriteString("(0/0)")
				default:
					if v == math.Floor(v) && math.Abs(v) < 1e15 {
						// integral floats: hex keeps them floats
					}
					sp := fmtSpec{conv: 'a', prec: -1}
					b.WriteString(formatFloat(v, &sp))
				}
			case nil, bool:
				b.WriteString(L.ToString(v))
			default:
				L.ArgError(argn, "value has no literal form")
			}
		case 's':
			s := L.ToString(args[argn-1])
			if len(form) == 2 {
				b.WriteString(s)
			} else {
				if strings.IndexByte(s, 0) >= 0 {
					L.ArgError(argn, "string contains zeros")
				}
				L.checkFormat(form, "-", true, &spec)
				if spec.prec < 0 && len(s) >= 100 {
					b.WriteString(s)
				} else {
					if spec.prec >= 0 && len(s) > spec.prec {
						s = s[:spec.prec]
					}
					b.WriteString(pad(s, &spec, 0, false))
				}
			}
		default:
			L.errorf("invalid conversion '%s' to 'format'", form)
		}
	}
	return []Value{b.String()}, nil
}

// ---------------------------------------------------------------------
// pack / unpack

type packHeader struct {
	L        *State
	little   bool
	maxAlign int
}

type kOption int

const (
	kInt kOption = iota
	kUint
	kFloat
	kNumber
	kDouble
	kChar
	kString
	kZstr
	kPadding
	kPaddAlign
	kNop
)

const maxIntSize = 16

func (h *packHeader) getNum(f string, i *int, df int) int {
	if *i >= len(f) || !isdigitb(f[*i]) {
		return df
	}
	a := 0
	for {
		a = a*10 + int(f[*i]-'0')
		*i++
		if *i >= len(f) || !isdigitb(f[*i]) || a > (math.MaxInt64-9)/10 {
			break
		}
	}
	return a
}

func (h *packHeader) getNumLimit(f string, i *int, df int) int {
	sz := h.getNum(f, i, df)
	if sz > maxIntSize || sz <= 0 {
		h.L.errorf("integral size (%d) out of limits [1,%d]", sz, maxIntSize)
	}
	return sz
}

func (h *packHeader) getOption(f string, i *int) (kOption, int) {
	opt := f[*i]
	*i++
	switch opt {
	case 'b':
		return kInt, 1
	case 'B':
		return kUint, 1
	case 'h':
		return kInt, 2
	case 'H':
		return kUint, 2
	case 'l', 'j':
		return kInt, 8
	case 'L', 'J', 'T':
		return kUint, 8
	case 'f':
		return kFloat, 4
	case 'n', 'd':
		return kDouble, 8
	case 'i':
		return kInt, h.getNumLimit(f, i, 4)
	case 'I':
		return kUint, h.getNumLimit(f, i, 4)
	case 's':
		return kString, h.getNumLimit(f, i, 8)
	case 'c':
		sz := h.getNum(f, i, -1)
		if sz == -1 {
			h.L.errorf("missing size for format option 'c'")
		}
		return kChar, sz
	case 'z':
		return kZstr, 0
	case 'x':
		return kPadding, 1
	case 'X':
		return kPaddAlign, 0
	case ' ':
	case '<':
		h.little = true
	case '>':
		h.little = false
	case '=':
		h.little = true
	case '!':
		h.maxAlign = h.getNumLimit(f, i, 8)
	default:
		h.L.errorf("invalid format option '%c'", opt)
	}
	return kNop, 0
}

func (h *packHeader) getDetails(total int, f string, i *int) (kOption, int, int) {
	opt, size := h.getOption(f, i)
	align := size
	if opt == kPaddAlign {
		if *i >= len(f) {
			h.L.ArgError(1, "invalid next option for option 'X'")
		}
		o2, a2 := h.getOption(f, i)
		align = a2
		if o2 == kChar || align == 0 {
			h.L.ArgError(1, "invalid next option for option 'X'")
		}
	}
	ntoalign := 0
	if align > 1 && opt != kChar {
		if align > h.maxAlign {
			align = h.maxAlign
		}
		if align&(align-1) != 0 {
			h.L.ArgError(1, "format asks for alignment not power of 2")
		}
		ntoalign = (align - (total & (align - 1))) & (align - 1)
	}
	return opt, size, ntoalign
}

func packInt(b *strings.Builder, n uint64, little bool, size int, neg bool) {
	buf := make([]byte, size)
	for i := 0; i < size; i++ {
		var byt byte
		if i < 8 {
			byt = byte(n >> (8 * uint(i)))
		} else if neg {
			byt = 0xff
		}
		if little {
			buf[i] = byt
		} else {
			buf[size-1-i] = byt
		}
	}
	b.Write(buf)
}

func strPack(L *State, args []Value) ([]Value, error) {
	f := L.CheckString(args, 1)
	h := &packHeader{L: L, little: true, maxAlign: 1}
	var b strings.Builder
	argn := 1
	total := 0
	for i := 0; i < len(f); {
		opt, size, ntoalign := h.getDetails(total, f, &i)
		if size+ntoalign > math.MaxInt64-total || size+ntoalign > maxStringSize-total {
			L.ArgError(argn, "result too long")
		}
		total += ntoalign + size
		for ; ntoalign > 0; ntoalign-- {
			b.WriteByte(0)
		}
		argn++
		switch opt {
		case kInt:
			n := L.CheckInt(args, argn)
			if size < 8 {
				lim := int64(1) << (uint(size)*8 - 1)
				if !(-lim <= n && n < lim) {
					L.ArgError(argn, "integer overflow")
				}
			}
			packInt(&b, uint64(n), h.little, size, n < 0)
		case kUint:
			n := L.CheckInt(args, argn)
			if size < 8 && uint64(n) >= uint64(1)<<(uint(size)*8) {
				L.ArgError(argn, "unsigned overflow")
			}
			packInt(&b, uint64(n), h.little, size, false)
		case kFloat:
			v := float32(L.CheckFloat(args, argn))
			var buf [4]byte
			if h.little {
				binary.LittleEndian.PutUint32(buf[:], math.Float32bits(v))
			} else {
				binary.BigEndian.PutUint32(buf[:], math.Float32bits(v))
			}
			b.Write(buf[:])
		case kDouble, kNumber:
			v := L.CheckFloat(args, argn)
			var buf [8]byte
			if h.little {
				binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v))
			} else {
				binary.BigEndian.PutUint64(buf[:], math.Float64bits(v))
			}
			b.Write(buf[:])
		case kChar:
			s := L.CheckString(args, argn)
			if len(s) > size {
				L.ArgError(argn, "string longer than given size")
			}
			b.WriteString(s)
			for k := len(s); k < size; k++ {
				b.WriteByte(0)
			}
		case kString:
			s := L.CheckString(args, argn)
			if size < 8 && uint64(len(s)) >= uint64(1)<<(uint(size)*8) {
				L.ArgError(argn, "string length does not fit in given size")
			}
			packInt(&b, uint64(len(s)), h.little, size, false)
			b.WriteString(s)
			total += len(s)
		case kZstr:
			s := L.CheckString(args, argn)
			if strings.IndexByte(s, 0) >= 0 {
				L.ArgError(argn, "string contains zeros")
			}
			b.WriteString(s)
			b.WriteByte(0)
			total += len(s) + 1
		case kPadding:
			b.WriteByte(0)
			argn--
		case kPaddAlign, kNop:
			argn--
		}
	}
	return []Value{b.String()}, nil
}

func strPacksize(L *State, args []Value) ([]Value, error) {
	f := L.CheckString(args, 1)
	h := &packHeader{L: L, little: true, maxAlign: 1}
	total := 0
	for i := 0; i < len(f); {
		opt, size, ntoalign := h.getDetails(total, f, &i)
		if opt == kString || opt == kZstr {
			L.ArgError(1, "variable-length format")
		}
		size += ntoalign
		if total > math.MaxInt64-size {
			L.ArgError(1, "format result too large")
		}
		total += size
	}
	return []Value{int64(total)}, nil
}

func (L *State) unpackInt(s string, little bool, size int, signed bool) int64 {
	var res uint64
	limit := size
	if limit > 8 {
		limit = 8
	}
	for i := limit - 1; i >= 0; i-- {
		res <<= 8
		if little {
			res |= uint64(s[i])
		} else {
			res |= uint64(s[size-1-i])
		}
	}
	if size < 8 {
		if signed {
			mask := uint64(1) << (uint(size)*8 - 1)
			res = (res ^ mask) - mask
		}
	} else if size > 8 {
		var mask byte
		if signed && int64(res) < 0 {
			mask = 0xff
		}
		for i := limit; i < size; i++ {
			var c byte
			if little {
				c = s[i]
			} else {
				c = s[size-1-i]
			}
			if c != mask {
				L.errorf("%d-byte integer does not fit into Lua Integer", size)
			}
		}
	}
	return int64(res)
}

func strUnpack(L *State, args []Value) ([]Value, error) {
	f := L.CheckString(args, 1)
	data := L.CheckString(args, 2)
	ld := len(data)
	pos := int(posRelatI(L.OptInt(args, 3, 1), ld)) - 1
	if pos > ld || pos < 0 {
		L.ArgError(3, "initial position out of string")
	}
	h := &packHeader{L: L, little: true, maxAlign: 1}
	var out []Value
	for i := 0; i < len(f); {
		opt, size, ntoalign := h.getDetails(pos, f, &i)
		if ntoalign+size > ld-pos {
			L.ArgError(2, "data string too short")
		}
		pos += ntoalign
		switch opt {
		case kInt, kUint:
			out = append(out, L.unpackInt(data[pos:], h.little, size, opt == kInt))
		case kFloat:
			var bits uint32
			if h.little {
				bits = binary.LittleEndian.Uint32([]byte(data[pos : pos+4]))
			} else {
				bits = binary.BigEndian.Uint32([]byte(data[pos : pos+4]))
			}
			out = append(out, float64(math.Float32frombits(bits)))
		case kDouble, kNumber:
			var bits uint64
			if h.little {
				bits = binary.LittleEndian.Uint64([]byte(data[pos : pos+8]))
			} else {
				bits = binary.BigEndian.Uint64([]byte(data[pos : pos+8]))
			}
			out = append(out, math.Float64frombits(bits))
		case kChar:
			out = append(out, data[pos:pos+size])
		case kString:
			l := uint64(L.unpackInt(data[pos:], h.little, size, false))
			if l > uint64(ld-pos-size) {
				L.ArgError(2, "data string too short")
			}
			out = append(out, data[pos+size:pos+size+int(l)])
			pos += int(l)
		case kZstr:
			l := strings.IndexByte(data[pos:], 0)
			if l < 0 {
				L.ArgError(2, "unfinished string for format 'z'")
			}
			out = append(out, data[pos:pos+l])
			pos += l + 1
		}
		pos += size
	}
	return append(out, int64(pos+1)), nil
}

func strDump(L *State, args []Value) ([]Value, error) {
	f, ok := arg(args, 1).(*Function)
	if !ok || f.gofn != nil {
		L.ArgError(1, "Lua function expected")
	}
	return []Value{L.dump(f, truthy(arg(args, 2)))}, nil
}
