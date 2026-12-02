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

package observe

import (
	"encoding/json"
	"os"
	"sync"
)

// FindingsEnv names a file every observer in the process appends its
// findings to, one JSON object a line, when it is set: the strict mode a
// test run uses in place of the waived observation weeks (the
// native-columns plan, N0). A test store is shared by every test of a
// binary, and the manager a start test runs opens its own, so no one test
// owns a finding: the run's gate reads the file (an empty file, once the
// tests that write as a foreign manager on purpose are set aside).
const FindingsEnv = "CLUSTARR_OWNERSHIP_FINDINGS"

// Finding is one write static ownership would refuse or compose
// differently, or one the observer could not check.
type Finding struct {
	What        string   `json:"what"` // violation, divergence or error
	Kind        string   `json:"kind"`
	Manager     string   `json:"manager"`
	Subresource string   `json:"subresource"`
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Error       string   `json:"error,omitempty"`
}

var findings struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// record appends f to the findings file, when one is named. The name is
// read at each finding (findings are rare), so a test that sets it late
// is heard.
//
// Each finding is one write(2) of one whole line on an O_APPEND file, and
// the suites' test binaries run in parallel (go test -p) into that one
// file: on Linux a regular file's write holds the inode's lock for the
// whole call and O_APPEND places it at the end inside that lock, so two
// binaries' lines never interleave (a finding is a few hundred bytes; a
// short write to a regular file happens only on a full disk, where the
// gate's json.loads fails the run loudly rather than passing it).
func record(f Finding) {
	path := os.Getenv(FindingsEnv)
	if path == "" {
		return
	}
	line, err := json.Marshal(f)
	if err != nil {
		return
	}
	findings.mu.Lock()
	defer findings.mu.Unlock()
	if findings.path != path {
		if findings.f != nil {
			_ = findings.f.Close()
		}
		findings.f, _ = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		findings.path = path
	}
	if findings.f != nil {
		_, _ = findings.f.Write(append(line, '\n'))
	}
}
