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

package observe_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mediactl/clustarr/pkg/library/ownership/observe"
)

// TestMain sends this package's findings to a file of its own: its tests
// write outside a share on purpose, to see the observer find it, and the
// run's gate (hack/ownership-gate.sh) reads every other package's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "observe-findings")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv(observe.FindingsEnv, filepath.Join(dir, "findings.jsonl")); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
