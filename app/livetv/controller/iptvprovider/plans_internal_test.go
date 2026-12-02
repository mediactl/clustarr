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

package iptvprovider

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
)

// TestAPlannedBlockIsPublishedOnlyOnceItsPlanIsServed (ADR-0025 part 8; the
// architect, 2026-12-02): the executor serves a plan some time after it is
// written, and a block keeps its device id across plans, so "every planned
// device is served" is not yet "this plan is served". The planned blocks
// reach status.blocks, where cluster-plex reads them, only when the
// executor's render is of the plan this pass published. Falsify by
// publishing on the device ids alone.
func TestAPlannedBlockIsPublishedOnlyOnceItsPlanIsServed(t *testing.T) {
	const dev = "c1u57a22"
	published := clustarrv1.BlockStatus{Start: "1001", First: "1001", Last: "1001", Channels: 1, DeviceID: dev, GuidePath: BlockGuidePath}
	planned := clustarrv1.BlockStatus{Start: "1001", First: "1001", Last: "1002", Channels: 2, DeviceID: dev, GuidePath: BlockGuidePath}
	served := func(plan string) *snapTuner {
		return &snapTuner{ok: true, snap: livetvstatus.Snapshot{
			PlaylistFetched: true, Plan: plan,
			Blocks: []livetvstatus.BlockState{{Start: "1001", DeviceID: dev, LineupHash: "aa", GuideHash: "bb"}},
		}}
	}
	for name, tc := range map[string]struct {
		planned string
		tn      *snapTuner
		want    int32
	}{
		"the render is of the plan before":          {"plan-2", served("plan-1"), 1},
		"the render is of this plan":                {"plan-2", served("plan-2"), 2},
		"a plan that was refused is never served":   {unplanned, served("plan-1"), 1},
		"no plan was written, as for a bad Secret":  {"", served("plan-1"), 2},
		"the executor has said nothing of it yet":   {"plan-2", &snapTuner{ok: false}, 2},
		"the executor has rendered no playlist yet": {"plan-2", &snapTuner{ok: true, snap: livetvstatus.Snapshot{Plan: "plan-1"}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
			p.Status.Blocks = []clustarrv1.BlockStatus{published}
			pl := plan{blocks: []clustarrv1.BlockStatus{planned}, planned: tc.planned}
			st := render(p, testAddress, pl, tc.tn, validCondition, resolved{}, false, time.Now()).Status
			require.Len(t, st.Blocks, 1)
			assert.Equal(t, tc.want, *st.Blocks[0].Channels)
		})
	}
}

// recordedPlans records what the controller asks of the plans.
type recordedPlans struct {
	published []schema.Ref
	refs      []tunerconfig.SecretRefs
	withdrawn []types.NamespacedName
}

func (r *recordedPlans) Publish(_ context.Context, provider schema.Ref, _ tunerconfig.Config, refs tunerconfig.SecretRefs) (string, bool, error) {
	r.published, r.refs = append(r.published, provider), append(r.refs, refs)
	return "plan", true, nil
}

func (r *recordedPlans) Withdraw(_ context.Context, key types.NamespacedName) error {
	r.withdrawn = append(r.withdrawn, key)
	return nil
}

// TestAProviderThatIsGoneHasItsPlanWithdrawn: the executor stops serving a
// provider when its plan is withdrawn, and reads no IPTVProvider to learn it
// is gone. Falsify by returning at NotFound without a word.
func TestAProviderThatIsGoneHasItsPlanWithdrawn(t *testing.T) {
	plans := &recordedPlans{}
	r := fakeReconciler(t, testAddress)
	r.Plans, r.Tuner = plans, &snapTuner{}
	key := types.NamespacedName{Namespace: "media", Name: "gone"}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{key}, plans.withdrawn)
	assert.Empty(t, plans.published)

	// A manager that does not hold the executor's records yet does nothing.
	r.Synced = func(context.Context) bool { return false }
	_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	assert.Len(t, plans.withdrawn, 1, "a pass ran before the status records were held")
}

// TestAPlanNamesTheSecretsItsCredentialsAreIn: the plan carries each
// Secret's name, key and the resourceVersion read, never a value, so a
// Secret rewritten in place is a new plan and the executor reads it again.
// Falsify by leaving the version out.
func TestAPlanNamesTheSecretsItsCredentialsAreIn(t *testing.T) {
	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	account := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "account", ResourceVersion: "41"},
		Data:       map[string][]byte{"username": []byte("viewer"), "password": []byte("hunter2")},
	}
	token := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "plex-token", ResourceVersion: "7"},
		Data:       map[string][]byte{"token": []byte("plex-token-value")},
	}
	r := &Reconciler{SecretReader: fake.NewClientBuilder().WithScheme(s).WithObjects(account, token).Build()}
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	p.Spec.Server, p.Spec.CredentialsRef.Name = "https://panel.example", "account"
	p.Spec.PlexGuide = &clustarrv1.PlexGuide{Lineup: plexLineupID}
	p.Spec.PlexGuide.CredentialsRef.Name, p.Spec.PlexGuide.CredentialsRef.Key = "plex-token", "token"
	p.Spec.GuideSources = &clustarrv1.GuideSources{Plex: &clustarrv1.PlexGuideSource{}}
	p.Spec.GuideSources.Plex.CredentialsRef.Name, p.Spec.GuideSources.Plex.CredentialsRef.Key = "absent", "token"

	res, valid := r.resolve(context.Background(), p)
	require.Equal(t, metav1.ConditionTrue, valid.Status, valid.Message)
	av, tv := res.refs.Account.Version, res.refs.PlexGuide.Version
	assert.NotEmpty(t, av, "the account's Secret has no version in the plan")
	assert.NotEmpty(t, tv)
	assert.Equal(t, tunerconfig.SecretRefs{
		Namespace: "media", Account: &tunerconfig.KeyRef{Name: "account", Version: av},
		PlexGuide:    &tunerconfig.KeyRef{Name: "plex-token", Key: "token", Version: tv},
		GuideSources: &tunerconfig.KeyRef{Name: "absent", Key: "token"},
	}, res.refs)

	// An M3U provider naming no Secret names none.
	res, valid = r.resolve(context.Background(), m3uProvider("https://lists.example/all.m3u", ""))
	require.Equal(t, metav1.ConditionTrue, valid.Status, valid.Message)
	assert.Equal(t, tunerconfig.SecretRefs{Namespace: "media"}, res.refs)
}

// TestAPlaylistTheTunerCouldNotStoreIsSaidOfTheLineup: the lineup is
// planned from the stored playlist, so a provider whose playlist could not
// be stored reads LineupApplied=False PlaylistNotCached, not a lineup that
// is silently never planned.
func TestAPlaylistTheTunerCouldNotStoreIsSaidOfTheLineup(t *testing.T) {
	p := lineupProvider(true)
	stored := &snapTuner{ok: true, snap: livetvstatus.Snapshot{PlaylistFetched: true}}
	st := render(p, testAddress, plan{}, stored, validCondition, resolved{}, false, time.Now()).Status
	assert.NotEqual(t, clustarrv1.ReasonPlaylistNotCached, *condition(st, clustarrv1.ConditionLineupApplied).Reason)

	notStored := &snapTuner{ok: true, snap: livetvstatus.Snapshot{PlaylistFetched: true, Playlist: livetvstatus.PlaylistState{NotStored: true}}}
	st = render(p, testAddress, plan{}, notStored, validCondition, resolved{}, false, time.Now()).Status
	c := condition(st, clustarrv1.ConditionLineupApplied)
	require.NotNil(t, c)
	assert.Equal(t, metav1.ConditionFalse, *c.Status)
	assert.Equal(t, clustarrv1.ReasonPlaylistNotCached, *c.Reason)

	// A provider with no spec.lineup has no lineup to say it of.
	plain := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	st = render(plain, testAddress, plan{}, notStored, validCondition, resolved{}, false, time.Now()).Status
	assert.Nil(t, condition(st, clustarrv1.ConditionLineupApplied))
}
