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

package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// printf writes to the report. A report that cannot be written has nowhere
// to say so.
func printf(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }

// stages times each step and reads, on Linux, the resident memory it started
// with and the most it reached.
type stages struct{ lines []string }

func (s *stages) run(name string, step func() error) error {
	debug.FreeOSMemory()
	// "5" resets VmHWM, the peak, to the present size.
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0o200)
	before := resident("VmRSS:")
	start := time.Now()
	err := step()
	took := time.Since(start)
	peak := resident("VmHWM:")
	s.lines = append(s.lines, fmt.Sprintf("%-28s %10s  rss before %6d MiB, peak %6d MiB, over %6d MiB",
		name, took.Round(time.Millisecond), before>>10, peak>>10, max(0, peak-before)>>10))
	return err
}

func (s *stages) write(w io.Writer) {
	printf(w, "\nstages\n%s\n", strings.Join(s.lines, "\n"))
}

// resident is a line of /proc/self/status in KiB, 0 where there is none.
func resident(field string) int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(b)) {
		if rest, ok := strings.CutPrefix(line, field); ok {
			f := strings.Fields(rest)
			if len(f) == 0 {
				return 0
			}
			v, _ := strconv.ParseInt(f[0], 10, 64)
			return v
		}
	}
	return 0
}
