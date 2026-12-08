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

// Command manager runs every Clustarr reconciler in one process (spec §3.4).
package main

import (
	"os"
	"runtime"
	"strings"

	_ "github.com/KimMachineGun/automemlimit"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/internal/cli/manager"
)

// heapSampleRate is the manager's heap-profile sampling rate: one sample
// per 4 MiB allocated, where Go's default is one per 512 KiB. The runtime
// keeps a record for every distinct call stack it has sampled, for the life
// of the process: 32 MiB of them in the talos manager after seven hours
// (2026-12-08), more than any one of its caches. A profile at this rate
// still shows every holder of more than a few MB.
const heapSampleRate = 4 << 20

func init() { runtime.MemProfileRate = profileRate(os.Getenv("GODEBUG"), runtime.MemProfileRate) }

// profileRate is the sampling rate to run with: heapSampleRate, unless
// GODEBUG names one (memprofilerate=N), which the runtime has already set
// as current.
func profileRate(godebug string, current int) int {
	for _, setting := range strings.Split(godebug, ",") {
		if strings.HasPrefix(strings.TrimSpace(setting), "memprofilerate=") {
			return current
		}
	}
	return heapSampleRate
}

func main() { cli.Main(manager.NewCommand) }
