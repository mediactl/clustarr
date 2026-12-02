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

package tunerconfig_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
)

var (
	key      = types.NamespacedName{Namespace: "media", Name: "argon"}
	provider = schema.Ref{Namespace: "media", Name: "argon", UID: "0b0e7c6a-6d0e-4b58-9f0a-5a0c7c0f3d11"}
	refs     = tunerconfig.SecretRefs{
		Namespace: "media", Account: &tunerconfig.KeyRef{Name: "argon-account", Version: "101"},
		PlexGuide: &tunerconfig.KeyRef{Name: "plex-token", Key: "token", Version: "7"},
	}
)

// fill sets every field under v to a value of its own, never a zero one:
// a Config no part of which a plan may lose.
func fill(v reflect.Value, n *int) {
	*n++
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("value-%d", *n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), n)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range 2 {
			fill(v.Index(i), n)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Date(2026, 12, 2, 0, 0, *n, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			fill(v.Field(i), n)
		}
	default:
		panic("fill: a Config field of kind " + v.Kind().String() + " that the plan's test does not know how to set")
	}
}

func filled() tunerconfig.Config {
	var c tunerconfig.Config
	n := 0
	fill(reflect.ValueOf(&c).Elem(), &n)
	c.Key, c.Plan = key, ""
	// A plan carries the channels in the order of their object names.
	c.Channels[0].Object, c.Channels[1].Object = "channel-a", "channel-b"
	return c
}

// credentialFields walks v for the string fields whose name says they hold
// a credential.
func credentialFields(v reflect.Value, path string, visit func(path, value string)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			credentialFields(v.Elem(), path, visit)
		}
	case reflect.Slice:
		for i := range v.Len() {
			credentialFields(v.Index(i), path, visit)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			name := path + "." + f.Name
			if f.Type.Kind() == reflect.String {
				l := strings.ToLower(f.Name)
				if strings.Contains(l, "username") || strings.Contains(l, "password") || strings.Contains(l, "token") || strings.Contains(l, "secret") {
					visit(name, v.Field(i).String())
				}
				continue
			}
			credentialFields(v.Field(i), name, visit)
		}
	}
}

func inflate(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	out, err := io.ReadAll(zr)
	require.NoError(t, err)
	return out
}

// TestAPlanCarriesTheWholeConfigAndNoCredential (the architect, 2026-12-02):
// the plan record is the manager's Config whole, so a field the tuner reads
// is never lost on the way to the executor, and no credential is in it.
// Falsify by leaving a field out of the wire form, or a credential in.
func TestAPlanCarriesTheWholeConfigAndNoCredential(t *testing.T) {
	c := filled()
	creds := tunerconfig.Credentials{
		Username: c.Username, Password: c.Password,
		PlexToken: c.Plex.Token, PlexTokenError: c.Plex.TokenError,
		GuideToken: c.GuideSources.Token, GuideTokenError: c.GuideSources.TokenError,
	}
	plan, err := tunerconfig.Encode(provider, c, refs)
	require.NoError(t, err)
	assert.Equal(t, tunerconfig.PlanVersion, plan.Version)
	assert.Equal(t, refs, plan.Secrets)
	require.NotNil(t, plan.Item)
	assert.Equal(t, schema.ItemRef{Kind: "IPTVProvider", Ref: provider}, *plan.Item)

	got, err := plan.Decode()
	require.NoError(t, err)
	assert.Equal(t, plan.Digest, got.Plan, "a decoded Config names the plan it came from")
	credentialFields(reflect.ValueOf(got), "Config", func(path, value string) {
		if path != "Config.Plan" {
			assert.Empty(t, value, "%s travelled in the plan", path)
		}
	})

	want := c
	want.Plan = plan.Digest
	assert.Equal(t, want, got.WithCredentials(creds), "the Config the executor applies is not the Config the manager built")

	wire, err := json.Marshal(plan)
	require.NoError(t, err)
	for name, secret := range map[string]string{"the username": c.Username, "the password": c.Password, "the Plex token": c.Plex.Token, "the guide token": c.GuideSources.Token} {
		assert.NotContains(t, string(inflate(t, plan.Config)), secret, "%s is in the plan's Config", name)
		assert.NotContains(t, string(wire), secret, "%s is in the plan record", name)
	}
	assert.Len(t, c.Channels, 2, "the caller's Config is not changed")
	assert.NotEmpty(t, c.Password)
}

type rig struct {
	kv  events.KV
	r   *records.Reader[*tunerconfig.Plan]
	now time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	kv := bus.KV(events.BucketLiveTVPlans)
	return &rig{kv: kv, r: records.NewReader(kv, tunerconfig.PlanSpec()), now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
}

// planner is a new Planner on the rig's bucket: a manager that has just
// started, remembering nothing.
func (g *rig) planner() *tunerconfig.Planner {
	return &tunerconfig.Planner{
		W:   records.NewWriter(g.kv, tunerconfig.PlanSpec(), "manager-0", "v-test"),
		Now: func() time.Time { return g.now },
	}
}

func (g *rig) revision(t *testing.T) uint64 {
	t.Helper()
	e, err := g.kv.Get(t.Context(), tunerconfig.PlanKey(key))
	require.NoError(t, err)
	return e.Revision
}

func (g *rig) stored(t *testing.T) *tunerconfig.Plan {
	t.Helper()
	p, _, ok, err := g.r.Get(t.Context(), tunerconfig.PlanKey(key))
	require.NoError(t, err)
	require.True(t, ok, "no plan is on record")
	return p
}

// lineup is a provider of n channels, as long and as little alike as a real
// panel's: talos holds 749, about 300 bytes each as JSON.
func lineup(n int) tunerconfig.Config {
	rng := rand.New(rand.NewPCG(1, 2))
	hex := func(k int) string {
		const digits = "0123456789abcdef"
		b := make([]byte, k)
		for i := range b {
			b[i] = digits[rng.IntN(16)]
		}
		return string(b)
	}
	c := tunerconfig.Config{
		Key: key, Type: "Xtream", Server: "https://panel.example", Username: "account", Password: "hunter2",
		Every: 6 * time.Hour, UserAgent: "ua", Buffer: 4, Linger: 30 * time.Second,
		Blocks: []tunerconfig.BlockConfig{{Start: "1", DeviceID: "c1u57a22", FriendlyName: "argon 1+"}},
	}
	for i := range n {
		num := fmt.Sprint(i + 1)
		c.Blocks[0].Numbers = append(c.Blocks[0].Numbers, num)
		c.Channels = append(c.Channels, tunerconfig.ChannelConfig{
			Object: fmt.Sprintf("argon-%s", hex(10)), Key: fmt.Sprint(100000 + rng.IntN(900000)), Number: num,
			Name: "US: " + hex(6) + " HD " + hex(4), Group: "US | " + hex(3), Logo: "https://logos.example/" + hex(24) + ".png",
			Active: true, Category: "Entertainment", PlexStation: hex(24),
		})
	}
	return c
}

// TestAPlanIsWrittenOnlyWhenItChanges: the provider controller publishes at
// every reconcile, and the record is written only when the Config or the
// Secrets it names moved. Falsify by writing at every Publish, or by letting
// the order the channels were listed in change the digest.
func TestAPlanIsWrittenOnlyWhenItChanges(t *testing.T) {
	g := newRig(t)
	p := g.planner()
	c := lineup(5)
	digest, written, err := p.Publish(t.Context(), provider, c, refs)
	require.NoError(t, err)
	require.True(t, written, "the first plan is written")
	assert.Equal(t, digest, g.stored(t).Digest)

	shuffled := lineup(5)
	slices.Reverse(shuffled.Channels)
	for name, pl := range map[string]*tunerconfig.Planner{"the same manager": p, "a restarted manager": g.planner()} {
		again, written, err := pl.Publish(t.Context(), provider, shuffled, refs)
		require.NoError(t, err)
		assert.False(t, written, "%s rewrote an unchanged plan", name)
		assert.Equal(t, digest, again, "%s: an unchanged plan has the digest on record", name)
	}

	c.Channels[2].Name = "another name"
	renamed, written, err := p.Publish(t.Context(), provider, c, refs)
	require.NoError(t, err)
	assert.True(t, written, "a renamed channel is a change")
	assert.NotEqual(t, digest, renamed)

	// A Secret rewritten in place changes no Config, and the executor must
	// still read it again.
	rotated := refs
	rotated.Account = &tunerconfig.KeyRef{Name: "argon-account", Version: "102"}
	again, written, err := p.Publish(t.Context(), provider, c, rotated)
	require.NoError(t, err)
	assert.True(t, written, "a rewritten Secret is a change")
	assert.NotEqual(t, renamed, again)

	// The credentials are no part of the digest: they are not in the plan.
	c.Password = "another password"
	_, written, err = p.Publish(t.Context(), provider, c, rotated)
	require.NoError(t, err)
	assert.False(t, written, "a credential moved the plan's digest")
}

// TestAPlanFitsItsBudget (the plan's review focus 3): the lineup talos holds
// is a small record, 5,000 channels fit the bucket's value limit, and a
// Config that cannot fit is refused whole -- the executor never applies a
// cut Config -- leaving the plan on record as it was. Falsify by storing the
// Config uncompressed.
func TestAPlanFitsItsBudget(t *testing.T) {
	g := newRig(t)
	p := g.planner()
	var sizes []int
	p.OnWritten = func(_ context.Context, _ schema.Ref, bytes int) { sizes = append(sizes, bytes) }
	size := func() int {
		e, err := g.kv.Get(t.Context(), tunerconfig.PlanKey(key))
		require.NoError(t, err)
		return len(e.Value)
	}
	_, _, err := p.Publish(t.Context(), provider, lineup(749), refs)
	require.NoError(t, err)
	assert.Less(t, size(), 96<<10, "talos' lineup")

	digest, _, err := p.Publish(t.Context(), provider, lineup(5000), refs)
	require.NoError(t, err, "5,000 channels were refused")
	assert.LessOrEqual(t, size(), tunerconfig.MaxPlanValue)
	got, err := g.stored(t).Decode()
	require.NoError(t, err)
	assert.Len(t, got.Channels, 5000)

	_, written, err := p.Publish(t.Context(), provider, lineup(40000), refs)
	require.ErrorIs(t, err, records.ErrTooLarge)
	assert.False(t, written)
	assert.Equal(t, digest, g.stored(t).Digest, "a refused plan replaced the one on record")
	// Each plan written says its size, so a provider growing toward the
	// limit is seen before it is refused; a refused plan wrote nothing.
	require.Len(t, sizes, 2)
	assert.InDelta(t, size(), sizes[1], 512, "but for the writer's stamp")
	assert.Less(t, sizes[0], sizes[1])
}

// TestAnUnknownPlanVersionIsRefused: an executor older than the manager
// does not guess at a plan it cannot read.
func TestAnUnknownPlanVersionIsRefused(t *testing.T) {
	plan, err := tunerconfig.Encode(provider, lineup(3), refs)
	require.NoError(t, err)
	plan.Version = tunerconfig.PlanVersion + 1
	_, err = plan.Decode()
	require.ErrorIs(t, err, tunerconfig.ErrUnknownVersion)
}

// TestAWithdrawnPlanIsWrittenOnce: a provider deleted or disabled has its
// plan withdrawn, which every later reconcile of it repeats; a provider
// that never had a plan has nothing to withdraw. Falsify by writing at every
// Withdraw.
func TestAWithdrawnPlanIsWrittenOnce(t *testing.T) {
	g := newRig(t)
	p := g.planner()
	require.NoError(t, p.Withdraw(t.Context(), key))
	_, err := g.kv.Get(t.Context(), tunerconfig.PlanKey(key))
	require.ErrorIs(t, err, events.ErrKeyNotFound, "a provider with no plan was given a withdrawn one")

	_, _, err = p.Publish(t.Context(), provider, lineup(3), refs)
	require.NoError(t, err)
	require.NoError(t, p.Withdraw(t.Context(), key))
	plan := g.stored(t)
	assert.True(t, plan.Removed)
	assert.Empty(t, plan.Config, "a withdrawn plan carries no Config")
	rev := g.revision(t)
	require.NoError(t, p.Withdraw(t.Context(), key))
	require.NoError(t, g.planner().Withdraw(t.Context(), key))
	assert.Equal(t, rev, g.revision(t), "a withdrawn plan was written again")

	_, written, err := p.Publish(t.Context(), provider, lineup(3), refs)
	require.NoError(t, err)
	assert.True(t, written, "a provider enabled again is planned again")
	assert.False(t, g.stored(t).Removed)
}
