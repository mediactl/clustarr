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

package naming

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/naming/catalogctx"
)

// wakeQueue records what a handler enqueues and at which priority.
type wakeQueue struct {
	priorityqueue.PriorityQueue[remediation.Key]
	added map[remediation.Key]int
}

func newWakeQueue() *wakeQueue { return &wakeQueue{added: map[remediation.Key]int{}} }

func (q *wakeQueue) Add(k remediation.Key) { q.added[k] = 0 }

func (q *wakeQueue) AddWithOpts(o priorityqueue.AddOpts, ks ...remediation.Key) {
	for _, k := range ks {
		p := 0
		if o.Priority != nil {
			p = *o.Priority
		}
		q.added[k] = p
	}
}

// TestAnAudiobookPartWakesItsSiblingsWhenTheOrderMoves is S12/MediaFile
// (2026-11-10 design D7, D11; the D6 review's wake finding): once a part
// is planned, a sibling appearing or going, a part re-keyed or moved to
// another audiobook, or a part's path moving -- an unnumbered part orders
// by it, and a numbered one breaks a tie with an equal key by it, the
// usual case for a disc rip without disc tags -- renumbers the others, so
// each other part of the audiobook (and of the one left) is enqueued at
// low priority, through the item index -- never the changed file itself,
// nothing on the initial list, nothing for a status-only update or a
// movie's file.
func TestAnAudiobookPartWakesItsSiblingsWhenTheOrderMoves(t *testing.T) {
	c := nonVideoFixture(t) // guards-audio-01 and -02 are the Audiobook's planned parts
	h := audiobookPartWakes(c)
	ctx := t.Context()
	key := func(name string) remediation.Key {
		return remediation.Key{Kind: remediation.KindMediaFile, Namespace: "media", Name: name}
	}
	part := func(name, audiobook, path string, index int32) *catalogv1alpha1.MediaFile {
		return &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta(name), Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: audiobook}, Path: path, PartIndex: index,
		}}
	}
	siblings := map[remediation.Key]int{key("guards-audio-01"): handler.LowPriority, key("guards-audio-02"): handler.LowPriority}
	third := part("guards-audio-03", "guards-audio", "/data/guards-audio-03", 1003)

	q := newWakeQueue()
	h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: third}, q)
	assert.Equal(t, siblings, q.added, "a third part appears: the two planned parts re-plan, not the new one (S1's)")

	q = newWakeQueue()
	h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: third, IsInInitialList: true}, q)
	assert.Empty(t, q.added, "the initial list: every file wakes itself")

	q = newWakeQueue()
	h.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: part("guards-audio-02", "guards-audio", "/data/guards-audio-02", 0)}, q)
	assert.Equal(t, map[remediation.Key]int{key("guards-audio-01"): handler.LowPriority}, q.added, "a part goes: the rest renumber")

	q = newWakeQueue()
	same := part("guards-audio-01", "guards-audio", "/data/guards-audio-01", 1001)
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: same, ObjectNew: same.DeepCopy()}, q)
	assert.Empty(t, q.added, "a status-only update moves no order")

	q = newWakeQueue()
	rekeyed := same.DeepCopy()
	rekeyed.Spec.PartIndex = 2001
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: same, ObjectNew: rekeyed}, q)
	assert.Equal(t, map[remediation.Key]int{key("guards-audio-02"): handler.LowPriority}, q.added, "a part re-keyed: its siblings, not itself")

	// Two parts of one key: track 1 of each disc of a rip without disc
	// tags (1001 both), ordered by their paths -- CD1 first. Renamed to its
	// canonical path, the first sorts after the second (its folder is the
	// author's, past "Guards Guards"), so the second is now part 1, and
	// nothing but this wake re-plans it.
	q = newWakeQueue()
	disc1 := part("guards-audio-01", "guards-audio", "/data/audiobooks/Guards Guards/CD1/01.mp3", 1001)
	disc2 := part("guards-audio-02", "guards-audio", "/data/audiobooks/Guards Guards/CD2/01.mp3", 1001)
	renamed := disc1.DeepCopy()
	renamed.Spec.Path = "/data/audiobooks/Terry Pratchett/Guards! Guards! (1989)/Guards! Guards! (01).mp3"
	require.Equal(t, []int32{2, 1},
		catalogctx.PartNumbers([]catalogctx.Part{{Index: renamed.Spec.PartIndex, Path: renamed.Spec.Path}, {Index: disc2.Spec.PartIndex, Path: disc2.Spec.Path}}),
		"the rename moved the order of the tied parts")
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: disc1, ObjectNew: renamed}, q)
	assert.Equal(t, map[remediation.Key]int{key("guards-audio-02"): handler.LowPriority}, q.added,
		"a numbered part's path moved: the sibling sharing its key renumbers")

	q = newWakeQueue()
	loose := part("guards-audio-01", "guards-audio", "/data/guards-audio-01", 0)
	looseRenamed := loose.DeepCopy()
	looseRenamed.Spec.Path = "/data/zz.mp3"
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: loose, ObjectNew: looseRenamed}, q)
	assert.Equal(t, map[remediation.Key]int{key("guards-audio-02"): handler.LowPriority}, q.added, "an unnumbered part orders by its path")

	q = newWakeQueue()
	moved := part("guards-audio-03", "other-audio", "/data/guards-audio-03", 1003)
	h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: third, ObjectNew: moved}, q)
	assert.Equal(t, siblings, q.added, "a part moved to another audiobook: the parts it left (the other has none listed)")

	q = newWakeQueue()
	movie := &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("heat-mkv"), Spec: catalogv1alpha1.MediaFileSpec{MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}}}
	h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: movie}, q)
	h.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: movie}, q)
	assert.Empty(t, q.added, "a movie's file is no part")
}

// TestThePartFeedWakesWhatTheWatchDid (the ADR-0025 batch, E2): the part
// wake on the MediaFile feed wakes, for each transition -- a part appearing,
// re-keyed, moved to another audiobook, its path moved, a status-only
// update, gone (with its object, and found by the anti-join with only what
// was kept) -- the siblings the informer's handler woke.
func TestThePartFeedWakesWhatTheWatchDid(t *testing.T) {
	c := nonVideoFixture(t)
	h := audiobookPartWakes(c)
	projs, feed := audiobookPartFeed(c)
	ctx := t.Context()
	part := func(audiobook, path string, index int32) *catalogv1alpha1.MediaFile {
		return &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("guards-audio-03"), Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: audiobook}, Path: path, PartIndex: index,
		}}
	}
	third := part("guards-audio", "/data/guards-audio-03", 1003)
	movieFile := func(path string) *catalogv1alpha1.MediaFile {
		return &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("guards-audio-03"), Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "a-movie"}, Path: path,
		}}
	}
	event := func(typ watch.EventType, old, nw client.Object) libfeed.Event {
		obj := nw
		if obj == nil {
			obj = old
		}
		e := libfeed.Event{Type: typ, Key: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, Object: obj, Changed: map[string]bool{}}
		for _, p := range projs {
			if typ != watch.Modified || p.Of(old) != p.Of(nw) {
				e.Changed[p.Name] = true
				if p.Keep && typ != watch.Added {
					e.Previous = map[string]string{p.Name: p.Of(old)}
				}
			}
		}
		return e
	}
	for _, tc := range []struct {
		name    string
		typ     watch.EventType
		old, nw *catalogv1alpha1.MediaFile
	}{
		{"appeared", watch.Added, nil, third},
		{"re-keyed", watch.Modified, third, part("guards-audio", "/data/guards-audio-03", 1001)},
		{"moved to another audiobook", watch.Modified, third, part("other", "/data/guards-audio-03", 1003)},
		{"its path moved", watch.Modified, third, part("guards-audio", "/data/guards-audio-03b", 1003)},
		{"status only", watch.Modified, third, func() *catalogv1alpha1.MediaFile { m := third.DeepCopy(); m.Status.ProbeHash = "p"; return m }()},
		{"gone", watch.Deleted, third, nil},
		// The kept value is empty for a file that is no part: these three
		// cross or stay off that line and must wake as the watch did.
		{"a part became no part", watch.Modified, third, movieFile("/data/guards-audio-03")},
		{"a file became a part", watch.Modified, movieFile("/data/guards-audio-03"), third},
		{"no part to no part", watch.Modified, movieFile("/data/a"), movieFile("/data/b")},
	} {
		iq, fq := newWakeQueue(), newWakeQueue()
		switch tc.typ {
		case watch.Added:
			h.Create(ctx, eventCreate(tc.nw), iq)
			feed(ctx, event(tc.typ, nil, tc.nw), fq)
		case watch.Modified:
			h.Update(ctx, eventUpdate(tc.old, tc.nw), iq)
			feed(ctx, event(tc.typ, tc.old, tc.nw), fq)
		case watch.Deleted:
			h.Delete(ctx, eventDelete(tc.old), iq)
			feed(ctx, event(tc.typ, tc.old, nil), fq)
			gone := event(tc.typ, tc.old, nil)
			gone.Object = nil
			aq := newWakeQueue()
			feed(ctx, gone, aq)
			assert.Equal(t, iq.added, aq.added, "gone, found by the anti-join")
		}
		assert.Equal(t, iq.added, fq.added, tc.name)
		switch tc.name {
		case "a part became no part", "a file became a part":
			assert.NotEmpty(t, fq.added, tc.name+" wakes the audiobook's siblings")
		case "no part to no part":
			assert.Empty(t, fq.added, tc.name)
		}
	}
}

// TestThePartFeedKeepsNothingForAFileThatIsNoPart: the kept value (held for
// every MediaFile of the library) is empty unless the file is an audiobook part.
func TestThePartFeedKeepsNothingForAFileThatIsNoPart(t *testing.T) {
	projs, _ := audiobookPartFeed(nonVideoFixture(t))
	mf := &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("f"), Spec: catalogv1alpha1.MediaFileSpec{
		MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "m"}, Path: "/data/f",
	}}
	assert.Empty(t, projs[0].Of(mf))
	mf.Spec.MediaRef = commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: "b"}
	assert.NotEmpty(t, projs[0].Of(mf))
}

func eventCreate(o client.Object) event.TypedCreateEvent[client.Object] {
	return event.TypedCreateEvent[client.Object]{Object: o}
}

func eventUpdate(old, nw client.Object) event.TypedUpdateEvent[client.Object] {
	return event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: nw}
}

func eventDelete(o client.Object) event.TypedDeleteEvent[client.Object] {
	return event.TypedDeleteEvent[client.Object]{Object: o}
}

// TestThePartFeedWakesOnAChangeAtFirstSight: a source that starts after a
// part was written delivers its first change as Modified with every
// projection changed and no Previous; the part's siblings wake, as they do
// for an addition.
func TestThePartFeedWakesOnAChangeAtFirstSight(t *testing.T) {
	c := nonVideoFixture(t)
	projs, feed := audiobookPartFeed(c)
	third := &catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("guards-audio-03"), Spec: catalogv1alpha1.MediaFileSpec{
		MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: "guards-audio"}, Path: "/data/guards-audio-03", PartIndex: 1003,
	}}
	e := libfeed.Event{Type: watch.Modified, Key: types.NamespacedName{Namespace: third.Namespace, Name: third.Name}, Object: third, Changed: map[string]bool{}}
	for _, p := range projs {
		e.Changed[p.Name] = true
	}
	fq, aq := newWakeQueue(), newWakeQueue()
	feed(t.Context(), e, fq)
	e.Type = watch.Added
	feed(t.Context(), e, aq)
	assert.NotEmpty(t, aq.added)
	assert.Equal(t, aq.added, fq.added, "a change at first sight wakes what an addition does")
}
