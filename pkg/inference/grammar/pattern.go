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
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The regex subset llama.cpp takes, translated against the characters of the
// JSON encoding of a string. llama.cpp matches them raw, so that there "." or
// a negated class can put a bare quote into the output; here they cannot.

type atom struct {
	text string
	// lit is the JSON-encoded form of one literal character.
	lit      string
	isLit    bool
	isBar    bool
	nullable bool
	repeated bool
}

type patternParser struct {
	b     *Builder
	name  string
	src   []rune
	pos   int
	depth int
	subs  map[string]string
}

// pattern adds the rule for a string matching an anchored pattern.
func (b *Builder) pattern(pattern, name string) (string, error) {
	inner, ok := strings.CutPrefix(pattern, "^")
	if ok {
		inner, ok = strings.CutSuffix(inner, "$")
	}
	// An odd run of backslashes before the "$" makes it a literal one.
	if !ok || (len(inner)-len(strings.TrimRight(inner, `\`)))%2 != 0 {
		return "", errors.New("not anchored with '^' and '$'")
	}
	p := &patternParser{b: b, name: name, src: []rune(inner), subs: map[string]string{}}
	body, _, err := p.alternation()
	if err != nil {
		return "", err
	}
	return b.add(name, `"\"" (`+body+`) "\""`), nil
}

// alternation reads up to the ")" closing the current group, or to the end.
func (p *patternParser) alternation() (string, bool, error) {
	var seq []atom
	for p.pos < len(p.src) {
		r := p.src[p.pos]
		p.pos++
		switch r {
		case '.':
			seq = append(seq, atom{text: p.b.add("dot", `[^"\\\x7F\x00-\x1F] | [\\] ["\\bft]`)})
		case '(':
			if p.pos < len(p.src) && p.src[p.pos] == '?' {
				if p.pos+1 >= len(p.src) || p.src[p.pos+1] != ':' {
					return "", false, errors.New("unsupported group syntax")
				}
				p.pos += 2
			}
			if p.depth++; p.depth > maxDepth {
				return "", false, errors.New("nesting too deep")
			}
			body, nullable, err := p.alternation()
			if err != nil {
				return "", false, err
			}
			if p.pos == 0 || p.src[p.pos-1] != ')' {
				return "", false, errors.New("unbalanced parentheses")
			}
			p.depth--
			seq = append(seq, atom{text: "(" + body + ")", nullable: nullable})
		case ')':
			if p.depth == 0 {
				return "", false, errors.New("unbalanced parentheses")
			}
			body, nullable := join(seq)
			return body, nullable, nil
		case '^', '$':
			return "", false, errors.New("anchor inside the pattern")
		case '[':
			text, err := p.class()
			if err != nil {
				return "", false, err
			}
			seq = append(seq, atom{text: text})
		case '|':
			// The anchors would bind to one branch only.
			if p.depth == 0 {
				return "", false, errors.New("'|' outside a group")
			}
			seq = append(seq, atom{text: "|", isBar: true})
		case '*', '+', '?', '{':
			if len(seq) == 0 || seq[len(seq)-1].isBar || seq[len(seq)-1].repeated {
				return "", false, errors.New("nothing to repeat, or a lazy or doubled quantifier")
			}
			if err := p.quantify(&seq[len(seq)-1], r); err != nil {
				return "", false, err
			}
		case ']', '}':
			return "", false, fmt.Errorf("unsupported character %q", r)
		case '\\':
			if p.pos < len(p.src) && strings.ContainsRune("^$.[]()|{}*+?", p.src[p.pos]) {
				r = p.src[p.pos]
				p.pos++
			} else {
				var err error
				if r, err = p.escape(); err != nil {
					return "", false, err
				}
			}
			seq = append(seq, literalAtom(r))
		default:
			seq = append(seq, literalAtom(r))
		}
	}
	body, nullable := join(seq)
	return body, nullable, nil
}

// join writes a sequence, merging neighbouring literal characters.
func join(seq []atom) (string, bool) {
	var parts []string
	var literal strings.Builder
	flush := func() {
		if literal.Len() > 0 {
			parts = append(parts, Literal(literal.String()))
			literal.Reset()
		}
	}
	branch, empty := true, false
	for _, a := range seq {
		if a.isLit {
			literal.WriteString(a.lit)
			branch = false
			continue
		}
		flush()
		parts = append(parts, a.text)
		if a.isBar {
			empty = empty || branch
			branch = true
			continue
		}
		branch = branch && a.nullable
	}
	flush()
	return strings.Join(parts, " "), empty || branch
}

// jsonEscape is how r reads inside a JSON string.
func jsonEscape(r rune) string {
	switch r {
	case '"':
		return `\"`
	case '\\':
		return `\\`
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case '\b':
		return `\b`
	case '\f':
		return `\f`
	}
	if r < 0x20 {
		return fmt.Sprintf(`\u%04x`, r)
	}
	return string(r)
}

func literalAtom(r rune) atom { return atom{isLit: true, lit: jsonEscape(r)} }

func (p *patternParser) quantify(a *atom, op rune) error {
	lo, hi := 0, unbounded
	switch op {
	case '+':
		lo = 1
	case '?':
		hi = 1
	case '{':
		end := slices.Index(p.src[p.pos:], '}')
		if end < 0 {
			return errors.New("unterminated curly brackets")
		}
		first, second, ranged := strings.Cut(string(p.src[p.pos:p.pos+end]), ",")
		p.pos += end + 1
		number := func(s string, def int) (int, error) {
			if s == "" && ranged {
				return def, nil
			}
			n, err := strconv.ParseUint(s, 10, 32)
			if err != nil || n > maxRepeat {
				return 0, fmt.Errorf("repetition %q is not a number up to %d", s, maxRepeat)
			}
			return int(n), nil
		}
		var err error
		if lo, err = number(first, 0); err != nil {
			return err
		}
		hi = lo
		if ranged {
			if hi, err = number(second, unbounded); err != nil {
				return err
			}
		}
		if lo > hi {
			return errors.New("repetition bounds are reversed")
		}
	}
	// Repeating what can match nothing is left recursion to llama.cpp.
	if a.nullable && op != '?' {
		return errors.New("repetition of something that can be empty")
	}
	text := a.text
	if a.isLit {
		text = Literal(a.lit)
	}
	switch op {
	case '{':
		if !a.isLit {
			id := p.subs[text]
			if id == "" {
				id = p.b.add(p.name+"-"+strconv.Itoa(len(p.subs)+1), text)
				p.subs[text] = id
			}
			text = id
		}
		text = repeat(text, lo, hi, "")
	default:
		text += string(op)
	}
	*a = atom{text: text, nullable: a.nullable || lo == 0, repeated: true}
	return nil
}

// escape reads what follows a backslash.
func (p *patternParser) escape() (rune, error) {
	if p.pos >= len(p.src) {
		return 0, errors.New("trailing backslash")
	}
	c := p.src[p.pos]
	p.pos++
	digits := 0
	switch c {
	case 't':
		return '\t', nil
	case 'r':
		return '\r', nil
	case 'n':
		return '\n', nil
	case '\\', '"', '[', ']', '-':
		return c, nil
	case 'x':
		digits = 2
	case 'u':
		digits = 4
	case 'U':
		digits = 8
	}
	if digits > 0 && p.pos+digits <= len(p.src) {
		n, err := strconv.ParseUint(string(p.src[p.pos:p.pos+digits]), 16, 32)
		if err == nil && n <= utf8.MaxRune {
			p.pos += digits
			return rune(n), nil
		}
	}
	return 0, fmt.Errorf(`unsupported escape \%c`, c)
}

type classRange struct{ lo, hi rune }

// merge sorts ranges and joins those that touch.
func merge(ranges []classRange) []classRange {
	slices.SortFunc(ranges, func(a, b classRange) int { return int(a.lo - b.lo) })
	var out []classRange
	for _, r := range ranges {
		if n := len(out); n > 0 && r.lo <= out[n-1].hi+1 {
			out[n-1].hi = max(out[n-1].hi, r.hi)
			continue
		}
		out = append(out, r)
	}
	return out
}

// classRune is r as written inside a GBNF character class.
func classRune(r rune) string {
	switch r {
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case '"', '\\', '[', ']', '-':
		return `\` + string(r)
	case '^':
		return `\x5E`
	}
	if r < 0x20 || r == 0x7f {
		return fmt.Sprintf(`\x%02X`, r)
	}
	return string(r)
}

func classBody(ranges []classRange) string {
	var out strings.Builder
	for _, r := range ranges {
		out.WriteString(classRune(r.lo))
		if r.hi > r.lo {
			out.WriteString("-" + classRune(r.hi))
		}
	}
	return out.String()
}

// class reads a character class after its "[". Members that JSON writes as an
// escape become alternatives beside the class of the raw ones.
func (p *patternParser) class() (string, error) {
	negated := p.pos < len(p.src) && p.src[p.pos] == '^'
	if negated {
		p.pos++
	}
	next := func() (rune, error) {
		r := p.src[p.pos]
		p.pos++
		if r == '\\' {
			return p.escape()
		}
		return r, nil
	}
	var ranges []classRange
	for p.pos < len(p.src) && p.src[p.pos] != ']' {
		lo, err := next()
		if err != nil {
			return "", err
		}
		hi := lo
		if p.pos+1 < len(p.src) && p.src[p.pos] == '-' && p.src[p.pos+1] != ']' {
			p.pos++
			if hi, err = next(); err != nil {
				return "", err
			}
			if hi < lo {
				return "", errors.New("reversed range in character class")
			}
		}
		ranges = append(ranges, classRange{lo, hi})
	}
	if p.pos >= len(p.src) {
		return "", errors.New("unterminated character class")
	}
	p.pos++
	if len(ranges) == 0 {
		return "", errors.New("empty character class")
	}
	ranges = merge(ranges)

	unsafe := []classRange{{0, 0x1f}, {'"', '"'}, {'\\', '\\'}}
	var alts []string
	for _, r := range []rune{'"', '\\', '\b', '\t', '\n', '\f', '\r'} {
		in := slices.ContainsFunc(ranges, func(c classRange) bool { return c.lo <= r && r <= c.hi })
		if in != negated {
			alts = append(alts, Literal(jsonEscape(r)))
		}
	}
	var raw string
	if negated {
		raw = "[^" + classBody(merge(append(ranges, unsafe...))) + "]"
	} else {
		for _, u := range unsafe {
			var kept []classRange
			for _, c := range ranges {
				if c.lo < u.lo {
					kept = append(kept, classRange{c.lo, min(c.hi, u.lo-1)})
				}
				if c.hi > u.hi {
					kept = append(kept, classRange{max(c.lo, u.hi+1), c.hi})
				}
			}
			ranges = kept
		}
		if len(ranges) > 0 {
			raw = "[" + classBody(ranges) + "]"
		}
	}
	if raw != "" {
		if len(alts) == 0 {
			return raw, nil
		}
		alts = append([]string{raw}, alts...)
	}
	if len(alts) == 0 {
		return "", errors.New("character class matches nothing a JSON string can hold")
	}
	return "(" + strings.Join(alts, " | ") + ")", nil
}
