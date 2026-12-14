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

package naming

import (
	"strings"
	"unicode/utf8"
)

// Filesystem limits SanitizeOptions defaults against.
const (
	DefaultMaxComponentBytes = 255  // ext4/XFS/NFSv4 NAME_MAX
	DefaultMaxTotalBytes     = 4096 // Linux PATH_MAX
)

// SanitizeOptions controls SanitizePath's behaviour.
type SanitizeOptions struct {
	// ReplaceIllegal is true to map each illegal character to a safe
	// substitute, false to delete it outright.
	ReplaceIllegal bool

	// IsPath is true when '/' is a path separator: each '/'-delimited
	// segment is sanitised independently and the separators are kept.
	// False treats '/' as itself illegal, like any other character in
	// illegalReplacements.
	IsPath bool

	// MaxComponentBytes caps each path segment (or the whole string, when
	// !IsPath) in bytes. Zero means DefaultMaxComponentBytes.
	MaxComponentBytes int

	// MaxTotalBytes caps the fully joined result in bytes. Zero means
	// DefaultMaxTotalBytes.
	MaxTotalBytes int

	// Ext is the extension of the file the final segment names, its dot
	// included (".m4b"); empty for a folder or a name without one. No cap
	// takes it: where the final segment ends in Ext and has to be
	// shortened, the stem before Ext is and Ext stays whole. Until
	// 2026-12-13 a name was cut as one string, so a rendered name over the
	// component limit lost its extension, and with it everything that
	// reads a file's kind from its name: a 15-narrator audiobook was
	// imported as 255 bytes of title and cast and no ".m4b", and Plex's
	// scanner, which takes audio by extension, never listed it.
	Ext string
}

// DefaultSanitizeOptions returns the recommended defaults: replace illegal
// characters, treat the input as a path, and cap at the ext4/NFSv4
// component limit and the Linux PATH_MAX total limit.
func DefaultSanitizeOptions() SanitizeOptions {
	return SanitizeOptions{ReplaceIllegal: true, IsPath: true, MaxComponentBytes: DefaultMaxComponentBytes, MaxTotalBytes: DefaultMaxTotalBytes}
}

// illegalReplacements is this package's own substitution table for
// characters that are illegal or discouraged in file and folder names on
// Windows/exFAT-influenced media-server conventions (: \ / > < ? * | "),
// chosen to stay readable rather than lossy. The character set itself is
// the *arr convention (note section A2, "Illegal characters and CleanTitle");
// the specific substitute for each one is Clustarr's own choice, since the
// note verifies the illegal set but not what each one becomes.
var illegalReplacements = map[rune]string{
	':':  "-",
	'\\': "-",
	'/':  "-",
	'>':  "",
	'<':  "",
	'"':  "'",
	'|':  "-",
	'?':  "",
	'*':  "",
}

// SanitizePath removes or replaces filesystem-illegal characters from s,
// trims trailing dots and spaces from each component (Windows shells
// silently drop them, so keeping them invites confusing mismatches), and
// caps component and total byte lengths. Non-ASCII text (accents, CJK, ...)
// passes through untouched -- only the fixed illegal-character set is
// touched.
func SanitizePath(s string, opts SanitizeOptions) string {
	if opts.MaxComponentBytes <= 0 {
		opts.MaxComponentBytes = DefaultMaxComponentBytes
	}
	if opts.MaxTotalBytes <= 0 {
		opts.MaxTotalBytes = DefaultMaxTotalBytes
	}
	segments := []string{s}
	if opts.IsPath {
		segments = strings.Split(s, "/")
	}
	ext := keptExt(opts)
	for i, seg := range segments {
		segExt := ""
		if i == len(segments)-1 {
			segExt = ext
		}
		segments[i] = sanitizeComponent(seg, opts, segExt)
	}
	sep := ""
	if opts.IsPath {
		sep = "/"
	}
	out := strings.Join(segments, sep)
	return capTotal(out, opts.MaxTotalBytes, opts.IsPath, ext)
}

// keptExt is opts.Ext as a sanitized segment ends in it: the illegal
// characters replaced and the trailing dots and spaces trimmed exactly as
// the segment's own are, so a segment that ended in opts.Ext ends in this.
// Empty -- nothing is kept -- for what is not an extension after that: no
// leading dot, or nothing but dots and spaces.
func keptExt(opts SanitizeOptions) string {
	ext := strings.TrimRight(replaceIllegal(opts.Ext, opts), ". ")
	if !strings.HasPrefix(ext, ".") || strings.Contains(ext, "/") {
		return ""
	}
	return ext
}

func replaceIllegal(s string, opts SanitizeOptions) string {
	var b strings.Builder
	for _, r := range s {
		repl, illegal := illegalReplacements[r]
		switch {
		case !illegal:
			b.WriteRune(r)
		case opts.ReplaceIllegal:
			b.WriteString(repl)
		}
	}
	return b.String()
}

// sanitizeComponent is one segment sanitized and cut to the component
// limit; ext is the extension to keep through the cut (keptExt), empty
// for every segment but a file's own.
func sanitizeComponent(s string, opts SanitizeOptions, ext string) string {
	out := strings.TrimRight(replaceIllegal(s, opts), ". ")
	if kept, ok := cutStem(out, opts.MaxComponentBytes, ext); ok {
		return kept
	}
	// Trimmed again after the cut: a 255-byte cut landing on a space or a
	// dot would leave a trailing one a second pass removes, and every
	// path the catalogue renders must be the sanitizer's fixed point --
	// the controllers' status.path and the import's file path sanitize the
	// same title once each (2026-11-10, catalogctx.ItemFolder).
	return strings.TrimRight(truncateBytes(out, opts.MaxComponentBytes), ". ")
}

// cutStem is name shortened to limit bytes by its stem alone, ext kept whole
// at the end: ok only where name is over limit, ends in ext, and the cut
// leaves the stem something. A dot or a space the cut leaves at the stem's
// end goes, as sanitizeComponent's own cut drops one, so the result is the
// sanitizer's fixed point with or without Ext set.
func cutStem(name string, limit int, ext string) (string, bool) {
	if ext == "" || len(name) <= limit || len(ext) >= limit {
		return "", false
	}
	stem, ok := strings.CutSuffix(name, ext)
	if !ok {
		return "", false
	}
	stem = strings.TrimRight(truncateBytes(stem, limit-len(ext)), ". ")
	if stem == "" {
		return "", false
	}
	return stem + ext, true
}

// truncateBytes trims s to at most max bytes without splitting a
// multi-byte rune.
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return string([]rune(s)[:runesForBytes(s, max)])
}

// runesForBytes returns the number of leading runes of s whose combined
// UTF-8 encoding fits within max bytes.
func runesForBytes(s string, max int) int {
	n, used := 0, 0
	for _, r := range s {
		rl := utf8.RuneLen(r)
		if used+rl > max {
			break
		}
		used += rl
		n++
	}
	return n
}

// capTotal caps the fully joined path (or plain string, when !isPath) at
// max bytes. For a path, only the final '/'-segment is shrunk, so a long
// leaf name is truncated but the directory structure above it survives
// intact; for a plain string the whole thing is truncated. ext is the
// extension the shrunk name keeps (keptExt, cutStem).
func capTotal(s string, max int, isPath bool, ext string) string {
	if len(s) <= max {
		return s
	}
	i := -1
	if isPath {
		i = strings.LastIndexByte(s, '/')
	}
	if i < 0 {
		if kept, ok := cutStem(s, max, ext); ok {
			return kept
		}
		return truncateBytes(s, max)
	}
	head, tail := s[:i+1], s[i+1:]
	room := max - len(head)
	if room <= 0 {
		return truncateBytes(s, max) // pathological: head alone already over budget
	}
	if kept, ok := cutStem(tail, room, ext); ok {
		return head + kept
	}
	return head + strings.TrimRight(truncateBytes(tail, room), ". ")
}
