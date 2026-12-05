package runtime

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Error is the error type that can be produced by running continuations.  Each
// error has a message and a context, which is a slice of continuations.  There
// is no call stack, but you can imagine you "unwind" the call stack by
// iterating over this slice.
type Error struct {
	message Value
	handled bool
	lineno  int
	source  string
	trace   string
}

// NewError returns a new error with the given message and no context.
func NewError(message Value) *Error {
	return &Error{message: message}
}

func newHandledError(message Value) *Error {
	return &Error{message: message, handled: true}
}

// AsError check if err can be converted to an *Error and returns that if
// successful.
func AsError(err error) (rtErr *Error, ok bool) {
	ok = errors.As(err, &rtErr)
	return
}

// ToError turns err into an *Error instance.
func ToError(err error) *Error {
	if err == nil {
		return nil
	}
	rtErr, ok := AsError(err)
	if ok {
		return rtErr
	}
	return NewError(StringValue(err.Error()))
}

// ErrorValue extracts a Value from err.  If err is an *Error then it returns
// its Value(), otherwise it builds a Value from the error string.
func ErrorValue(err error) Value {
	if err == nil {
		return NilValue
	}
	rtErr, ok := AsError(err)
	if ok {
		return rtErr.Value()
	}
	return StringValue(err.Error())
}

func runtimeOfCont(c Cont) *Runtime {
	for c != nil {
		switch x := c.(type) {
		case *LuaCont:
			return x.rt
		case *GoCont:
			return x.rt
		case *protectedCall:
			return x.rt
		case *resumeCont:
			return x.rt
		case *coroutineEndCont:
			return x.thread.Runtime
		case *Termination:
			c = x.parent
		case *messageHandlerCont:
			c = x.c
		default:
			return nil
		}
	}
	return nil
}

// AddContext returns a new error with the lineno / source fields set if not
// already set. Levels <= 0 omit file/line context per Lua's error() semantics.
func (e *Error) AddContext(c Cont, depth int) *Error {
	if e.lineno != 0 || e.handled {
		return e
	}
	e = &Error{
		lineno:  -1,
		source:  "?",
		message: e.message,
	}
	if depth <= 0 {
		return e
	}
	r := runtimeOfCont(c)
	for depth > 1 && c != nil {
		if r != nil {
			r.RequireCPU(1)
		}
		c = c.Parent()
		depth--
	}
	return e.attachContContext(r, c)
}

func (e *Error) addNearestLuaContext(r *Runtime, c Cont) *Error {
	if e.lineno != 0 || e.handled {
		return e
	}
	e = &Error{
		lineno:  -1,
		source:  "?",
		message: e.message,
	}
	for c != nil {
		if _, ok := c.(*LuaCont); ok {
			break
		}
		if r != nil {
			r.RequireCPU(1)
		}
		if term, ok := c.(*Termination); ok {
			c = term.parent
			continue
		}
		c = c.Parent()
	}
	return e.attachContContext(r, c)
}

func (e *Error) attachContContext(r *Runtime, c Cont) *Error {
	if c == nil {
		return e
	}
	info := c.DebugInfo()
	if info == nil {
		return e
	}
	if info.CurrentLine != 0 {
		e.lineno = int(info.CurrentLine)
	}
	e.source = info.Source
	s, ok := e.message.TryString()
	if ok && e.lineno > 0 {
		src := shortSource(e.source)
		var lineBuf [24]byte
		lineBytes := strconv.AppendInt(lineBuf[:0], int64(e.lineno), 10)
		outLen := len(src) + 1 + len(lineBytes) + 2 + len(s)
		if r != nil {
			r.RequireCPU(uint64(outLen/64) + 1)
			r.RequireBytes(outLen)
		}
		e.message = StringValue(src + ":" + string(lineBytes) + ": " + s)
	}
	return e
}

// Value returns the message of the error (which can be any Lua Value).
func (e *Error) Value() Value {
	if e == nil {
		return NilValue
	}
	return e.message
}

// Handled returns true if the error has been handled (i.e. the message handler
// has processed it).
func (e *Error) Handled() bool {
	return e.handled
}

// Error implements the error interface.
func (e *Error) Error() string {
	s, _ := e.message.ToString()
	return fmt.Sprintf("error: %s", s)
}

// Location returns the source and line where the error originated, if known.
func (e *Error) Location() string {
	if e.source == "" {
		return ""
	}
	if e.lineno > 0 {
		return fmt.Sprintf("%s:%d", shortSource(e.source), e.lineno)
	}
	return shortSource(e.source)
}

// Traceback returns the stack captured when an uncaught error left Lua.
func (e *Error) Traceback() string {
	if e.trace != "" {
		return e.trace
	}
	return e.Location()
}

func (e *Error) captureTraceback(c Cont) {
	if e.trace != "" {
		return
	}
	const maxFrames = 32
	var trace strings.Builder
	for range maxFrames {
		if c == nil {
			break
		}
		if info := c.DebugInfo(); info != nil {
			if trace.Len() > 0 {
				trace.WriteByte('\n')
			}
			trace.WriteString(formatTraceFrame(info))
		}
		c = c.Parent()
	}
	if c != nil {
		trace.WriteString("\n...")
	}
	e.trace = trace.String()
}

func formatTraceFrame(info *DebugInfo) string {
	source := shortSource(info.Source)
	if info.CurrentLine > 0 {
		source = fmt.Sprintf("%s:%d", source, info.CurrentLine)
	}
	return fmt.Sprintf("in function %s (file %s)", info.Name, source)
}

// Traceback produces a traceback string of the continuation, requiring memory
// for the string.
func (r *Runtime) Traceback(pfx string, c Cont) string {
	sb := strings.Builder{}
	needNewline := false
	if len(pfx) > 0 {
		r.RequireBytes(len(pfx))
		sb.WriteString(pfx)
		needNewline = true
	}
	for c != nil {
		info := c.DebugInfo()
		if info != nil {
			if needNewline {
				r.RequireBytes(1)
				sb.WriteByte('\n')
			}
			line := formatTraceFrame(info)
			r.RequireBytes(len(line))
			sb.WriteString(line)
			needNewline = true
		}
		c = c.Parent()
	}
	return sb.String()
}
