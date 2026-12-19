package stringlib

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/base"
)

func format(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	f, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	s, err := Format(t, f, c.Etc())
	if err != nil {
		return nil, err
	}
	t.RequireBytes(len(s))
	return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
}

const maxFormatSpecLen = 32

var (
	errNotEnoughValues = errors.New("not enough values for format string")
	errInvalidFormat   = errors.New("invalid format string")
)

// Format implements Lua's string.format().
//
// It parses printf directives strictly according to [flags][width][.precision]specifier,
// validates modifiers per specifier, and formats each directive into the output buffer.
//
// It temporarily requires the memory needed while assembling the formatted string and
// releases it before returning, so callers must charge the returned string length.
func Format(t *rt.Thread, format string, values []rt.Value) (string, error) {
	var tmpMem uint64
	defer func() { t.ReleaseMem(tmpMem) }()

	t.RequireCPU(uint64(len(format) + 1))

	var out strings.Builder
	argIndex := 0
	literalStart := 0

	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		var prefix string
		if i > literalStart {
			tmpMem += t.RequireBytes(i - literalStart)
			// Charge the literal immediately. For a leading literal followed
			// by a plain decimal, wait for the digits before sizing the buffer.
			if literalStart == 0 && i+1 < len(format) && (format[i+1] == 'd' || format[i+1] == 'i' || format[i+1] == 'u') {
				prefix = format[:i]
			} else {
				out.WriteString(format[literalStart:i])
			}
		}

		specStart := i
		i++
		if i >= len(format) {
			return "", errInvalidFormat
		}
		if format[i] == '%' {
			tmpMem += t.RequireBytes(1)
			out.WriteByte('%')
			literalStart = i + 1
			continue
		}

		var (
			flagMinus  bool
			flagPlus   bool
			flagSpace  bool
			flagHash   bool
			flagZero   bool
			flagCount  int
			hasWidth   bool
			width      int
			widthCount int
			hasPrec    bool
			precision  int
			precCount  int
		)

		for i < len(format) {
			switch format[i] {
			case '-':
				flagMinus = true
			case '+':
				flagPlus = true
			case ' ':
				flagSpace = true
			case '#':
				flagHash = true
			case '0':
				flagZero = true
			default:
				goto ParseWidth
			}
			flagCount++
			if i-specStart >= maxFormatSpecLen {
				return "", errInvalidFormat
			}
			i++
		}
	ParseWidth:
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			hasWidth = true
			widthCount++
			width = width*10 + int(format[i]-'0')
			if width >= 100 || widthCount > 2 {
				return "", errors.New("length too long")
			}
			i++
		}
		if i < len(format) && format[i] == '.' {
			hasPrec = true
			i++
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				precCount++
				precision = precision*10 + int(format[i]-'0')
				if precision >= 100 || precCount > 2 {
					return "", errors.New("precision too long")
				}
				i++
			}
		}
		if i >= len(format) || i-specStart >= maxFormatSpecLen {
			return "", errInvalidFormat
		}

		spec := format[i]
		hasModifiers := flagCount > 0 || hasWidth || hasPrec

		switch spec {
		case 'p':
			return "", errors.New("pointer formatting '%p' is disabled")
		case 'q':
			if hasModifiers {
				return "", errors.New("specifier '%q' cannot have modifiers")
			}
			if argIndex >= len(values) {
				return "", errNotEnoughValues
			}
			v := values[argIndex]
			argIndex++
			if strVal, isStr := v.TryString(); isStr {
				t.RequireCPU(uint64(len(strVal)/8 + 1))
				quotedLen := luastrings.QuotedLen(strVal, '"')
				tmpMem += t.RequireBytes(quotedLen)
				luastrings.WriteQuoted(&out, strVal, '"')
			} else {
				quoted, ok := quoteNonString(v)
				if !ok {
					return "", errors.New("no literal")
				}
				tmpMem += t.RequireBytes(len(quoted))
				out.WriteString(quoted)
			}
		case 'c':
			if flagPlus || flagSpace || flagHash || flagZero || hasPrec {
				return "", errInvalidFormat
			}
			if argIndex >= len(values) {
				return "", errNotEnoughValues
			}
			chargeStringConversionCPU(t, values[argIndex])
			n, ok := rt.ToInt(values[argIndex])
			if !ok {
				return "", errors.New("invalid value for integer format")
			}
			argIndex++
			padding := max(0, width-1)
			tmpMem += t.RequireBytes(1 + padding)
			if flagMinus {
				out.WriteByte(byte(n & 0xff))
				writeSpaces(&out, padding)
			} else {
				writeSpaces(&out, padding)
				out.WriteByte(byte(n & 0xff))
			}
		case 's':
			if flagPlus || flagSpace || flagHash || flagZero {
				return "", errInvalidFormat
			}
			if argIndex >= len(values) {
				return "", errNotEnoughValues
			}
			var s string
			if strVal, ok := values[argIndex].TryString(); ok {
				s = strVal
			} else {
				var err error
				s, err = base.ToString(t, values[argIndex])
				if err != nil {
					return "", err
				}
			}
			argIndex++
			t.RequireCPU(uint64(len(s)/16 + 1))
			if !hasModifiers {
				if literalStart == 0 && i == 1 && len(format) == 2 {
					return s, nil
				}
				tmpMem += t.RequireBytes(len(s))
				out.WriteString(s)
				break
			}
			if strings.IndexByte(s, 0) >= 0 {
				return "", errors.New("string contains zeros")
			}
			if hasPrec && precision < len(s) {
				s = s[:precision]
			}
			padding := max(0, width-len(s))
			tmpMem += t.RequireBytes(len(s) + padding)
			if flagMinus {
				out.WriteString(s)
				writeSpaces(&out, padding)
			} else {
				writeSpaces(&out, padding)
				out.WriteString(s)
			}
		case 'd', 'i', 'u', 'o', 'x', 'X':
			switch spec {
			case 'd', 'i':
				if flagHash {
					return "", errInvalidFormat
				}
			case 'u':
				if flagPlus || flagSpace || flagHash {
					return "", errInvalidFormat
				}
			case 'o', 'x', 'X':
				if flagPlus || flagSpace {
					return "", errInvalidFormat
				}
			}
			if argIndex >= len(values) {
				return "", errNotEnoughValues
			}
			chargeStringConversionCPU(t, values[argIndex])
			n, ok := rt.ToInt(values[argIndex])
			if !ok {
				return "", errors.New("invalid value for integer format")
			}
			argIndex++
			if (spec == 'x' || spec == 'X') && n == 0 {
				flagHash = false
			}
			if spec == 'o' && flagHash && hasPrec && precision == 0 && n == 0 {
				precision = 1
			}
			estimate := uint64(max(24, width, precision+4))
			t.RequireMem(estimate)
			if !hasModifiers && (spec == 'd' || spec == 'i' || spec == 'u') {
				// Both signed and unsigned decimal values fit in 20 bytes,
				// within the 24-byte minimum reservation above.
				var buf [20]byte
				var digits []byte
				if spec == 'u' {
					digits = strconv.AppendUint(buf[:0], uint64(n), 10)
				} else {
					digits = strconv.AppendInt(buf[:0], n, 10)
				}
				size := uint64(len(digits))
				t.ReleaseMem(estimate - size)
				tmpMem += size
				if prefix != "" {
					out.Grow(len(prefix) + len(digits))
					out.WriteString(prefix)
				}
				out.Write(digits)
				break
			}
			goVerb := spec
			var arg any
			switch spec {
			case 'd', 'i':
				goVerb = 'd'
				arg = n
			case 'u':
				goVerb = 'd'
				arg = uint64(n)
			case 'o', 'x', 'X':
				arg = uint64(n)
			}
			specStr := buildPrintfSpec(flagMinus, flagPlus, flagSpace, flagHash, flagZero, hasWidth, width, hasPrec, precision, goVerb)
			formatted := fmt.Sprintf(specStr, arg)
			formattedLen := uint64(len(formatted))
			if estimate > formattedLen {
				t.ReleaseMem(estimate - formattedLen)
			} else if formattedLen > estimate {
				t.RequireMem(formattedLen - estimate)
			}
			tmpMem += formattedLen
			out.WriteString(formatted)
		case 'a', 'A', 'e', 'E', 'f', 'F', 'g', 'G':
			if argIndex >= len(values) {
				return "", errNotEnoughValues
			}
			chargeStringConversionCPU(t, values[argIndex])
			f, ok := rt.ToFloat(values[argIndex])
			if !ok {
				return "", errors.New("invalid value for float format")
			}
			argIndex++
			if math.IsInf(f, 0) || math.IsNaN(f) {
				formatted := formatNonFiniteFloat(f, spec, flagPlus, flagSpace)
				padding := max(0, width-len(formatted))
				tmpMem += t.RequireBytes(len(formatted) + padding)
				if flagMinus {
					out.WriteString(formatted)
					writeSpaces(&out, padding)
				} else {
					writeSpaces(&out, padding)
					out.WriteString(formatted)
				}
				break
			}
			goVerb := spec
			if spec == 'a' || spec == 'A' {
				goVerb += 'x' - 'a'
			}
			var estimate uint64
			if spec == 'f' || spec == 'F' {
				effectivePrec := precision
				if !hasPrec {
					effectivePrec = 6
				}
				estimate = uint64(max(320+effectivePrec, width))
			} else {
				effectivePrec := precision
				if !hasPrec {
					effectivePrec = 16
				}
				estimate = uint64(max(64+effectivePrec, width))
			}
			t.RequireMem(estimate)
			specStr := buildPrintfSpec(flagMinus, flagPlus, flagSpace, flagHash, flagZero, hasWidth, width, hasPrec, precision, goVerb)
			formatted := fmt.Sprintf(specStr, f)
			if spec == 'a' || spec == 'A' {
				if trimmed, changed := trimHexFloatExponent(formatted); changed {
					formatted = trimmed
					if hasWidth && len(formatted) < width {
						switch {
						case flagMinus:
							formatted += " "
						case flagZero:
							if len(formatted) > 0 && (formatted[0] == '-' || formatted[0] == '+' || formatted[0] == ' ') {
								formatted = formatted[:1] + "0" + formatted[1:]
							} else {
								formatted = "0" + formatted
							}
						default:
							formatted = " " + formatted
						}
					}
				}
			}
			formattedLen := uint64(len(formatted))
			if estimate > formattedLen {
				t.ReleaseMem(estimate - formattedLen)
			} else if formattedLen > estimate {
				t.RequireMem(formattedLen - estimate)
			}
			tmpMem += formattedLen
			out.WriteString(formatted)
		default:
			return "", errInvalidFormat
		}
		literalStart = i + 1
	}

	if literalStart < len(format) {
		tmpMem += t.RequireBytes(len(format) - literalStart)
		out.WriteString(format[literalStart:])
	}
	return out.String(), nil
}

func buildPrintfSpec(
	flagMinus, flagPlus, flagSpace, flagHash, flagZero bool,
	hasWidth bool, width int,
	hasPrec bool, precision int,
	verb byte,
) string {
	var buf [16]byte
	n := 0
	buf[n] = '%'
	n++
	if flagMinus {
		buf[n] = '-'
		n++
	}
	if flagPlus {
		buf[n] = '+'
		n++
	} else if flagSpace {
		buf[n] = ' '
		n++
	}
	if flagHash {
		buf[n] = '#'
		n++
	}
	if flagZero && !flagMinus {
		buf[n] = '0'
		n++
	}
	if hasWidth {
		if width >= 10 {
			buf[n] = byte('0' + width/10)
			n++
		}
		buf[n] = byte('0' + width%10)
		n++
	}
	if hasPrec {
		buf[n] = '.'
		n++
		if precision >= 10 {
			buf[n] = byte('0' + precision/10)
			n++
		}
		buf[n] = byte('0' + precision%10)
		n++
	}
	buf[n] = verb
	n++
	return string(buf[:n])
}

func formatNonFiniteFloat(f float64, spec byte, flagPlus, flagSpace bool) string {
	uppercase := spec == 'A' || spec == 'E' || spec == 'F' || spec == 'G'
	var word string
	var sign string
	if math.IsNaN(f) {
		if uppercase {
			word = "NAN"
		} else {
			word = "nan"
		}
		if flagPlus {
			sign = "+"
		} else if flagSpace {
			sign = " "
		}
	} else {
		if uppercase {
			word = "INF"
		} else {
			word = "inf"
		}
		if f < 0 {
			sign = "-"
		} else if flagPlus {
			sign = "+"
		} else if flagSpace {
			sign = " "
		}
	}
	return sign + word
}

func writeSpaces(builder *strings.Builder, count int) {
	for range count {
		builder.WriteByte(' ')
	}
}

// quoteNonString formats a non-string Lua value as a valid Lua literal.
func quoteNonString(v rt.Value) (string, bool) {
	if v.IsNil() {
		return "nil", true
	}
	switch v.Type() {
	case rt.IntType:
		n := v.AsInt()
		if n == math.MinInt64 {
			return "0x8000000000000000", true
		}
		return strconv.FormatInt(n, 10), true
	case rt.FloatType:
		x := v.AsFloat()
		if math.IsInf(x, 0) {
			if x > 0 {
				return "1e9999", true
			}
			return "-1e9999", true
		}
		if math.IsNaN(x) {
			return "(0/0)", true
		}
		trimmed, _ := trimHexFloatExponent(strconv.FormatFloat(x, 'x', -1, 64))
		return trimmed, true
	case rt.BoolType:
		return strconv.FormatBool(v.AsBool()), true
	default:
		return "", false
	}
}

func trimHexFloatExponent(formatted string) (string, bool) {
	expIndex := strings.LastIndexAny(formatted, "pP")
	if expIndex < 0 || expIndex+3 >= len(formatted) {
		return formatted, false
	}
	sign := formatted[expIndex+1]
	if sign != '+' && sign != '-' {
		return formatted, false
	}
	digitsStart := expIndex + 2
	digitsEnd := digitsStart
	for digitsEnd < len(formatted) && formatted[digitsEnd] >= '0' && formatted[digitsEnd] <= '9' {
		digitsEnd++
	}
	if digitsEnd-digitsStart > 1 && formatted[digitsStart] == '0' {
		return formatted[:digitsStart] + formatted[digitsStart+1:], true
	}
	return formatted, false
}
