package pattern

import "errors"

type patternMatcher struct {
	Pattern
	s               string // string to match
	captures        [MaxCaptures + 1]Capture
	si              int // current index in s (string to match)
	ci              int
	pi              int // current index in pattern
	trackbackInline [8]trackback
	trackbackCount  int
	trackbacks      []trackback

	budget uint64
	used   uint64
}

type trackback struct {
	si, ci, pi int
	siMin      int
}

func (m *patternMatcher) reset(si int) {
	m.trackbackCount = 0
	m.trackbacks = m.trackbacks[:0]
	m.si = si
	m.ci = 0
	m.pi = 0
}

func (m *patternMatcher) find() (bool, error) {
	for si := m.si; si <= len(m.s); si++ {
		if err := m.consumeBudget(); err != nil {
			return false, err
		}
		m.reset(si)
		matched, err := m.matchToEnd()
		if err != nil {
			return false, err
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func (m *patternMatcher) findFromStart() (bool, error) {
	if m.startAnchor {
		if err := m.consumeBudget(); err != nil {
			return false, err
		}
		return m.matchToEnd()
	}
	return m.find()
}

func (m *patternMatcher) matchToEnd() (bool, error) {
	m.captures[0].start = m.si
	for {
		if err := m.match(); err != nil {
			return false, err
		}
		if m.si == -1 {
			return false, nil
		}
		if !m.endAnchor || m.si == len(m.s) {
			m.captures[0].end = m.si
			return true, nil
		}
		if err := m.trackback(); err != nil {
			return false, err
		}
	}
}

func (m *patternMatcher) match() error {
	for m.pi < len(m.items) {
		if err := m.consumeBudget(); err != nil {
			return err
		}
		switch item := &m.items[m.pi]; item.ptnType {
		case ptnOnce:
			matched, err := m.matchNext(&item.bytes)
			if err != nil {
				return err
			}
			if !matched {
				if err := m.trackback(); err != nil {
					return err
				}
			} else {
				m.pi++
			}
		case ptnGreedyRepeat:
			si := m.si
			for {
				matched, err := m.matchNext(&item.bytes)
				if err != nil {
					return err
				}
				if !matched {
					break
				}
			}
			m.pi++
			if si < m.si {
				if err := m.addTrackback(m.si-1, si); err != nil {
					return err
				}
			}
		case ptnGreedyRepeatOnce:
			matched, err := m.matchNext(&item.bytes)
			if err != nil {
				return err
			}
			if !matched {
				if err := m.trackback(); err != nil {
					return err
				}
			} else {
				si := m.si
				for {
					more, err := m.matchNext(&item.bytes)
					if err != nil {
						return err
					}
					if !more {
						break
					}
				}
				m.pi++
				if si < m.si {
					if err := m.addTrackback(m.si-1, si); err != nil {
						return err
					}
				}
			}
		case ptnRepeat:
			matched, err := m.matchNext(&item.bytes)
			if err != nil {
				return err
			}
			if matched {
				if err := m.addTrackback(m.si, m.si); err != nil {
					return err
				}
				m.si--
			}
			m.pi++
		case ptnOptional:
			si := m.si
			m.pi++
			matched, err := m.matchNext(&item.bytes)
			if err != nil {
				return err
			}
			if matched {
				if err := m.addTrackback(si, si); err != nil {
					return err
				}
			}
		case ptnCapture:
			c := m.captures[item.bytes[0]]
			if c.end < c.start {
				if err := m.trackback(); err != nil {
					return err
				}
				continue
			}
			captureLen := c.end - c.start
			if captureLen > 16 {
				if err := m.consumeBudgetN(uint64(captureLen / 16)); err != nil {
					return err
				}
			}
			end := m.si + captureLen
			if end <= len(m.s) && m.s[c.start:c.end] == m.s[m.si:end] {
				m.si = end
				m.pi++
			} else {
				if err := m.trackback(); err != nil {
					return err
				}
			}
		case ptnBalanced:
			op := byte(item.bytes[0])
			b, ok, err := m.getNext()
			if err != nil {
				return err
			}
			if !ok || b != op {
				if err := m.trackback(); err != nil {
					return err
				}
			} else {
				cl := byte(item.bytes[1])
				depth := 1
			BLoop:
				for {
					b, ok, err := m.getNext()
					if err != nil {
						return err
					}
					if !ok {
						if err := m.trackback(); err != nil {
							return err
						}
						break BLoop
					}
					switch b {
					case cl:
						depth--
						if depth == 0 {
							m.pi++
							break BLoop
						}
					case op:
						depth++
					}
				}
			}
		case ptnFrontier:
			var p, n byte
			if m.si > 0 {
				p = m.s[m.si-1]
			}
			if m.si < len(m.s) {
				n = m.s[m.si]
			}
			s := &item.bytes
			if s.contains(p) || !s.contains(n) {
				if err := m.trackback(); err != nil {
					return err
				}
			} else {
				m.pi++
			}
		case ptnStartCapture:
			// The end of the capture is set to -1. If this is an empty
			// capture, no ptnEndCapture item was emitted so the end will remain
			// -1.
			m.captures[item.bytes[0]] = Capture{m.si, -1}
			m.pi++
		case ptnEndCapture:
			m.captures[item.bytes[0]].end = m.si
			m.pi++
		default:
			panic("???")
		}
	}
	return nil
}

func (m *patternMatcher) matchNext(s *byteSet) (bool, error) {
	match := m.si < len(m.s) && s.contains(m.s[m.si])
	if match {
		m.si++
		if err := m.consumeBudget(); err != nil {
			return false, err
		}
	}
	return match, nil
}

func (m *patternMatcher) getNext() (b byte, ok bool, err error) {
	ok = m.si < len(m.s)
	if ok {
		b = m.s[m.si]
		m.si++
		if err = m.consumeBudget(); err != nil {
			return 0, false, err
		}
	}
	return b, ok, nil
}

const maxTrackbacks = 1024

func (m *patternMatcher) trackback() error {
	if err := m.consumeBudget(); err != nil {
		return err
	}
	if m.trackbackCount == 0 {
		m.pi = len(m.items)
		m.si = -1
		return nil
	}
	i := m.trackbackCount - 1
	var t *trackback
	if i < len(m.trackbackInline) {
		t = &m.trackbackInline[i]
	} else {
		t = &m.trackbacks[i-len(m.trackbackInline)]
	}
	m.si = t.si
	m.pi = t.pi
	m.ci = t.ci
	if t.si > t.siMin {
		t.si--
	} else {
		m.trackbackCount = i
		if i >= len(m.trackbackInline) {
			m.trackbacks = m.trackbacks[:i-len(m.trackbackInline)]
		}
	}
	return nil
}

func (m *patternMatcher) addTrackback(si, siMin int) error {
	if m.trackbackCount >= maxTrackbacks {
		return errPatternTooComplex
	}
	entry := trackback{si, m.ci, m.pi, siMin}
	if m.trackbackCount < len(m.trackbackInline) {
		m.trackbackInline[m.trackbackCount] = entry
	} else {
		m.trackbacks = append(m.trackbacks, entry)
	}
	m.trackbackCount++
	return nil
}

func (m *patternMatcher) consumeBudget() error {
	m.used++
	if m.budget > 0 && m.used >= m.budget {
		return errBudgetConsumed
	}
	return nil
}

func (m *patternMatcher) consumeBudgetN(n uint64) error {
	if n == 0 {
		return nil
	}
	if m.used+n < m.used {
		m.used = ^uint64(0)
	} else {
		m.used += n
	}
	if m.budget > 0 && m.used >= m.budget {
		return errBudgetConsumed
	}
	return nil
}

func (m *patternMatcher) errorUsed(budget uint64, err error) uint64 {
	used := m.used
	if errors.Is(err, errBudgetConsumed) && budget > 0 && used < budget {
		return budget
	}
	return used
}

func (m *patternMatcher) publicError(err error) error {
	if errors.Is(err, errBudgetConsumed) {
		return nil
	}
	return err
}

var errBudgetConsumed = errors.New("budget consumed")
