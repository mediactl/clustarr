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
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
	"github.com/mediactl/clustarr/test/fixtures/importliststub"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
)

// The personal collections' scenario (the design of 2026-12-30), the half
// of it that follows TestRecommendedRowsAreChosenForTheirPersonAlone's
// people: that test runs these steps on its own library, its stubs and its
// Plex Home, after the steps that are about who has a list (a person with no
// plays waits, and a Home watchlist is evidence), because a library of
// twenty-one scanned films is minutes of the rig's time and these steps
// need the same one.
//
//   - a declaration for everyone whose title has no {name} and that says
//     recommended.smart gives two people each a collection of one title,
//     both smart (members.smart) and sorted as the declaration says, and
//     their rows are titled alike and smart too (smartFamily);
//   - a collection of a topic, and a member whose profile avoids it, puts
//     the topic's label in the excluded labels of the member's share, as
//     plex.tv received them, and in nobody else's (topicExclusion);
//   - a profile edit on a person whose invite was declined sends no new
//     invite (declinedProfileEdit).
//
// Every object these steps make is named by personalPrefix, is removed by
// t.Cleanup whether the step passed or not, and sweepPersonalLeftovers
// removes what an earlier run that was killed left: the kind rig is shared
// and keeps what a scenario that failed did not tear down for weeks.
const personalPrefix = "e2e-personal-"

// personalScenario is what the steps need of the scenario that runs them.
type personalScenario struct {
	ctx     context.Context
	plexURL string
	// writesBefore is how many writes the Plex stub held when the run began.
	writesBefore int
	// ids are the library's films (Orbit first), tmdbOf the TMDB id of a
	// Movie by name and movieOf the other way.
	ids     []int64
	tmdbOf  map[string]int64
	movieOf map[int64]string
	// page is the activity the Plex stub answers; the steps add plays to it
	// and put it again.
	page *plexpush.ActivityPage
	// everyone is the declaration of the scenario before, whose people the
	// smart declaration takes over.
	everyone       *catalogv1alpha1.PlexCollection
	friend, member *catalogv1alpha1.PlexUser
}

// newPersonalHomeList is an ImportList of the Plex Home that the stub
// answers a PersonalToken with: one managed member, recTeen, whose
// watchlist is three of the library's films. Nothing is added, monitored or
// searched for: the list is evidence. It stays until t's end.
func newPersonalHomeList(ctx context.Context, t *testing.T, rootFolder string) *catalogv1alpha1.ImportList {
	t.Helper()
	sec := &corev1.Secret{
		Name: uniqueName(personalPrefix + "home-creds"), Namespace: Namespace,
		StringData: map[string]string{"token": importliststub.PersonalToken},
	}
	require.NoError(t, k8sClient.Create(ctx, sec))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), sec) })
	il := &catalogv1alpha1.ImportList{
		Name: uniqueName(personalPrefix + "home"), Namespace: Namespace,
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds:        []string{"movie"},
			AutomaticAdd: new(false),
			SecretRef:    &corev1.LocalObjectReference{Name: sec.Name},
			Plex:         &catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged},
			Defaults: catalogv1alpha1.ListDefaults{
				QualityProfileRef: QualityProfileName, RootFolderRef: rootFolder,
				Monitored: new(false), SearchOnAdd: new(false),
			},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, il))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), il) })
	return il
}

// sweepPersonalLeftovers deletes what an earlier run of these steps left:
// by personalPrefix alone, and nothing else.
func sweepPersonalLeftovers(ctx context.Context, t *testing.T) {
	t.Helper()
	left := func(name string) bool { return strings.HasPrefix(name, personalPrefix) }
	var cols catalogv1alpha1.PlexCollectionList
	require.NoError(t, k8sClient.List(ctx, &cols, client.InNamespace(Namespace)))
	for i := range cols.Items {
		if left(cols.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &cols.Items[i])
		}
	}
	var users catalogv1alpha1.PlexUserList
	require.NoError(t, k8sClient.List(ctx, &users, client.InNamespace(Namespace)))
	for i := range users.Items {
		if left(users.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &users.Items[i])
		}
	}
	var lists catalogv1alpha1.ImportListList
	require.NoError(t, k8sClient.List(ctx, &lists, client.InNamespace(Namespace)))
	for i := range lists.Items {
		if left(lists.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &lists.Items[i])
		}
	}
	var secrets corev1.SecretList
	require.NoError(t, k8sClient.List(ctx, &secrets, client.InNamespace(Namespace)))
	for i := range secrets.Items {
		if left(secrets.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &secrets.Items[i])
		}
	}
}

// play adds a finished play of film, and its setting, to the page.
func (p *personalScenario) play(account, film int64, viewID int64, at time.Time) {
	guid := plexstub.MovieGUID(film)
	p.page.Views = append(p.page.Views, plexpush.ActivityView{
		ID: viewID, Account: account, GUID: guid, Type: plexpush.ActivityTypeMovie,
		Season: -1, Episode: -1, ViewedAt: at.Unix(),
	})
	p.page.Settings = append(p.page.Settings, plexpush.ActivitySetting{
		Account: account, GUID: guid, Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
		Duration: 6_000_000, ViewCount: 1, LastViewedAt: at.Unix(), ChangedAt: at.Unix(),
	})
}

// smartFamily is the third step: the friend and the teen play three Orbit
// films each, the declaration that is not smart is taken away, and one that
// is, with no {name} in its title, gives them a collection each.
func (p *personalScenario) smartFamily(t *testing.T) {
	t.Helper()
	ctx := p.ctx
	now := time.Now()
	friendPlays := []int64{p.ids[13], p.ids[14], p.ids[15]}
	teenPlays := []int64{p.ids[8], p.ids[9], p.ids[16]}
	for i, id := range friendPlays {
		p.play(recFriendID, id, int64(100+i), now.Add(-time.Duration(20+i)*time.Hour))
	}
	for i, id := range teenPlays {
		p.play(recTeenID, id, int64(110+i), now.Add(-time.Duration(30+i)*time.Hour))
	}
	stubDo(ctx, t, http.MethodPut, p.plexURL+"/_stub/activity", *p.page, nil)

	// A person is given one declaration's collection of a library; the
	// declaration of the scenario before makes way.
	require.NoError(t, client.IgnoreNotFound(k8sClient.Delete(ctx, p.everyone)))
	waitFor(t, ctx, 3*time.Minute, "the collections of the declaration that makes way are gone", func(ctx context.Context) (bool, error) {
		var cols catalogv1alpha1.PlexCollectionList
		if err := k8sClient.List(ctx, &cols, client.InNamespace(Namespace)); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		for i := range cols.Items {
			if metav1.IsControlledBy(&cols.Items[i], p.everyone) {
				return false, nil
			}
		}
		return true, nil
	})

	const title = "Recommended Movies"
	sort := catalogv1alpha1.PlexSort{Field: "random"}
	decl := &catalogv1alpha1.PlexCollection{
		Name: uniqueName(personalPrefix + "smart"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: title,
			Sort:       &sort,
			Visibility: &catalogv1alpha1.PlexVisibility{Home: true},
			// recRows, three: Up next is given from three rows declared
			// (rows.NextFromRows). A declaration of two has Top picks and a
			// panel, and a person who rated nothing has no panel.
			Recommended: &catalogv1alpha1.PlexRecommended{
				Everyone: true, Limit: recLimit, Rows: recRows, Smart: &catalogv1alpha1.PlexSmart{Unwatched: true},
			},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, decl))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), decl) })

	people := map[int64]string{recFriendID: recFriend, recTeenID: recTeen}
	family := map[int64]catalogv1alpha1.PlexCollection{}
	describe := func() string {
		var cols catalogv1alpha1.PlexCollectionList
		_ = k8sClient.List(context.Background(), &cols, client.InNamespace(Namespace))
		var out []string
		for _, c := range cols.Items {
			if !strings.HasPrefix(c.Name, decl.Name) {
				continue
			}
			n := 0
			if c.Spec.Members != nil {
				n = len(c.Spec.Members.Items)
			}
			rows := 0
			if c.Status.Recommended != nil {
				rows = len(c.Status.Recommended.Rows)
			}
			out = append(out, fmt.Sprintf("%s title=%q members=%d rows=%d labels=%v", c.Name, c.Spec.Title, n, rows, c.Spec.Labels))
		}
		return strings.Join(out, "\n")
	}
	waitFor(t, ctx, 15*time.Minute, "each of the friend and the teen has a smart collection of the one title, filled and labelled for them alone", func(ctx context.Context) (bool, error) {
		for id := range people {
			var c catalogv1alpha1.PlexCollection
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: fmt.Sprintf("%s-%d", decl.Name, id)}, &c); err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			if c.Spec.Members == nil || len(c.Spec.Members.Items) == 0 || c.Spec.Members.Smart == nil ||
				!slices.Contains(c.Spec.Labels, recommend.RowLabel(id)) {
				return false, nil
			}
			family[id] = c
		}
		return true, nil
	}, describe)
	for id, name := range people {
		c := family[id]
		require.Equal(t, title, c.Spec.Title, "a smart family is titled alike for everyone")
		require.Equal(t, []string{name}, c.Spec.Recommended.Users)
		require.NotNil(t, c.Spec.Recommended.Smart)
		require.NotNil(t, c.Spec.Members.Smart)
		require.True(t, c.Spec.Members.Smart.Unwatched, "members.smart is the declaration's")
		require.Equal(t, &sort, c.Spec.Sort, "the declaration's sort")
		require.Equal(t, []string{recommend.RowLabel(id)}, c.Spec.Labels)
		require.True(t, metav1.IsControlledBy(&c, decl), "%s does not go with its declaration", c.Name)
		for _, m := range c.Spec.Members.Items {
			require.NotZero(t, p.tmdbOf[m.Name], "%s holds %s, which is not one of the scenario's films", c.Name, m.Name)
		}
	}
	require.Equal(t, family[recFriendID].Spec.Title, family[recTeenID].Spec.Title)
	var held catalogv1alpha1.PlexCollection
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(decl), &held))
	require.Nil(t, held.Spec.Members, "the declaration holds nothing")

	// Each has Up next, a row of its own: its title names nobody, so the
	// two people's rows are titled alike, and it is smart like the family.
	titles := map[int64]string{}
	waitFor(t, ctx, 10*time.Minute, "the friend and the teen each have an Up next collection", func(ctx context.Context) (bool, error) {
		for id := range people {
			var c catalogv1alpha1.PlexCollection
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: fmt.Sprintf("%s-%d", decl.Name, id)}, &c); err != nil || c.Status.Recommended == nil {
				return false, nil //nolint:nilerr // keep polling
			}
			found := false
			for _, r := range c.Status.Recommended.Rows {
				if recommend.RowKind(r.Kind) == recommend.RowNext && r.Collection != "" {
					found = true
					titles[id] = r.Title
				}
			}
			if !found {
				return false, nil
			}
			family[id] = c
		}
		return true, nil
	}, describe)
	for id, name := range people {
		for _, r := range family[id].Status.Recommended.Rows {
			if r.Collection == "" {
				continue
			}
			var row catalogv1alpha1.PlexCollection
			require.NoError(t, k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: r.Collection}, &row))
			require.Equal(t, r.Title, row.Spec.Title)
			require.NotContains(t, row.Spec.Title, name, "the row %s names its person", r.Key)
			require.NotContains(t, row.Spec.Title, "(", "the row %s names its person", r.Key)
			require.NotNil(t, row.Spec.Members, r.Key)
			require.NotNil(t, row.Spec.Members.Smart, "the row %s is a normal collection of a title another person's shares", r.Key)
			require.Equal(t, &sort, row.Spec.Sort, "the row %s", r.Key)
			require.Equal(t, []string{recommend.RowLabel(id)}, row.Spec.Labels, "the row %s", r.Key)
		}
	}
	require.Equal(t, titles[recFriendID], titles[recTeenID], "the two people's Up next are titled alike")
	t.Logf("two people, one title %q; their Up next is %q", title, titles[recFriendID])

	// The declaration says who is listed.
	waitFor(t, ctx, 5*time.Minute, "the declaration lists both people", func(ctx context.Context) (bool, error) {
		var d catalogv1alpha1.PlexCollection
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(decl), &d); err != nil || d.Status.Recommended == nil {
			return false, nil //nolint:nilerr // keep polling
		}
		listed := 0
		for _, person := range d.Status.Recommended.People {
			if person.State == catalogv1alpha1.PlexRecommendedListed && people[person.Account] != "" &&
				person.Evidence >= recommend.MinEvidence && person.Collection == fmt.Sprintf("%s-%d", decl.Name, person.Account) {
				listed++
			}
		}
		return listed == len(people), nil
	}, func() string {
		var d catalogv1alpha1.PlexCollection
		_ = k8sClient.Get(context.Background(), client.ObjectKeyFromObject(decl), &d)
		return fmt.Sprintf("status.recommended: %+v", d.Status.Recommended)
	})
}

// writes are the writes plex.tv received in this run, from the Plex stub
// (which keeps those of every run it has lived through).
func (p *personalScenario) writes(t *testing.T) []stubWrite {
	t.Helper()
	var state struct {
		Writes []stubWrite `json:"writes"`
	}
	stubDo(p.ctx, t, http.MethodGet, p.plexURL+"/_stub/state", nil, &state)
	return state.Writes[min(p.writesBefore, len(state.Writes)):]
}

// stubWrite is a plex.tv write the Plex stub recorded.
type stubWrite struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body"`
}

// topicExclusion is the fourth step: a collection of the topic "orbit", and
// the member's profile avoiding "Orbit", and the member's share excludes
// Clustarr-topic-orbit as plex.tv received it, and the friend's, who avoids
// nothing, does not.
func (p *personalScenario) topicExclusion(t *testing.T) {
	t.Helper()
	ctx := p.ctx
	label := topics.Label("Orbit")
	require.Equal(t, "Clustarr-topic-orbit", label)
	orbit := &catalogv1alpha1.PlexCollection{
		Name: uniqueName(personalPrefix + "orbit"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", ItemType: catalogv1alpha1.PlexItemMovie, Title: "E2E Personal Orbit",
			Members: &catalogv1alpha1.PlexMembers{Items: []catalogv1alpha1.PlexMember{{Kind: "Movie", Name: p.movieOf[p.ids[0]]}}},
			Topics:  []string{"orbit"},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, orbit))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), orbit) })

	var live catalogv1alpha1.PlexUser
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(p.member), &live))
	before := live.DeepCopy()
	live.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Avoids: []string{"Orbit"}}
	require.NoError(t, k8sClient.Patch(ctx, &live, client.MergeFrom(before)))

	member, friend := client.ObjectKeyFromObject(p.member), client.ObjectKeyFromObject(p.friend)
	waitFor(t, ctx, 5*time.Minute, "the member's share excludes the topic's label", func(ctx context.Context) (bool, error) {
		var u catalogv1alpha1.PlexUser
		if err := k8sClient.Get(ctx, member, &u); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return slices.Contains(u.Status.ExcludedLabels, label), nil
	}, describePlexUser(member))
	var f catalogv1alpha1.PlexUser
	require.NoError(t, k8sClient.Get(ctx, friend, &f))
	require.NotContains(t, f.Status.ExcludedLabels, label, "the friend avoids nothing")

	// At plex.tv: the share was written with the label among its excluded
	// ones, in a "label!=" filter, and the friend's never.
	memberShare := fmt.Sprintf("/api/v2/shared_servers/%d", recMemberShare)
	friendShare := fmt.Sprintf("/api/v2/shared_servers/%d", recFriendShare)
	var told bool
	for _, w := range p.writes(t) {
		if w.Method != http.MethodPost {
			continue
		}
		switch w.Path {
		case memberShare:
			told = told || (strings.Contains(w.Body, label) && strings.Contains(w.Body, "label!="))
		case friendShare:
			require.NotContains(t, w.Body, label, "the friend's share was told to exclude a topic they never avoided")
		}
	}
	require.True(t, told, "plex.tv was never told to exclude %s on the member's share: %+v", label, p.writes(t))
}

// declinedProfileEdit is the fifth step: a person invited by e-mail who
// never answered (the stub lists no invite, as plex.tv does for one who
// declined) is Declined; an edit of their profile moves the generation
// and sends no invite.
func (p *personalScenario) declinedProfileEdit(t *testing.T) {
	t.Helper()
	ctx := p.ctx
	email := personalPrefix + "decline@example.com"
	u := &catalogv1alpha1.PlexUser{
		Name: uniqueName(personalPrefix + "decline"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexUserSpec{
			Account: email,
			Share:   catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, u))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), u) })
	key := client.ObjectKeyFromObject(u)
	invites := func() int {
		n := 0
		for _, w := range p.writes(t) {
			if w.Method == http.MethodPost && strings.HasSuffix(w.Path, "/shared_servers") && strings.Contains(w.Body, email) {
				n++
			}
		}
		return n
	}

	var declined catalogv1alpha1.PlexUser
	waitFor(t, ctx, 15*time.Minute, "the person is invited, and the invite is gone without a share: Declined", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, key, &declined); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return declined.Status.State == catalogv1alpha1.PlexUserDeclined && declined.Status.ObservedGeneration == declined.Generation, nil
	}, describePlexUser(key))
	require.NotEmpty(t, declined.Status.ShareHash)
	require.Equal(t, 1, invites(), "one invite was sent for the first generation")

	// The edit: nothing an invite is sent for moves, and the generation does.
	was := declined.DeepCopy()
	declined.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Likes: []string{"orbit"}, Notes: "an edit of a profile"}
	require.NoError(t, k8sClient.Patch(ctx, &declined, client.MergeFrom(was)))
	gen := declined.Generation
	require.Greater(t, gen, was.Generation, "a profile edit moves the generation")
	var after catalogv1alpha1.PlexUser
	waitFor(t, ctx, 15*time.Minute, "the person's new generation is observed", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, key, &after); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return after.Status.ObservedGeneration >= gen, nil
	}, describePlexUser(key))
	require.Equal(t, catalogv1alpha1.PlexUserDeclined, after.Status.State, "an edit of the profile is no reason to invite again")
	require.Equal(t, declined.Status.ShareHash, after.Status.ShareHash, "nothing an invite is sent for moved")
	require.Equal(t, 1, invites(), "a profile edit sent an invite")
}
