package stringlib

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/stringlib/pattern"
)

var errInvalidReplPct = errors.New("invalid use of '%' in replacement string")

const patternCacheCapacity = 32

type patternCacheKey struct {
	pattern  string
	anchored bool
}

type patternCacheEntry struct {
	key patternCacheKey
	pat *pattern.Pattern
	mem uint64
}

type patternCache struct {
	generation uint64
	entries    [patternCacheCapacity]patternCacheEntry
	count      int
	nextSlot   int
	index      map[patternCacheKey]int
}

func newPatternCache(generation uint64) *patternCache {
	return &patternCache{
		generation: generation,
		index:      make(map[patternCacheKey]int, patternCacheCapacity),
	}
}

func (cache *patternCache) clear() {
	clear(cache.entries[:cache.count])
	clear(cache.index)
	cache.count = 0
	cache.nextSlot = 0
}

func (cache *patternCache) get(t *rt.Thread, patternStr string, anchored bool) (*pattern.Pattern, error) {
	if gen := t.ResetGeneration(); gen != cache.generation {
		cache.clear()
		cache.generation = gen
	}
	key := patternCacheKey{pattern: patternStr, anchored: anchored}
	if slot, ok := cache.index[key]; ok {
		t.RequireCPU(1)
		return cache.entries[slot].pat, nil
	}
	pat, patternMem, err := compilePattern(t, patternStr, anchored)
	if err != nil {
		return nil, err
	}
	slot := cache.nextSlot
	if cache.count == patternCacheCapacity {
		evicted := cache.entries[slot]
		delete(cache.index, evicted.key)
		t.ReleaseMem(evicted.mem)
	} else {
		cache.count++
	}
	cache.entries[slot] = patternCacheEntry{
		key: key,
		pat: pat,
		mem: patternMem,
	}
	cache.index[key] = slot
	cache.nextSlot = (slot + 1) % patternCacheCapacity
	return pat, nil
}

func compilePattern(t *rt.Thread, patternStr string, anchored bool) (*pattern.Pattern, uint64, error) {
	t.RequireCPU(uint64(len(patternStr) + 1))
	if anchored {
		return pattern.NewWithMemory(patternStr, t.RequireBytes, t.ReleaseMem)
	}
	return pattern.NewUnanchoredWithMemory(patternStr, t.RequireBytes, t.ReleaseMem)
}

func (cache *patternCache) find(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var (
		s, patternStr string
		init          int64 = 1
		plain         bool
	)
	err := c.CheckNArgs(2)
	if err == nil {
		s, err = c.StringArg(0)
	}
	if err == nil {
		patternStr, err = c.StringArg(1)
	}
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		init, err = intArg(t, c, 2)
	}
	if err == nil && c.NArgs() >= 4 {
		plain = rt.Truth(c.Arg(3))
	}
	if err != nil {
		return nil, err
	}
	si := max(luastrings.StringNormPos(s, rt.ClampToInt(init))-1, 0)
	next := c.Next()
	switch {
	case si > len(s):
		t.Push1(next, rt.NilValue)
	case plain || len(patternStr) == 0:
		// strings.Index is linear.
		t.RequireCPU(uint64(len(s)-si) + 1)
		i := strings.Index(s[si:], patternStr)
		if i == -1 {
			t.Push1(next, rt.NilValue)
		} else {
			t.Push1(next, rt.IntValue(int64(si+i+1)))
			t.Push1(next, rt.IntValue(int64(si+i+len(patternStr))))
		}
	default:
		pat, err := cache.get(t, patternStr, true)
		if err != nil {
			return nil, err
		}
		captures, usedCPU, matchErr := pat.MatchFromStart(s, si, t.UnusedCPU())
		t.RequireCPU(usedCPU)
		if matchErr != nil {
			return nil, matchErr
		}
		if len(captures) == 0 {
			t.Push1(next, rt.NilValue)
		} else {
			first := captures[0]
			t.Push1(next, rt.IntValue(int64(first.Start()+1)))
			t.Push1(next, rt.IntValue(int64(first.End())))
			pushExtraCaptures(t.Runtime, captures, s, next)
		}
	}
	return next, nil
}

func (cache *patternCache) match(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var (
		s, patternStr string
		init          int64 = 1
	)
	err := c.CheckNArgs(2)
	if err == nil {
		s, err = c.StringArg(0)
	}
	if err == nil {
		patternStr, err = c.StringArg(1)
	}
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		init, err = intArg(t, c, 2)
	}
	if err != nil {
		return nil, err
	}
	si := max(luastrings.StringNormPos(s, rt.ClampToInt(init))-1, 0)
	next := c.Next()
	if si > len(s) {
		t.Push1(next, rt.NilValue)
		return next, nil
	}
	pat, patternErr := cache.get(t, patternStr, true)
	if patternErr != nil {
		return nil, patternErr
	}
	captures, usedCPU, matchErr := pat.MatchFromStart(s, si, t.UnusedCPU())
	t.RequireCPU(usedCPU)
	if matchErr != nil {
		return nil, matchErr
	}
	pushCaptures(t.Runtime, captures, s, next)
	return next, nil
}

func pushCaptures(r *rt.Runtime, captures []pattern.Capture, s string, next rt.Cont) {
	switch len(captures) {
	case 0:
		r.Push1(next, rt.NilValue)
	case 1:
		c := captures[0]
		r.RequireBytes(c.End() - c.Start())
		r.Push1(next, rt.StringValue(s[c.Start():c.End()]))
	default:
		pushExtraCaptures(r, captures, s, next)
	}
}

func pushExtraCaptures(r *rt.Runtime, captures []pattern.Capture, s string, next rt.Cont) {
	if len(captures) < 2 {
		return
	}
	for _, c := range captures[1:] {
		r.Push1(next, captureValue(r, c, s))
	}
}

func captureValue(r *rt.Runtime, c pattern.Capture, s string) rt.Value {
	if c.IsEmpty() {
		return rt.IntValue(int64(c.Start() + 1))
	}
	r.RequireBytes(c.End() - c.Start())
	return rt.StringValue(s[c.Start():c.End()])
}

func (cache *patternCache) gmatch(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var (
		s, patternStr string
		err                 = c.CheckNArgs(2)
		init          int64 = 1
	)
	if err == nil {
		s, err = c.StringArg(0)
	}
	if err == nil {
		patternStr, err = c.StringArg(1)
	}
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		init, err = intArg(t, c, 2)
	}
	if err != nil {
		return nil, err
	}
	// In Lua 5.5, a leading '^' in string.gmatch is a literal character, not an anchor.
	pat, patternErr := cache.get(t, patternStr, false)
	if patternErr != nil {
		return nil, patternErr
	}
	si := max(luastrings.StringNormPos(s, rt.ClampToInt(init))-1, 0)
	allowEmpty := true
	var iterator = func(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
		t.RequireCPU(1)
		next := c.Next()
		var (
			scratch  [4]pattern.Capture // Whole match and up to three explicit captures.
			captures []pattern.Capture
			usedCPU  uint64
			matchErr error
		)
		for {
			captures, usedCPU, matchErr = pat.MatchInto(s, si, t.UnusedCPU(), scratch[:])
			t.RequireCPU(usedCPU)
			if matchErr != nil {
				return nil, matchErr
			}
			if len(captures) == 0 {
				return next, nil
			}
			gc := captures[0]
			start, end := gc.Start(), gc.End()
			if allowEmpty || start != si || end != si {
				allowEmpty = start >= end
				if allowEmpty {
					si = start + 1
				} else {
					si = end
				}
				break
			}
			si++
			allowEmpty = true
		}
		pushCaptures(t.Runtime, captures, s, next)
		return next, nil
	}
	iterGof := t.NewGoFunction(iterator, "gmatchiterator", 0, false, rt.NoYieldAcross)
	iterGof.SolemnlyDeclareCompliance(rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe)
	return c.PushingNext(t.Runtime, rt.FunctionValue(iterGof)), nil
}

func writeGsubReplacement(t *rt.Thread, out *strings.Builder, replacementString, s string, captures []pattern.Capture) (uint64, error) {
	t.RequireCPU(uint64(len(replacementString)/16 + 1))
	if strings.IndexByte(replacementString, '%') == -1 {
		mem := t.RequireBytes(len(replacementString))
		out.WriteString(replacementString)
		return mem, nil
	}

	var (
		chargedMem uint64
		lastCopied int
		maxIndex   = len(captures) - 1
	)
	if len(captures) == 1 {
		maxIndex = 1
	}

	for i := 0; i < len(replacementString); i++ {
		if replacementString[i] != '%' {
			continue
		}
		if i+1 >= len(replacementString) {
			t.ReleaseMem(chargedMem)
			return 0, errInvalidReplPct
		}
		if i > lastCopied {
			chargedMem += t.RequireBytes(i - lastCopied)
			out.WriteString(replacementString[lastCopied:i])
		}
		i++
		b := replacementString[i]
		switch {
		case b == '%':
			chargedMem += t.RequireBytes(1)
			out.WriteByte('%')
		case b >= '0' && b <= '9':
			index := int(b - '0')
			if index > maxIndex {
				t.ReleaseMem(chargedMem)
				return 0, pattern.ErrInvalidCaptureIdx(index)
			}
			captureIndex := index
			if len(captures) == 1 && index == 1 {
				captureIndex = 0
			}
			capture := captures[captureIndex]
			if capture.IsEmpty() {
				positionStr := strconv.FormatInt(int64(capture.Start()+1), 10)
				chargedMem += t.RequireBytes(len(positionStr))
				out.WriteString(positionStr)
			} else {
				captureStr := s[capture.Start():capture.End()]
				t.RequireCPU(uint64(len(captureStr)/16 + 1))
				chargedMem += t.RequireBytes(len(captureStr))
				out.WriteString(captureStr)
			}
		default:
			t.ReleaseMem(chargedMem)
			return 0, errInvalidReplPct
		}
		lastCopied = i + 1
	}
	if lastCopied < len(replacementString) {
		chargedMem += t.RequireBytes(len(replacementString) - lastCopied)
		out.WriteString(replacementString[lastCopied:])
	}
	return chargedMem, nil
}

func (cache *patternCache) gsub(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var (
		s, patternStr   string
		maxReplacements int64
		hasLimit        bool
		replacement     rt.Value
	)
	err := c.CheckNArgs(3)
	if err == nil {
		s, err = c.StringArg(0)
	}
	if err == nil {
		patternStr, err = c.StringArg(1)
	}
	if err == nil && c.NArgs() >= 4 && !c.Arg(3).IsNil() {
		hasLimit = true
		maxReplacements, err = intArg(t, c, 3)
	}
	if err != nil {
		return nil, err
	}
	replacement = c.Arg(2)
	pat, patternErr := cache.get(t, patternStr, true)
	if patternErr != nil {
		return nil, patternErr
	}

	var (
		replacementString string
		isStringRepl      bool
		// replacementFunc computes the substitution string for table/callable
		// replacements, charges its memory, and reports whether the original
		// matched substring should be kept.
		replacementFunc func([]pattern.Capture) (string, uint64, bool, error)
	)

	if str, ok := replacement.ToString(); ok {
		replacementString = str
		isStringRepl = true
	} else if replacementTable, ok := replacement.TryTable(); ok {
		replacementFunc = func(captures []pattern.Capture) (string, uint64, bool, error) {
			gc := captures[0]
			i := 0
			if len(captures) >= 2 {
				i = 1
			}
			val, err := rt.Index(t, rt.TableValue(replacementTable), captureValue(t.Runtime, captures[i], s))
			if err != nil {
				return "", 0, false, err
			}
			return subToString(t.Runtime, s[gc.Start():gc.End()], val)
		}
	} else if replacementCallable, ok := replacement.TryCallable(); ok {
		term := rt.NewTerminationWith(c, 1, false)
		replacementFunc = func(captures []pattern.Capture) (string, uint64, bool, error) {
			term.Reset()
			cont := replacementCallable.Continuation(t, term)
			gc := captures[0]
			i := 0
			if len(captures) >= 2 {
				i = 1
			}
			for _, capture := range captures[i:] {
				t.Push1(cont, captureValue(t.Runtime, capture, s))
			}
			err := t.RunContinuation(cont)
			if err != nil {
				return "", 0, false, err
			}
			return subToString(t.Runtime, s[gc.Start():gc.End()], term.Get(0))
		}
	} else {
		return nil, errors.New("#3 must be a string, table or function")
	}

	var (
		si         int
		sj         int
		sb         strings.Builder
		builderMem uint64
		matchCount int64
		modified   bool
		allowEmpty = true
		captures   []pattern.Capture
		anchored   = pat.HasStartAnchor()
	)
	for !hasLimit || matchCount < maxReplacements {
		var (
			usedCPU  uint64
			matchErr error
		)
		if anchored {
			captures, usedCPU, matchErr = pat.MatchFromStart(s, si, t.UnusedCPU())
		} else {
			captures, usedCPU, matchErr = pat.MatchInto(s, si, t.UnusedCPU(), captures)
		}
		t.RequireCPU(usedCPU)
		if matchErr != nil {
			t.ReleaseMem(builderMem)
			return nil, matchErr
		}
		if len(captures) == 0 {
			break
		}
		gc := captures[0]
		start, end := gc.Start(), gc.End()
		if allowEmpty || start != si || end != si {
			matchCount++
			if isStringRepl {
				if start > sj {
					builderMem += t.RequireBytes(start - sj)
					_, _ = sb.WriteString(s[sj:start])
				}
				subMem, replErr := writeGsubReplacement(t, &sb, replacementString, s, captures)
				if replErr != nil {
					t.ReleaseMem(builderMem)
					return nil, replErr
				}
				builderMem += subMem
				sj = end
				modified = true
			} else {
				sub, subMem, same, replErr := replacementFunc(captures)
				if replErr != nil {
					t.ReleaseMem(builderMem)
					return nil, replErr
				}
				if !same {
					builderMem += subMem
					builderMem += t.RequireBytes(start - sj)
					_, _ = sb.WriteString(s[sj:start])
					_, _ = sb.WriteString(sub)
					sj = end
					modified = true
				}
			}
		}
		if anchored {
			break
		}
		allowEmpty = start >= end
		if allowEmpty {
			si = start + 1
		} else {
			si = end
		}
	}

	var result rt.Value
	if !modified {
		if c.Arg(0).Type() == rt.StringType {
			result = c.Arg(0)
		} else {
			t.RequireBytes(len(s))
			result = rt.StringValue(s)
		}
	} else {
		if sj < len(s) {
			t.RequireBytes(len(s) - sj)
			_, _ = sb.WriteString(s[sj:])
		}
		result = rt.StringValue(sb.String())
	}
	next := c.Next()
	t.Push1(next, result)
	t.Push1(next, rt.IntValue(matchCount))
	return next, nil
}

func subToString(r *rt.Runtime, key string, val rt.Value) (string, uint64, bool, error) {
	if !rt.Truth(val) {
		return key, 0, true, nil
	}
	res, ok := val.ToString()
	if ok {
		mem := r.RequireBytes(len(res))
		return res, mem, false, nil
	}
	return "", 0, false, fmt.Errorf("invalid replacement value (a %s)", val.TypeName())
}
