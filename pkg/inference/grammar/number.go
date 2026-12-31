/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package grammar

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// unbounded is a repetition with no maximum.
const unbounded = math.MaxInt32

// repeat is llama.cpp's build_repetition.
func repeat(item string, minItems, maxItems int, separator string) string {
	maxItems = max(minItems, maxItems)
	hasMax := maxItems != unbounded
	switch {
	case maxItems == 0:
		return ""
	case minItems == 0 && maxItems == 1:
		return item + "?"
	}
	if separator == "" {
		switch {
		case minItems == 1 && !hasMax:
			return item + "+"
		case minItems == 0 && !hasMax:
			return item + "*"
		}
		upper := ""
		if hasMax {
			upper = strconv.Itoa(maxItems)
		}
		return item + "{" + strconv.Itoa(minItems) + "," + upper + "}"
	}
	rest := unbounded
	if hasMax {
		rest = maxItems - 1
	}
	out := item + " " + repeat("("+separator+" "+item+")", max(minItems-1, 0), rest, "")
	if minItems == 0 {
		out = "(" + out + ")?"
	}
	return out
}

// bound reads a numeric bound, rounding a fraction towards the integers it
// still admits and applying the exclusive offset.
func bound(v any, roundUp bool, offset int64) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, errors.New("must be a number")
	}
	i, err := n.Int64()
	if err != nil {
		f, _, perr := big.ParseFloat(n.String(), 10, 128, big.ToNearestEven)
		if perr != nil {
			return 0, perr
		}
		var whole big.Int
		_, accuracy := f.Int(&whole)
		// Int truncates towards zero.
		switch {
		case roundUp && accuracy == big.Below:
			whole.Add(&whole, big.NewInt(1))
		case !roundUp && accuracy == big.Above:
			whole.Sub(&whole, big.NewInt(1))
		}
		// An exclusive bound that was a fraction is already inside.
		if !f.IsInt() {
			offset = 0
		}
		if !whole.IsInt64() {
			return 0, errors.New("does not fit 64 bits")
		}
		i = whole.Int64()
	}
	if i <= math.MinInt64+1 || i >= math.MaxInt64-1 {
		return 0, errors.New("does not fit 64 bits")
	}
	return i + offset, nil
}

func (c *converter) integer(s map[string]any, rule, path string) (string, error) {
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	for _, k := range numberWords {
		v, ok := s[k]
		if !ok {
			continue
		}
		var offset int64
		lower := k == "minimum" || k == "exclusiveMinimum"
		switch k {
		case "exclusiveMinimum":
			offset = 1
		case "exclusiveMaximum":
			offset = -1
		}
		n, err := bound(v, lower, offset)
		if err != nil {
			return "", unsupported(path, k, err.Error())
		}
		if lower {
			lo = max(lo, n)
		} else {
			hi = min(hi, n)
		}
	}
	if lo == math.MinInt64 && hi == math.MaxInt64 {
		return c.primitive(rule, "integer"), nil
	}
	if lo > hi {
		return "", unsupported(path, "maximum", "no integer is within the bounds")
	}
	var out strings.Builder
	out.WriteByte('(')
	minMaxInt(&out, lo, hi, 16, true)
	out.WriteByte(')')
	return c.b.add(rule, out.String()), nil
}

func digitRange(out *strings.Builder, from, to byte) {
	out.WriteByte('[')
	out.WriteByte(from)
	if from != to {
		out.WriteByte('-')
		out.WriteByte(to)
	}
	out.WriteByte(']')
}

func moreDigits(out *strings.Builder, minDigits, maxDigits int) {
	out.WriteString("[0-9]")
	if minDigits == 1 && maxDigits == 1 {
		return
	}
	out.WriteString("{" + strconv.Itoa(minDigits))
	if maxDigits != minDigits {
		out.WriteString("," + strconv.Itoa(maxDigits))
	}
	out.WriteByte('}')
}

// uniformRange matches the digit strings from..to, which have one length.
func uniformRange(out *strings.Builder, from, to string) {
	i := 0
	for i < len(from) && i < len(to) && from[i] == to[i] {
		i++
	}
	if i > 0 {
		out.WriteString(`"` + from[:i] + `"`)
	}
	if i >= len(from) || i >= len(to) {
		return
	}
	if i > 0 {
		out.WriteByte(' ')
	}
	subLen := len(from) - i - 1
	if subLen == 0 {
		out.WriteString("[" + from[i:i+1] + "-" + to[i:i+1] + "]")
		return
	}
	fromSub, toSub := from[i+1:], to[i+1:]
	zeros, nines := strings.Repeat("0", subLen), strings.Repeat("9", subLen)
	toReached := false
	out.WriteByte('(')
	if fromSub == zeros {
		digitRange(out, from[i], to[i]-1)
		out.WriteByte(' ')
		moreDigits(out, subLen, subLen)
	} else {
		out.WriteString("[" + from[i:i+1] + "] (")
		uniformRange(out, fromSub, nines)
		out.WriteByte(')')
		if from[i] < to[i]-1 {
			out.WriteString(" | ")
			if toSub == nines {
				digitRange(out, from[i]+1, to[i])
				toReached = true
			} else {
				digitRange(out, from[i]+1, to[i]-1)
			}
			out.WriteByte(' ')
			moreDigits(out, subLen, subLen)
		}
	}
	if !toReached {
		out.WriteString(" | ")
		digitRange(out, to[i], to[i])
		out.WriteByte(' ')
		uniformRange(out, zeros, toSub)
	}
	out.WriteByte(')')
}

// minMaxInt is llama.cpp's build_min_max_int. MinInt64 and MaxInt64 mean no
// bound. Two of its cases are corrected here: a lower bound of three digits or
// more (it took 15 for at least 105), and a negative upper bound of one digit
// (it allowed -05).
func minMaxInt(out *strings.Builder, lo, hi int64, decimals int, top bool) {
	hasLo, hasHi := lo != math.MinInt64, hi != math.MaxInt64
	if hasLo && hasHi {
		if lo < 0 && hi < 0 {
			out.WriteString(`"-" (`)
			minMaxInt(out, -hi, -lo, decimals, true)
			out.WriteByte(')')
			return
		}
		if lo < 0 {
			out.WriteString(`"-" (`)
			minMaxInt(out, 0, -lo, decimals, true)
			out.WriteString(") | ")
			lo = 0
		}
		from, to := strconv.FormatInt(lo, 10), strconv.FormatInt(hi, 10)
		for digits := len(from); digits < len(to); digits++ {
			uniformRange(out, from, strings.Repeat("9", digits))
			from = "1" + strings.Repeat("0", digits)
			out.WriteString(" | ")
		}
		uniformRange(out, from, to)
		return
	}
	less := max(decimals-1, 1)
	if hasLo {
		switch {
		case lo < 0:
			out.WriteString(`"-" (`)
			minMaxInt(out, math.MinInt64, -lo, decimals, false)
			out.WriteString(") | [0] | [1-9] ")
			moreDigits(out, 0, decimals-1)
		case lo == 0:
			if top {
				out.WriteString("[0] | [1-9] ")
				moreDigits(out, 0, less)
			} else {
				moreDigits(out, 1, decimals)
			}
		case lo <= 9:
			c := byte('0' + lo)
			start := byte('0')
			if top {
				start = '1'
			}
			if c > start {
				digitRange(out, start, c-1)
				out.WriteByte(' ')
				moreDigits(out, 1, less)
				out.WriteString(" | ")
			}
			digitRange(out, c, '9')
			out.WriteByte(' ')
			moreDigits(out, 0, less)
		default:
			from := strconv.FormatInt(lo, 10)
			n := len(from)
			c := from[0]
			if n >= 3 {
				// Every longer number, then those of this length from lo up.
				if n < 16 {
					out.WriteString("[1-9] ")
					moreDigits(out, n, 15)
					out.WriteString(" | ")
				}
				uniformRange(out, from, strings.Repeat("9", n))
				return
			}
			if c > '1' {
				start := byte('0')
				if top {
					start = '1'
				}
				digitRange(out, start, c-1)
				out.WriteByte(' ')
				moreDigits(out, n, less)
				out.WriteString(" | ")
			}
			digitRange(out, c, c)
			out.WriteString(" (")
			minMaxInt(out, int64(from[1]-'0'), math.MaxInt64, less, false)
			out.WriteByte(')')
			if c < '9' {
				out.WriteString(" | ")
				digitRange(out, c+1, '9')
				out.WriteByte(' ')
				moreDigits(out, n-1, less)
			}
		}
		return
	}
	if hi >= 0 {
		if top {
			out.WriteString(`"-" [1-9] `)
			moreDigits(out, 0, less)
			out.WriteString(" | ")
		}
		minMaxInt(out, 0, hi, decimals, true)
		return
	}
	out.WriteString(`"-" (`)
	minMaxInt(out, -hi, math.MaxInt64, decimals, true)
	out.WriteByte(')')
}
