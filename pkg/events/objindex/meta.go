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

package objindex

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"sync"
)

// An entry's metadata is one string: a count, then each pair in key order
// as the key's number in the shared key table (or 0 and the key itself,
// once the table is full) and the value's length and bytes. The length is doubled, its low bit set for 64
// lower-case hex characters kept as the 32 bytes they spell. Key order makes
// the encoding canonical, so two maps are equal exactly when their
// encodings are, which is how a metadata-only change is noticed.

// maxKeys bounds the shared key table. An artwork object carries about
// twenty distinct keys in all; past the bound a key is written out in full,
// so a store whose keys never repeat costs its own bytes and no table.
const maxKeys = 1024

var keyTable = struct {
	sync.RWMutex
	ids   map[string]uint64 // key -> number, from 1
	names []string          // number-1 -> key
}{ids: map[string]uint64{}}

// keyID is k's number in the table, adding it when there is room; 0 when
// the table is full.
func keyID(k string) uint64 {
	keyTable.RLock()
	id, ok := keyTable.ids[k]
	keyTable.RUnlock()
	if ok {
		return id
	}
	keyTable.Lock()
	defer keyTable.Unlock()
	if id, ok := keyTable.ids[k]; ok {
		return id
	}
	if len(keyTable.names) >= maxKeys {
		return 0
	}
	k = string([]byte(k)) // own copy: never keep the caller's buffer
	keyTable.names = append(keyTable.names, k)
	id = uint64(len(keyTable.names))
	keyTable.ids[k] = id
	return id
}

// keyNames is the table as it stands: it only grows, so the slice stays
// good for every number it holds.
func keyNames() []string {
	keyTable.RLock()
	defer keyTable.RUnlock()
	return keyTable.names
}

// encodeMeta is m's encoding; "" for an empty or nil map.
func encodeMeta(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	b := make([]byte, 0, 16+len(m)*24)
	b = binary.AppendUvarint(b, uint64(len(m)))
	for _, k := range keys {
		id := keyID(k)
		b = binary.AppendUvarint(b, id)
		if id == 0 {
			b = binary.AppendUvarint(b, uint64(len(k)))
			b = append(b, k...)
		}
		v := m[k]
		if len(v) == 2*sha256.Size && lowerHex(v) {
			// A digest (a rendition's reference to its original, an overlay's
			// source) is kept as its 32 bytes.
			var raw [sha256.Size]byte
			_, _ = hex.Decode(raw[:], []byte(v))
			b = binary.AppendUvarint(b, sha256.Size<<1|1)
			b = append(b, raw[:]...)
			continue
		}
		b = binary.AppendUvarint(b, uint64(len(v))<<1)
		b = append(b, v...)
	}
	return string(b)
}

// decodeMeta is the map s encodes, nil for "". Its values are substrings of
// s, so a decode allocates the map and the digests it holds as bytes.
func decodeMeta(s string) map[string]string {
	if s == "" {
		return nil
	}
	names := keyNames()
	n, i := uvarint(s, 0)
	m := make(map[string]string, n)
	for range n {
		var id, l uint64
		id, i = uvarint(s, i)
		var k string
		if id == 0 {
			l, i = uvarint(s, i)
			k, i = s[i:i+int(l)], i+int(l)
		} else {
			k = names[id-1]
		}
		l, i = uvarint(s, i)
		isHex := l&1 == 1
		l >>= 1
		if isHex {
			m[k] = hex.EncodeToString([]byte(s[i : i+int(l)]))
		} else {
			m[k] = s[i : i+int(l)]
		}
		i += int(l)
	}
	return m
}

// uvarint reads the uvarint at s[i:], returning it and the index after it.
func uvarint(s string, i int) (uint64, int) {
	var v uint64
	for shift := uint(0); ; shift += 7 {
		c := s[i]
		i++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, i
		}
	}
}
