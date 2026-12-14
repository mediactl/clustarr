/*
Copyright 2026 The clustarr Authors.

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

package usenet

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// rar5Signature opens a RAR 5 archive file.
var rar5Signature = []byte("Rar!\x1a\x07\x01\x00")

// RAR 5 header fields read here (the format's technote).
const (
	rar5MainHeader   = 1
	rar5HasExtraArea = 0x0001
	rar5HasDataArea  = 0x0002
	rar5IsVolume     = 0x0001
	rar5HasVolNumber = 0x0002
	// rar5HeadBytes holds the signature and a main header through its
	// volume number: five fields of at most ten bytes after the checksum.
	rar5HeadBytes = 64
)

// rar5VolumeNumber is the place in its set a RAR 5 volume's own main header
// gives it, counted from 0: the format numbers every volume after the first
// there. ok is false for a file that says no such thing: another format (a
// RAR 4 main header carries no number), an archive that is no volume of a
// set, headers that are encrypted, and bytes that start no archive at all
// -- a self-extracting stub, a hole where an article is missing.
func rar5VolumeNumber(path string) (n int, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, rar5HeadBytes)
	k, _ := io.ReadFull(f, head)
	return parseRar5VolumeNumber(head[:k])
}

// parseRar5VolumeNumber reads rar5VolumeNumber's answer from a file's
// first bytes.
func parseRar5VolumeNumber(head []byte) (n int, ok bool) {
	if !bytes.HasPrefix(head, rar5Signature) || len(head) < len(rar5Signature)+4 {
		return 0, false
	}
	b := head[len(rar5Signature)+4:] // past the header's checksum
	field := func() uint64 {
		v, size := binary.Uvarint(b)
		if size <= 0 {
			ok = false
			return 0
		}
		b = b[size:]
		return v
	}
	ok = true
	_ = field() // header size
	typ, flags := field(), field()
	if !ok || typ != rar5MainHeader {
		return 0, false // an encryption header comes first when headers are encrypted
	}
	if flags&rar5HasExtraArea != 0 {
		_ = field()
	}
	if flags&rar5HasDataArea != 0 {
		_ = field()
	}
	archive := field()
	if !ok || archive&rar5IsVolume == 0 {
		return 0, false
	}
	if archive&rar5HasVolNumber == 0 {
		return 0, true
	}
	number := field()
	if !ok || number == 0 || number > 1<<20 {
		return 0, false
	}
	return int(number), true
}

// volumeNumberPlan is the names the volumes of a new-numbered RAR set are
// to take when its listing numbers them otherwise than they number
// themselves. names are the job's files as they are on disk; number is file
// i's own account (rar5VolumeNumber), ok false where it gives none.
//
// A set is the files that share a name before ".partNN.rar". It is left
// alone unless every one of its volumes says which it is and together they
// say 1 to N once each: a set short of a volume, or one whose listing mixes
// two posts, has no order to restore, and the unpacker judges it as before.
// It is left alone, too, when the listing already counts as the volumes do,
// in digits of one width. Otherwise every volume takes
// "<set>.part<its number>.rar", in two digits or as many as the count
// needs -- the names an unpacker follows from the first volume.
func volumeNumberPlan(names []string, number func(i int) (n int, ok bool)) []plannedRename {
	type volume struct {
		i            int
		stem, digits string
		at           int
	}
	sets := map[string][]volume{}
	var order []string
	for i, name := range names {
		m := rarPartRE.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		set := strings.ToLower(m[1])
		if _, seen := sets[set]; !seen {
			order = append(order, set)
		}
		sets[set] = append(sets[set], volume{i: i, stem: m[1], digits: m[2]})
	}
	var plan []plannedRename
	for _, set := range order {
		vols := sets[set]
		if len(vols) < 2 {
			continue
		}
		taken := make([]bool, len(vols))
		whole, agree, stem := true, true, vols[0].stem
		for k := range vols {
			v := &vols[k]
			n, ok := number(v.i)
			if !ok || n >= len(vols) || taken[n] {
				whole = false
				break
			}
			taken[n], v.at = true, n
			if n == 0 {
				stem = v.stem
			}
			if listed, err := strconv.Atoi(v.digits); err != nil || listed != n+1 || len(v.digits) != len(vols[0].digits) {
				agree = false
			}
		}
		if !whole || agree {
			continue
		}
		width := max(2, len(strconv.Itoa(len(vols))))
		for _, v := range vols {
			if to := fmt.Sprintf("%s.part%0*d.rar", stem, width, v.at+1); to != names[v.i] {
				plan = append(plan, plannedRename{i: v.i, to: to})
			}
		}
	}
	return plan
}

// renumberVolumes gives the volumes of a RAR 5 set the numbers their own
// headers carry, when the NZB lists them under others, and reports how many
// it renamed.
//
// An indexer's NZB can number a set its own way. nzbgeek lists a post made
// under a scrambled name as "<release>.partNN.rar" and numbers the files in
// an order of its own: "The Incal 001 [2001] 1" (talos, 2026-12-14; owner:
// "Why does the following manual search download fail ... `The files could
// not be written`") lists the set's second volume as part01, its first as
// part02, and its tenth and eleventh as part010 and part011, while the
// articles name them ".part01.rar" to ".part11.rar" as their headers do.
// The unpacker opened the listed part01 and the decoder refused it, "bad
// volume number", with every article in hand; twelve more NZBs of that
// series were numbered as loosely. A listing that reads as one tidy set is
// what renameStrayVolumes leaves alone, so the wire names were never asked.
//
// The headers are asked here instead, as SABnzbd's rar_renamer asks them:
// they are the set's own order whatever a listing or an article's name
// says, and the unpacker checks every one again. A name a par2 set records
// stays (par2 would no longer find the file), and a RAR 4 set is not read:
// its main header carries no number.
func (j *job) renumberVolumes(ctx context.Context) int {
	dir := j.contentDir()
	j.mu.Lock()
	kept := make(map[string]bool, len(j.par2Names))
	for _, n := range j.par2Names {
		kept[n] = true
	}
	j.mu.Unlock()
	names := make([]string, len(j.nzb.Files))
	for i, f := range j.nzb.Files {
		names[i] = safeName(f.Name)
	}
	plan := volumeNumberPlan(names, func(i int) (int, bool) {
		if kept[j.nzb.Files[i].Name] {
			return 0, false
		}
		return rar5VolumeNumber(filepath.Join(dir, names[i]))
	})
	if len(plan) == 0 {
		return 0
	}
	renamed := j.renameSet(ctx, plan)
	logging.FromContext(ctx).InfoContext(ctx, "usenet: a RAR set's volumes take the numbers their headers carry",
		"download", j.id, "volumes", renamed)
	return renamed
}
