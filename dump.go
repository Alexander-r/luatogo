package luatogo

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"

	"github.com/Alexander-r/luatogo/syntax"
)

// Functions are "dumped" as their chunk source plus the position of the
// function inside the chunk; loading re-compiles the chunk. This keeps
// string.dump/load working without a bytecode format. The header is the
// same as the reference implementation's (Lua 5.5, 64-bit little endian).

const dumpSignature = "\x1bLua"

var dumpHeader = func() string {
	var b strings.Builder
	b.WriteString(dumpSignature)
	b.WriteByte(0x55) // version
	b.WriteByte(0)    // format
	b.WriteString("\x19\x93\r\n\x1a\n")
	b.WriteByte(4) // sizeof(int)
	var buf [8]byte
	v := int32(-0x5678)
	binary.LittleEndian.PutUint32(buf[:4], uint32(v))
	b.Write(buf[:4])
	b.WriteByte(4) // size of an instruction
	binary.LittleEndian.PutUint32(buf[:4], 0x12345678)
	b.Write(buf[:4])
	b.WriteByte(8) // size of a Lua integer
	iv := int64(-0x5678)
	binary.LittleEndian.PutUint64(buf[:], uint64(iv))
	b.Write(buf[:])
	b.WriteByte(8) // size of a Lua float
	binary.LittleEndian.PutUint64(buf[:], math.Float64bits(-370.5))
	b.Write(buf[:])
	return b.String()
}()

func (L *State) dump(f *Function, strip bool) string {
	code := f.code
	var path []string
	for c := code; c.parent != nil; c = c.parent {
		for i, ch := range c.parent.children {
			if ch == c {
				path = append([]string{strconv.Itoa(i)}, path...)
				break
			}
		}
	}
	var payload strings.Builder
	if strip || code.stripped {
		payload.WriteByte('s')
	} else {
		payload.WriteByte('n')
	}
	payload.WriteString(strings.Join(path, ","))
	payload.WriteByte(0)
	name := code.chunkName
	if strip || code.stripped {
		name = "=?"
	}
	payload.WriteString(strconv.Itoa(len(name)))
	payload.WriteByte(0)
	payload.WriteString(name)
	payload.WriteString(code.source)
	var b strings.Builder
	b.WriteString(dumpHeader)
	var lenbuf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(lenbuf[:], uint64(payload.Len()))
	b.Write(lenbuf[:n])
	b.WriteString(payload.String())
	return b.String()
}

func (L *State) undump(src, chunkname string, env Value) (*Function, *Error) {
	fail := func(why string) (*Function, *Error) {
		return nil, &Error{Value: syntax.ChunkID(chunkname) + ": bad binary format (" + why + ")"}
	}
	n := min(len(src), len(dumpHeader))
	if src[:n] != dumpHeader[:n] {
		return fail("not a binary chunk")
	}
	if len(src) < len(dumpHeader) {
		return fail("truncated chunk")
	}
	rest := src[len(dumpHeader):]
	plen, k := binary.Uvarint([]byte(rest[:min(len(rest), binary.MaxVarintLen64)]))
	if k <= 0 {
		return fail("truncated chunk")
	}
	rest = rest[k:]
	if uint64(len(rest)) < plen {
		return fail("truncated chunk")
	}
	rest = rest[:plen]
	if len(rest) == 0 {
		return fail("corrupted chunk")
	}
	stripped := rest[0] == 's'
	rest = rest[1:]
	i := strings.IndexByte(rest, 0)
	if i < 0 {
		return fail("corrupted chunk")
	}
	pathStr := rest[:i]
	rest = rest[i+1:]
	i = strings.IndexByte(rest, 0)
	if i < 0 {
		return fail("corrupted chunk")
	}
	nl, err := strconv.Atoi(rest[:i])
	rest = rest[i+1:]
	if err != nil || nl > len(rest) {
		return fail("corrupted chunk")
	}
	origName := rest[:nl]
	source := rest[nl:]
	code, cerr := compileChunk(source, origName)
	if cerr != nil {
		return fail("corrupted chunk")
	}
	if stripped {
		markStripped(code)
	}
	if pathStr != "" {
		for _, p := range strings.Split(pathStr, ",") {
			k, err := strconv.Atoi(p)
			if err != nil || k >= len(code.children) {
				return fail("corrupted chunk")
			}
			code = code.children[k]
		}
	}
	ups := make([]*cell, len(code.proto.Upvals))
	for i := range ups {
		ups[i] = &cell{}
	}
	if len(ups) > 0 {
		ups[0].v = env
	}
	return &Function{code: code, upvals: ups}, nil
}

// markStripped marks a function tree as having no debug information.
func markStripped(c *funcCode) {
	c.stripped = true
	for _, ch := range c.children {
		markStripped(ch)
	}
}
