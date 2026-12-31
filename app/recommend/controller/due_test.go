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

package controller_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// dueSent is one message the keeper of due people published.
type dueSent struct {
	subject string
	env     *events.Envelope
	id      string
	dup     bool
}

// dueBus publishes on the rig's bus and remembers what it published.
type dueBus struct {
	inner events.Publisher
	sent  []dueSent
	// during, when set, runs once as a turn is being published: the moment
	// a play can arrive between the decision and the record.
	during func()
	// refuse, when set, is the bus refusing a turn.
	refuse error
}

func (b *dueBus) Publish(ctx context.Context, subject string, e *events.Envelope, opts ...events.PublishOption) (events.Receipt, error) {
	if b.during != nil && e.Schema == (schema.RecommendTurnTask{}).Schema() {
		f := b.during
		b.during = nil
		f()
	}
	if b.refuse != nil && e.Schema == (schema.RecommendTurnTask{}).Schema() {
		return events.Receipt{}, b.refuse
	}
	rc, err := b.inner.Publish(ctx, subject, e, opts...)
	b.sent = append(b.sent, dueSent{subject, e, events.ResolvePublishOptions(e, opts).MsgID, rc.Duplicate})
	return rc, err
}

func (b *dueBus) turns(t *testing.T) []recommend.Turn {
	t.Helper()
	var out []recommend.Turn
	for _, s := range b.sent {
		if s.env.Schema != (schema.RecommendTurnTask{}).Schema() {
			continue
		}
		var task schema.RecommendTurnTask
		require.NoError(t, schema.Decode(s.env.Schema, s.env.Data, &task))
		out = append(out, task.Turn)
	}
	return out
}

// lastTurn is the last turn task published.
func (b *dueBus) lastTurn(t *testing.T) dueSent {
	t.Helper()
	for _, s := range slices.Backward(b.sent) {
		if s.env.Schema == (schema.RecommendTurnTask{}).Schema() {
			return s
		}
	}
	require.Fail(t, "no turn was published")
	return dueSent{}
}

func (b *dueBus) settles(t *testing.T) []recommend.Settle {
	t.Helper()
	var out []recommend.Settle
	for _, s := range b.sent {
		if s.env.Schema != (schema.RecommendSettleTask{}).Schema() {
			continue
		}
		var task schema.RecommendSettleTask
		require.NoError(t, schema.Decode(s.env.Schema, s.env.Data, &task))
		out = append(out, task.Settle)
	}
	return out
}

type dueKeeper struct{ touched []int64 }

func (k *dueKeeper) Touch(account int64) { k.touched = append(k.touched, account) }

type dueRig struct {
	*keeperRig
	due     *controller.Due
	bus     *dueBus
	keeper2 *dueKeeper
}

func dueNew(t *testing.T) *dueRig {
	t.Helper()
	k := keeperNew(t, recommended("top", "u-top", ""))
	r := &dueRig{keeperRig: k, bus: &dueBus{inner: k.bus}, keeper2: &dueKeeper{}}
	r.due = r.newDue()
	return r
}

// newDue is a Due as the manager starts one: nothing in its memory, the
// bucket as it stands.
func (r *dueRig) newDue() *controller.Due {
	return &controller.Due{
		Bus: r.bus, Signals: r.sig, Collections: r.keeper, Keeper: r.keeper2,
		Quiet: controller.DueQuiet, MaxWait: controller.DueMaxWait, Weekly: controller.DueWeekly, Clock: r.clock.Now,
	}
}

// watch is the owner playing guid: the feed reads it from Plex and Note is
// told what it found, as the manager wires them. The feed rig records
// what Notify heard.
func (r *dueRig) watch(t *testing.T, guid string, when time.Time) []signals.Event {
	t.Helper()
	before := len(r.told)
	r.plex.play(plexOwner, guid, when)
	require.NoError(t, r.feed.Once(t.Context()))
	require.Greater(t, len(r.told), before, "the feed told Notify of the play")
	var evs []signals.Event
	for _, told := range r.told[before:] {
		if told.account == owner {
			evs = append(evs, told.events...)
		}
	}
	require.NotEmpty(t, evs)
	r.due.Note(t.Context(), owner, evs)
	return evs
}

func TestNotePublishesTheSettleTaskAtOnceAndTouchesTheKeeper(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	evs := r.watch(t, guidArrival, at(0))

	assert.Equal(t, []int64{owner}, r.keeper2.touched)
	settles := r.bus.settles(t)
	require.Len(t, settles, 1, "a play needs no model: the pools and rows are settled now")
	assert.Equal(t, owner, settles[0].Account)
	require.Len(t, settles[0].Collections, 1)
	assert.Equal(t, "u-top", settles[0].Collections[0].UID)
	assert.Empty(t, r.bus.turns(t), "the turn waits for quiet")
	assert.Equal(t, events.WorkRecommendSettleSubject("13371337"), r.bus.sent[0].subject)

	r.due.Note(t.Context(), owner, nil)
	r.due.Note(t.Context(), 0, evs)
	assert.Len(t, r.bus.sent, 1, "no events, or no account, nothing to do")

	// The same event told twice is one message to the bus.
	r.due.Note(t.Context(), owner, evs)
	require.Len(t, r.bus.sent, 2)
	assert.Equal(t, r.bus.sent[0].id, r.bus.sent[1].id)
	assert.True(t, r.bus.sent[1].dup, "the bus drops it by its Msg-ID")
}

func TestAPersonNamedByNoCollectionGetsNoTask(t *testing.T) {
	r := dueNew(t)
	r.plex.play(friend, guidArrival, at(1))
	require.NoError(t, r.feed.Once(t.Context()))
	var evs []signals.Event
	for _, told := range r.told {
		if told.account == friend {
			evs = told.events
		}
	}
	require.NotEmpty(t, evs)
	r.due.Note(t.Context(), friend, evs)
	assert.Empty(t, r.bus.sent, "no collection names them: no settle task")
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1, "the owner's first turn, and no one else's")
	assert.Equal(t, owner, turns[0].Account)
}

func TestTheFirstTurnIsARebuildAndAnUpdateWaitsForQuiet(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)
	assert.Equal(t, recommend.TurnRebuild, turns[0].Kind)
	assert.Equal(t, []string{"first turn"}, turns[0].Reasons)
	assert.Equal(t, owner, turns[0].Account)
	require.Len(t, turns[0].Collections, 1)
	assert.Equal(t, owner, turns[0].Collections[0].Accounts[0])
	assert.Equal(t, events.WorkRecommendTurnSubject("13371337"), r.bus.sent[0].subject)

	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1, "nothing is pending and it is no week yet")

	r.watch(t, guidArrival, at(0))
	for _, wait := range []time.Duration{0, 9 * time.Minute} {
		r.clock.Advance(wait)
		require.NoError(t, r.due.Once(t.Context()))
		assert.Len(t, r.bus.turns(t), 1, "quiet for less than 10 minutes")
	}
	r.clock.Advance(time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	turns = r.bus.turns(t)
	require.Len(t, turns, 2, "ten minutes of quiet")
	assert.Equal(t, recommend.TurnUpdate, turns[1].Kind)
	assert.Equal(t, []string{"finished " + idArrival}, turns[1].Reasons)

	r.clock.Advance(time.Hour)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "published once; what is pending is cleared")
}

func TestAnEveningsPlaysAreOneTurnAfterTheLongestWait(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	guids := []string{guidArrival, guidAnnihilation}
	// A play every eight minutes: the person is never quiet for ten.
	played := 0
	for i := range 8 {
		if i < len(guids) {
			r.watch(t, guids[i], r.clock.Now())
			played++
		} else {
			r.plex.rate(plexOwner, guidArrival, "movie", float64(i), r.clock.Now())
			require.NoError(t, r.feed.Once(t.Context()))
			for _, told := range r.told[len(r.told)-1:] {
				r.due.Note(t.Context(), owner, told.events)
			}
		}
		r.clock.Advance(8 * time.Minute)
		require.NoError(t, r.due.Once(t.Context()))
		if i < 7 {
			assert.Len(t, r.bus.turns(t), 1, "round %d: not yet, %v since the first", i, time.Duration(i+1)*8*time.Minute)
		}
	}
	// 64 minutes after the first event, 8 since the last.
	turns := r.bus.turns(t)
	require.Len(t, turns, 2, "60 minutes after the first pending event, quiet or not")
	assert.Equal(t, recommend.TurnUpdate, turns[1].Kind)
	assert.GreaterOrEqual(t, len(turns[1].Reasons), 2, "the turn lists everything that happened")
}

func TestARebuildIsDueWeeklyAndWhenACollectionChanges(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)
	require.Len(t, r.bus.settles(t), 1, "a rebuild's settle is what first works out what needs no model")

	r.clock.Advance(controller.DueWeekly - time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1)
	assert.Len(t, r.bus.settles(t), 1)
	// A week on, with nothing changed: no rebuild, and the mark moves on.
	// What needs no model is settled again: the library is not the
	// person, and it moved.
	skipped := dueSkipped()
	r.clock.Advance(time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1, "nothing changed in a week")
	assert.InDelta(t, skipped+1, dueSkipped(), 1e-9)
	settles := r.bus.settles(t)
	require.Len(t, settles, 2, "the week's settle")
	assert.Equal(t, owner, settles[1].Account)
	require.Len(t, settles[1].Collections, 1)
	r.clock.Advance(controller.DueWeekly - time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)
	assert.InDelta(t, skipped+1, dueSkipped(), 1e-9, "it is not looked at again before the next mark")
	assert.Len(t, r.bus.settles(t), 2)
	// A title arrived on the server since the mark: something new to choose
	// from and nothing to learn, so the turn is an update, once.
	arrived := r.clock.Now().Add(-time.Hour)
	r.due.Arrived = func() time.Time { return arrived }
	r.clock.Advance(time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 2)
	assert.Equal(t, recommend.TurnUpdate, turns[1].Kind)
	assert.Equal(t, []string{controller.ReasonArrivals}, turns[1].Reasons)
	assert.InDelta(t, skipped+1, dueSkipped(), 1e-9, "an update for arrivals is not a skip")
	assert.Len(t, r.bus.settles(t), 3, "and it is a week's look: settled")
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "and the mark moved on")
	assert.Len(t, r.bus.settles(t), 3)
	// The same arrival a week later is no news.
	r.clock.Advance(controller.DueWeekly)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2)
	assert.InDelta(t, skipped+2, dueSkipped(), 1e-9)

	// The owner changes the collection's steer.
	var pc catalogv1.PlexCollection
	require.NoError(t, r.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "top"}, &pc))
	pc.Spec.Recommended.Prompt = "something grim"
	require.NoError(t, r.client.Update(t.Context(), &pc))
	r.keeper.Touch(0) // forget nothing; the declared collections are read live
	require.NoError(t, r.due.Once(t.Context()))
	turns = r.bus.turns(t)
	require.Len(t, turns, 3)
	assert.Equal(t, recommend.TurnRebuild, turns[2].Kind)
	assert.Equal(t, []string{"a collection changed"}, turns[2].Reasons)
	assert.Equal(t, "something grim", turns[2].Collections[0].Prompt)

	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 3, "the new declaration is the standing one")
}

func TestWhatIsPendingSurvivesANewDueOnTheSameBucket(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	r.watch(t, guidArrival, at(0))
	r.clock.Advance(3 * time.Minute)

	// The manager restarts: a new Due, nothing in its memory.
	again := r.newDue()
	require.NoError(t, again.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1, "still not quiet long enough, and the first turn was done")

	r.clock.Advance(8 * time.Minute)
	require.NoError(t, again.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 2, "the pending play is published after the restart")
	assert.Equal(t, recommend.TurnUpdate, turns[1].Kind)
	assert.Equal(t, []string{"finished " + idArrival}, turns[1].Reasons)

	// And what was published is not published again by a third.
	third := r.newDue()
	r.clock.Advance(time.Hour)
	require.NoError(t, third.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2)
}

func TestTheTurnsMsgIDIsStableSoTheBusDropsARepublish(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	first := r.bus.lastTurn(t)
	assert.Contains(t, first.id, "recommend-turn:13371337:rebuild:")
	assert.False(t, first.dup)

	// A manager that lost its due record would publish the same first turn
	// again within the bus's window: the Msg-ID is the account, kind and stamp.
	require.NoError(t, r.sig.Delete(t.Context(), "due.13371337"))
	require.NoError(t, r.newDue().Once(t.Context()))
	require.Len(t, r.bus.turns(t), 2)
	second := r.bus.lastTurn(t)
	assert.Equal(t, first.id, second.id)
	assert.True(t, second.dup)
}

func TestTheTasksPublishedAreCounted(t *testing.T) {
	count := func(kind string) float64 { return catalogValue(metrics.RecommendDueTotal.WithLabelValues(kind)) }
	rebuilds, updates, settles := count("rebuild"), count("update"), count("settle")
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	r.watch(t, guidArrival, at(0))
	r.clock.Advance(controller.DueQuiet)
	require.NoError(t, r.due.Once(t.Context()))
	assert.InDelta(t, rebuilds+1, count("rebuild"), 1e-9)
	assert.InDelta(t, updates+1, count("update"), 1e-9)
	assert.InDelta(t, settles+2, count("settle"), 1e-9, "the first turn's and the play's")
}

// TestAnArrivalsUpdateTheBusRefusesIsTriedAgain: the week is marked looked
// at when the update is out, not before, or a refused publish would lose
// the arrivals until the week after.
func TestAnArrivalsUpdateTheBusRefusesIsTriedAgain(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)

	r.clock.Advance(controller.DueWeekly)
	arrived := r.clock.Now().Add(-time.Hour)
	r.due.Arrived = func() time.Time { return arrived }
	r.bus.refuse = errors.New("the bus is down")
	require.Error(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)
	assert.Len(t, r.bus.settles(t), 1, "no settle for a turn that did not go out")

	r.bus.refuse = nil
	r.clock.Advance(time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 2, "the next pass publishes it")
	assert.Equal(t, recommend.TurnUpdate, turns[1].Kind)
	assert.Equal(t, []string{controller.ReasonArrivals}, turns[1].Reasons)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "once")
}

func TestAPlayThatArrivesWhileATurnIsPublishedStaysPending(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	r.watch(t, guidArrival, at(0))
	r.clock.Advance(controller.DueQuiet)

	r.bus.during = func() {
		r.clock.Advance(time.Second)
		r.watch(t, guidAnnihilation, r.clock.Now())
	}
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 2)
	assert.Equal(t, []string{"finished " + idArrival}, turns[1].Reasons, "the turn was decided before the second play")

	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "the second play has not been quiet yet")
	r.clock.Advance(controller.DueQuiet)
	require.NoError(t, r.due.Once(t.Context()))
	turns = r.bus.turns(t)
	require.Len(t, turns, 3, "and it was not lost when the first turn cleared what was pending")
	assert.Equal(t, []string{"finished " + idAnnihilation}, turns[2].Reasons)
}

// No turn is chosen from a part of the library: nothing is published until
// the catalog has been through all of it, and what was due is published
// then. talos, 2026-12-16: the first turn went out two minutes after the
// manager started, the catalog's first pass a third done.
func TestNoTurnIsPublishedUntilTheCatalogIsWhole(t *testing.T) {
	r := dueNew(t)
	c := catalogNew(t)
	r.due.Ready = c.pass.Ready
	require.NoError(t, r.feed.Once(t.Context()))
	r.watch(t, guidArrival, at(0))
	r.clock.Advance(controller.DueMaxWait + time.Minute)

	require.NoError(t, r.due.Once(t.Context()))
	assert.Empty(t, r.bus.turns(t), "the catalog has not been through the library")

	require.NoError(t, c.pass.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)
	assert.Equal(t, recommend.TurnRebuild, turns[0].Kind)
	assert.Contains(t, turns[0].Reasons, "finished "+idArrival, "what was due while it waited is in the turn")
}

// A shelf chosen before rebuildVersion was raised is chosen again once: the
// record of an earlier build carries the fingerprint of the declaration alone,
// or of the version before.
func TestAShelfOfAnEarlierRebuildVersionIsBuiltAgainOnce(t *testing.T) {
	for name, prefix := range map[string]string{"no version": "", "version 5": "v5\n"} {
		t.Run(name, func(t *testing.T) { builtAgainOnce(t, prefix) })
	}
}

func builtAgainOnce(t *testing.T, prefix string) {
	t.Helper()
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)

	// The record as the build before this one wrote it.
	key := "due." + strconv.FormatInt(owner, 10)
	e, err := r.sig.Get(t.Context(), key)
	require.NoError(t, err)
	var rec map[string]any
	require.NoError(t, json.Unmarshal(e.Value, &rec))
	b, err := json.Marshal(turns[0].Collections)
	require.NoError(t, err)
	sum := sha256.Sum256(append([]byte(prefix), b...))
	require.NotEqual(t, hex.EncodeToString(sum[:8]), rec["spec"])
	rec["spec"] = hex.EncodeToString(sum[:8])
	b, err = json.Marshal(rec)
	require.NoError(t, err)
	_, err = r.sig.Put(t.Context(), key, b)
	require.NoError(t, err)

	again := r.newDue()
	require.NoError(t, again.Once(t.Context()))
	turns = r.bus.turns(t)
	require.Len(t, turns, 2)
	assert.Equal(t, recommend.TurnRebuild, turns[1].Kind)
	require.NoError(t, again.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "once")
}

func dueSkipped() float64 { return catalogValue(metrics.RecommendDueTotal.WithLabelValues("skipped")) }

func TestAWeeklyRebuildIsMadeWhenThePersonsSignalsChanged(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)
	r.clock.Advance(time.Hour)
	evs := r.watch(t, guidArrival, r.clock.Now())
	r.due.Note(t.Context(), owner, evs)
	r.clock.Advance(controller.DueQuiet + time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 2, "their update turn")
	r.clock.Advance(controller.DueWeekly)
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 3)
	assert.Equal(t, recommend.TurnRebuild, turns[2].Kind)
	assert.Contains(t, turns[2].Reasons, "weekly")
}

// putProfile is the feed's write of a person's declared profile onto their
// record, with nothing else changed.
func (r *dueRig) putProfile(t *testing.T, p *recommend.PersonProfile) {
	t.Helper()
	rec, ok, err := signals.Read(t.Context(), r.sig, owner)
	require.NoError(t, err)
	require.True(t, ok)
	rec.Profile = p
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = r.sig.Put(t.Context(), signals.Key(owner), b)
	require.NoError(t, err)
}

func TestAChangedProfileIsARebuildAndTheSameProfileIsNot(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)

	r.putProfile(t, &recommend.PersonProfile{Likes: []string{"Westerns", "Noir"}})
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 2)
	assert.Equal(t, recommend.TurnRebuild, turns[1].Kind)
	assert.Equal(t, []string{"the person's profile changed"}, turns[1].Reasons)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2, "the digest was kept with the rebuild")

	// The same profile as the feed writes it again, topics in another order
	// and padded: no rebuild, even for a Due with no memory.
	r.putProfile(t, &recommend.PersonProfile{Likes: []string{" Noir", "Westerns "}})
	require.NoError(t, r.newDue().Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2)

	// Their profile is taken away.
	r.putProfile(t, nil)
	require.NoError(t, r.due.Once(t.Context()))
	turns = r.bus.turns(t)
	require.Len(t, turns, 3)
	assert.Equal(t, []string{"the person's profile changed"}, turns[2].Reasons)

	// The record holds the digest, never the profile.
	e, err := r.sig.Get(t.Context(), "due."+strconv.FormatInt(owner, 10))
	require.NoError(t, err)
	assert.NotContains(t, string(e.Value), "Westerns")
}

func TestAFirstTurnForAPersonWithAProfileIsOneRebuildNotTwo(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	r.putProfile(t, &recommend.PersonProfile{Likes: []string{"Noir"}})
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)
	assert.Equal(t, []string{"first turn"}, turns[0].Reasons)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1)
}

// dueWaker is the model the turns are held with.
type dueWaker struct {
	ready bool
	asked int
	held  bool
}

func (*dueWaker) Lead(context.Context) time.Duration { return 2 * time.Minute }
func (w *dueWaker) Ready(context.Context) bool       { w.asked++; w.held = true; return w.ready }
func (w *dueWaker) Idle()                            { w.held = false }

// The model is woken two minutes before a turn is due and let go once nobody
// is near.
func TestTheModelIsWokenBeforeATurnIsDueAndLetGoAfter(t *testing.T) {
	r := dueNew(t)
	w := &dueWaker{ready: true}
	r.due.Model = w
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	require.Len(t, r.bus.turns(t), 1)
	require.NoError(t, r.due.Once(t.Context()))
	require.False(t, w.held, "nobody is near")

	r.watch(t, guidArrival, at(0))
	require.NoError(t, r.due.Once(t.Context()))
	assert.False(t, w.held, "ten minutes to go")
	r.clock.Advance(7*time.Minute + 59*time.Second)
	require.NoError(t, r.due.Once(t.Context()))
	assert.False(t, w.held)
	r.clock.Advance(time.Second)
	require.NoError(t, r.due.Once(t.Context()))
	assert.True(t, w.held, "two minutes to go")
	assert.Len(t, r.bus.turns(t), 1, "and not due yet")
	r.clock.Advance(2 * time.Minute)
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 2)
	require.NoError(t, r.due.Once(t.Context()))
	assert.False(t, w.held)
}

// While the model wakes the turn stays due, and its settle, which needs no
// model, goes out once.
func TestATurnWaitsForItsModelAndItsSettleDoesNot(t *testing.T) {
	r := dueNew(t)
	w := &dueWaker{}
	r.due.Model = w
	require.NoError(t, r.feed.Once(t.Context()))
	for range 5 {
		require.NoError(t, r.due.Once(t.Context()))
		r.clock.Advance(30 * time.Second)
	}
	assert.Empty(t, r.bus.turns(t))
	assert.Len(t, r.bus.settles(t), 1)
	assert.Equal(t, 5, w.asked)
	assert.True(t, w.held)

	w.ready = true
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)
	assert.Equal(t, recommend.TurnRebuild, turns[0].Kind)
	assert.Len(t, r.bus.settles(t), 1, "it was settled when it began to wait")
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1)
}

// Two people's turns in one pass are one look at the model.
func TestTheModelIsAskedOnceAPassWhoeverIsDue(t *testing.T) {
	r := dueNew(t)
	require.NoError(t, r.client.Create(t.Context(), keeperCollection("both", "u-both", "Friend", "owner")))
	r.plex.play(plexOwner, guidArrival, at(5))
	r.plex.play(friend, guidArrival, at(5))
	require.NoError(t, r.feed.Once(t.Context()))
	w := &dueWaker{}
	r.due.Model = w
	require.NoError(t, r.due.Once(t.Context()))
	assert.Equal(t, 1, w.asked)
	assert.Empty(t, r.bus.turns(t))

	w.ready = true
	require.NoError(t, r.due.Once(t.Context()))
	assert.Equal(t, 2, w.asked)
	assert.Len(t, r.bus.turns(t), 2, "the owner's and the friend's")
}

// A play while the turn waits is in the turn.
func TestWhatHappensWhileATurnWaitsIsInIt(t *testing.T) {
	r := dueNew(t)
	r.due.Model = &dueWaker{}
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	r.watch(t, guidArrival, at(0))
	r.due.Model = &dueWaker{ready: true}
	require.NoError(t, r.due.Once(t.Context()))
	turns := r.bus.turns(t)
	require.Len(t, turns, 1)
	assert.Contains(t, turns[0].Reasons, "finished "+idArrival)
}

// A collection that names a server of its own needs no model of clustarr's.
func TestATurnOnAnotherServerWaitsForNoModel(t *testing.T) {
	r := dueNew(t)
	w := &dueWaker{}
	r.due.Model = w
	pc := &catalogv1.PlexCollection{}
	key := types.NamespacedName{Namespace: ns, Name: "top"}
	require.NoError(t, r.client.Get(t.Context(), key, pc))
	pc.Spec.Recommended.URL = "http://elsewhere"
	require.NoError(t, r.client.Update(t.Context(), pc))
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.turns(t), 1)
	assert.Zero(t, w.asked)
}
