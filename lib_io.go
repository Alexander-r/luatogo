package luatogo

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/Alexander-r/luatogo/syntax"
)

// luaFile is the Go side of a Lua file handle.
type luaFile struct {
	f       *os.File      // nil for non-seekable streams
	rd      io.Reader     // underlying reader (if readable)
	wr      io.Writer     // underlying writer (if writable)
	r       *bufio.Reader // read buffer
	w       *bufio.Writer // write buffer
	closed  bool
	std     bool // standard file: cannot be closed
	cmd     *exec.Cmd
	bufMode string
	err     error
}

type ioState struct {
	meta   *Table
	input  *Userdata
	output *Userdata
	stdout *luaFile
	stderr *luaFile
}

func (L *State) newFile(lf *luaFile) *Userdata {
	u := &Userdata{Value: lf, meta: L.stdio.meta}
	if !lf.std {
		L.registerFinalizer(u)
	}
	return u
}

func (lf *luaFile) flush() error {
	if lf.w != nil && lf.w.Buffered() > 0 {
		if err := lf.w.Flush(); err != nil {
			// like C stdio, the stream stays usable after an error
			lf.w.Reset(lf.wr)
			return err
		}
	}
	return nil
}

// prepRead makes sure pending writes are flushed before reading.
func (lf *luaFile) prepRead() {
	lf.flush()
	if lf.r == nil && lf.rd != nil {
		lf.r = bufio.NewReader(lf.rd)
	}
}

// prepWrite discards read-ahead before writing on a seekable file.
func (lf *luaFile) prepWrite() {
	if lf.r != nil && lf.r.Buffered() > 0 && lf.f != nil {
		n := lf.r.Buffered()
		lf.f.Seek(int64(-n), io.SeekCurrent)
		lf.r.Reset(lf.rd)
	}
	if lf.w == nil && lf.wr != nil {
		lf.w = bufio.NewWriter(lf.wr)
	}
}

func (lf *luaFile) close() error {
	err := lf.flush()
	lf.closed = true
	if lf.cmd != nil {
		if c, ok := lf.wr.(io.Closer); ok {
			c.Close()
		}
		return lf.cmd.Wait()
	}
	if lf.f != nil {
		if e := lf.f.Close(); e != nil && err == nil {
			err = e
		}
	}
	return err
}

func (L *State) flushStdio() {
	if L.stdio == nil {
		return
	}
	if L.stdio.stdout != nil {
		L.stdio.stdout.flush()
	}
	if L.stdio.output != nil {
		if lf, ok := L.stdio.output.Value.(*luaFile); ok && !lf.closed {
			lf.flush()
		}
	}
}

// Close releases resources of the state: it runs pending finalizers and
// flushes standard output. The finalizers together may run for MaxRunTime.
func (L *State) Close() {
	L.protect(L.runAllFinalizers)
	L.flushStdio()
}

func (L *State) toFile(args []Value, n int) *luaFile {
	u, ok := arg(args, n).(*Userdata)
	if ok {
		if lf, ok := u.Value.(*luaFile); ok {
			if lf.closed {
				L.errorf("attempt to use a closed file")
			}
			return lf
		}
	}
	L.TypeError(args, n, "FILE*")
	return nil
}

func checkMode(mode string) bool {
	if mode == "" || strings.IndexByte("rwa", mode[0]) < 0 {
		return false
	}
	mode = mode[1:]
	if strings.HasPrefix(mode, "+") {
		mode = mode[1:]
	}
	return strings.Trim(mode, "b") == ""
}

func (L *State) openFile(name, mode string) (*luaFile, error) {
	flag := 0
	plus := strings.Contains(mode, "+")
	switch mode[0] {
	case 'r':
		flag = os.O_RDONLY
		if plus {
			flag = os.O_RDWR
		}
	case 'w':
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if plus {
			flag = os.O_RDWR | os.O_CREATE | os.O_TRUNC
		}
	case 'a':
		flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		if plus {
			flag = os.O_RDWR | os.O_CREATE | os.O_APPEND
		}
	}
	f, err := L.fsOpen(name, flag, 0666)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, err
	}
	lf := &luaFile{f: f}
	if mode[0] == 'r' || plus {
		lf.rd = f
	}
	if mode[0] != 'r' || plus {
		lf.wr = f
	}
	if fi, e := f.Stat(); e == nil && fi.IsDir() && mode[0] == 'r' {
		// reading a directory fails on read, like C
	}
	return lf, nil
}

func (L *State) openIO() {
	st := &ioState{}
	L.stdio = st
	meta := NewTable(0, 6)
	meta.RawSet("__name", "FILE*")
	methods := newLib(map[string]GoFunc{
		"close":   ioClose,
		"flush":   fFlush,
		"lines":   fLines,
		"read":    fRead,
		"seek":    fSeek,
		"setvbuf": fSetvbuf,
		"write":   fWrite,
	})
	meta.RawSet("__index", methods)
	meta.RawSet("__tostring", NewFunction("tostring", func(L *State, args []Value) ([]Value, error) {
		u := args[0].(*Userdata)
		lf := u.Value.(*luaFile)
		if lf.closed {
			return []Value{"file (closed)"}, nil
		}
		return []Value{fmt.Sprintf("file (%p)", lf)}, nil
	}))
	gc := NewFunction("gc", func(L *State, args []Value) ([]Value, error) {
		if u, ok := arg(args, 1).(*Userdata); ok {
			if lf, ok := u.Value.(*luaFile); ok {
				if !lf.closed && !lf.std {
					lf.close()
				}
				return nil, nil
			}
		}
		L.TypeError(args, 1, "FILE*")
		return nil, nil
	})
	meta.RawSet("__gc", gc)
	meta.RawSet("__close", gc)
	st.meta = meta

	stdin := &luaFile{rd: dynReader{L}, std: true}
	if f, ok := L.Stdin.(*os.File); ok {
		stdin.f = f
	}
	stdout := &luaFile{wr: dynWriter{L, false}, std: true, bufMode: "line"}
	stderr := &luaFile{wr: dynWriter{L, true}, std: true, bufMode: "no"}
	st.stdout = stdout
	st.stderr = stderr
	uin, uout, uerr := L.newFile(stdin), L.newFile(stdout), L.newFile(stderr)
	st.input, st.output = uin, uout

	lib := newLib(map[string]GoFunc{
		"close": func(L *State, args []Value) ([]Value, error) {
			if len(args) == 0 {
				return ioClose(L, []Value{L.stdio.output})
			}
			return ioClose(L, args)
		},
		"flush": func(L *State, args []Value) ([]Value, error) {
			lf := L.getIOFile(L.stdio.output, "output")
			if err := lf.flush(); err != nil {
				return fileResult(false, unwrapPathErr(err), ""), nil
			}
			return []Value{L.stdio.output}, nil
		},
		"input": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.ioFileArg(args, &L.stdio.input, "r")}, nil
		},
		"output": func(L *State, args []Value) ([]Value, error) {
			return []Value{L.ioFileArg(args, &L.stdio.output, "w")}, nil
		},
		"lines": func(L *State, args []Value) ([]Value, error) {
			if arg(args, 1) == nil {
				L.getIOFile(L.stdio.input, "input")
				nargs := append([]Value{L.stdio.input}, argsFrom(args, 2)...)
				return []Value{L.linesIter(nargs, false), nil, nil, nil}, nil
			}
			name := L.CheckString(args, 1)
			lf, err := L.openFile(name, "r")
			if err != nil {
				_, msg := errnoOf(err)
				L.errorf("%s: %s", name, msg)
			}
			u := L.newFile(lf)
			nargs := append([]Value{u}, argsFrom(args, 2)...)
			return []Value{L.linesIter(nargs, true), nil, nil, u}, nil
		},
		"open": func(L *State, args []Value) ([]Value, error) {
			name := L.CheckString(args, 1)
			mode := L.OptString(args, 2, "r")
			if !checkMode(mode) {
				L.ArgError(2, "invalid mode")
			}
			lf, err := L.openFile(name, mode)
			if err != nil {
				return fileResult(false, err, name), nil
			}
			return []Value{L.newFile(lf)}, nil
		},
		"popen": func(L *State, args []Value) ([]Value, error) {
			prog := L.CheckString(args, 1)
			mode := L.OptString(args, 2, "r")
			if mode != "r" && mode != "w" {
				L.ArgError(2, "invalid mode")
			}
			L.flushStdio()
			cmd := exec.Command("/bin/sh", "-c", prog)
			cmd.Args[0] = "sh"
			lf := &luaFile{cmd: cmd}
			if mode == "r" {
				out, err := cmd.StdoutPipe()
				if err != nil {
					return fileResult(false, err, prog), nil
				}
				cmd.Stdin = os.Stdin
				cmd.Stderr = os.Stderr
				lf.rd = out
			} else {
				in, err := cmd.StdinPipe()
				if err != nil {
					return fileResult(false, err, prog), nil
				}
				cmd.Stdout = L.Stdout
				cmd.Stderr = os.Stderr
				lf.wr = in
			}
			if err := cmd.Start(); err != nil {
				return fileResult(false, err, prog), nil
			}
			return []Value{L.newFile(lf)}, nil
		},
		"read": func(L *State, args []Value) ([]Value, error) {
			lf := L.getIOFile(L.stdio.input, "input")
			return L.gRead(lf, args, 1), nil
		},
		"tmpfile": func(L *State, args []Value) ([]Value, error) {
			f, err := os.CreateTemp("", "lua_tmp")
			if err != nil {
				return fileResult(false, err, ""), nil
			}
			os.Remove(f.Name())
			return []Value{L.newFile(&luaFile{f: f, rd: f, wr: f})}, nil
		},
		"type": func(L *State, args []Value) ([]Value, error) {
			L.CheckAny(args, 1)
			if u, ok := args[0].(*Userdata); ok {
				if lf, ok := u.Value.(*luaFile); ok {
					if lf.closed {
						return []Value{"closed file"}, nil
					}
					return []Value{"file"}, nil
				}
			}
			return []Value{nil}, nil
		},
		"write": func(L *State, args []Value) ([]Value, error) {
			lf := L.getIOFile(L.stdio.output, "output")
			return L.gWrite(lf, L.stdio.output, args, 1), nil
		},
	})
	lib.RawSet("stdin", uin)
	lib.RawSet("stdout", uout)
	lib.RawSet("stderr", uerr)
	L.setLoaded("io", lib)
}

// dynWriter writes to the state's current Stdout or Stderr.
type dynWriter struct {
	L   *State
	err bool
}

func (w dynWriter) Write(p []byte) (int, error) {
	if w.err {
		return w.L.Stderr.Write(p)
	}
	return w.L.Stdout.Write(p)
}

type dynReader struct{ L *State }

func (r dynReader) Read(p []byte) (int, error) { return r.L.Stdin.Read(p) }

// writeStdout writes s to standard output (used by print).
func (L *State) writeStdout(s string) {
	if L.stdio == nil || L.stdio.stdout == nil {
		io.WriteString(L.Stdout, s)
		return
	}
	lf := L.stdio.stdout
	lf.prepWrite()
	lf.w.WriteString(s)
	if lf.bufMode == "no" || (lf.bufMode == "line" && strings.IndexByte(s, '\n') >= 0) {
		lf.w.Flush()
	}
}

func argsFrom(args []Value, n int) []Value {
	if n-1 >= len(args) {
		return nil
	}
	return args[n-1:]
}

func (L *State) getIOFile(u *Userdata, what string) *luaFile {
	lf := u.Value.(*luaFile)
	if lf.closed {
		L.errorf("default %s file is closed", what)
	}
	return lf
}

func (L *State) ioFileArg(args []Value, slot **Userdata, mode string) Value {
	if arg(args, 1) != nil {
		if name, ok := args[0].(string); ok {
			lf, err := L.openFile(name, mode)
			if err != nil {
				_, msg := errnoOf(err)
				L.errorf("cannot open file '%s' (%s)", name, msg)
			}
			*slot = L.newFile(lf)
		} else {
			L.toFile(args, 1)
			*slot = args[0].(*Userdata)
		}
	}
	return *slot
}

func ioClose(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	if lf.std {
		return []Value{nil, "cannot close standard file"}, nil
	}
	err := lf.close()
	if lf.cmd != nil {
		return execResult(err), nil
	}
	return fileResult(err == nil, err, ""), nil
}

func fFlush(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	if err := lf.flush(); err != nil {
		return fileResult(false, unwrapPathErr(err), ""), nil
	}
	return []Value{args[0]}, nil
}

func unwrapPathErr(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func fWrite(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	return L.gWrite(lf, args[0], args, 2), nil
}

func (L *State) gWrite(lf *luaFile, self Value, args []Value, first int) []Value {
	if lf.wr == nil {
		return []Value{nil, "Bad file descriptor", int64(9)}
	}
	lf.prepWrite()
	total := 0
	for i := first; i <= len(args); i++ {
		var s string
		switch v := args[i-1].(type) {
		case int64, float64:
			s, _ = toStringCoerce(v)
		default:
			s = L.CheckString(args, i)
		}
		n, err := lf.w.WriteString(s)
		total += n
		if err != nil {
			r := fileResult(false, err, "")
			return append(r, int64(total))
		}
	}
	if lf.bufMode == "no" {
		lf.w.Flush()
	} else if lf.bufMode == "line" && lastWriteHasNewline(args, first) {
		lf.w.Flush()
	}
	return []Value{self}
}

func lastWriteHasNewline(args []Value, first int) bool {
	for i := first; i <= len(args); i++ {
		if s, ok := args[i-1].(string); ok && strings.IndexByte(s, '\n') >= 0 {
			return true
		}
	}
	return false
}

func fRead(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	return L.gRead(lf, args, 2), nil
}

func fLines(L *State, args []Value) ([]Value, error) {
	L.toFile(args, 1)
	return []Value{L.linesIter(args, false)}, nil
}

func (L *State) linesIter(args []Value, toclose bool) *Function {
	if len(args)-1 > 250 {
		L.ArgError(252, "too many arguments")
	}
	u := args[0].(*Userdata)
	formats := append([]Value{nil}, args[1:]...)
	return NewFunction("lines", func(L *State, _ []Value) ([]Value, error) {
		lf := u.Value.(*luaFile)
		if lf.closed {
			L.errorf("file is already closed")
		}
		r := L.gRead(lf, formats, 2)
		if len(r) > 0 && r[0] != nil {
			return r, nil
		}
		if len(r) > 1 {
			if s, ok := r[1].(string); ok {
				L.errorf("%s", s)
			}
		}
		if toclose {
			lf.close()
		}
		return []Value{nil}, nil
	})
}

func (L *State) gRead(lf *luaFile, args []Value, first int) []Value {
	if lf.rd == nil {
		return []Value{nil, "Bad file descriptor", int64(9)}
	}
	lf.prepRead()
	lf.err = nil
	if len(args) < first {
		v, ok := lf.readLine(true)
		if lf.err != nil {
			return fileResult(false, lf.err, "")
		}
		if !ok {
			return []Value{nil}
		}
		return []Value{v}
	}
	var out []Value
	for n := first; n <= len(args); n++ {
		var v Value
		ok := true
		switch f := args[n-1].(type) {
		case int64, float64:
			l := L.CheckInt(args, n)
			if l == 0 {
				_, err := lf.r.Peek(1)
				ok = err == nil
				v = ""
			} else {
				buf := make([]byte, l)
				k, _ := io.ReadFull(lf.r, buf)
				ok = k > 0
				v = string(buf[:k])
			}
		default:
			p := L.CheckString(args, n)
			p = strings.TrimPrefix(p, "*")
			_ = f
			if p == "" {
				L.ArgError(n, "invalid format")
			}
			switch p[0] {
			case 'n':
				v, ok = lf.readNumber()
			case 'l':
				v, ok = lf.readLine(true)
			case 'L':
				v, ok = lf.readLine(false)
			case 'a':
				b, _ := io.ReadAll(lf.r)
				v = string(b)
			default:
				L.ArgError(n, "invalid format")
			}
		}
		if lf.err != nil {
			return fileResult(false, lf.err, "")
		}
		if !ok {
			out = append(out, nil)
			return out
		}
		out = append(out, v)
	}
	return out
}

func (lf *luaFile) readLine(chop bool) (Value, bool) {
	var sb strings.Builder
	for {
		line, err := lf.r.ReadSlice('\n')
		sb.Write(line)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			lf.err = err
		}
		break
	}
	s := sb.String()
	if s == "" {
		return nil, false
	}
	if chop && strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	return s, true
}

func (lf *luaFile) readNumber() (Value, bool) {
	const maxLen = 200
	var buf []byte
	r := lf.r
	peek := func() int {
		b, err := r.Peek(1)
		if err != nil {
			return -1
		}
		return int(b[0])
	}
	// skip spaces
	for {
		c := peek()
		if c < 0 || !isspaceb(byte(c)) {
			break
		}
		r.ReadByte()
	}
	fail := false
	test2 := func(set string) bool {
		c := peek()
		if c >= 0 && strings.IndexByte(set, byte(c)) >= 0 {
			if len(buf) >= maxLen {
				fail = true
				return false
			}
			r.ReadByte()
			buf = append(buf, byte(c))
			return true
		}
		return false
	}
	readDigits := func(hex bool) int {
		n := 0
		for {
			c := peek()
			if c < 0 || !(isdigitb(byte(c)) || (hex && isxdigit(byte(c)))) {
				return n
			}
			if len(buf) >= maxLen {
				fail = true
				return n
			}
			r.ReadByte()
			buf = append(buf, byte(c))
			n++
		}
	}
	count := 0
	hex := false
	test2("-+")
	if test2("0") {
		if test2("xX") {
			hex = true
		} else {
			count = 1
		}
	}
	count += readDigits(hex)
	if test2(".") {
		count += readDigits(hex)
	}
	if count > 0 {
		exp := "eE"
		if hex {
			exp = "pP"
		}
		if test2(exp) {
			test2("-+")
			readDigits(false)
		}
	}
	if fail {
		return nil, false
	}
	if v, ok := syntax.StrToNumber(string(buf)); ok {
		return v, true
	}
	return nil, false
}

func fSeek(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	opts := []string{"set", "cur", "end"}
	op := L.checkOption(args, 2, "cur", opts)
	offset := L.OptInt(args, 3, 0)
	if lf.f == nil {
		return []Value{nil, "Illegal seek", int64(29)}, nil
	}
	lf.flush()
	if op == 1 && lf.r != nil {
		offset -= int64(lf.r.Buffered())
	}
	pos, err := lf.f.Seek(offset, op)
	if lf.r != nil {
		lf.r.Reset(lf.rd)
	}
	if err != nil {
		return fileResult(false, err, ""), nil
	}
	return []Value{pos}, nil
}

func fSetvbuf(L *State, args []Value) ([]Value, error) {
	lf := L.toFile(args, 1)
	opts := []string{"no", "full", "line"}
	op := L.checkOption(args, 2, "", opts)
	lf.flush()
	lf.bufMode = opts[op]
	return []Value{true}, nil
}
