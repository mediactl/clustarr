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
// architect, 2026-12-02): cluster-plex registers what status.blocks names,
// so a planned block reaches it only on evidence that the executor serves
// it: the executor reports this provider, has rendered a playlist, its
// render is of the plan this pass published (a block keeps its device id
// across plans, so "the device is served" says too little), and every
// planned device is in it. With anything less the status keeps the blocks it
// has. Falsify by publishing whenever nothing says otherwise, the rule until
// this test: each "kept" case then publishes.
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
		"the render is of this plan":                                 {"plan-2", served("plan-2"), 2},
		"kept: the render is of the plan before":                     {"plan-2", served("plan-1"), 1},
		"kept: a plan that was refused is never served":              {unplanned, served("plan-1"), 1},
		"kept: no plan was written, as for a bad Secret":             {"", served("plan-1"), 1},
		"kept: the executor has said nothing of the provider":        {"plan-2", &snapTuner{ok: false}, 1},
		"kept: an executor just started has rendered no playlist":    {"plan-2", &snapTuner{ok: true, snap: livetvstatus.Snapshot{}}, 1},
		"kept: a playlist-less render names the plan and its device": {"plan-2", &snapTuner{ok: true, snap: livetvstatus.Snapshot{Plan: "plan-2", Blocks: []livetvstatus.BlockState{{Start: "1001", DeviceID: dev}}}}, 1},
		"kept: the plan is served on another device":                 {"plan-2", &snapTuner{ok: true, snap: livetvstatus.Snapshot{PlaylistFetched: true, Plan: "plan-2", Blocks: []livetvstatus.BlockState{{Start: "1001", DeviceID: "0ther"}}}}, 1},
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

	// A new provider has no block to keep, and gets none until one is served.
	fresh := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	pl := plan{blocks: []clustarrv1.BlockStatus{planned}, planned: "plan-1"}
	assert.Empty(t, render(fresh, testAddress, pl, &snapTuner{ok: false}, validCondition, resolved{}, false, time.Now()).Status.Blocks)
	assert.Len(t, render(fresh, testAddress, pl, served("plan-1"), validCondition, resolved{}, false, time.Now()).Status.Blocks, 1)
}

// TestAnotherProvidersRecordIsNoEvidence (the architect, 2026-12-02): the
// status records are kept by name, and a provider deleted and made again is
// another provider, of which the executor has said nothing yet. The record
// of the one before -- its plan, its served devices, its refusal -- is not
// read as this one's. Falsify by reading the record whatever its uid.
func TestAnotherProvidersRecordIsNoEvidence(t *testing.T) {
	const dev = "c1u57a22"
	rec := livetvstatus.Record{
		RecordHeader: schema.RecordHeader{Item: &schema.ItemRef{Kind: "IPTVProvider", Ref: schema.Ref{Namespace: "media", Name: "news", UID: "uid-before"}}},
		PlanError:    "Secret media/account does not exist",
		Snapshot: livetvstatus.Snapshot{
			PlaylistFetched: true, Plan: "plan-1",
			Blocks: []livetvstatus.BlockState{{Start: "1001", DeviceID: dev, LineupHash: "aa"}},
		},
	}
	planned := clustarrv1.BlockStatus{Start: "1001", First: "1001", Last: "1001", Channels: 1, DeviceID: dev, GuidePath: BlockGuidePath}
	pl := plan{blocks: []clustarrv1.BlockStatus{planned}, planned: "plan-1"}
	r := &Reconciler{Tuner: &recordTuner{rec: rec, ok: true}, Executor: func(context.Context) (bool, error) { return true, nil }}

	same := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news", UID: "uid-before"}}
	assert.Len(t, render(same, testAddress, pl, r.tunerOf(same), validCondition, resolved{}, false, time.Now()).Status.Blocks, 1, "the provider's own record is its evidence")
	c, _, err := r.executorCondition(context.Background(), same, time.Now())
	require.NoError(t, err)
	assert.Equal(t, clustarrv1.ReasonPlanNotApplied, c.Reason)

	again := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news", UID: "uid-after"}}
	assert.Empty(t, render(again, testAddress, pl, r.tunerOf(again), validCondition, resolved{}, false, time.Now()).Status.Blocks, "the record of the provider before published this one's blocks")
	c, _, err = r.executorCondition(context.Background(), again, time.Now())
	require.NoError(t, err)
	assert.Equal(t, metav1.ConditionTrue, c.Status, "the refusal of the provider before was said of this one")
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
