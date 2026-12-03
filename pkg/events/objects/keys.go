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

package objects

import (
	"fmt"
	"strings"
)

// Key is name as its record's key in the store's index: each '/' between
// two segments is '.', so a name's path is its key's tokens and a prefix of
// whole segments is a subject filter (List); a letter, digit, '-' or '_'
// is itself; every other byte -- '.', '=', '@', a '/' that does not sit
// between two segments -- is "=" and two upper-case hex digits. So a key is
// a valid NATS KV key (no empty token, no wildcard) and "@" never occurs in
// one. Name is its inverse.
func Key(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := range len(name) {
		c := name[i]
		switch {
		case plain(c):
			b.WriteByte(c)
		case c == '/' && i > 0 && i < len(name)-1 && name[i-1] != '/' && name[i+1] != '/':
			b.WriteByte('.')
		default:
			fmt.Fprintf(&b, "=%02X", c)
		}
	}
	return b.String()
}

// BlobPrefix is what every blob key of name starts with: its index key
// with its separators as '/' -- a clean filer path, with no "." or ".."
// segment, since a literal '.' is escaped -- and "@". The random rest
// follows.
func BlobPrefix(name string) string {
	return strings.ReplaceAll(Key(name), ".", "/") + "@"
}

// validBlobName reports a name ObjectMeta.BlobName may carry.
func validBlobName(s string) bool {
	if s == "" || len(s) > 128 || !plain(s[0]) || strings.Contains(s, "..") {
		return false
	}
	for i := range len(s) {
		if !plain(s[i]) && s[i] != '.' {
			return false
		}
	}
	return true
}

// validName refuses a name with an empty segment: a leading, trailing or
// doubled '/'. Every name clustarr writes is a path of segments, and List's
// prefix filter relies on it.
func validName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return fmt.Errorf("objects: %q is no object name: empty, or an empty segment", name)
	}
	return nil
}

// Name is the object name key was made from by Key.
func Name(key string) (string, error) {
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '.':
			b.WriteByte('/')
			continue
		case '=':
		default:
			b.WriteByte(key[i])
			continue
		}
		if i+2 >= len(key) {
			return "", fmt.Errorf("objects: key %q ends inside an escape", key)
		}
		hi, lo := unhex(key[i+1]), unhex(key[i+2])
		if hi < 0 || lo < 0 {
			return "", fmt.Errorf("objects: key %q has a malformed escape at %d", key, i)
		}
		b.WriteByte(byte(hi<<4 | lo))
		i += 2
	}
	return b.String(), nil
}

func plain(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}
