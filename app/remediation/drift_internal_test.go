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

package remediation

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// TestDriftIsAnAuditPassThatWrote (C4): a pass has drifted when its only
// trigger was the audit lane's, its key was not due, and it wrote; it is
// counted against what wrote first.
func TestDriftIsAnAuditPassThatWrote(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	wrote := &passInfo{wrote: true, by: "status", fields: []string{"transcode"}}
	for _, tc := range []struct {
		name     string
		triggers []string
		due      time.Time
		info     *passInfo
		planner  string
		drifted  bool
		miss     bool
	}{
		{name: "an audit pass that wrote", triggers: []string{TriggerPacer}, info: wrote, planner: "status", drifted: true},
		{name: "one whose due is still to come", triggers: []string{TriggerPacer}, due: now.Add(time.Hour), info: wrote, planner: "status", drifted: true},
		{name: "one that kept", triggers: []string{TriggerPacer}, info: &passInfo{}},
		{name: "a version-lane pass that wrote", triggers: []string{TriggerVersion}, info: wrote},
		{name: "an audit pass whose due had come", triggers: []string{TriggerPacer}, due: now.Add(-time.Minute), info: wrote},
		{name: "a pass the audit and an event asked for", triggers: []string{TriggerPacer, "S1"}, info: wrote},
		{name: "an event's pass", triggers: []string{"S1"}, info: wrote},
		// The on-demand audit (C9): its passes are judged as the audit
		// lane's, and a write is also its miss.
		{name: "an on-demand pass that wrote", triggers: []string{TriggerAudit}, info: wrote, planner: "status", drifted: true, miss: true},
		{name: "an on-demand pass whose due had come", triggers: []string{TriggerAudit}, due: now.Add(-time.Minute), info: wrote, miss: true},
		{name: "an on-demand pass that kept", triggers: []string{TriggerAudit}, info: &passInfo{}, miss: true},
		{name: "an on-demand pass an event also asked for", triggers: []string{TriggerAudit, "S1"}, info: wrote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planner, drifted := driftOf(tc.triggers, tc.due, now, tc.info)
			assert.Equal(t, tc.drifted, drifted)
			assert.Equal(t, tc.planner, planner)
			assert.Equal(t, tc.miss, onDemandMiss(tc.triggers), "counted as the on-demand audit's when it drifts")
		})
	}
}

// TestEveryDriftReasonNamesItsEventMapping (C4, A1-12): every reason the
// package counts drift under has a row in driftReasons naming the event
// mapping whose fix would have prevented it.
func TestEveryDriftReasonNamesItsEventMapping(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	consts := map[string]string{}
	var calls []*ast.CallExpr
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if i < len(n.Values) {
						if lit, ok := n.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							consts[name.Name] = v
						}
					}
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "countDrift" {
					calls = append(calls, n)
				}
			}
			return true
		})
	}
	require.NotEmpty(t, calls)
	for _, c := range calls {
		require.Len(t, c.Args, 5)
		var reason string
		switch a := c.Args[3].(type) {
		case *ast.Ident:
			reason = consts[a.Name]
		case *ast.BasicLit:
			reason, _ = strconv.Unquote(a.Value)
		case *ast.SelectorExpr:
			if a.Sel.Name == "reason" { // an invariant's: the invariants list is held below
				continue
			}
			t.Errorf("%s: a drift reason is a constant, a literal or an invariant's reason", fset.Position(c.Pos()))
			continue
		default:
			t.Errorf("%s: a drift reason is a constant or a literal, so this test can read it", fset.Position(c.Pos()))
			continue
		}
		assert.NotEmpty(t, driftReasons[reason], "%s counts drift as %q, which names no event mapping in driftReasons", fset.Position(c.Pos()), reason)
	}
	for _, inv := range invariants {
		assert.NotEmpty(t, driftReasons[inv.reason], "the invariant %q names no event mapping in driftReasons", inv.reason)
	}
	for reason, mapping := range driftReasons {
		assert.NotEmpty(t, mapping, "%s names no mapping", reason)
	}
}

// invariantRows answers fixed keys per reason and records repairs.
type invariantRows struct {
	keys     map[string][]Key
	asked    []string
	repaired int
}

func (r *invariantRows) Invariant(_ context.Context, reason string, _ int) ([]Key, error) {
	r.asked = append(r.asked, reason)
	return r.keys[reason], nil
}

func (r *invariantRows) RepairIndexOrphans(context.Context) error { r.repaired++; return nil }

// TestEachInvariantRunsAtItsMinuteOnceAnHour (C4; A1-11, the architect's
// jitter): each invariant runs at a minute of its own, once an hour; every
// key it finds is drift under its reason; an orphaned index row is repaired
// by the store, any other key passed through the fan-out.
func TestEachInvariantRunsAtItsMinuteOnceAnHour(t *testing.T) {
	gone := Key{Kind: KindIssue, Namespace: "media", Name: "gone"}
	dangling := Key{Kind: KindMediaFile, Namespace: "media", Name: "backs-nothing"}
	rows := &invariantRows{keys: map[string][]Key{driftIndexOrphan: {gone}, driftMediaRefDangling: {dangling}}}
	f := &FanOut{}
	r := &invariantRunner{reader: rows, fanOut: f}
	minutes := map[int]bool{}
	for _, inv := range invariants {
		minutes[minuteOf(inv.reason)] = true
	}
	assert.Greater(t, len(minutes), 1, "not all at one minute")

	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	orphans0 := counted(t, metrics.AuditDriftTotal, "Issue", "index", driftIndexOrphan, "")
	dangling0 := counted(t, metrics.AuditDriftTotal, "MediaFile", "import", driftMediaRefDangling, "")
	tickAll := func(from time.Time, span time.Duration) {
		for m := time.Duration(0); m < span; m += time.Minute {
			now := from.Add(m)
			r.now = func() time.Time { return now }
			r.tick(context.Background())
		}
	}
	tickAll(t0, time.Hour)
	assert.Len(t, rows.asked, len(invariants), "each once in an hour")
	assert.Equal(t, orphans0+1, counted(t, metrics.AuditDriftTotal, "Issue", "index", driftIndexOrphan, ""))
	assert.Equal(t, dangling0+1, counted(t, metrics.AuditDriftTotal, "MediaFile", "import", driftMediaRefDangling, ""))
	assert.Equal(t, 1, rows.repaired, "the store drops orphaned index rows")
	assert.Equal(t, 1, f.Pending(), "the dangling file is passed")

	tickAll(t0.Add(time.Hour), time.Hour)
	assert.Len(t, rows.asked, 2*len(invariants), "once again the next hour")
}

// checkedObjects records what the index check was handed.
type checkedObjects struct{ objs []client.Object }

func (c *checkedObjects) CheckIndex(_ context.Context, obj client.Object) {
	c.objs = append(c.objs, obj)
}

// TestOnlyAnAuditPassChecksItsIndexRows (C4): the index check is handed
// the object an audit-lane pass read, and nothing for any other pass.
func TestOnlyAnAuditPassChecksItsIndexRows(t *testing.T) {
	checker := &checkedObjects{}
	r := &Reconciler{IndexCheck: checker}
	obj := &unstructured.Unstructured{}
	for _, triggers := range [][]string{{TriggerVersion}, {"S1"}, {TriggerPacer, "S1"}, {TriggerDue}} {
		r.auditIndex(withTriggers(context.Background(), triggers), &passInfo{obj: obj})
	}
	assert.Empty(t, checker.objs)
	r.auditIndex(withTriggers(context.Background(), []string{TriggerPacer}), &passInfo{obj: obj})
	assert.Equal(t, []client.Object{obj}, checker.objs)
	r.auditIndex(withTriggers(context.Background(), []string{TriggerPacer}), &passInfo{})
	assert.Len(t, checker.objs, 1, "a pass that read nothing")
}

// TestAnOnDemandAuditsDriftHasItsOwnReason (C9; the architect, A1-12): an
// on-demand audit's drifted pass counts as ondemand_wrote and as that
// audit's miss, never as audit_wrote; the audit lane's counts as
// audit_wrote and is no miss. Drift per reason keeps an operator's request
// apart from the daily audit.
func TestAnOnDemandAuditsDriftHasItsOwnReason(t *testing.T) {
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "reasoned"}
	count := func(reason string) float64 {
		return counterValue(t, metrics.AuditDriftTotal.WithLabelValues(string(k.Kind), "status", reason, ""))
	}
	miss := func() float64 {
		return counterValue(t, metrics.AuditOnDemandMissesTotal.WithLabelValues(string(k.Kind), "status"))
	}
	audit0, ondemand0, miss0 := count(driftAuditWrote), count(driftOnDemandWrote), miss()

	countAuditDrift(t.Context(), k, []string{TriggerAudit}, "status", nil, driftAt{})
	assert.Equal(t, ondemand0+1, count(driftOnDemandWrote), "the on-demand audit's reason")
	assert.Equal(t, audit0, count(driftAuditWrote), "never the daily audit's")
	assert.Equal(t, miss0+1, miss(), "and its miss")

	countAuditDrift(t.Context(), k, []string{TriggerPacer}, "status", nil, driftAt{})
	assert.Equal(t, audit0+1, count(driftAuditWrote), "the audit lane's reason")
	assert.Equal(t, ondemand0+1, count(driftOnDemandWrote))
	assert.Equal(t, miss0+1, miss(), "no miss")
}

// TestADriftSaysWhetherItsKeyWasPassedSinceTheStart (the architect's
// condition B, 2026-12-02): under resume the shadow judge is off, and an
// audit pass that writes is the live detector. since_start tells a key the
// start should have woken -- no pass since the latest start: true -- from
// an event mapping missing in steady state (false); an invariant's drift,
// which is no pass, carries none. Falsify by labelling every drift alike.
func TestADriftSaysWhetherItsKeyWasPassedSinceTheStart(t *testing.T) {
	started := time.Date(2026, 12, 2, 13, 54, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		started  time.Time
		lastPass time.Time
		want     string
	}{
		{name: "never passed", started: started, want: "true"},
		{name: "last passed before the start", started: started, lastPass: started.Add(-time.Hour), want: "true"},
		{name: "passed since the start", started: started, lastPass: started.Add(time.Minute), want: "false"},
		{name: "no start known", lastPass: started, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sinceStart(tc.started, tc.lastPass))
		})
	}

	k := Key{Kind: KindEpisode, Namespace: "media", Name: "missed"}
	count := func(since string) float64 {
		return counterValue(t, metrics.AuditDriftTotal.WithLabelValues(string(k.Kind), "status", driftAuditWrote, since))
	}
	true0, false0 := count("true"), count("false")
	countAuditDrift(t.Context(), k, []string{TriggerPacer}, "status", nil, driftAt{started: started, lastPass: started.Add(-time.Hour), now: started.Add(3 * time.Hour)})
	assert.Equal(t, true0+1, count("true"), "a key the start should have woken")
	assert.Equal(t, false0, count("false"))
	countAuditDrift(t.Context(), k, []string{TriggerPacer}, "status", nil, driftAt{started: started, lastPass: started.Add(time.Hour), now: started.Add(3 * time.Hour)})
	assert.Equal(t, false0+1, count("false"), "an event mapping missing in steady state")
}

// TestAProviderChangeAheadOfAContainersDueIsItsOwnDrift (the architect,
// 2026-12-02): an audit pass of a container whose daily fan-out is still
// due, that wrote only its children's provider fields (catalog-series'
// Episodes, catalog-fanout's Issues), found a provider change the daily
// fan-out would have applied within a day: provider_ahead_of_due, counted
// and no on-demand miss -- shows add and retitle episodes all the time. A
// pass that also wrote anything of its own, a container with no due on
// record, or a kind that is no container, is drift that alerts. Falsify by
// counting every such pass as ondemand_wrote.
func TestAProviderChangeAheadOfAContainersDueIsItsOwnDrift(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 43, 0, 0, time.UTC)
	due := now.Add(4 * time.Hour)
	for _, tc := range []struct {
		name    string
		kind    KeyKind
		due     time.Time
		writers []string
		want    bool
	}{
		{name: "a Series that wrote only its Episodes' provider fields", kind: KindSeries, due: due, writers: []string{writerChildProvider}, want: true},
		{name: "a Comic that wrote only its Issues'", kind: KindComic, due: due, writers: []string{writerChildProvider}, want: true},
		{name: "and its own status too", kind: KindSeries, due: due, writers: []string{writerChildProvider, "item"}},
		{name: "a container with no due on record", kind: KindSeries, writers: []string{writerChildProvider}},
		{name: "a container whose due has come", kind: KindSeries, due: now.Add(-time.Minute), writers: []string{writerChildProvider}},
		{name: "no container", kind: KindMovie, due: due, writers: []string{writerChildProvider}},
		{name: "nothing written", kind: KindSeries, due: due},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, providerAheadOfDue(tc.kind, tc.due, now, tc.writers))
		})
	}

	k := Key{Kind: KindSeries, Namespace: "media", Name: "show"}
	count := func(reason string) float64 {
		return counterValue(t, metrics.AuditDriftTotal.WithLabelValues(string(k.Kind), "apply", reason, "false"))
	}
	miss := func() float64 {
		return counterValue(t, metrics.AuditOnDemandMissesTotal.WithLabelValues(string(k.Kind), "apply"))
	}
	ahead0, wrote0, miss0 := count(driftProviderAhead), count(driftOnDemandWrote), miss()
	countAuditDrift(t.Context(), k, []string{TriggerAudit}, "apply", nil, driftAt{started: now.Add(-time.Hour), lastPass: now.Add(-time.Minute), now: now, providerAhead: true})
	assert.Equal(t, ahead0+1, count(driftProviderAhead))
	assert.Equal(t, wrote0, count(driftOnDemandWrote), "a provider change ahead of its due was counted as a miss")
	assert.Equal(t, miss0, miss(), "a provider change ahead of its due was counted as the start's miss")
}

// TestAChildsProviderApplyIsNamedInThePassRecord: a status apply under
// catalog-series or catalog-fanout -- which write only an Episode's or an
// Issue's provider fields -- is the pass's child-provider write; any other
// manager's is "apply". Falsify by naming every status apply "apply".
func TestAChildsProviderApplyIsNamedInThePassRecord(t *testing.T) {
	owner := func(m k8s.FieldManager) []client.SubResourceApplyOption {
		return []client.SubResourceApplyOption{client.FieldOwner(string(m)), client.ForceOwnership}
	}
	assert.Equal(t, writerChildProvider, statusApplyWriter(owner(k8s.ManagerCatalogSeries)))
	assert.Equal(t, writerChildProvider, statusApplyWriter(owner(k8s.ManagerCatalogFanout)))
	assert.Equal(t, "apply", statusApplyWriter(owner(k8s.ManagerCatalog)))
	assert.Equal(t, "apply", statusApplyWriter(nil))
}
