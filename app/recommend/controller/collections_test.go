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
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
)

// plexOwner is the server owner's local account in Plex's own tables: the
// feed knows them by their plex.tv id, owner, once it has met them.
const plexOwner = 1

// keeperFilms are the films of the keeper's library beside the three
// everyone has: each on the server, with the TMDB id the keeper finds it by.
var keeperFilms = []struct {
	name, guid string
	tmdb       int64
	year       int32
}{
	{"heat", "plex://movie/aaa3", 949, 1995},
	{"ronin", "plex://movie/aaa4", 8195, 1998},
	{"collateral", "plex://movie/aaa5", 1538, 2004},
	{"thief", "plex://movie/aaa6", 11, 1981},
	{"manhunter", "plex://movie/aaa7", 12, 1986},
}

func keeperLibrary() []client.Object {
	objs := library()
	for _, o := range objs {
		if m, ok := o.(*catalogv1.Movie); ok {
			m.Status.Metadata.ExternalIDs["tmdb"] = strconv.FormatInt(m.Spec.TmdbID, 10)
			m.Status.HasFile = true
			// What the films have in common is what a person who played one
			// has a reason to be shown another for.
			m.Status.Metadata.Genres, m.Status.Metadata.Keywords = []string{"Thriller"}, []string{"heist"}
		}
	}
	for _, f := range keeperFilms {
		m := known(movie(f.name, types.UID("u-"+f.name), f.tmdb), f.guid, f.name, f.year)
		m.Status.Metadata.ExternalIDs["tmdb"] = strconv.FormatInt(f.tmdb, 10)
		m.Status.HasFile = true
		m.Status.Metadata.Genres, m.Status.Metadata.Keywords = []string{"Thriller"}, []string{"heist"}
		objs = append(objs, m)
	}
	return objs
}

// ownedMovie is a Movie of the library with the TMDB and Plex ids the keeper
// and the rows find it by (the rows' tests use it too).
func ownedMovie(name string, tmdb int64, plexID string) *catalogv1.Movie {
	m := movie(name, types.UID("u-"+name), tmdb)
	m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: map[string]string{"tmdb": strconv.FormatInt(tmdb, 10), "plex": plexID}}
	return m
}

// recommended is a recommended PlexCollection of the Movies library, for
// whoever it names (the owner by default).
func recommended(name string, uid types.UID, prompt string) *catalogv1.PlexCollection {
	return &catalogv1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid},
		Spec: catalogv1.PlexCollectionSpec{
			Library: "Movies", Title: "Weeknight", ItemType: catalogv1.PlexItemMovie,
			Recommended: &catalogv1.PlexRecommended{Prompt: prompt, Limit: 5},
		},
	}
}

func keeperCollection(name string, uid types.UID, users ...string) *catalogv1.PlexCollection {
	return &catalogv1.PlexCollection{
		Namespace: ns, Name: name, UID: uid,
		Spec: catalogv1.PlexCollectionSpec{
			Library: "Movies", Title: "Top picks", ItemType: catalogv1.PlexItemMovie,
			Recommended: &catalogv1.PlexRecommended{Limit: 5, Users: users},
		},
	}
}

// keeperRig is the whole chain with only the model scripted: Plex's tables
// become signals by the feed, the library becomes the catalog by the
// catalog pass, a turn of the harness writes the picks, and the keeper
// applies them.
type keeperRig struct {
	*rig
	keeper *controller.Collections
	cat    *controller.Catalog
	// sections is where Plex holds each film; a test moves one.
	sections catalogSections
	picks    events.KV
	mem      events.KV
}

func keeperNew(t *testing.T, objs ...client.Object) *keeperRig {
	t.Helper()
	r := newRig(t, append(append(keeperLibrary(), people()...), objs...)...)
	k := &keeperRig{rig: r, picks: r.bus.KV(events.BucketRecommend), mem: r.bus.KV(events.BucketRecommendMemory)}
	k.keeper = &controller.Collections{
		Client: statusAsApply(r.client.(client.WithWatch)), Namespace: ns, Signals: r.sig, Picks: k.picks, Clock: r.clock.Now,
		Catalog: r.bus.KV(events.BucketRecommendCatalog),
	}
	sections := catalogSections{by: map[string]string{
		guidArrival: "Movies", guidAnnihilation: "Movies", guidSeverance: "TV Shows",
	}, fail: map[string]bool{}}
	for _, f := range keeperFilms {
		sections.by[f.guid] = "Movies"
	}
	k.sections = sections
	k.cat = k.catalog(sections)
	return k
}

// catalog is a catalog pass over the library, Plex answering as sections
// says.
func (k *keeperRig) catalog(sections catalogSections) *controller.Catalog {
	return &controller.Catalog{
		Reader: k.client, Namespace: ns, Extended: k.bus.KV(events.BucketMetadataExtended), Catalog: k.bus.KV(events.BucketRecommendCatalog),
		Placer: &collection.Placer{Plex: sections, Clock: k.clock.Now}, Clock: k.clock.Now,
	}
}

// turn is one rebuild turn of the harness for every person the collection
// names, as the agent runs it: the declared collections come from the
// keeper, the model picks the first n titles its schema allows, and the
// harness fills the places that leaves open from the person's window.
func (k *keeperRig) turn(t *testing.T, n int) {
	t.Helper()
	require.NoError(t, k.feed.Once(t.Context()))
	require.NoError(t, k.cat.Once(t.Context()))
	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	model := scriptedPicks{n: n}
	h := &harness.Harness{
		Model: &model, ModelName: "qwen",
		Profiles: &profile.Loader{Signals: k.sig, Catalog: k.bus.KV(events.BucketRecommendCatalog), Memory: k.mem},
		Memory:   memory.Store{KV: k.mem}, Signals: k.sig, Picks: k.picks, Clock: k.clock.Now,
	}
	for _, d := range declared {
		for _, a := range d.Accounts {
			require.NoError(t, h.Run(t.Context(), recommend.Turn{Account: a, Kind: recommend.TurnRebuild, Collections: declared}, true))
		}
	}
}

// scriptedPicks is a model that explores nothing and names the first n
// titles its answer's schema allows.
type scriptedPicks struct{ n int }

func (m *scriptedPicks) Chat(_ context.Context, req llm.Chat) (llm.Answer, error) {
	if req.ToolChoice != "none" {
		return llm.Answer{}, nil
	}
	enum := req.Schema["properties"].(map[string]any)["top"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]string)
	var top []map[string]any
	for _, id := range enum[:min(m.n, len(enum))] {
		top = append(top, map[string]any{"id": id, "reason": "", "basis": []string{}})
	}
	b, _ := json.Marshal(map[string]any{"top": top, "notes": []any{}, "passed": []any{}})
	return llm.Answer{Content: string(b)}, nil
}

func (k *keeperRig) members(t *testing.T, name string) []string {
	t.Helper()
	var pc catalogv1.PlexCollection
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &pc))
	var out []string
	if pc.Spec.Members != nil {
		for _, m := range pc.Spec.Members.Items {
			out = append(out, m.Name)
		}
	}
	return out
}

func (k *keeperRig) pickTitles(t *testing.T, uid string) []string {
	t.Helper()
	e, err := k.picks.Get(t.Context(), uid)
	require.NoError(t, err)
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	var out []string
	for _, pk := range p.Picks {
		out = append(out, strings.ToLower(pk.Title)) // the library names a film by its title
	}
	return out
}

func TestTheKeeperAppliesTheAgentsPicksAsMembersAndAWatchedTitleLeavesWithinOneTouch(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.plex.play(plexOwner, guidArrival, at(3))
	k.turn(t, 5)
	picked := k.pickTitles(t, "u-top")
	require.Len(t, picked, 5)
	assert.NotContains(t, picked, "Arrival", "what the owner watched is not picked")

	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, picked, k.members(t, "top"), "the shelf is the model's, in its order; the library's names are the titles'")

	// They watch the first pick now. Run is going, so the keeper hears of
	// it by Touch rather than waiting out its period.
	first := picked[0]
	guid := map[string]string{"annihilation": guidAnnihilation}[first]
	for _, f := range keeperFilms {
		if f.name == first {
			guid = f.guid
		}
	}
	require.NotEmpty(t, guid, first)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { _ = k.keeper.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return len(k.members(t, "top")) == 5 }, 5*time.Second, 5*time.Millisecond)

	k.plex.play(plexOwner, guid, now)
	require.NoError(t, k.feed.Once(t.Context()))
	k.keeper.Touch(owner)
	require.Eventually(t, func() bool { return len(k.members(t, "top")) == 4 }, 5*time.Second, 5*time.Millisecond,
		"the watched title left on that Touch, with no new answer from the model")
	assert.NotContains(t, k.members(t, "top"), first)
	assert.Equal(t, picked[1:], k.members(t, "top"))
	assert.Equal(t, picked, k.pickTitles(t, "u-top"), "the agent's answer is untouched: the keeper only withholds")
}

func TestTheKeeperForgetsTheAnswersOfCollectionsThatAreGone(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.turn(t, 3)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err := k.picks.Get(t.Context(), "u-top")
	require.NoError(t, err)

	var pc catalogv1.PlexCollection
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "top"}, &pc))
	require.NoError(t, k.client.Delete(t.Context(), &pc))
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err = k.picks.Get(t.Context(), "u-top")
	require.NoError(t, err, "the pass that first finds an answer with no collection leaves it")
	k.clock.Advance(controller.ForgetAfter - time.Second)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err = k.picks.Get(t.Context(), "u-top")
	require.NoError(t, err, "and so does every pass until it has stood so for ForgetAfter")
	k.clock.Advance(time.Second)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err = k.picks.Get(t.Context(), "u-top")
	assert.ErrorIs(t, err, events.ErrKeyNotFound)
}

// keysBefore is the picks whose next listing of the keys comes after
// before has run, once: what happens between a pass reading the
// collections and the same pass forgetting.
type keysBefore struct {
	events.KV
	before func()
}

func (k *keysBefore) Keys(ctx context.Context) ([]string, error) {
	if f := k.before; f != nil {
		k.before = nil
		f()
	}
	return k.KV.Keys(ctx)
}

// The pass that makes a person's collection read the collections before
// it made it. The collection is declared to the agent from a reading of
// its own, and a turn with no model to ask answers in milliseconds: the
// answer is there before the pass forgets, under a UID the pass's reading
// never held. Seen on the kind rig, 2026-12-30: the person's first answer
// was deleted and their collection stood empty until their next turn.
func TestAnAnswerForACollectionThePassMadeIsNotForgottenByThatPass(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	mine := personOf("for-you", owner)
	k.keeper.Picks = &keysBefore{KV: k.picks, before: func() {
		k.uids(t)
		k.turn(t, 4)
		_, err := k.picks.Get(t.Context(), "u-"+mine)
		require.NoError(t, err, "the turn answered for the collection the pass has just made")
	}}
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err := k.picks.Get(t.Context(), "u-"+mine)
	require.NoError(t, err, "an answer for a collection made since the pass read them stands")

	require.NoError(t, k.keeper.Once(t.Context()))
	assert.GreaterOrEqual(t, len(k.members(t, mine)), 2, "and the next pass, which reads the collection, applies it")
	k.clock.Advance(2 * controller.ForgetAfter)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err = k.picks.Get(t.Context(), "u-"+mine)
	require.NoError(t, err, "nor is it due later: a pass that finds its collection stops the wait")
}

func TestOnlyTheOwnerAndTheManagedAreGivenACollection(t *testing.T) {
	k := keeperNew(t,
		keeperCollection("owners", "u-owners"),
		keeperCollection("mixed", "u-mixed", "Friend", "VIOLET", "owner", "nobody"),
		keeperCollection("home", "u-home", "violet"),
	)
	// Plays make the feed write each person's record, with who they are.
	k.plex.play(plexOwner, guidArrival, at(5))
	k.plex.play(friend, guidArrival, at(5))
	k.plex.play(homeUser, guidArrival, at(5))
	require.NoError(t, k.feed.Once(t.Context()))
	require.True(t, k.record(t, friend).Managed)
	require.False(t, k.record(t, homeUser).Managed)

	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	byName := map[string]recommend.Declared{}
	for _, d := range declared {
		byName[d.Name] = d
	}
	assert.Equal(t, []int64{owner}, byName["owners"].Accounts, "naming nobody is the owner's")
	assert.Equal(t, []int64{owner, friend}, byName["mixed"].Accounts, "names are matched without case; a Home member and a stranger get nothing")
	assert.Empty(t, byName["home"].Accounts, "a Plex Home member's rows cannot be hidden from the rest: no collection")
	assert.Equal(t, "Movies", byName["owners"].Section)
	assert.Equal(t, recommend.KindMovie, byName["owners"].Kind)
	assert.Equal(t, 5, byName["owners"].Limit)
}

// A managed member of the owner's Plex Home has no plex.tv username: the
// PlexUser that declares them (spec.home) makes them a managed person, and
// a collection names them as the Home does.
func TestAHomeMemberAPlexUserDeclaresIsGivenACollectionByTheirHomeName(t *testing.T) {
	const nick = int64(20020009)
	member := &catalogv1.PlexUser{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "nick"}}
	member.Spec.Account, member.Spec.Home = "Nick", true
	member.Status.State, member.Status.ID, member.Status.Title, member.Status.Home = catalogv1.PlexUserActive, nick, "Nick", true
	k := keeperNew(t, member, keeperCollection("nicks", "u-nicks", "nick"))
	k.plex.play(nick, guidArrival, at(5))
	require.NoError(t, k.feed.Once(t.Context()))
	rec := k.record(t, nick)
	require.True(t, rec.Managed)
	require.True(t, rec.Home)
	require.Equal(t, "Nick", rec.Username, "the name the Home gives them stands where a username would")

	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	require.Len(t, declared, 1)
	assert.Equal(t, []int64{nick}, declared[0].Accounts)
}

func TestTheKeeperAppliesTheMembersAloneAsACompleteDeclarationUnderItsManager(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.plex.play(plexOwner, guidArrival, at(3))
	k.turn(t, 4)
	type applied struct {
		manager string
		body    []byte
	}
	var sent []applied
	k.keeper.Client = interceptor.NewClient(statusAsApply(k.client.(client.WithWatch)), interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			b, err := json.Marshal(obj)
			require.NoError(t, err)
			ao := &client.ApplyOptions{}
			ao.ApplyOptions(opts)
			sent = append(sent, applied{ao.FieldManager, b})
			return c.Apply(ctx, obj, opts...)
		},
	})
	members := func() (out []applied) {
		for _, a := range sent {
			if a.manager == string(k8s.ManagerCatalogRecommend) {
				out = append(out, a)
			}
		}
		return out
	}
	require.NoError(t, k.keeper.Once(t.Context()))
	names := k.pickTitles(t, "u-top")
	require.GreaterOrEqual(t, len(names), recommend.MinRowPicks)
	got := members()
	require.Len(t, got, 1)
	var items []string
	for _, name := range names {
		items = append(items, fmt.Sprintf(`{"kind":"Movie","name":%q}`, name))
	}
	assert.JSONEq(t, `{"kind":"PlexCollection","apiVersion":"catalog.clustarr.io/v1alpha1",`+
		`"metadata":{"name":"top","namespace":"clustarr-system"},"spec":{"members":{"items":[`+strings.Join(items, ",")+`]}}}`,
		string(got[0].body))

	// Members that already stand are not applied again.
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Len(t, members(), 1)
}

func TestAShelfWhoseAnswerIsGoneReleasesItsMembers(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.turn(t, 4)
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Equal(t, k.pickTitles(t, "u-top"), k.members(t, "top"))

	require.NoError(t, k.picks.Delete(t.Context(), "u-top"))
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Empty(t, k.members(t, "top"), "no answer from the agent, no members")
}

func TestATitleTheLibraryNoLongerHoldsIsLeftOffTheShelf(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.plex.play(plexOwner, guidArrival, at(3))
	k.turn(t, 5)
	picked := k.pickTitles(t, "u-top")
	var gone catalogv1.Movie
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: picked[0]}, &gone))
	require.NoError(t, k.client.Delete(t.Context(), &gone))
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, picked[1:], k.members(t, "top"))
}

// statusAsApply is c with the status subresource's apply made a write of
// the status field the manager owns: the rig's fake client does not hold
// PlexCollection's status apart (newRig builds it for the feed's kinds), and
// the keeper writes the people's status and the rows' there. The people's
// manager owns status.recommended.people and the rows' manager
// status.recommended.rows.
func statusAsApply(c client.WithWatch) client.WithWatch {
	return interceptor.NewClient(c, interceptor.Funcs{
		// The fake client reads an apply that names no library or item
		// type (the members' alone, the label's alone) as one that blanks
		// them, which an apiserver does not: put them back.
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			b, err := json.Marshal(obj)
			if err != nil {
				return err
			}
			var in catalogv1.PlexCollection
			if json.Unmarshal(b, &in) != nil || in.Kind != "PlexCollection" {
				return c.Apply(ctx, obj, opts...)
			}
			var before catalogv1.PlexCollection
			found := c.Get(ctx, client.ObjectKeyFromObject(&in), &before) == nil
			if err := c.Apply(ctx, obj, opts...); err != nil {
				return err
			}
			var after catalogv1.PlexCollection
			if found && in.Spec.Library == "" && c.Get(ctx, client.ObjectKeyFromObject(&in), &after) == nil && after.Spec.Library == "" {
				orig := after.DeepCopy()
				after.Spec.Library, after.Spec.ItemType = before.Spec.Library, before.Spec.ItemType
				return c.Patch(ctx, &after, client.MergeFrom(orig))
			}
			return nil
		},
		SubResourceApply: func(ctx context.Context, c client.Client, _ string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			ao := &client.SubResourceApplyOptions{}
			ao.ApplyOpts(opts)
			b, err := json.Marshal(obj)
			if err != nil {
				return err
			}
			var in catalogv1.PlexCollection
			if err := json.Unmarshal(b, &in); err != nil {
				return err
			}
			var cur catalogv1.PlexCollection
			if err := c.Get(ctx, client.ObjectKeyFromObject(&in), &cur); err != nil {
				return err
			}
			orig := cur.DeepCopy()
			if cur.Status.Recommended == nil {
				cur.Status.Recommended = &catalogv1.PlexRecommendedStatus{}
			}
			var sent catalogv1.PlexRecommendedStatus
			if in.Status.Recommended != nil {
				sent = *in.Status.Recommended
			}
			if ao.FieldManager == string(k8s.ManagerCatalogRecommendPeople) {
				cur.Status.Recommended.People = sent.People
			} else {
				cur.Status.Recommended.Rows = sent.Rows
			}
			return c.Patch(ctx, &cur, client.MergeFrom(orig))
		},
	})
}
