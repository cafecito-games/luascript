package pattern

import (
	"errors"
	"fmt"
	"slices"
	"unsafe"
)

const maxPatternSize = 10000

type patternBuilder struct {
	items                   []patternItem
	ciMax                   uint64
	cStack                  []uint64
	ptn                     string
	i                       int
	allowStartAnchor        bool
	anchorLeft, anchorRight bool
	requireBytes            func(int) uint64
	releaseMem              func(uint64)
	chargedMem              uint64
}

func (pb *patternBuilder) charge(bytes int) {
	if pb.requireBytes != nil && bytes > 0 {
		pb.chargedMem += pb.requireBytes(bytes)
	}
}

func (pb *patternBuilder) release(bytes uint64) {
	if pb.releaseMem != nil && bytes > 0 {
		pb.releaseMem(bytes)
		pb.chargedMem -= bytes
	}
}

func (pb *patternBuilder) releaseAll() {
	if pb.releaseMem != nil && pb.chargedMem > 0 {
		pb.releaseMem(pb.chargedMem)
		pb.chargedMem = 0
	}
}

func (pb *patternBuilder) getPattern() (*Pattern, uint64, error) {
	pb.charge(int(unsafe.Sizeof(Pattern{})))
	sz := 0
	for pb.i < len(pb.ptn) {
		sz++
		if sz > maxPatternSize {
			pb.releaseAll()
			return nil, 0, errPatternTooComplex
		}
		err := pb.getPatternItem()
		if err != nil {
			pb.releaseAll()
			return nil, 0, err
		}
	}
	if len(pb.cStack) != 0 {
		pb.releaseAll()
		return nil, 0, errUnfinishedCapture
	}
	return &Pattern{
		items:        pb.items,
		captureCount: int(pb.ciMax),
		startAnchor:  pb.anchorLeft,
		endAnchor:    pb.anchorRight,
	}, pb.chargedMem, nil
}

func (pb *patternBuilder) next() (byte, error) {
	if pb.i >= len(pb.ptn) {
		return 0, errInvalidPattern
	}
	b := pb.ptn[pb.i]
	pb.i++
	return b, nil
}

func (pb *patternBuilder) back() {
	pb.i--
}

func (pb *patternBuilder) emit(item patternItem) {
	if len(pb.items) == cap(pb.items) {
		oldCap := cap(pb.items)
		newCap := min(max(oldCap*2, 8), maxPatternSize)
		oldBytes := oldCap * int(unsafe.Sizeof(patternItem{}))
		newBytes := newCap * int(unsafe.Sizeof(patternItem{}))
		pb.charge(newBytes)
		grown := make([]patternItem, len(pb.items), newCap)
		copy(grown, pb.items)
		pb.items = grown
		pb.release(uint64(oldBytes))
	}
	pb.items = append(pb.items, item)
}

func (pb *patternBuilder) getPatternItem() error {
	b, err := pb.next()
	if err != nil {
		return err
	}
	var s byteSet
	switch b {
	case '^':
		if pb.allowStartAnchor && pb.i == 1 {
			pb.anchorLeft = true
			return nil
		}
		pb.back()
		s, err = pb.getCharClass()
	case '$':
		if pb.i == len(pb.ptn) {
			pb.anchorRight = true
			return nil
		}
		pb.back()
		s, err = pb.getCharClass()
	case '(':
		pb.ciMax++
		if pb.ciMax > MaxCaptures {
			return errTooManyCaptures
		}
		b, err = pb.next()
		if err != nil {
			return err
		}
		if b != ')' {
			// Special case: empty capture will generate a position. So we only
			// emit a ptnStartCapture and skip the ptnEndCapture.  The pattern
			// matcher will then create a capture whose end is -1.
			pb.back()
			pb.cStack = append(pb.cStack, pb.ciMax)
		}
		pb.emit(patternItem{byteSet{pb.ciMax}, ptnStartCapture})
		return nil
	case ')':
		i := len(pb.cStack) - 1
		if i < 0 {
			return errInvalidPatternCapture
		}
		pb.emit(patternItem{byteSet{pb.cStack[i]}, ptnEndCapture})
		pb.cStack = pb.cStack[:i]
		return nil
	case '%':
		c, err := pb.next()
		if err != nil {
			return err
		}
		switch {
		case c == 'f':
			nextByte, err := pb.next()
			if err != nil || nextByte != '[' {
				return errors.New("missing '[' after '%f' in pattern")
			}
			s, err := pb.getUnion()
			if err == nil {
				pb.emit(patternItem{s, ptnFrontier})
			}
			return err
		case c == 'b':
			op, err := pb.next()
			if err != nil {
				return err
			}
			cl, err := pb.next()
			if err != nil {
				return err
			}
			// The doc says op and cl must be different, but the 5.3.4
			// implementation allows them to be equal.
			// if op == cl {
			// 	return errInvalidPattern
			// }
			pb.emit(patternItem{[4]uint64{uint64(op), uint64(cl)}, ptnBalanced})
			return nil
		case c >= '1' && c <= '9':
			ci := uint64(c - '0')
			if !pb.checkCapture(ci) {
				return ErrInvalidCaptureIdx(int(ci))
			}
			pb.emit(patternItem{[4]uint64{ci}, ptnCapture})
			return nil
		default:
			s, err = getCharRange(c)
			if err != nil {
				return err
			}
		}
	default:
		pb.back()
		s, err = pb.getCharClass()
	}
	if err != nil {
		return err
	}
	b, err = pb.next()
	ptnType := ptnOnce
	if err == nil {
		switch b {
		case '*':
			ptnType = ptnGreedyRepeat
		case '+':
			ptnType = ptnGreedyRepeatOnce
		case '-':
			ptnType = ptnRepeat
		case '?':
			ptnType = ptnOptional
		default:
			pb.back()
		}
	}
	pb.emit(patternItem{s, ptnType})
	return nil
}

func (pb *patternBuilder) checkCapture(ci uint64) bool {
	if ci == 0 || ci > pb.ciMax {
		return false
	}
	return !slices.Contains(pb.cStack, ci)
}

func (pb *patternBuilder) getCharClass() (byteSet, error) {
	b, err := pb.next()
	if err != nil {
		return byteSet{}, err
	}
	switch b {
	case '.':
		return fullSet, nil
	case '%':
		b, err := pb.next()
		if err != nil {
			return byteSet{}, err
		}
		return getCharRange(b)
	case '[':
		return pb.getUnion()
	default:
		s := byteSet{}
		s.add(b)
		return s, nil
	}
}

func (pb *patternBuilder) getUnion() (byteSet, error) {
	var s byteSet
	if pb.i >= len(pb.ptn) {
		return s, errInvalidPattern
	}
	neg := false
	if pb.ptn[pb.i] == '^' {
		neg = true
		pb.i++
	}
	start := pb.i
	end := start
	for {
		if end >= len(pb.ptn) {
			return byteSet{}, errInvalidPattern
		}
		if pb.ptn[end] == '%' && end+1 < len(pb.ptn) {
			end += 2
		} else {
			end++
		}
		if end >= len(pb.ptn) {
			return byteSet{}, errInvalidPattern
		}
		if pb.ptn[end] == ']' {
			break
		}
	}
	pb.i = end + 1

	unionItems := 0
	for pos := start; pos < end; {
		unionItems++
		if unionItems > maxPatternSize*2 {
			return byteSet{}, errPatternTooComplex
		}
		b := pb.ptn[pos]
		if b == '%' {
			r, err := getCharRange(pb.ptn[pos+1])
			if err != nil {
				return byteSet{}, err
			}
			s.merge(r)
			pos += 2
		} else if pos+2 < end && pb.ptn[pos+1] == '-' {
			s.merge(byteRange(b, pb.ptn[pos+2]))
			pos += 3
		} else {
			s.add(b)
			pos++
		}
	}
	if neg {
		s.complement()
	}
	return s, nil
}

func getCharRange(c byte) (byteSet, error) {
	s, ok := namedByteSet[c]
	if !ok {
		switch {
		case c == '0':
			return s, ErrInvalidCaptureIdx(0)
		case (c >= '1' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
			return s, ErrInvalidPct
		default:
			s.add(c)
		}
	}
	return s, nil
}

var ErrInvalidPct = errors.New("invalid use of '%'")

func ErrInvalidCaptureIdx(i int) error {
	return fmt.Errorf("invalid capture index %%%d", i)
}
