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

package forms

import (
	"strings"

	"github.com/mediactl/clustarr/ui/schema"
)

// Entry is what a control tells the keyboard and the form's check at submit
// about the data typed into it (style guide §5.3, R5-settings-3 and
// R5-settings-7; HIG Entering data). The zero Entry is prose: a person's
// words keep the platform's capitalisation, correction and spelling.
type Entry struct {
	// Technical marks an identifier, path, address, key, cron expression,
	// duration or pattern: the keyboard neither capitalises, corrects nor
	// underlines it.
	Technical bool
	// Type is "url" for a full web address ("" for a text input).
	Type string
	// InputMode is the on-screen keyboard: "numeric" for an integer,
	// "decimal" for a decimal, "url" for an address that is not a full URL.
	InputMode string
	// Pattern is the HTML pattern attribute: the whole value must match.
	Pattern string
	// Message is what a refused value says under its field (the form's
	// data-invalid-message), for Pattern and for a Type of "url".
	Message string
}

const (
	// NamePattern and NameMessage are the rule of an object's name, which
	// the CRD does not carry (metadata.name is no spec field). The class's
	// hyphen is escaped, as the browser's v flag wants.
	NamePattern = `[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?`
	NameMessage = "Use lowercase letters, numbers and hyphens, starting and ending with a letter or number."

	rootPathPattern = `/data/media/.+`
	rootPathMessage = "Choose a folder under /data/media/."

	// cronPattern is what the server's parser accepts: five fields or a
	// descriptor.
	cronPattern = `(@(yearly|annually|monthly|weekly|daily|midnight|hourly)|@every \S+|\S+( \S+){4})`
	cronMessage = "Use a cron expression of five fields, like 0 3 * * *."

	// durationPattern is a Go duration, or a bare 0.
	durationPattern = `0|([0-9]+(\.[0-9]+)?(ns|us|µs|μs|ms|s|m|h))+`
	durationMessage = "Use a duration like 15m, 1h or 1h30m."

	urlMessage = "Use a full address, like https://example.com."

	// formatMessage is what a schema's own pattern says when this file
	// has no words for it.
	formatMessage = "This is not in the form the field expects."
)

// prose names the text fields whose words a person reads back as words
// (kind slug, then the field's path): a channel's display name and group,
// the name Plex shows for a tuner.
var prose = map[string]map[string]bool{
	"iptvchannels":  {"name": true, "group": true},
	"iptvproviders": {"device.friendlyName": true},
	// A prompt is a person's words to a model.
	"importlists":     {"llm.prompt": true},
	"plexcollections": {"recommended.prompt": true},
}

// durationSuffixes end the name of a field that holds a Go duration.
var durationSuffixes = []string{"timeout", "delay", "interval", "refresh", "time", "delta", "duration", "deadline", "linger"}

// entry works out how a control of type t over field f is entered.
func (b *builder) entry(f *schema.Field, t ControlType) Entry {
	switch t {
	case ControlNumber:
		if f.Type == schema.TypeInteger {
			return Entry{InputMode: "numeric"}
		}
		return Entry{InputMode: "decimal"}
	case ControlText, ControlLines, ControlMap:
	default:
		return Entry{}
	}
	if prose[b.kind.Slug][f.Path] {
		return Entry{}
	}
	e := Entry{Technical: true}
	if t != ControlText {
		return e
	}
	last := strings.ToLower(f.Name)
	switch {
	case f.Pattern != "":
		e.Pattern = HTMLPattern(f.Pattern)
		e.Message = patternMessage(f.Pattern)
	case b.kind.Slug == "rootfolders" && f.Path == "path":
		e.Pattern, e.Message = rootPathPattern, rootPathMessage
	case strings.Contains(last, "schedule"):
		e.Pattern, e.Message = cronPattern, cronMessage
	case strings.HasPrefix(f.Path, "cacheTTL.") || hasDurationSuffix(last):
		e.Pattern, e.Message = durationPattern, durationMessage
	}
	switch {
	case f.Format == "uri", strings.HasPrefix(f.Pattern, "^https?"), strings.HasSuffix(last, "url"):
		e.Type, e.Message = "url", urlMessage
	case last == "endpoint", last == "server", last == "logo":
		e.InputMode = "url"
	}
	return e
}

func hasDurationSuffix(name string) bool {
	for _, s := range durationSuffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// patternMessage words a schema pattern's refusal.
func patternMessage(p string) string {
	switch {
	case strings.HasPrefix(p, "^https?"):
		return urlMessage
	case strings.HasPrefix(p, "^(hf://"):
		return "Use hf://owner/repository, with :quant to pick one, or pvc://claim/path/to/file.gguf."
	case p == "^/":
		return "Use an absolute path, starting with /."
	case p == "^0[0-7]{3}$":
		return "Use four octal digits, like 0644."
	case strings.HasPrefix(p, `^(\+|-)?(([0-9]+`):
		return "Use a number, with a unit if it takes one, like 1.5 or 10Gi."
	}
	return formatMessage
}

// HTMLPattern is a schema pattern as the pattern attribute takes it. The
// attribute matches the whole value, so a pattern's ^ and $ are dropped and
// one that is open at an end gains ".*" there, as a CRD's search does. The
// browser compiles it with the v flag, which wants a character class's
// "-", "|", brackets, braces and parentheses written with a backslash.
func HTMLPattern(p string) string {
	if strings.HasPrefix(p, "^") {
		p = p[1:]
	} else {
		p = ".*" + p
	}
	if strings.HasSuffix(p, "$") && !strings.HasSuffix(p, `\$`) {
		p = p[:len(p)-1]
	} else {
		p += ".*"
	}
	var out strings.Builder
	in := false
	rs := []rune(p)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\\' && i+1 < len(rs):
			out.WriteRune(r)
			i++
			out.WriteRune(rs[i])
			continue
		case !in && r == '[':
			in = true
			out.WriteRune(r)
			if i+1 < len(rs) && rs[i+1] == '^' {
				i++
				out.WriteRune('^')
			}
			// a leading "-" is a letter of the class
			if i+1 < len(rs) && rs[i+1] == '-' {
				i++
				out.WriteString(`\-`)
			}
			continue
		case in && r == ']':
			in = false
		case in && r == '-':
			// a range's dash sits between two letters
			if !(out.Len() > 0 && i+1 < len(rs) && rs[i+1] != ']') {
				out.WriteString(`\-`)
				continue
			}
		case in && strings.ContainsRune(`|(){}/[`, r):
			out.WriteRune('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}
