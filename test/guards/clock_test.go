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

package guards

// The clock guard (the resumable-reconcile design §5, the time test; the
// architect's ruling of 2026-11-28). What a pass of the loop plans must be
// a function of what it read and of one moment, the pass's (the loop's
// Clock, handed to the stages in their view and to a kind's own pass as
// itempass.Now), so that the same item read later plans the same until the
// due time it named -- and so that the time test can move the moment. A
// planner, stage or kind that asks the process's clock itself cannot be
// moved by a test and would pass the time test while depending on the
// clock. So the loop and the kinds' controllers call time.Now, time.Since
// and time.Until nowhere but in the places listed here, each with what it
// is for.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/test/installtest"
)

// clockScanDirs are the trees whose code plans a pass, and the shared rules
// those plans call (a file walks as itself).
var clockScanDirs = []string{
	"app/remediation", "app/catalog/controller", "app/catalog/searchplan", "app/catalog/grabplan",
	"pkg/metadata/refresh.go", "app/catalog/metadatainputs",
}

// clockTestSupport are directories under them no binary links.
var clockTestSupport = []string{"app/remediation/remediationtest", "app/remediation/itemtest"}

// clockReads are the files that read the process's clock, with how many
// times and why none of them is a plan's. A new read is a new line here,
// with its reason, or it takes the pass's moment.
var clockReads = map[string]struct {
	n   int
	why string
}{
	"app/catalog/controller/itempass/itempass.go": {1, "the pass's moment itself: the process's clock outside a staged pass"},
	"app/remediation/invariants.go":               {3, "the invariants' tick (C4): which runs at this minute (2), and how long one run took (1, metrics)"},
	"app/remediation/pacer.go":                    {1, "the pacer's tick (C3): its lanes' credit and its stats, not any pass's plan"},
	"app/remediation/dueloader.go":                {1, "the due loader's tick (C2): which keys to add and how long until each is due, not any pass's plan"},
	"app/remediation/items.go":                    {8, "the item pass's injected clock, defaulting here (1); how long a pass and its phases took (7, metrics)"},
	"app/remediation/itemstage.go":                {2, "how long a stage took (metrics)"},
	"app/remediation/isolate.go":                  {2, "how long a planner took (metrics)"},
	"app/remediation/reconciler.go":               {4, "the loop's injected clock, defaulting here (2); how long a pass took (2, metrics)"},
	"app/remediation/manager/register.go":         {1, "the loop's injected clock, defaulting here: the pacer and the backlog gate take the same one"},
	"app/remediation/artwork/stage.go":            {1, "the artwork stage's injected clock, defaulting here"},
	"app/remediation/downloads/stage.go":          {1, "the downloads stage's injected clock, defaulting here"},
	"app/remediation/grab/stage.go":               {1, "the grab stage's injected clock, defaulting here"},
	"app/remediation/search/stage.go":             {1, "the search stage's injected clock, defaulting here"},
	"app/remediation/search/sources.go":           {1, "the search ledger source's injected clock, defaulting here"},
	"app/remediation/backlog.go":                  {1, "the subtitle backlog gate's injected clock, defaulting here"},
	"app/remediation/io.go":                       {1, "the IO executor's clock, for how old a stat is"},
	"app/remediation/rename/actuator.go":          {1, "the rename actuator's injected clock, defaulting here"},
	"app/remediation/itemeffects.go":              {1, "an effect's own bookkeeping after its apply landed: when the indexer's grab was counted"},
	"app/remediation/wakes.go":                    {3, "the start's settle: when the first pass began, when the queue went quiet; the passes' clock defaulting to the process's in a table built without a reconciler (moment)"},
	"app/remediation/shadow.go":                   {4, "the start's reckoning: the due horizon, an incarnation's name, the first passes' wait for it"},
	"app/remediation/lists.go":                    {1, "an incarnation's name when a kind's sequence starts over"},
	"app/remediation/manager/loopend.go":          {2, "how long the writers waited for the passes at a stop (a log line)"},
	// Not passes of the loop: controllers of their own and runnables,
	// which the time test does not hold.
	"app/catalog/controller/wantedcron/runnable.go":       {1, "the sweep's own clock, injected, defaulting here"},
	"app/catalog/controller/backlogsearch/controller.go":  {1, "the BacklogSearch controller's clock, injected, defaulting here"},
	"app/catalog/controller/search/reconciler.go":         {1, "the Search controller's clock, injected, defaulting here"},
	"app/catalog/controller/overlayprofile/controller.go": {1, "a render task's timestamp, in the OverlayProfile controller"},
	"app/catalog/controller/metadatarefresh/refresher.go": {1, "a forced refresh task's timestamp, in the refresh-annotation controller"},
	"app/catalog/controller/metadataprovider/prober.go":   {1, "the provider probe's lookback"},
}

// scanForClockReads is each production file under root's clockScanDirs
// with how often it calls time.Now, time.Since or time.Until, and how many
// files were read.
func scanForClockReads(root string) (reads map[string]int, checked int, err error) {
	reads = map[string]int{}
	for _, dir := range clockScanDirs {
		walkErr := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				for _, skip := range clockTestSupport {
					if rel == skip {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			checked++
			local := ""
			for _, imp := range f.Imports {
				if ip, _ := strconv.Unquote(imp.Path.Value); ip == "time" {
					local = "time"
					if imp.Name != nil {
						local = imp.Name.Name
					}
				}
			}
			if local == "" {
				return nil
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == local {
					switch sel.Sel.Name {
					case "Now", "Since", "Until":
						reads[rel]++
					}
				}
				return true
			})
			return nil
		})
		if walkErr != nil {
			return nil, 0, walkErr
		}
	}
	return reads, checked, nil
}

// TestThePassesReadOneClock: no planner, stage, actuator or kind reads the
// process's clock. A read counts wherever time.Now, time.Since or
// time.Until is named, called or handed on as a value (`clock = time.Now`).
func TestThePassesReadOneClock(t *testing.T) {
	reads, checked, err := scanForClockReads(installtest.RepoRoot(t))
	require.NoError(t, err)
	require.Greater(t, checked, 150, "the walk found too few files; it is not looking where it thinks it is")
	var files []string
	for f := range reads {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		allowed, listed := clockReads[f]
		switch {
		case !listed:
			t.Errorf("%s reads the process's clock %d time(s): a pass plans at its own moment (a stage's view, itempass.Now, the planner's View.Now); a read that is no plan's is listed in clockReads with its reason", f, reads[f])
		case reads[f] != allowed.n:
			t.Errorf("%s reads the process's clock %d time(s), clockReads lists %d (%s): a new read takes the pass's moment, or the list says why not", f, reads[f], allowed.n, allowed.why)
		}
	}
	for f, allowed := range clockReads {
		assert.NotEmpty(t, allowed.why, "%s is listed with no reason", f)
		if _, ok := reads[f]; !ok {
			t.Errorf("%s is listed in clockReads and reads no clock any more: the list names what is gone", f)
		}
	}
}
