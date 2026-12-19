package pattern

import (
	"errors"
	"unsafe"
)

// MaxCaptures is the maximum number of captures allowed in a Lua pattern (LUA_MAXCAPTURES).
const MaxCaptures = 32

// A Pattern is a data structure able to interpret a Lua "pattern" (see e.g.
// https://www.lua.org/manual/5.5/manual.html#6.5.1).
type Pattern struct {
	items                  []patternItem
	captureCount           int
	startAnchor, endAnchor bool
}

// New returns a new Pattern built from the given string (or an error if it is
// not a valid pattern string). A leading '^' is interpreted as a start anchor.
func New(ptn string) (*Pattern, error) {
	pat, _, err := NewWithMemory(ptn, nil, nil)
	return pat, err
}

// NewWithMemory compiles ptn while charging memory incrementally before slice
// growth and releasing any charged memory if compilation fails.
func NewWithMemory(ptn string, requireBytes func(int) uint64, releaseMem func(uint64)) (*Pattern, uint64, error) {
	pb := &patternBuilder{
		ptn:              ptn,
		allowStartAnchor: true,
		requireBytes:     requireBytes,
		releaseMem:       releaseMem,
	}
	return pb.getPattern()
}

// NewUnanchored returns a new Pattern where a leading '^' is treated as a
// literal character rather than a start anchor (as required by string.gmatch).
func NewUnanchored(ptn string) (*Pattern, error) {
	pat, _, err := NewUnanchoredWithMemory(ptn, nil, nil)
	return pat, err
}

// NewUnanchoredWithMemory compiles an unanchored pattern while charging memory
// incrementally before slice growth and releasing any charged memory on error.
func NewUnanchoredWithMemory(ptn string, requireBytes func(int) uint64, releaseMem func(uint64)) (*Pattern, uint64, error) {
	pb := &patternBuilder{
		ptn:              ptn,
		allowStartAnchor: false,
		requireBytes:     requireBytes,
		releaseMem:       releaseMem,
	}
	return pb.getPattern()
}

// HasStartAnchor reports whether the pattern is anchored to the start of the
// subject string with a leading '^'.
func (p *Pattern) HasStartAnchor() bool {
	return p.startAnchor
}

// MemSize returns the approximate heap memory size of the compiled pattern in bytes.
func (p *Pattern) MemSize() int {
	return int(unsafe.Sizeof(*p)) + cap(p.items)*int(unsafe.Sizeof(patternItem{}))
}

// MatchFromStart returns a slice of Capture instances that match the given
// string, starting from the `init` index. If the pattern is start-anchored, it
// only attempts a match at `init`.
func (p *Pattern) MatchFromStart(s string, init int, budget uint64) ([]Capture, uint64, error) {
	matcher := patternMatcher{
		Pattern: *p,
		s:       s,
		si:      init,
		budget:  budget,
	}
	matched, err := matcher.findFromStart()
	if err != nil {
		return nil, matcher.errorUsed(budget, err), matcher.publicError(err)
	}
	if !matched {
		return nil, matcher.used, nil
	}
	captures := make([]Capture, matcher.captureCount+1)
	copy(captures, matcher.captures[:matcher.captureCount+1])
	return captures, matcher.used, nil
}

// Match returns a slice of Capture instances that match the given
// string, scanning forward from the `init` index.
func (p *Pattern) Match(s string, init int, budget uint64) ([]Capture, uint64, error) {
	return p.MatchInto(s, init, budget, nil)
}

// MatchInto is like Match but reuses dst's backing array when it fits.
// The returned captures may be overwritten on the next use of dst.
func (p *Pattern) MatchInto(s string, init int, budget uint64, dst []Capture) ([]Capture, uint64, error) {
	matcher := patternMatcher{
		Pattern: *p,
		s:       s,
		si:      init,
		budget:  budget,
	}
	matched, err := matcher.find()
	if err != nil {
		return nil, matcher.errorUsed(budget, err), matcher.publicError(err)
	}
	if !matched {
		return nil, matcher.used, nil
	}
	n := matcher.captureCount + 1
	if cap(dst) < n {
		dst = make([]Capture, n)
	}
	captures := dst[:n]
	copy(captures, matcher.captures[:n])
	return captures, matcher.used, nil
}

// A Capture represents a matching substring.
type Capture struct {
	start, end int
}

// Start index of the capture.
func (c Capture) Start() int {
	return c.start
}

// End index of the capture.
func (c Capture) End() int {
	return c.end
}

// IsEmpty is true if the Capture is an empty position capture.
func (c Capture) IsEmpty() bool {
	return c.end == -1
}

type patternItemType byte

const (
	ptnOnce patternItemType = iota
	ptnGreedyRepeat
	ptnGreedyRepeatOnce
	ptnRepeat
	ptnOptional
	ptnCapture
	ptnBalanced
	ptnFrontier
	ptnStartCapture
	ptnEndCapture
)

type patternItem struct {
	bytes   byteSet
	ptnType patternItemType
}

var errInvalidPattern = errors.New("malformed pattern")
var errUnfinishedCapture = errors.New("unfinished capture")
var errInvalidPatternCapture = errors.New("invalid pattern capture")
var errPatternTooComplex = errors.New("pattern too complex")
var errTooManyCaptures = errors.New("too many captures")
