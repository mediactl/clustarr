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

package childsync_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/daily"
)

// The memo table (2026-11-10 design D2): a container fans out once per
// process, and again only when its spec generation or its metadata refresh
// moved since the last complete fan-out. The add options are no input
// (childsync.Key): every container keyed its fan-outs under the flag true,
// so the Key no longer carries one.
func TestTheMemoIsDueOnlyWhenAFanOutInputMoved(t *testing.T) {
	at := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	base := childsync.KeyAt(3, at)
	for name, tc := range map[string]struct {
		synced  *childsync.Key // nil: never synced
		now     childsync.Key
		wantDue bool
	}{
		"never fanned out":           {nil, base, true},
		"nothing moved":              {&base, base, false},
		"the spec moved":             {&base, childsync.KeyAt(4, at), true},
		"the metadata was refreshed": {&base, childsync.KeyAt(3, at.Add(time.Hour)), true},
		"the refresh read in another zone": {
			&base, childsync.KeyAt(3, at.In(time.FixedZone("west", -5*3600))), false,
		},
		// metav1.Time is stored to the second: the refresh a pass carries
		// at nanoseconds (a record just incorporated) is the one it reads
		// back from the apiserver.
		"the refresh carried at nanoseconds before its round trip": {
			&base, childsync.KeyAt(3, at.Add(123*time.Millisecond)), false,
		},
		"the refresh moved by a whole second": {
			&base, childsync.KeyAt(3, at.Add(time.Second)), true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var m childsync.Memo
			uid := types.UID("u-1")
			if tc.synced != nil {
				m.Synced(nil, uid, *tc.synced, true, time.Now())
			}
			assert.Equal(t, tc.wantDue, m.Due(nil, uid, tc.now, true, time.Now()))
		})
	}
}

// A container without metadata has no Key: it is always due and records
// nothing, so the first pass after its metadata lands fans out.
func TestAContainerWithoutMetadataIsAlwaysDue(t *testing.T) {
	var m childsync.Memo
	uid := types.UID("u-2")
	k := childsync.KeyAt(1, time.Time{})
	assert.True(t, m.Due(nil, uid, k, false, time.Now()))
	m.Synced(nil, uid, k, false, time.Now())
	assert.True(t, m.Due(nil, uid, k, false, time.Now()), "a sync without metadata records nothing")
	assert.True(t, m.Due(nil, uid, k, true, time.Now()), "and the first pass with metadata is due")
}

// Each UID is remembered on its own, and Forget drops one.
func TestTheMemoIsPerUIDAndForgets(t *testing.T) {
	var m childsync.Memo
	k := childsync.KeyAt(1, time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC))
	m.Synced(nil, "a", k, true, time.Now())
	assert.False(t, m.Due(nil, "a", k, true, time.Now()))
	assert.True(t, m.Due(nil, "b", k, true, time.Now()), "another UID never synced")
	m.Forget("a")
	assert.True(t, m.Due(nil, "a", k, true, time.Now()), "forgotten: due again")
	m.Forget("never-seen")
}

// recorded is a Store in memory.
type recorded map[types.UID]struct {
	k  childsync.Key
	at time.Time
}

func (r recorded) Last(uid types.UID) (childsync.Key, time.Time, bool) {
	e, ok := r[uid]
	return e.k, e.at, ok
}

func (r recorded) Record(uid types.UID, k childsync.Key, at time.Time) {
	r[uid] = struct {
		k  childsync.Key
		at time.Time
	}{k, at}
}

// A fan-out a manager recorded stands for the next one: a memo that has
// not fanned a container out in its own process asks the Store, and takes
// a record of the same Key that is younger than StoreValidity. An older
// one, one of another Key, or none is a fan-out due; and what this process
// has itself fanned out is never asked of the Store again (ADR-0025: every
// Series asked the gateway for its list at each manager start).
func TestAStoredFanOutStandsForTheNextManager(t *testing.T) {
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	k := childsync.KeyAt(3, at)
	store := recorded{}
	var first childsync.Memo
	first.Synced(store, "series", k, true, at)
	written := store["series"].at
	require.Equal(t, at, written, "the fan-out was not recorded in the store at the pass's moment")

	for name, tc := range map[string]struct {
		key     childsync.Key
		now     time.Time
		wantDue bool
	}{
		"nothing moved, an hour on":          {k, written.Add(time.Hour), false},
		"nothing moved, a day on":            {k, daily.After("series", written), true},
		"the metadata was refreshed":         {childsync.KeyAt(3, at.Add(time.Minute)), written.Add(time.Hour), true},
		"the spec moved":                     {childsync.KeyAt(4, at), written.Add(time.Hour), true},
		"nothing moved, just short of a day": {k, daily.After("series", written).Add(-time.Second), false},
	} {
		t.Run(name, func(t *testing.T) {
			var next childsync.Memo // another process
			assert.Equal(t, tc.wantDue, next.Due(store, "series", tc.key, true, tc.now))
		})
	}

	var next childsync.Memo
	assert.True(t, next.Due(store, "never", k, true, written), "a container the store has no record of is due")
	assert.True(t, next.Due(nil, "series", k, true, written), "with no store a new process is due, as it always was")
	assert.True(t, next.Due(store, "series", k, false, written), "a container with no metadata is due whatever is stored")

	// Once taken from the store the record is this process's own, and
	// stands until a day from its making -- not from its taking -- as the
	// process's own fan-outs do (the architect's ruling on set 17's kill
	// start, 2026-12-01).
	require.False(t, next.Due(store, "series", k, true, written.Add(time.Hour)))
	delete(store, "series")
	assert.False(t, next.Due(store, "series", k, true, daily.After("series", written).Add(-time.Second)), "the store is not asked again")
	assert.Equal(t, time.Second, next.In("series", daily.After("series", written).Add(-time.Second)))
	assert.True(t, next.Due(store, "series", k, true, daily.After("series", written)), "a day from its making, held in this process")
}

// A process plans what a start plans: its own fan-out stands until a day
// on at the container's own time of day (daily.After, the ADR-0025 batch,
// C5), as a stored one does, and In names that moment as the container's
// due time, so no pass between plans anything else and none after is left
// to a start (set 17's kill start fanned out every container a manager up
// 2.5 days held, at once).
func TestAFanOutStandsADayAndNamesItsEnd(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	k := childsync.KeyAt(3, at)
	var m childsync.Memo
	assert.Zero(t, m.In("u", at), "nothing fanned out: no due time")
	m.Synced(nil, "u", k, true, at)
	due := daily.After("u", at)
	assert.Equal(t, due.Sub(at), m.In("u", at))
	assert.Equal(t, time.Hour, m.In("u", due.Add(-time.Hour)))
	for _, d := range []time.Duration{0, time.Second, time.Hour, due.Sub(at) - time.Second} {
		assert.False(t, m.Due(nil, "u", k, true, at.Add(d)), "%s on", d)
	}
	assert.True(t, m.Due(nil, "u", k, true, due), "at its time of day, a day on")
	assert.Equal(t, time.Second, m.In("u", at.Add(48*time.Hour)), "past due: at once, never a past moment")

	m.Synced(nil, "u", k, true, due)
	assert.False(t, m.Due(nil, "u", k, true, due.Add(time.Hour)), "the fan-out at its time of day stands for the next day")
	assert.Equal(t, childsync.StoreValidity-time.Hour, m.In("u", due.Add(time.Hour)), "a period on, at the same time of day")
}

// TestAnAuditContextIsMarked (C5): the loop marks an audit pass's context,
// and nothing else is marked.
func TestAnAuditContextIsMarked(t *testing.T) {
	assert.False(t, childsync.Audited(context.Background()))
	assert.True(t, childsync.Audited(childsync.WithAudit(context.Background())))
}
