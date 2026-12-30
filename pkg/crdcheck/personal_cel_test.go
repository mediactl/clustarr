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
package crdcheck

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestPersonalCollectionsCEL holds the rules the personal collections
// design (2026-12-30) added: smart members and recommended.smart, sort and
// limit, settings.order, topics, a collection for everyone's title, the
// declared profile, the status caps. It writes through a dynamic client so
// an absent key stays absent on the wire.
func TestPersonalCollectionsCEL(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test` to install the CRDs")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	dyn, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	ctx := context.Background()
	gvr := func(res string) dynamic.ResourceInterface {
		return dyn.Resource(schema.GroupVersionResource{Group: "catalog.clustarr.io", Version: "v1alpha1", Resource: res}).Namespace("default")
	}
	cols, users, sharings := gvr("plexcollections"), gvr("plexusers"), gvr("plexsharings")

	obj := func(kind, name string, spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": kind,
			"metadata": map[string]any{"name": name}, "spec": spec,
		}}
	}
	col := func(name string, spec map[string]any) *unstructured.Unstructured {
		s := map[string]any{"library": "Movies", "title": name, "itemType": "movie"}
		maps.Copy(s, spec)
		return obj("PlexCollection", name, s)
	}
	members := func(n int, smart bool) map[string]any {
		items := make([]any, n)
		for i := range items {
			items[i] = map[string]any{"kind": "Movie", "name": fmt.Sprintf("m%d", i)}
		}
		m := map[string]any{"items": items}
		if smart {
			m["smart"] = map[string]any{}
		}
		return m
	}
	sortOn := map[string]any{"field": "random"}
	smartRec := map[string]any{"smart": map[string]any{}}
	topics := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = fmt.Sprintf("topic-%d", i)
		}
		return out
	}
	// each case names the message the refusal must carry.
	type kase struct {
		name string
		res  dynamic.ResourceInterface
		o    *unstructured.Unstructured
		want string // empty: accepted
	}
	check := func(cases []kase) {
		for _, c := range cases {
			_, err := c.res.Create(ctx, c.o, metav1.CreateOptions{})
			if c.want == "" {
				require.NoError(t, err, c.name)
			} else {
				require.ErrorContains(t, err, c.want, c.name)
			}
		}
	}
	const (
		sortMsg  = "sort belongs to a smart collection"
		limitMsg = "limit belongs to a smart collection's filter"
		topicMsg = "carries no topics"
		everyMsg = "must be smart"
		smartMsg = "names at most 200"
	)
	check([]kase{
		// sort and limit.
		{"sort-members-smart", cols, col("sort-members-smart", map[string]any{"members": members(2, true), "sort": sortOn}), ""},
		{"sort-recommended-smart", cols, col("sort-recommended-smart", map[string]any{"recommended": smartRec, "sort": sortOn}), ""},
		{"sort-plain-normal", cols, col("sort-plain-normal", map[string]any{"members": members(2, false), "sort": sortOn}), sortMsg},
		{"sort-plain-recommended", cols, col("sort-plain-recommended", map[string]any{"recommended": map[string]any{}, "sort": sortOn}), sortMsg},
		{"limit-members-smart", cols, col("limit-members-smart", map[string]any{"members": members(2, true), "limit": int64(5)}), limitMsg},
		// settings.order is a normal collection's, never a smart one's.
		{"order-normal", cols, col("order-normal", map[string]any{"members": members(2, false), "settings": map[string]any{"order": "alphabetical"}}), ""},
		{"order-members-smart", cols, col("order-members-smart", map[string]any{"members": members(2, true), "settings": map[string]any{"order": "alphabetical"}}), "settings.order belongs"},
		{"order-recommended-smart", cols, col("order-recommended-smart", map[string]any{"recommended": smartRec, "settings": map[string]any{"order": "alphabetical"}}), "settings.order belongs"},
		// topics.
		{"topics-normal", cols, col("topics-normal", map[string]any{"members": members(2, false), "topics": []any{"westerns", "Sci-Fi"}}), ""},
		{"topics-recommended", cols, col("topics-recommended", map[string]any{"recommended": map[string]any{}, "topics": []any{"westerns"}}), topicMsg},
		{"topics-sixteen", cols, col("topics-sixteen", map[string]any{"members": members(2, false), "topics": topics(16)}), ""},
		{"topics-seventeen", cols, col("topics-seventeen", map[string]any{"members": members(2, false), "topics": topics(17)}), "topics"},
		{"topics-no-letter", cols, col("topics-no-letter", map[string]any{"members": members(2, false), "topics": []any{"+-!"}}), "topics"},
		{"topics-comma", cols, col("topics-comma", map[string]any{"members": members(2, false), "topics": []any{"a,b"}}), "topics"},
		{"topics-unicode", cols, col("topics-unicode", map[string]any{"members": members(2, false), "topics": []any{"アニメ"}}), ""},
		// a collection for everyone.
		{"every-no-name", cols, col("every-no-name", map[string]any{"recommended": map[string]any{"everyone": true}}), everyMsg},
		{"every-smart", cols, col("every-smart", map[string]any{"recommended": map[string]any{"everyone": true, "smart": map[string]any{}}}), ""},
		{"every-name", cols, col("every-name", map[string]any{"title": "Picks for {name}", "recommended": map[string]any{"everyone": true}}), ""},
		// smart members: 200 at most.
		{"smart-200", cols, col("smart-200", map[string]any{"members": members(200, true)}), ""},
		{"smart-201", cols, col("smart-201", map[string]any{"members": members(201, true)}), smartMsg},
		{"normal-201", cols, col("normal-201", map[string]any{"members": members(201, false)}), ""},
		// the declared profile.
		{"user-ok", users, obj("PlexUser", "user-ok", map[string]any{"account": "a", "profile": map[string]any{"birthYear": int64(1980), "likes": []any{"westerns"}}}), ""},
		{"user-year-1899", users, obj("PlexUser", "user-year", map[string]any{"account": "b", "profile": map[string]any{"birthYear": int64(1899)}}), "birthYear"},
		{"user-33-likes", users, obj("PlexUser", "user-likes", map[string]any{"account": "c", "profile": map[string]any{"likes": topics(33)}}), "likes"},
		{"user-32-avoids", users, obj("PlexUser", "user-avoids", map[string]any{"account": "d", "profile": map[string]any{"avoids": topics(32)}}), ""},
		{"user-avoid-no-letter", users, obj("PlexUser", "user-avoid-bad", map[string]any{"account": "e", "profile": map[string]any{"avoids": []any{"+-!"}}}), "avoids"},
		{"sharing-owner-profile", sharings, obj("PlexSharing", "sharing", map[string]any{"ownerProfile": map[string]any{"birthYear": int64(1970), "avoids": []any{"gore"}}}), ""},
		{"sharing-owner-year", sharings, obj("PlexSharing", "sharing-bad", map[string]any{"ownerProfile": map[string]any{"birthYear": int64(2101)}}), "birthYear"},
	})

	// status caps.
	status := func(name string, set func(*unstructured.Unstructured), ok bool) {
		got, err := cols.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		set(got)
		_, err = cols.UpdateStatus(ctx, got, metav1.UpdateOptions{})
		if ok {
			require.NoError(t, err, name)
		} else {
			require.Error(t, err, name)
		}
	}
	labels := func(n int) func(*unstructured.Unstructured) {
		return func(u *unstructured.Unstructured) {
			l := make([]any, n)
			for i := range l {
				l[i] = fmt.Sprintf("l%d", i)
			}
			require.NoError(t, unstructured.SetNestedSlice(u.Object, l, "status", "labels"))
		}
	}
	people := func(n int) func(*unstructured.Unstructured) {
		return func(u *unstructured.Unstructured) {
			p := make([]any, n)
			for i := range p {
				p[i] = map[string]any{"name": strings.Repeat("p", 3) + fmt.Sprint(i), "account": int64(i), "state": "Waiting"}
			}
			require.NoError(t, unstructured.SetNestedSlice(u.Object, p, "status", "recommended", "people"))
		}
	}
	status("topics-normal", labels(24), true)
	status("topics-normal", labels(25), false)
	status("every-smart", people(100), true)
	status("every-smart", people(101), false)
	status("every-smart", func(u *unstructured.Unstructured) {
		require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{map[string]any{"name": "x", "account": int64(1), "state": "Elsewhere"}}, "status", "recommended", "people"))
	}, false)
}
