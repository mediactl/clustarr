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

package cardigann

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// A bundle is a directory of Cardigann definitions loaded together at
// startup -- the corpus a cluster ships with rather than one an operator
// applies as IndexerDefinition objects one at a time.
//
// LoadBundle takes an fs.FS, so one loader serves both bundles index
// knows: the corpus compiled into the binary (app/indexer/bundle/embedded, a
// deflated zip read through archive/zip's *zip.Reader -- Prowlarr's
// definitions, added to the project by its owner on 2026-09-23, which
// superseded gap-fix ruling R-13's "embed nothing") and a directory an
// operator mounts (os.DirFS; what hack/sync-cardigann writes). The upstream
// licensing record R-13 was decided on is in hack/sync-cardigann's package
// doc.

// MaxDefinitionBytes is the largest definition LoadBundle accepts: the
// 1 MiB MaxLength on IndexerDefinition.spec.yaml, so every bundled
// definition can be created as an IndexerDefinition. The v11 corpus's
// largest file is 64 KB.
const MaxDefinitionBytes = 1 << 20

// BundledDefinition is one definition LoadBundle accepted.
type BundledDefinition struct {
	// File is the definition's file name within the bundle.
	File string
	// YAML is the file's bytes, unchanged -- what an IndexerDefinition's
	// spec.yaml would carry.
	YAML []byte
	// Definition is YAML loaded (schema-validated and decoded).
	Definition *Definition
}

// ID is the definition's own id, the name an Indexer's spec.definition
// selects it by.
func (b BundledDefinition) ID() string { return b.Definition.ID }

// objectNameInvalid is every run of characters a Kubernetes object name may
// not contain.
var objectNameInvalid = regexp.MustCompile(`[^a-z0-9.-]+`)

// ObjectName is the IndexerDefinition name a bundled definition is created
// under: its id as a DNS-1123 subdomain -- lower-cased, other characters
// replaced by "-", trimmed of leading and trailing separators, capped at 253.
// The corpus needs this once, for "Bittorrentfiles". The id itself is
// untouched in spec.yaml, which is what an Indexer's spec.definition
// resolves against. Both producers of bundle objects name them through
// this -- hack/sync-cardigann's manifests and index's bundle loader --
// so applying the one and mounting the other converge on the same objects
// instead of creating each definition twice. "" means the id yields no
// valid name.
func ObjectName(id string) string {
	name := objectNameInvalid.ReplaceAllString(strings.ToLower(id), "-")
	name = strings.Trim(name, "-.")
	if len(name) > 253 {
		name = strings.Trim(name[:253], "-.")
	}
	return name
}

// BundleIssue is one file LoadBundle refused, and why. Err is bounded (a
// schema failure is a *SchemaError), so it can go into a condition message.
type BundleIssue struct {
	File string
	Err  error
}

func (i BundleIssue) Error() string { return i.File + ": " + i.Err.Error() }

// Unwrap exposes the cause to errors.Is/As.
func (i BundleIssue) Unwrap() error { return i.Err }

// ErrDuplicateID is a BundleIssue's cause when a file declares an id another
// file already provides; see LoadBundle for which of them loads.
var ErrDuplicateID = errors.New("cardigann: duplicate definition id")

// ErrDefinitionTooLarge is a BundleIssue's cause when a file exceeds
// MaxDefinitionBytes.
var ErrDefinitionTooLarge = errors.New("cardigann: definition exceeds the size limit")

// LoadBundle loads every *.yml and *.yaml file at the root of fsys (not
// recursively), in name order. A file that fails -- too large, rejected by
// Load, or declaring an id another file provides -- is reported as a
// BundleIssue and skipped; one bad definition never keeps the rest from
// loading. The error is only for fsys itself failing (an unreadable
// directory), in which case nothing is returned.
//
// When several files declare one id, the file named after the id loads and
// the others are the duplicates; with none so named, the first in name
// order loads. A renamed upstream definition leaves its old file behind in
// a definitions folder: Prowlarr's bundle carries btsate.yml and
// torrent-explosiv.yml, stale copies of btstate.yml and explosiv-world.yml
// (whose `replaces` lists the old names) declaring the same ids. Plain name
// order kept the stale btsate.yml -- an older search API query -- and
// refused the current btstate.yml, until gap fix Z6. Prowlarr itself never
// meets the pair: it takes its list from indexers.prowlarr.com, which names
// only current files.
func LoadBundle(fsys fs.FS) ([]BundledDefinition, []BundleIssue, error) {
	names, err := bundleFiles(fsys)
	if err != nil {
		return nil, nil, err
	}

	var (
		loaded []BundledDefinition
		issues []BundleIssue
		winner = map[string]int{} // id -> index into loaded of the file that provides it
	)
	for _, name := range names {
		data, err := readCapped(fsys, name)
		if err != nil {
			issues = append(issues, BundleIssue{File: name, Err: err})
			continue
		}
		def, err := Load(data)
		if err != nil {
			issues = append(issues, BundleIssue{File: name, Err: err})
			continue
		}
		loaded = append(loaded, BundledDefinition{File: name, YAML: data, Definition: def})
		i := len(loaded) - 1
		if w, dup := winner[def.ID]; !dup || (!namedAfterID(loaded[w]) && namedAfterID(loaded[i])) {
			winner[def.ID] = i
		}
	}

	var out []BundledDefinition
	for i, b := range loaded {
		if w := winner[b.ID()]; w != i {
			issues = append(issues, BundleIssue{File: b.File, Err: fmt.Errorf("%w %q, provided by %s", ErrDuplicateID, b.ID(), loaded[w].File)})
			continue
		}
		out = append(out, b)
	}
	sort.SliceStable(issues, func(a, b int) bool { return issues[a].File < issues[b].File })
	return out, issues, nil
}

// readCapped reads name from fsys, refusing more than MaxDefinitionBytes
// without buffering past it.
func readCapped(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("cardigann: open %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(f, MaxDefinitionBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cardigann: read %s: %w", name, err)
	}
	if n > MaxDefinitionBytes {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrDefinitionTooLarge, MaxDefinitionBytes)
	}
	return buf.Bytes(), nil
}

// namedAfterID reports whether b's file name, less its extension, is its
// definition's id.
func namedAfterID(b BundledDefinition) bool { return namedAfter(b.File, b.ID()) }

// namedAfter reports a file named after the id it declares.
func namedAfter(file, id string) bool { return strings.TrimSuffix(file, path.Ext(file)) == id }

// bundleFiles is every *.yml and *.yaml file at fsys's root, in name order.
func bundleFiles(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("cardigann: read bundle: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(path.Ext(e.Name())) {
		case ".yml", ".yaml":
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// ScannedDefinition is a bundle file read without a parse: its bytes and the
// id its top-level id line declares.
type ScannedDefinition struct {
	File string
	YAML []byte
	ID   string
}

// ScanBundle reads the files LoadBundle reads and keeps, for each id, the
// one LoadBundle would load -- the file named after the id, else the first
// in name order -- taking each id from the document's top-level `id:` line:
// nothing is parsed or validated (the architect, 2026-12-02: the bundle
// loader's parse of all 752 definitions was 24% of a manager start's CPU on
// talos, at every start, for a bundle that changes only with a build).
// dups counts the files another was kept over. ok is false when a file's id
// cannot be read from a line -- none at the top level, or a file over
// MaxDefinitionBytes -- and LoadBundle must decide. The error is fsys's own.
func ScanBundle(fsys fs.FS) (defs []ScannedDefinition, dups int, ok bool, err error) {
	names, err := bundleFiles(fsys)
	if err != nil {
		return nil, 0, false, err
	}
	all := make([]ScannedDefinition, 0, len(names))
	winner := map[string]int{}
	for _, name := range names {
		data, err := readCapped(fsys, name)
		if err != nil {
			return nil, 0, false, nil
		}
		id := scanID(data)
		if id == "" {
			return nil, 0, false, nil
		}
		all = append(all, ScannedDefinition{File: name, YAML: data, ID: id})
		i := len(all) - 1
		if w, dup := winner[id]; !dup || (!namedAfter(all[w].File, id) && namedAfter(name, id)) {
			winner[id] = i
		}
	}
	for i, d := range all {
		if winner[d.ID] != i {
			dups++
			continue
		}
		defs = append(defs, d)
	}
	return defs, dups, true, nil
}

// scanID is the value of data's first top-level `id:` line, unquoted and
// without a trailing comment; "" for none.
func scanID(data []byte) string {
	for line := range strings.Lines(string(data)) {
		v, found := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "id:")
		if !found {
			continue
		}
		if i := strings.Index(v, " #"); i >= 0 {
			v = v[:i]
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		return v
	}
	return ""
}
