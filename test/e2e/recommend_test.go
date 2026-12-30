//go:build e2e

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

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	"github.com/mediactl/clustarr/test/fixtures/importliststub"
	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommender's scenario (the recommender service design, 2026-12-16,
// phases 1 to 3), on real controllers, a real recommend agent and real
// NATS, with config/e2e's plex-stub for everything Plex-shaped and llm-stub
// for the model:
//
//   - the library is two of tmdbstub's families: eighteen Orbit films, of
//     which the owner played and rated five (fewer than window.ThinTitles
//     that tell something and the owner's shelf would be the window, with
//     no model asked: 2026-12-29), and three Valley films (the member's
//     plays are three more Orbit films: a person needs evidence, §4.1);
//   - the manager's feed reads those plays from the Plex deployment's
//     activity route and writes the owner's signals;
//   - its catalog pass writes each film as a candidate, in the Plex section
//     the Plex server holds it in, by the Plex id the metadata agent
//     resolved;
//   - a PlexCollection with spec.recommended has the scheduler publish the
//     owner's turn; the agent takes it with the model, which calls a tool
//     of the agent's MCP server and then answers the schema;
//   - the keeper applies the picks as the collection's members, makes a
//     collection for each row formed beside it and labels them all for the
//     owner alone;
//   - the users controller excludes that label on the share of everyone
//     else, at plex.tv;
//   - and a member of the owner's Plex Home, which has a name and no
//     username, is managed by a PlexUser with spec.home: its share is brought
//     to the spec (never invited, its Live TV level kept), it is given a
//     collection of its own from what it played, labelled for it alone, and
//     the friend's share excludes both people's labels;
//   - and nobody need declare a person at all (§19): a second member of the
//     Home, whose share allows films of one rating, is declared by the users
//     controller as plex.tv holds it once the PlexSharing says adopt, and a
//     collection that says everyone gives a person with evidence a
//     collection of their own, filled in a turn of their own and labelled
//     for them alone, while the owner and the first member keep the ones
//     declared by hand; the friend and the teen have played nothing and
//     wait (status.recommended.people says so, with their evidence), and
//     the teen is given a list once a Home watchlist holds three of the
//     library's films for them; every share then excludes the labels of
//     everyone else with a collection, and the adopted one keeps its
//     rating, its Live TV level and every library;
//   - the rest of the personal collections' scenario (personal_test.go,
//     which this one runs): a declaration with no {name} that is smart,
//     a topic and an avoid, and a profile edit that invites nobody;
//   - and the owner's wants (§21.3): tmdbstub lists the Orbit family's last
//     two films beside its first, which the owner played, and the library
//     stops short of them; the settle published with the owner's rebuild
//     looks them up through the metadata agent, scores them and keeps them
//     in clustarr-recommend-wants with no model asked, and an ImportList
//     that names the owner under spec.recommended has the import agent read
//     that record and the manager make a Movie for each want on the list's
//     defaults, and for nothing else.
//
// What it cannot show is Plex hiding a labelled collection from a share
// that excludes the label: there is no Plex here. That was read on a live
// server (docs/claude/status.md).
const (
	// recOwnerAccount is the owner's plex.tv id as sharingtest's plex.tv
	// answers it, and so the account the owner's rows are labelled for.
	recOwnerAccount = 1
	recFriendID     = 4242
	recFriendShare  = 77
	recFriend       = "e2e-friend"
	// recMember is a member of the owner's Plex Home as the Home names it:
	// a name, and no username or email.
	recMember      = "E2E Kid"
	recMemberID    = 5151
	recMemberShare = 88
	// recTeen is a second member of the Home, whom nobody declares: every
	// library, Live TV, and films of one rating alone (the rating
	// tmdbstub gives every film). Its PlexUser is the users controller's
	// to make (PlexSharing spec.adopt), named by this name's slug, which
	// the sweep knows by its prefix.
	recTeen       = "E2E Rec Teen"
	recTeenID     = 6161
	recTeenShare  = 99
	recTeenRating = "PG-13"
	// recNotHeld is a film's TMDB id that no fixture library holds.
	recNotHeld = 999001
	// recSeeds are how many Orbit films the owner played, recOrbit how many
	// Orbit films the library holds and recValley how many Valley films.
	// The owner is asked about with the model, which takes window.ThinTitles
	// titles that tell something; the member, who played recMemberPlays
	// Orbit films (the evidence a person needs, recommend.MinEvidence; one
	// Valley film used to do, when everybody was given a list), is given the
	// reasoned window. The friend and the teen have played nothing, and are
	// waiting (the personal collections design, 2026-12-30).
	recSeeds       = 5
	recMemberPlays = 3
	recOrbit       = 18
	recValley      = 3
	// recLimit is the collection's limit and recRows its rows: Top picks
	// and what forms beside it.
	recLimit = 4
	recRows  = 3
)

func TestRecommendedRowsAreChosenForTheirPersonAlone(t *testing.T) {
	// Longer than scenarioTimeout: twenty-one films are scanned and probed,
	// and then four periodic passes take their turn (the feed's 30 s, the
	// catalog's 20 s, the scheduler's 30 s and the keeper's two minutes,
	// twice: the members, then the rows).
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	requireFixtureService(ctx, t, "llm-stub")

	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()
	llmURL, stopLLM := portForwardService(ctx, t, "llm-stub", 80)
	defer stopLLM()
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	defer stopNATS()
	bus, nc, err := busconn.Connect(strings.Replace(natsBase, "http://", "nats://", 1), "e2e-recommend")
	require.NoError(t, err)
	defer nc.Close()
	defer func() { _ = bus.Close() }()

	sweepRecommendLeftovers(ctx, t)
	sweepPersonalLeftovers(ctx, t)
	// Nor are an earlier run's wants this one's: the owner's record is the
	// settler's to write again, from this run's plays.
	wanted := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	require.NoError(t, wanted.Delete(ctx, recOwnerAccount))

	// What an earlier run or scenario left the stubs with is not this one's.
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	stubDo(ctx, t, http.MethodDelete, llmURL+"/_stub/requests", nil, nil)
	// The Plex stub keeps every write it was ever sent and has no way to
	// forget them: on a rig whose stub outlives a run, an earlier run's
	// writes name the same shares. Only those after this point are this
	// run's.
	var before struct {
		Writes []json.RawMessage `json:"writes"`
	}
	stubDo(ctx, t, http.MethodGet, plexURL+"/_stub/state", nil, &before)
	writesBefore := len(before.Writes)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = stubTry(c, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
		_ = stubTry(c, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	})

	// ---- the library: twenty-one films with a file each ----
	var ids []int64
	for i := range recOrbit {
		ids = append(ids, tmdbstub.FamilyFirst+int64(i))
	}
	for i := range recValley {
		ids = append(ids, tmdbstub.FamilyFirst+tmdbstub.FamilySize+int64(i))
	}
	seeds := ids[:recSeeds]
	rf := newRootFolder(ctx, t, "e2e-rec-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	root := rf.Spec.Path
	for _, id := range ids {
		title := tmdbstub.FamilyTitle(id)
		year := tmdbstub.FamilyYear(id)
		folder := fmt.Sprintf("%s (%d) {tmdb-%d}", title, year, id)
		file := fmt.Sprintf("%s.%d.1080p.BluRay.x264-GROUP.mkv", strings.ReplaceAll(title, " ", "."), year)
		plantMedia(t, hostPath(path.Join(root, folder, file)))
	}
	// A scan is Completed when its walk is, and the manager may still be
	// recording what the walk observed: status.filesMatched is whatever was
	// recorded by then (the whole suite on one rig: 2 of 21), so what is
	// asked of the scan is the walk's own answer, and of the files below
	// that every one is recorded.
	scan := runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull)
	require.EqualValues(t, len(ids), scan.Status.FilesSeen, "the walk should have seen every planted film")
	require.Empty(t, scan.Status.Unmatched, "every planted film should have been attributed")

	// The Movies the scan made, by TMDB id, found through their files.
	movieOf := map[int64]string{}
	tmdbOf := map[string]int64{}
	for _, mf := range waitForMediaFileCount(ctx, t, root, len(ids)) {
		m := requireMovie(ctx, t, mf.Spec.MediaRef.Name)
		movieOf[m.Spec.TmdbID], tmdbOf[m.Name] = m.Name, m.Spec.TmdbID
		cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, &m) })
	}
	require.Len(t, movieOf, len(ids), "one Movie for each planted film")

	// Each has its file, and the Plex id the metadata agent resolved at
	// the plex MetadataProvider: the feed finds a play's title by it and
	// the catalog its Plex section.
	waitFor(t, ctx, 6*time.Minute, "every film has a file and a Plex id", func(ctx context.Context) (bool, error) {
		for id, name := range movieOf {
			var m catalogv1alpha1.Movie
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: name}, &m); err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			if !m.Status.HasFile || m.Status.Metadata == nil {
				return false, nil
			}
			if got, want := "plex://movie/"+m.Status.Metadata.ExternalIDs["plex"], plexstub.MovieGUID(id); got != want {
				return false, nil
			}
		}
		return true, nil
	})

	// ---- the people: the owner, one friend with a share, and a member of
	// the owner's Plex Home, whose share reads Live TV at level 2 ----
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{{
		ID: recFriendID, Username: recFriend, Email: recFriend + "@example.com", Title: recFriend,
		Shares: []sharingtest.Share{{ID: recFriendShare, Machine: sharingtest.Machine}},
	}, {
		ID: recMemberID, Title: recMember, Home: true, Tuners: true, TunerLevel: 2,
		Shares: []sharingtest.Share{{ID: recMemberShare, Machine: sharingtest.Machine, All: true}},
	}, {
		// Nobody declares this one: spec.adopt does, further down.
		ID: recTeenID, Title: recTeen, Home: true, Tuners: true, TunerLevel: 2, Movies: "contentRating=" + recTeenRating,
		Shares: []sharingtest.Share{{ID: recTeenShare, Machine: sharingtest.Machine, All: true}},
	}}, nil)
	sharing := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-sharing"), Namespace: Namespace}}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), sharing) })
	friend := &catalogv1alpha1.PlexUser{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-friend"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexUserSpec{
			Account: recFriend,
			Share:   catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "TV"}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, friend))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), friend) })
	waitFor(t, ctx, 3*time.Minute, "the PlexSharing names the owner and the friend is Active", func(ctx context.Context) (bool, error) {
		var s catalogv1alpha1.PlexSharing
		var u catalogv1alpha1.PlexUser
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &s); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(friend), &u); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return s.Status.OwnerID == recOwnerAccount && u.Status.State == catalogv1alpha1.PlexUserActive && u.Status.ID == recFriendID, nil
	}, describePlexUser(client.ObjectKeyFromObject(friend)))
	// The member is named as the Home names it and found by that name; a
	// PlexUser without spec.home would have been refused, not invited.
	member := &catalogv1alpha1.PlexUser{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-member"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexUserSpec{
			Account: recMember, Home: true,
			Share: catalogv1alpha1.PlexShare{AllowLiveTV: true},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, member))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), member) })
	waitFor(t, ctx, 3*time.Minute, "the Home member is Active by the name the Home gives it", func(ctx context.Context) (bool, error) {
		var u catalogv1alpha1.PlexUser
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(member), &u); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return u.Status.State == catalogv1alpha1.PlexUserActive && u.Status.ID == recMemberID && u.Status.Home, nil
	}, describePlexUser(client.ObjectKeyFromObject(member)))

	// ---- what the owner did: played and rated the seeds; and the member
	// played three Orbit films ----
	memberPlays := ids[recSeeds : recSeeds+recMemberPlays]
	now := time.Now()
	var page plexpush.ActivityPage
	for i, id := range seeds {
		at := now.Add(-time.Duration(24*(recSeeds-i)) * time.Hour).Unix()
		ten := 10.0
		page.Views = append(page.Views, plexpush.ActivityView{
			ID: int64(i + 1), Account: 1, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: 1, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &ten, RatedAt: at, Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: at,
		})
	}
	for i, id := range memberPlays {
		at := now.Add(-time.Duration(12+i) * time.Hour).Unix()
		page.Views = append(page.Views, plexpush.ActivityView{
			ID: int64(len(seeds) + 1 + i), Account: recMemberID, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: recMemberID, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: at,
		})
	}
	// The friend and the teen played nothing. A rig that ran this scenario
	// before may hold what they played in it still: the feed reads a
	// person again when a row names them, and the plays this stub no
	// longer answers name nobody (a record is whole again at the feed's
	// repair, hours on). A mark on a film the library does not hold names
	// them and is evidence of nothing.
	for _, account := range []int64{recFriendID, recTeenID} {
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: account, GUID: plexstub.MovieGUID(recNotHeld), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Duration: 6_000_000, ChangedAt: now.Unix(),
		})
	}
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", page, nil)

	// The feed read it (every 30 s) and wrote the owner's record with both
	// films as the library's own titles.
	sig := bus.KV(events.BucketRecommendSignals)
	waitFor(t, ctx, 3*time.Minute, "the owner's signals hold the two films they played", func(ctx context.Context) (bool, error) {
		rec, ok, err := signals.Read(ctx, sig, recOwnerAccount)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		var got []int64
		for _, e := range rec.Entries {
			got = append(got, e.TmdbID)
		}
		slices.Sort(got)
		return rec.Owner && rec.Managed && slices.Equal(got, seeds), nil
	})
	// And the member's, under the name the Home gives it: managed, because
	// its PlexUser is Active.
	waitFor(t, ctx, 3*time.Minute, "the member's signals hold the films it played, under its Home name", func(ctx context.Context) (bool, error) {
		rec, ok, err := signals.Read(ctx, sig, recMemberID)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		var got []int64
		for _, e := range rec.Entries {
			got = append(got, e.TmdbID)
		}
		slices.Sort(got)
		return !rec.Owner && rec.Managed && rec.Username == recMember && slices.Equal(got, memberPlays), nil
	})

	// The catalog pass (every 20 s here) wrote every film as a candidate
	// on the server, in the section the Plex server answered.
	cat := bus.KV(events.BucketRecommendCatalog)
	waitFor(t, ctx, 3*time.Minute, "every film is a candidate in the catalog", func(ctx context.Context) (bool, error) {
		for _, id := range ids {
			e, err := cat.Get(ctx, recommend.CatalogKey(recommend.KindMovie, id))
			if err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			var title recommend.Title
			if err := json.Unmarshal(e.Value, &title); err != nil {
				return false, err
			}
			if !title.OnServer || title.Section != "Movies" || !slices.Contains(title.Keywords, tmdbstub.FamilyTrait(id)) {
				return false, nil
			}
		}
		return true, nil
	})

	// ---- the collection ----
	pc := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for the owner",
			Recommended: &catalogv1alpha1.PlexRecommended{Limit: recLimit, Rows: recRows},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, pc))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), pc) })
	label := recommend.RowLabel(recOwnerAccount)
	// And one for the member, named as the Home names it.
	memberPC := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-member"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for the member",
			Recommended: &catalogv1alpha1.PlexRecommended{Limit: recLimit, Rows: 1, Users: []string{recMember}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, memberPC))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), memberPC) })
	memberLabel := recommend.RowLabel(recMemberID)
	require.NotEqual(t, label, memberLabel)

	// The turn: published by the scheduler (every 30 s), taken by the
	// agent with the model, applied by the keeper (every 2 minutes).
	var live catalogv1alpha1.PlexCollection
	waitFor(t, ctx, 8*time.Minute, "the collection has the model's picks as members", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return live.Spec.Members != nil && len(live.Spec.Members.Items) > 0 && slices.Contains(live.Spec.Labels, label), nil
	}, describeRecommended(ctx, bus, client.ObjectKeyFromObject(pc), llmURL))

	// The members are films the owner has not played, each with a file,
	// and they are what the agent wrote as the picks.
	require.LessOrEqual(t, len(live.Spec.Members.Items), recLimit)
	var memberIDs []int64
	for _, m := range live.Spec.Members.Items {
		require.Equal(t, "Movie", m.Kind)
		mv := requireMovie(ctx, t, m.Name)
		require.True(t, mv.Status.HasFile, "the member %s has no file", m.Name)
		require.NotContains(t, seeds, mv.Spec.TmdbID, "%s was played by the owner and is recommended to them", m.Name)
		memberIDs = append(memberIDs, mv.Spec.TmdbID)
	}
	picks := readPicks(ctx, t, bus, string(live.UID))
	var pickIDs []int64
	for _, p := range picks.Picks {
		pickIDs = append(pickIDs, p.TmdbID)
	}
	require.ElementsMatch(t, pickIDs, memberIDs, "the members are not the picks the agent wrote")
	require.EqualValues(t, recOwnerAccount, picks.Account)
	require.Equal(t, []string{label}, live.Spec.Labels, "the collection is labelled for the owner alone")

	// The model was asked as designed: with tools on it called one of the
	// agent's MCP tools, the tool answered from the catalog the manager
	// wrote, and then it answered the top ask's schema. The tool's answer
	// is either a film by name or, when the ask had shown every one it
	// found already, their count: every film with a file that the owner
	// has not played.
	shown := fmt.Sprintf("%d already shown", len(ids)-recSeeds)
	var asked []llmstub.Entry
	stubDo(ctx, t, http.MethodGet, llmURL+"/_stub/requests", nil, &asked)
	var called, answered, committed bool
	for _, e := range asked {
		switch {
		case e.Case == llmstub.CaseExploreCall && strings.HasPrefix(e.ToolCall, "search_library "):
			called = true
		case e.Case == llmstub.CaseCommit && e.SchemaName == "shelf_top":
			committed = true
		}
		for _, r := range e.ToolResults {
			if strings.Contains(r, "Fixture") || strings.Contains(r, shown) {
				answered = true
			}
		}
	}
	require.True(t, called, "the model never called search_library: %+v", asked)
	require.True(t, answered, "no tool result named a film of the library or counted them (%s): %+v", shown, asked)
	require.True(t, committed, "the model was never asked for the top ask's answer: %+v", asked)

	// ---- the rows beside it ----
	// Three rows are declared: Top picks, Up next, and one panel. Up next
	// is what is most alike to what the owner just played; the panel is a
	// film the owner rated and what is alike to it, which needs
	// rows.PanelMinNew films nobody has claimed: thirteen Orbit films are
	// unplayed, fewer Top picks and Up next. The keeper makes each a
	// collection of its own.
	var formed []catalogv1alpha1.PlexRecommendedRow
	waitFor(t, ctx, 5*time.Minute, "Up next and a panel each have a collection of their own", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		if live.Status.Recommended == nil {
			return false, nil
		}
		formed = formed[:0]
		var next, panel bool
		for _, r := range live.Status.Recommended.Rows {
			if r.Collection == "" {
				continue
			}
			switch recommend.RowKind(r.Kind) {
			case recommend.RowNext:
				next = true
			case recommend.RowSeed, recommend.RowPool:
				panel = true
			default:
				continue
			}
			formed = append(formed, r)
		}
		return next && panel, nil
	}, describeRecommended(ctx, bus, client.ObjectKeyFromObject(pc), llmURL))
	inRow := map[int64]string{}
	for _, row := range formed {
		var child catalogv1alpha1.PlexCollection
		require.NoError(t, k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: row.Collection}, &child))
		require.Equal(t, []string{label}, child.Spec.Labels, "the collection of row %s is labelled for the owner alone", row.Key)
		require.True(t, slices.ContainsFunc(child.OwnerReferences, func(o metav1.OwnerReference) bool { return o.UID == live.UID }),
			"the collection of row %s is not owned by the collection it is a row of", row.Key)
		require.NotNil(t, child.Spec.Members)
		require.GreaterOrEqual(t, len(child.Spec.Members.Items), recommend.MinRowPicks, "row %s", row.Key)
		for _, m := range child.Spec.Members.Items {
			id := tmdbOf[m.Name]
			require.NotZero(t, id, "row %s holds %s, which is not one of the scenario's films", row.Key, m.Name)
			require.NotContains(t, seeds, id, "row %s holds a film the owner played", row.Key)
			require.NotContains(t, memberIDs, id, "row %s holds a film that is on Top picks", row.Key)
			require.Empty(t, inRow[id], "rows %s and %s both hold %s", row.Key, inRow[id], m.Name)
			inRow[id] = row.Key
		}
		t.Logf("row %s (%s, %q): %d films in %s", row.Key, row.Kind, row.Title, len(child.Spec.Members.Items), child.Name)
	}

	// The panel was the model's to fill: the near ask's schema named the
	// film it is for, and the model answered a panel for it.
	asked = nil
	stubDo(ctx, t, http.MethodGet, llmURL+"/_stub/requests", nil, &asked)
	require.True(t, slices.ContainsFunc(asked, func(e llmstub.Entry) bool {
		return e.Case == llmstub.CaseCommit && e.SchemaName == "shelf_near" &&
			(strings.Contains(e.Content, `"seed"`) || strings.Contains(e.Content, `"pool"`))
	}), "the model was never asked to fill a panel: %+v", asked)

	// ---- the owner's wants ----
	// The settle published with the owner's rebuild looked up what the
	// provider lists beside the films they are for and no library row
	// holds: the Orbit family's last two, listed beside the first film the
	// owner played and stopped short of by the library. It scored each as
	// it scores a film of the library's and kept what the owner's record
	// speaks for. No model is asked for any of it.
	leads := tmdbstub.FamilyListed(seeds[0])
	require.NotEmpty(t, leads, "the first film the owner played has films listed beside it")
	for _, id := range leads {
		require.NotContains(t, ids, id, "a film listed beside the owner's is in the library: it would be no lead")
	}
	var owned wants.Record
	waitFor(t, ctx, 5*time.Minute, "the owner's wants hold a film the provider lists beside one they played", func(ctx context.Context) (bool, error) {
		rec, ok, err := wanted.Read(ctx, recOwnerAccount)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		owned = rec
		return slices.ContainsFunc(rec.Wants, func(w wants.Want) bool {
			return w.Kind == recommend.KindMovie && slices.Contains(leads, w.TmdbID)
		}), nil
	}, func() string { return fmt.Sprintf("the owner's wants: %+v", owned) })
	require.NotEmpty(t, strings.TrimSpace(owned.Username), "the owner's wants name nobody an ImportList could name")
	for _, w := range owned.Wants {
		require.NotContains(t, ids, w.TmdbID, "%s is wanted and the library holds it", w.Title)
		require.GreaterOrEqual(t, w.Score, wants.Floor, "%s is kept under the floor", w.Title)
		require.GreaterOrEqual(t, w.Confidence, wants.MinConfidence, "%s is wanted on no evidence", w.Title)
		t.Logf("the owner wants %s (TMDB %d) at %.2f, confidence %.2f", w.Title, w.TmdbID, w.Score, w.Confidence)
	}

	// ---- the member's own collection ----
	// Chosen in a turn of its own, from what the member played: the film it
	// played is not recommended to it, the picks are its account's, and
	// the collection is labelled for it alone.
	var memberLive catalogv1alpha1.PlexCollection
	waitFor(t, ctx, 8*time.Minute, "the member's collection has picks of its own as members", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(memberPC), &memberLive); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return memberLive.Spec.Members != nil && len(memberLive.Spec.Members.Items) > 0 &&
			slices.Contains(memberLive.Spec.Labels, memberLabel), nil
	}, describeRecommended(ctx, bus, client.ObjectKeyFromObject(memberPC), llmURL))
	require.Equal(t, []string{memberLabel}, memberLive.Spec.Labels, "the member's collection is labelled for the member alone")
	memberPicks := readPicks(ctx, t, bus, string(memberLive.UID))
	require.EqualValues(t, recMemberID, memberPicks.Account)
	var memberPickIDs, memberMemberIDs []int64
	for _, p := range memberPicks.Picks {
		memberPickIDs = append(memberPickIDs, p.TmdbID)
	}
	for _, m := range memberLive.Spec.Members.Items {
		id := tmdbOf[m.Name]
		require.NotZero(t, id, "the member's collection holds %s, which is not one of the scenario's films", m.Name)
		memberMemberIDs = append(memberMemberIDs, id)
	}
	require.ElementsMatch(t, memberPickIDs, memberMemberIDs, "the member's members are not the picks the agent wrote for it")
	for _, id := range memberPlays {
		require.NotContains(t, memberMemberIDs, id, "a film the member played is recommended to it")
	}
	t.Logf("the owner's Top picks %v; the member's %v (it played %v, the owner %v)", memberIDs, memberMemberIDs, memberPlays, seeds)

	// ---- nobody else sees them ----
	// The users controller excluded both people's labels on the friend's
	// share, and the owner's alone on the member's, at plex.tv, for both
	// library types.
	waitFor(t, ctx, 3*time.Minute, "the friend's share excludes both labels and the member's the owner's", func(ctx context.Context) (bool, error) {
		var u, m catalogv1alpha1.PlexUser
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(friend), &u); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(member), &m); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return slices.Contains(u.Status.ExcludedLabels, label) && slices.Contains(u.Status.ExcludedLabels, memberLabel) &&
			slices.Equal(m.Status.ExcludedLabels, []string{label}), nil
	}, describePlexUser(client.ObjectKeyFromObject(friend)), describePlexUser(client.ObjectKeyFromObject(member)))
	type write struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Body   string `json:"body"`
	}
	var state struct {
		Writes        []write `json:"writes"`
		ActivityReads int     `json:"activityReads"`
	}
	stubDo(ctx, t, http.MethodGet, plexURL+"/_stub/state", nil, &state)
	state.Writes = state.Writes[min(writesBefore, len(state.Writes)):]
	told := slices.ContainsFunc(state.Writes, func(w write) bool {
		return w.Method == http.MethodPost && w.Path == fmt.Sprintf("/api/v2/shared_servers/%d", recFriendShare) &&
			strings.Contains(w.Body, "label!="+label)
	})
	require.True(t, told, "plex.tv was never told to exclude %s on the friend's share: %+v", label, state.Writes)

	// The member's share: told to exclude the owner's label and never its
	// own, its Live TV level kept at 2; and the member was never invited,
	// nor its share removed.
	memberShare := fmt.Sprintf("/api/v2/shared_servers/%d", recMemberShare)
	var toldMember bool
	for _, w := range state.Writes {
		if strings.Contains(w.Path, "/invites") || (w.Method == http.MethodPost && strings.HasSuffix(w.Path, "/shared_servers")) {
			require.NotContains(t, w.Body, recMember, "the member was invited: %s %s", w.Method, w.Path)
		}
		if !strings.HasSuffix(w.Path, fmt.Sprintf("/shared_servers/%d", recMemberShare)) {
			continue
		}
		require.NotEqual(t, http.MethodDelete, w.Method, "the member's share was removed")
		if w.Method != http.MethodPost || w.Path != memberShare {
			continue
		}
		require.NotContains(t, w.Body, memberLabel, "the member's share was told to exclude the member's own label")
		require.Contains(t, w.Body, `"allowTuners":2`, "the member's Live TV level was not kept")
		if strings.Contains(w.Body, "label!="+label) {
			toldMember = true
		}
	}
	require.True(t, toldMember, "plex.tv was never told to exclude %s on the member's share: %+v", label, state.Writes)
	require.Positive(t, state.ActivityReads)

	// ---- everyone, with nobody declared by hand (§19) ----
	// The teen has been on the server all along and is nobody's: listed by
	// the PlexSharing, its share never written.
	teenShare := fmt.Sprintf("/api/v2/shared_servers/%d", recTeenShare)
	for _, w := range state.Writes {
		require.NotContains(t, w.Path, fmt.Sprintf("/shared_servers/%d", recTeenShare), "the teen's share was written before anybody declared it: %s", w.Method)
	}
	var listed catalogv1alpha1.PlexSharing
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &listed))
	require.True(t, slices.ContainsFunc(listed.Status.Unmanaged, func(u catalogv1alpha1.PlexUnmanagedUser) bool { return u.ID == recTeenID }),
		"the PlexSharing does not list the teen as nobody's: %+v", listed.Status.Unmanaged)

	// spec.adopt has the users controller declare it, as plex.tv holds it.
	adopting := listed.DeepCopy()
	adopting.Spec.Adopt = true
	require.NoError(t, k8sClient.Patch(ctx, adopting, client.MergeFrom(&listed)))
	cleanupUnlessFailed(t, func() {
		// Before the PlexUser goes, or it is declared again.
		var s catalogv1alpha1.PlexSharing
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sharing), &s); err == nil {
			was := s.DeepCopy()
			s.Spec.Adopt = false
			_ = k8sClient.Patch(context.Background(), &s, client.MergeFrom(was))
		}
		var us catalogv1alpha1.PlexUserList
		_ = k8sClient.List(context.Background(), &us, client.InNamespace(Namespace), client.MatchingLabels{"clustarr.io/origin": "adopted"})
		for i := range us.Items {
			_ = k8sClient.Delete(context.Background(), &us.Items[i])
		}
	})
	var teen catalogv1alpha1.PlexUser
	waitFor(t, ctx, 3*time.Minute, "the teen has a PlexUser nobody wrote, and it is Active", func(ctx context.Context) (bool, error) {
		var us catalogv1alpha1.PlexUserList
		if err := k8sClient.List(ctx, &us, client.InNamespace(Namespace), client.MatchingLabels{"clustarr.io/origin": "adopted"}); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		for i := range us.Items {
			if us.Items[i].Spec.Account == recTeen {
				teen = us.Items[i]
				return teen.Status.State == catalogv1alpha1.PlexUserActive && teen.Status.ID == recTeenID, nil
			}
		}
		return false, nil
	}, func() string {
		var s catalogv1alpha1.PlexSharing
		_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &s)
		return fmt.Sprintf("PlexSharing: %+v", s.Status.Conditions)
	})
	require.True(t, strings.HasPrefix(teen.Name, "e2e-rec-"), "the adopted PlexUser is named %s", teen.Name)
	require.True(t, teen.Spec.Home, "a member of the Home is declared as one")
	require.Empty(t, teen.Spec.Share.Libraries, "a share of every library is declared as one")
	require.True(t, teen.Spec.Share.AllowLiveTV)
	require.NotNil(t, teen.Spec.Share.Restrictions)
	require.NotNil(t, teen.Spec.Share.Restrictions.Movies)
	require.Equal(t, []string{recTeenRating}, teen.Spec.Share.Restrictions.Movies.AllowRatings, "the rating its share allows is declared with it")
	require.Empty(t, teen.Spec.Share.Restrictions.Movies.ExcludeLabels)
	require.Len(t, adoptedUsers(ctx, t), 1, "the friend and the member have a PlexUser already and are not declared twice")

	// A declaration for each person: the friend and the teen have no
	// collection of this library, the owner and the member each have the
	// one declared above.
	everyone := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-everyone"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: "For {name}",
			Visibility:  &catalogv1alpha1.PlexVisibility{Home: true},
			Recommended: &catalogv1alpha1.PlexRecommended{Everyone: true, Limit: recLimit, Rows: 1},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, everyone))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), everyone) })
	// The CRD refuses one that says everyone and names somebody.
	both := everyone.DeepCopy()
	both.ObjectMeta = metav1.ObjectMeta{Name: uniqueName("e2e-rec-both"), Namespace: Namespace}
	both.Spec.Recommended.Users = []string{recFriend}
	err = k8sClient.Create(ctx, both)
	require.Error(t, err, "a collection for everyone that names somebody was accepted")
	require.Contains(t, err.Error(), "everyone names nobody")

	// ---- no list without evidence (the personal collections design, §4.1) ----
	// The friend and the teen played nothing and hold nothing on a
	// watchlist: the declaration makes them no collection, and says it is
	// waiting for them and on how much. (They used to be given one, filled
	// with the window of the library's best-rated and newest films: that
	// assertion is changed.)
	parent := t
	step := func(name string, f func(t *testing.T)) {
		t.Helper()
		if !t.Run(name, f) {
			t.FailNow()
		}
	}
	childOf := func(decl *catalogv1alpha1.PlexCollection, account int64) client.ObjectKey {
		return client.ObjectKey{Namespace: Namespace, Name: fmt.Sprintf("%s-%d", decl.Name, account)}
	}
	standingOf := func(decl *catalogv1alpha1.PlexCollection) map[int64]catalogv1alpha1.PlexRecommendedPerson {
		var d catalogv1alpha1.PlexCollection
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(decl), &d); err != nil || d.Status.Recommended == nil {
			return nil
		}
		out := map[int64]catalogv1alpha1.PlexRecommendedPerson{}
		for _, p := range d.Status.Recommended.People {
			out[p.Account] = p
		}
		return out
	}
	describeStanding := func(decl *catalogv1alpha1.PlexCollection) func() string {
		return func() string { return fmt.Sprintf("status.recommended.people of %s: %+v", decl.Name, standingOf(decl)) }
	}
	step("a person with no plays is waiting, with their evidence, and has no collection", func(t *testing.T) {
		t.Helper()
		waitFor(t, ctx, 8*time.Minute, "the declaration says the friend and the teen are waiting", func(ctx context.Context) (bool, error) {
			got := standingOf(everyone)
			return got[recFriendID].State == catalogv1alpha1.PlexRecommendedWaiting &&
				got[recTeenID].State == catalogv1alpha1.PlexRecommendedWaiting, nil
		}, describeStanding(everyone))
		// The owner and the member have a collection declared by hand and
		// are not the declaration's people. (Not "exactly these two": a rig
		// that outlives a run keeps the signals records of other scenarios'
		// people, and the declaration is for them too.)
		got := standingOf(everyone)
		require.NotContains(t, got, int64(recOwnerAccount), "the owner has a collection declared by hand")
		require.NotContains(t, got, int64(recMemberID), "the member has a collection declared by hand")
		for _, id := range []int64{recFriendID, recTeenID} {
			require.Zero(t, got[id].Evidence, "account %d has no plays and no watchlist", id)
			require.Empty(t, got[id].Collection)
			require.Zero(t, got[id].Picks)
			require.Equal(t, map[int64]string{recFriendID: recFriend, recTeenID: recTeen}[id], got[id].Name)
			err := k8sClient.Get(ctx, childOf(everyone, id), &catalogv1alpha1.PlexCollection{})
			require.True(t, apierrors.IsNotFound(err), "account %d was given a collection with no evidence: %v", id, err)
		}
	})

	// A Home watchlist of three of the library's films is evidence: the
	// import list of the teen's Home (importliststub's personal Home) keeps
	// them in clustarr-importlist, naming the teen on each, and the feed
	// reads them into the teen's signals.
	var theirs catalogv1alpha1.PlexCollection
	step("three films on a Home watchlist give the teen a list, and the friend still waits", func(t *testing.T) {
		t.Helper()
		list := newPersonalHomeList(ctx, parent, rf.Name)
		synced := waitForImportListSynced(ctx, t, list)
		require.Empty(t, synced.Status.LastError, "the sync of the Home's managed members reported an error")
		require.EqualValues(t, len(importliststub.PersonalWatchlist), synced.Status.ItemCount)

		waitFor(t, ctx, 12*time.Minute, "the teen has a collection of their own, filled and labelled for them alone", func(ctx context.Context) (bool, error) {
			var c catalogv1alpha1.PlexCollection
			if err := k8sClient.Get(ctx, childOf(everyone, recTeenID), &c); err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			if c.Spec.Members == nil || len(c.Spec.Members.Items) == 0 || !slices.Contains(c.Spec.Labels, recommend.RowLabel(recTeenID)) {
				return false, nil
			}
			theirs = c
			return true, nil
		}, describeStanding(everyone))
		c := theirs
		require.Equal(t, "For "+recTeen, c.Spec.Title)
		require.Equal(t, []string{recTeen}, c.Spec.Recommended.Users)
		require.False(t, c.Spec.Recommended.Everyone)
		require.Equal(t, []string{recommend.RowLabel(recTeenID)}, c.Spec.Labels)
		require.Equal(t, &catalogv1alpha1.PlexVisibility{FriendsHome: true}, c.Spec.Visibility, "one that is not the owner's is never on the owner's Home")
		require.True(t, metav1.IsControlledBy(&c, everyone), "%s does not go with its declaration", c.Name)
		picks := readPicks(ctx, t, bus, string(c.UID))
		require.EqualValues(t, recTeenID, picks.Account)
		for _, m := range c.Spec.Members.Items {
			id := tmdbOf[m.Name]
			require.NotZero(t, id, "%s holds %s, which is not one of the scenario's films", c.Name, m.Name)
			require.NotContains(t, importliststub.PersonalWatchlist, id, "%s is on the teen's watchlist already", m.Name)
		}
		t.Logf("%s (%q): %d films, labelled %v", c.Name, c.Spec.Title, len(c.Spec.Members.Items), c.Spec.Labels)

		waitFor(t, ctx, 5*time.Minute, "the declaration says the teen is listed on their evidence and the friend waits", func(ctx context.Context) (bool, error) {
			got := standingOf(everyone)
			return got[recTeenID].State == catalogv1alpha1.PlexRecommendedListed && got[recTeenID].Collection == c.Name &&
				got[recFriendID].State == catalogv1alpha1.PlexRecommendedWaiting, nil
		}, describeStanding(everyone))
		got := standingOf(everyone)
		require.GreaterOrEqual(t, got[recTeenID].Evidence, int32(recommend.MinEvidence), "the three films are the teen's evidence")
		require.Zero(t, got[recFriendID].Evidence)
		err := k8sClient.Get(ctx, childOf(everyone, recFriendID), &catalogv1alpha1.PlexCollection{})
		require.True(t, apierrors.IsNotFound(err), "the friend was given a collection with no evidence: %v", err)
	})
	// The owner and the member keep the ones declared by hand and are
	// given no second; the declaration itself holds nothing.
	for _, id := range []int64{recOwnerAccount, recMemberID} {
		var c catalogv1alpha1.PlexCollection
		err := k8sClient.Get(ctx, childOf(everyone, id), &c)
		require.True(t, apierrors.IsNotFound(err), "account %d was given a second collection of the library: %v", id, err)
	}
	var declaration catalogv1alpha1.PlexCollection
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(everyone), &declaration))
	require.Nil(t, declaration.Spec.Members)
	require.Empty(t, declaration.Spec.Labels)

	// Three people have a collection, three labels (the friend, who waits,
	// has none): each share excludes the other people's and never its own,
	// and the teen's keeps what it held.
	labels := map[int64]string{}
	for _, id := range []int64{recOwnerAccount, recMemberID, recTeenID} {
		labels[id] = recommend.RowLabel(id)
	}
	others := func(id int64) []string {
		var out []string
		for other, l := range labels {
			if other != id {
				out = append(out, l)
			}
		}
		slices.Sort(out)
		return out
	}
	waitFor(t, ctx, 3*time.Minute, "every share excludes the labels of everyone else who has a collection", func(ctx context.Context) (bool, error) {
		for id, key := range map[int64]client.ObjectKey{
			recFriendID: client.ObjectKeyFromObject(friend), recMemberID: client.ObjectKeyFromObject(member), recTeenID: client.ObjectKeyFromObject(&teen),
		} {
			var u catalogv1alpha1.PlexUser
			if err := k8sClient.Get(ctx, key, &u); err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			if !slices.Equal(u.Status.ExcludedLabels, others(id)) {
				return false, nil
			}
		}
		return true, nil
	}, describePlexUser(client.ObjectKeyFromObject(friend)), describePlexUser(client.ObjectKeyFromObject(member)), describePlexUser(client.ObjectKeyFromObject(&teen)))
	state.Writes = nil
	stubDo(ctx, t, http.MethodGet, plexURL+"/_stub/state", nil, &state)
	state.Writes = state.Writes[min(writesBefore, len(state.Writes)):]
	var toldTeen bool
	for _, w := range state.Writes {
		if strings.Contains(w.Path, "/invites") || (w.Method == http.MethodPost && strings.HasSuffix(w.Path, "/shared_servers")) {
			require.NotContains(t, w.Body, recTeen, "the teen was invited: %s %s", w.Method, w.Path)
		}
		if !strings.HasSuffix(w.Path, fmt.Sprintf("/shared_servers/%d", recTeenShare)) {
			continue
		}
		require.NotEqual(t, http.MethodDelete, w.Method, "the teen's share was removed")
		if w.Method != http.MethodPost || w.Path != teenShare {
			continue
		}
		require.Contains(t, w.Body, "contentRating="+recTeenRating, "the rating the teen's share allows was not kept")
		require.Contains(t, w.Body, `"allowTuners":2`, "the teen's Live TV level was not kept")
		require.Contains(t, w.Body, `"librarySectionIds":[]`, "the teen's share of every library was narrowed")
		require.NotContains(t, w.Body, labels[recTeenID], "the teen's share was told to exclude the teen's own label")
		if strings.Contains(w.Body, labels[recOwnerAccount]) && strings.Contains(w.Body, labels[recMemberID]) {
			toldTeen = true
		}
	}
	require.True(t, toldTeen, "plex.tv was never told to exclude everyone else's labels on the teen's share: %+v", state.Writes)

	// ---- the rest of the personal collections' scenario (personal_test.go) ----
	// Before the wants, which add to the library every turn above reads.
	personal := &personalScenario{
		ctx: ctx, plexURL: plexURL, writesBefore: writesBefore, ids: ids, tmdbOf: tmdbOf, movieOf: movieOf, page: &page,
		everyone: everyone, friend: friend, member: member,
	}
	step("a smart declaration with no {name} gives two people one title, and their rows are smart and name nobody", personal.smartFamily)
	step("a topic and a member who avoids it: the share excludes the topic's label", personal.topicExclusion)
	step("a profile edit on a person who declined sends no invite", personal.declinedProfileEdit)

	// ---- the owner's wants are an import list's ----
	// One list for the owner, at the lowest bar the recommender keeps
	// anything at (what a bar passes is pkg/importlist/recommended's own
	// tests'): the import agent reads the owner's record, and the manager
	// makes a Movie on the list's defaults for each want and for nothing
	// else. Last, because it adds to the library every turn above reads.
	owned, kept, err := wanted.Read(ctx, recOwnerAccount)
	require.NoError(t, err)
	require.True(t, kept, "the owner's wants are gone")
	var wantIDs []int64
	for _, w := range owned.Wants {
		if w.Kind == recommend.KindMovie {
			wantIDs = append(wantIDs, w.TmdbID)
		}
	}
	require.True(t, slices.ContainsFunc(wantIDs, func(id int64) bool { return slices.Contains(leads, id) }),
		"the owner's wants no longer hold a film listed beside one they played: %+v", owned.Wants)
	for _, id := range wantIDs {
		require.Nil(t, findMovieByTmdbID(ctx, t, id), "a Movie for the want %d exists before any list named the owner", id)
	}
	il := &catalogv1alpha1.ImportList{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-wants"), Namespace: Namespace},
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds:       []string{"movie"},
			Recommended: &catalogv1alpha1.RecommendedList{User: strings.ToUpper(owned.Username), MinScore: 70},
			Defaults:    catalogv1alpha1.ListDefaults{QualityProfileRef: QualityProfileName, RootFolderRef: rf.Name},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, il))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), il) })
	synced := waitForImportListSynced(ctx, t, il)
	require.Empty(t, synced.Status.LastError, "the owner's list reported an error")
	require.EqualValues(t, len(wantIDs), synced.Status.ItemCount, "the list holds the owner's wanted films and nothing else")
	require.EqualValues(t, len(wantIDs), synced.Status.AddedCount, "every wanted film is added, once")
	for _, id := range wantIDs {
		m := findMovieByTmdbID(ctx, t, id)
		require.NotNil(t, m, "the owner's list made no Movie for the want %d", id)
		cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, m) })
		require.Equal(t, rf.Name, m.Spec.RootFolderRef)
		require.Equal(t, QualityProfileName, m.Spec.QualityProfileRef)
		require.NotNil(t, m.Spec.Monitored)
		require.True(t, *m.Spec.Monitored, "a wanted film is to be searched for")
	}
	var all catalogv1alpha1.MovieList
	require.NoError(t, k8sClient.List(ctx, &all, client.InNamespace(Namespace)))
	for i := range all.Items {
		id := all.Items[i].Spec.TmdbID
		if id < tmdbstub.FamilyFirst || id > tmdbstub.FamilyLast {
			continue
		}
		require.True(t, slices.Contains(ids, id) || slices.Contains(wantIDs, id),
			"%s (TMDB %d) is neither one of the scenario's films nor a want of the owner's", all.Items[i].Name, id)
	}
	t.Logf("the owner's list %s added %v", il.Name, wantIDs)
}

// adoptedUsers are the PlexUsers the users controller declared itself.
func adoptedUsers(ctx context.Context, t *testing.T) []catalogv1alpha1.PlexUser {
	t.Helper()
	var us catalogv1alpha1.PlexUserList
	require.NoError(t, k8sClient.List(ctx, &us, client.InNamespace(Namespace), client.MatchingLabels{"clustarr.io/origin": "adopted"}))
	return us.Items
}

// readPicks is the picks the agent wrote for the collection with uid.
func readPicks(ctx context.Context, t *testing.T, bus events.Bus, uid string) recommend.Picks {
	t.Helper()
	e, err := bus.KV(events.BucketRecommend).Get(ctx, uid)
	require.NoError(t, err, "the picks of collection %s", uid)
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	return p
}

// stubDo sends in as JSON to a stub's control route and decodes the answer
// into out; nil skips either.
func stubDo(ctx context.Context, t *testing.T, method, url string, in, out any) {
	t.Helper()
	require.NoError(t, stubTry(ctx, method, url, in, out), "%s %s", method, url)
}

func stubTry(ctx context.Context, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// describePlexUser prints a PlexUser's status for a failed wait.
func describePlexUser(key client.ObjectKey) func() string {
	return func() string {
		var u catalogv1alpha1.PlexUser
		if err := k8sClient.Get(context.Background(), key, &u); err != nil {
			return fmt.Sprintf("PlexUser %s: %v", key.Name, err)
		}
		out := fmt.Sprintf("PlexUser %s: state=%s id=%d excludedLabels=%v", key.Name, u.Status.State, u.Status.ID, u.Status.ExcludedLabels)
		for _, c := range u.Status.Conditions {
			out += fmt.Sprintf("\n    condition %s=%s reason=%s message=%q", c.Type, c.Status, c.Reason, c.Message)
		}
		return out
	}
}

// describeRecommended prints what a failed wait on a recommended collection
// needs: the collection, the picks the agent wrote for it, and what the
// model was asked.
func describeRecommended(ctx context.Context, bus events.Bus, key client.ObjectKey, llmURL string) func() string {
	return func() string {
		var pc catalogv1alpha1.PlexCollection
		if err := k8sClient.Get(context.Background(), key, &pc); err != nil {
			return fmt.Sprintf("PlexCollection %s: %v", key.Name, err)
		}
		members := 0
		if pc.Spec.Members != nil {
			members = len(pc.Spec.Members.Items)
		}
		out := fmt.Sprintf("PlexCollection %s: members=%d labels=%v status.recommended=%+v", key.Name, members, pc.Spec.Labels, pc.Status.Recommended)
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		switch e, err := bus.KV(events.BucketRecommend).Get(c, string(pc.UID)); {
		case errors.Is(err, events.ErrKeyNotFound):
			out += "\n    picks: none written"
		case err != nil:
			out += fmt.Sprintf("\n    picks: %v", err)
		default:
			out += fmt.Sprintf("\n    picks: %s", e.Value)
		}
		var asked []llmstub.Entry
		if err := stubTry(c, http.MethodGet, llmURL+"/_stub/requests", nil, &asked); err != nil {
			out += fmt.Sprintf("\n    model requests: %v", err)
		}
		for _, e := range asked {
			out += fmt.Sprintf("\n    model: %s schema=%q tools=%d call=%q results=%d", e.Case, e.SchemaName, len(e.Tools), e.ToolCall, len(e.ToolResults))
		}
		return out
	}
}

// sweepRecommendLeftovers deletes what an earlier failed run of this
// scenario left. A failing scenario tears nothing down
// (cleanupUnlessFailed), and unlike the rest of the suite this one's
// objects do collide with the next run's: its films carry the fixture
// family's TMDB ids, so a scan attributes a newly planted file to the
// Movie that already has the id, under the root folder of the run before;
// its PlexUser names the one friend; and a recommended collection left
// behind is given the owner's picks beside the new one (kind, 2026-12-16:
// the run after a failed one found its films already there).
func sweepRecommendLeftovers(ctx context.Context, t *testing.T) {
	t.Helper()
	left := func(name string) bool { return strings.HasPrefix(name, "e2e-rec-") }

	var cols catalogv1alpha1.PlexCollectionList
	require.NoError(t, k8sClient.List(ctx, &cols, client.InNamespace(Namespace)))
	for i := range cols.Items {
		if left(cols.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &cols.Items[i])
		}
	}
	// The PlexSharing first: one that adopts would declare a share again
	// as its PlexUser went.
	var sharings catalogv1alpha1.PlexSharingList
	require.NoError(t, k8sClient.List(ctx, &sharings, client.InNamespace(Namespace)))
	for i := range sharings.Items {
		if left(sharings.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &sharings.Items[i])
		}
	}
	var users catalogv1alpha1.PlexUserList
	require.NoError(t, k8sClient.List(ctx, &users, client.InNamespace(Namespace)))
	for i := range users.Items {
		if left(users.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &users.Items[i])
		}
	}
	// A list of an earlier run would add the owner's wants again as the
	// films below went.
	var lists catalogv1alpha1.ImportListList
	require.NoError(t, k8sClient.List(ctx, &lists, client.InNamespace(Namespace)))
	for i := range lists.Items {
		if left(lists.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &lists.Items[i])
		}
	}
	var roots catalogv1alpha1.RootFolderList
	require.NoError(t, k8sClient.List(ctx, &roots, client.InNamespace(Namespace)))
	for i := range roots.Items {
		if left(roots.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &roots.Items[i])
		}
	}
	var movies catalogv1alpha1.MovieList
	require.NoError(t, k8sClient.List(ctx, &movies, client.InNamespace(Namespace)))
	for i := range movies.Items {
		if id := movies.Items[i].Spec.TmdbID; id >= tmdbstub.FamilyFirst && id <= tmdbstub.FamilyLast {
			t.Logf("deleting %s, left with the fixture's TMDB id %d by an earlier run", movies.Items[i].Name, id)
			deleteMovieAndWait(t, &movies.Items[i])
			continue
		}
		// The recommender reads the whole library, and the scenario counts
		// what a person is shown and names every film it may be given: a
		// film another scenario left is a candidate too (kind, 2026-12-16:
		// one left by a failed scenario of a whole-suite run was shown to
		// everyone and chosen first).
		t.Logf("deleting %s (TMDB %d), a film another scenario left: the library is to hold this scenario's alone",
			movies.Items[i].Name, movies.Items[i].Spec.TmdbID)
		deleteMovieAndWait(t, &movies.Items[i])
	}
}
