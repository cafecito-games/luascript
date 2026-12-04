package base

import (
	"errors"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func isLuaSpace(b byte) bool {
	return b == ' ' || b == '\f' || b == '\n' || b == '\r' || b == '\t' || b == '\v'
}

func trimLuaSpace(s string) string {
	start := 0
	for start < len(s) && isLuaSpace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isLuaSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func tonumber(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	next := c.Next()
	input := c.Arg(0)
	if c.NArgs() == 1 || c.Arg(1).IsNil() {
		if s, ok := input.TryString(); ok {
			t.RequireCPU(uint64(len(s)/16 + 1))
			trimmed := trimLuaSpace(s)
			if len(trimmed) == 0 || trimmed[0] >= 0x80 || trimmed[len(trimmed)-1] >= 0x80 {
				t.Push1(next, rt.NilValue)
				return next, nil
			}
			if len(trimmed) != len(s) {
				input = rt.StringValue(trimmed)
			}
		}
		converted, numberType := rt.ToNumberValue(input)
		if numberType != rt.NaN {
			t.Push1(next, converted)
		} else {
			t.Push1(next, rt.NilValue)
		}
		return next, nil
	}
	if baseString, ok := c.Arg(1).TryString(); ok {
		t.RequireCPU(uint64(len(baseString)/64 + 1))
	}
	base, err := c.IntArg(1)
	if err != nil {
		return nil, err
	}
	if base < 2 || base > 36 {
		return nil, errors.New("#2 out of range")
	}
	s, ok := input.TryString()
	if !ok {
		return nil, errors.New("#1 must be a string")
	}
	t.RequireCPU(uint64(len(s)/8 + 1))
	digits := trimLuaSpace(s)
	if len(digits) == 0 {
		t.Push1(next, rt.NilValue)
		return next, nil
	}
	var number int64
	var sign int64 = 1
	if digits[0] == '-' || digits[0] == '+' {
		if digits[0] == '-' {
			sign = -1
		}
		digits = digits[1:]
		if len(digits) == 0 {
			t.Push1(next, rt.NilValue)
			return next, nil
		}
	}
	for index := 0; index < len(digits); index++ {
		digit := digits[index]
		var digitValue int64
		switch {
		case '0' <= digit && digit <= '9':
			digitValue = int64(digit - '0')
		case 'a' <= digit && digit <= 'z':
			digitValue = int64(digit - 'a' + 10)
		case 'A' <= digit && digit <= 'Z':
			digitValue = int64(digit - 'A' + 10)
		default:
			t.Push1(next, rt.NilValue)
			return next, nil
		}
		if digitValue >= base {
			t.Push1(next, rt.NilValue)
			return next, nil
		}
		number = number*base + digitValue
	}
	t.Push1(next, rt.IntValue(sign*number))
	return next, nil
}
