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

package actions_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/ui/actions"
	uischema "github.com/mediactl/clustarr/ui/schema"
)

// configField is one top-level spec field a fixture sets or changes, and the
// value it sends. Values are JSON-shaped ([]any, map[string]any, int64,
// string) so what comes back from the apiserver compares equal to what went
// in.
type configField struct {
	key   string
	value any
}

// configFixture is what one Settings kind needs from this test: the least
// spec its CRD accepts (required fields and CEL rules, read from
// config/crd/bases/<group>_<resource>.yaml); one field with NO CRD default
// that is set at create and nulled by the update -- a nulled defaulted field
// comes back defaulted, so it could never show the null landing; the field
// the update changes; and a spec the CRD rejects, with what rejects it.
type configFixture struct {
	minimal  map[string]any
	nullable configField
	change   configField
	invalid  map[string]any
	rejects  string
}

func (f configFixture) createSpec() map[string]any {
	spec := make(map[string]any, len(f.minimal)+1)
	for k, v := range f.minimal {
		spec[k] = v
	}
	spec[f.nullable.key] = f.nullable.value
	return spec
}

func (f configFixture) updatePatch() map[string]any {
	return map[string]any{f.change.key: f.change.value, f.nullable.key: nil}
}

// configFixtures is keyed by ConfigKind.Slug; the test fails on a kind with
// no fixture and on a fixture with no kind.
var configFixtures = map[string]configFixture{
	"rootfolders": {
		minimal:  map[string]any{"path": "/data/media/movies", "kind": "movie"},
		nullable: configField{"scanSchedule", "0 3 * * *"},
		change:   configField{"minFreeBytes", int64(1 << 30)},
		invalid:  map[string]any{"path": "/tmp/x", "kind": "movie"},
		rejects:  "the CEL rule 'path must start with /data/media/'",
	},
	"qualityprofiles": {
		minimal: map[string]any{
			"mediaKind": "video",
			"tiers":     []any{map[string]any{"name": "HD", "qualities": []any{"Bluray-1080p"}}},
			"cutoff":    "HD",
		},
		nullable: configField{"enabledFormatGroups", []any{"audio"}},
		change:   configField{"minFormatScore", int64(100)},
		invalid: map[string]any{
			"mediaKind": "video",
			"tiers":     []any{map[string]any{"name": "HD", "qualities": []any{"Bluray-1080p"}}},
			"cutoff":    "SD",
		},
		rejects: "the CEL rule 'cutoff must be the name of one of the tiers'",
	},
	"importlists": {
		// exactly one provider sub-object (Plex is the empty one), the kinds
		// it yields, and the defaults an added item gets
		minimal: map[string]any{
			"kinds":    []any{"movie"},
			"plex":     map[string]any{},
			"defaults": map[string]any{"qualityProfileRef": "hd", "rootFolderRef": "movies"},
		},
		nullable: configField{"refreshInterval", "12h"},
		change:   configField{"syncLevel", "logOnly"},
	},
	"metadataproviders": {
		minimal:  map[string]any{"type": "tmdb"},
		nullable: configField{"baseURL", "https://tmdb.example"},
		change:   configField{"priority", int64(10)},
		invalid:  map[string]any{"type": "musicbrainz"},
		rejects:  "the CEL rule 'contactUserAgent is required for musicbrainz and openlibrary'",
	},
	"indexers": {
		minimal:  map[string]any{"baseURL": "https://example.org", "generic": map[string]any{"protocol": "torrent"}},
		nullable: configField{"tags", []any{"anime"}},
		change:   configField{"priority", int64(10)},
		invalid:  map[string]any{"baseURL": "https://example.org"},
		rejects:  "the CEL rule 'exactly one of definition, definitionRef, generic or libgen must be set'",
	},
	"indexerproxies": {
		minimal:  map[string]any{"type": "http", "host": "proxy.example.org", "port": int64(8080)},
		nullable: configField{"secretRef", map[string]any{"name": "proxy-credentials"}},
		change:   configField{"port", int64(3128)},
		invalid:  map[string]any{"type": "http", "host": "proxy.example.org", "port": int64(0)},
		rejects:  "the minimum on spec.port",
	},
	"downloadclients": {
		minimal:  map[string]any{"protocol": "torrent", "torrent": map[string]any{}},
		nullable: configField{"categories", map[string]any{"movie": "films"}},
		change:   configField{"priority", int64(5)},
		invalid:  map[string]any{"protocol": "usenet"},
		rejects:  "the CEL rule 'exactly the member named by protocol must be set'",
	},
	"subtitleproviders": {
		minimal:  map[string]any{"type": "gestdown"},
		nullable: configField{"endpoint", "https://gestdown.example"},
		change:   configField{"priority", int64(90)},
		invalid:  map[string]any{"type": "nope"},
		rejects:  "the enum on spec.type",
	},
	"subtitleprofiles": {
		minimal:  map[string]any{"languages": []any{map[string]any{"key": "en", "language": "en"}}},
		nullable: configField{"cutoff", "en"},
		change:   configField{"hiExtension", "hi"},
		invalid:  map[string]any{"languages": []any{map[string]any{"key": "en", "language": "en"}}, "cutoff": "fr"},
		rejects:  "the CEL rule 'cutoff must be one of spec.languages[].key'",
	},
	"transcodeprofiles": {
		minimal:  map[string]any{},
		nullable: configField{"maxConcurrent", int64(2)},
		change:   configField{"priority", int64(10)},
		invalid:  map[string]any{"chunking": map[string]any{"enabled": true}},
		rejects:  "the CEL rule 'chunking is not supported in v1alpha1'",
	},
	"models": {
		minimal:  map[string]any{"source": "hf://owner/repo"},
		nullable: configField{"cpuTensors", []any{"output"}},
		change:   configField{"contextTokens", int64(4096)},
		invalid:  map[string]any{"source": "pvc://weights/m.gguf", "sourceSecretRef": map[string]any{"name": "token"}},
		rejects:  "the CEL rule 'sourceSecretRef is for an hf:// source'",
	},
	"iptvproviders": {
		minimal:  map[string]any{"server": "panel.example", "credentialsRef": map[string]any{"name": "panel-credentials"}},
		nullable: configField{"guideURL", "https://epg.example/guide.xml"},
		change:   configField{"tuners", int64(2)},
		invalid:  map[string]any{"type": "M3U"},
		rejects:  "the CEL rule 'an Xtream provider needs server and credentialsRef; an M3U provider needs playlistURL'",
	},
	"iptvchannels": {
		minimal:  map[string]any{"providerRef": "acme-tv", "key": "n:espn", "number": "1001"},
		nullable: configField{"name", "ESPN HD"},
		change:   configField{"number", "1005"},
		invalid: map[string]any{
			"providerRef": "acme-tv", "key": "n:espn", "number": "1001",
			"epg": map[string]any{"channelID": "US-ESPN", "dummy": true},
		},
		rejects: "the CEL rule 'set exactly one of channelID and dummy'",
	},
}

// TestConfigActionsAgainstARealAPIServer proves the Settings page's
// writes, asked of the data service (ADR-0028) served over a real
// apiserver, as the form makes them: each kind's spec carried in its
// message by the form the service serves, a check that stores nothing, a
// create the CRD defaults and validates, an update whose mask clears a
// setting the message leaves out, a refusal as the actions' own error, and
// metadata.managedFields -- read through the direct client, since every
// cache strips them -- recording the service's manager on spec and never
// on status; and the Secrets, written into only when they are the ui's.
func TestConfigActionsAgainstARealAPIServer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}

	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	scheme := configScheme(t)
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	ctx := t.Context()
	a := (*actions.Actions)(nil).WithData(actions.DataOf(datatest.Serve(t, c, datatest.Options{Namespace: "default", Origin: actions.OriginUI})))
	kinds := actions.ConfigKinds()
	require.Len(t, configFixtures, len(kinds), "one fixture per Settings kind, and none for a kind that is gone")

	for _, k := range kinds {
		t.Run(k.Slug, func(t *testing.T) {
			fx, ok := configFixtures[k.Slug]
			require.True(t, ok, "no fixture for %s; add one", k.Slug)
			ns := ""
			if k.Namespaced {
				ns = "default"
			}
			name := "cfg-" + k.Slug
			gvk := schema.GroupVersionKind{Group: k.Group, Version: k.Version, Kind: k.Kind}
			form, err := mapping.SettingsForms[k.Message]()
			require.NoError(t, err)
			root := uischema.FromForm(form)
			message := func(spec map[string]any) proto.Message {
				t.Helper()
				m := a.NewConfig(k)
				require.NoError(t, uischema.FromSpec(root, spec, m.ProtoReflect()))
				return m
			}
			absent := func(name string) {
				t.Helper()
				u := &unstructured.Unstructured{}
				u.SetGroupVersionKind(gvk)
				getErr := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u)
				require.True(t, apierrors.IsNotFound(getErr), "want nothing stored, got %v", getErr)
			}

			t.Run("a checked create validates and stores nothing", func(t *testing.T) {
				require.NoError(t, a.CreateConfig(ctx, k, name, message(fx.createSpec()), true))
				absent(name)
				err := a.CreateConfig(ctx, k, name+"-invalid", message(fx.invalid), true)
				require.ErrorIs(t, err, actions.ErrInvalid, "the check must refuse what the create would (%s)", fx.rejects)
			})

			t.Run("create labels the object and owns spec, never status", func(t *testing.T) {
				require.NoError(t, a.CreateConfig(ctx, k, name, message(fx.createSpec()), false))

				got := getUnstructured(ctx, t, c, gvk, name, ns)
				require.Equal(t, actions.OriginUI, got.GetLabels()[actions.LabelOrigin])
				requireSpecField(t, got, fx.nullable.key, fx.nullable.value)
				// The minimal fields are asserted present, not equal: the
				// apiserver defaults inside them (torrent: {} comes back
				// with eight defaulted leaves; a languages[] item with four).
				for key := range fx.minimal {
					requireSpecFieldPresent(t, got, key)
				}

				entry := requireOneEntryOf(t, got, dataserver.FieldManager)
				requireFieldsContain(t, entry, "f:metadata", "f:labels", "f:"+actions.LabelOrigin)
				requireFieldsContain(t, entry, "f:spec", "f:"+fx.nullable.key)
				requireNeverOnStatusOf(t, got, dataserver.FieldManager)
			})

			t.Run("a checked create of a taken name conflicts and a checked update changes nothing", func(t *testing.T) {
				require.ErrorIs(t, a.CreateConfig(ctx, k, name, message(fx.createSpec()), true), actions.ErrConflict)

				before := getUnstructured(ctx, t, c, gvk, name, ns)
				patch := fx.updatePatch()
				require.NoError(t, a.UpdateConfig(ctx, k, name, message(patch), uischema.Mask(root, patch), true))
				after := getUnstructured(ctx, t, c, gvk, name, ns)
				require.Equal(t, before.GetResourceVersion(), after.GetResourceVersion(), "a check must write nothing")
			})

			t.Run("update changes one setting and the mask clears another", func(t *testing.T) {
				patch := fx.updatePatch()
				mask := uischema.Mask(root, patch)
				require.Len(t, mask, 2, "the change and the cleared setting: %v", mask)
				require.NoError(t, a.UpdateConfig(ctx, k, name, message(patch), mask, false))

				got := getUnstructured(ctx, t, c, gvk, name, ns)
				requireSpecField(t, got, fx.change.key, fx.change.value)
				v, found, err := unstructured.NestedFieldNoCopy(got.Object, "spec", fx.nullable.key)
				require.NoError(t, err)
				// A plain metav1.Duration (ImportList's refreshInterval) is
				// never omitted by a typed write: cleared, it reads "0s",
				// which the controller takes as unset.
				if d, ok := v.(string); found && ok {
					if dur, perr := time.ParseDuration(d); perr == nil && dur == 0 {
						found = false
					}
				}
				require.False(t, found, "spec.%s was masked and left out, and must be gone", fx.nullable.key)
				for key := range fx.minimal {
					requireSpecFieldPresent(t, got, key)
				}
				requireNeverOnStatusOf(t, got, dataserver.FieldManager)
			})

			t.Run("an empty mask sends nothing", func(t *testing.T) {
				before := getUnstructured(ctx, t, c, gvk, name, ns)
				require.NoError(t, a.UpdateConfig(ctx, k, name, message(nil), nil, false))
				after := getUnstructured(ctx, t, c, gvk, name, ns)
				require.Equal(t, before.GetResourceVersion(), after.GetResourceVersion(), "nothing may have been written")
			})

			t.Run("delete removes the object", func(t *testing.T) {
				require.NoError(t, a.DeleteConfig(ctx, k, name))
				absent(name)
				require.ErrorIs(t, a.DeleteConfig(ctx, k, name), actions.ErrNotFound)
			})

			t.Run("a spec the CRD rejects is refused and creates nothing", func(t *testing.T) {
				bad := name + "-invalid"
				require.ErrorIs(t, a.CreateConfig(ctx, k, bad, message(fx.invalid), false), actions.ErrInvalid, fx.rejects)
				absent(bad)
			})
		})
	}

	t.Run("WriteSecret creates, then writes only the given keys", func(t *testing.T) {
		const name = "cfg-credentials"
		require.NoError(t, a.WriteSecret(ctx, name, map[string]string{"apikey": "a", "username": "u"}))
		require.NoError(t, a.WriteSecret(ctx, name, map[string]string{"password": "p"}))

		var s corev1.Secret
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "default", Name: name}, &s))
		require.Equal(t, map[string][]byte{"apikey": []byte("a"), "username": []byte("u"), "password": []byte("p")}, s.Data,
			"the second write must add password and keep the keys it did not send")
		require.Empty(t, s.StringData, "stringData is write-only; the apiserver folds it into data")
		require.Equal(t, actions.OriginUI, s.Labels[actions.LabelOrigin])

		entry := requireOneEntryOf(t, &s, dataserver.FieldManager)
		requireFieldsContain(t, entry, "f:data", "f:password")
	})

	// The service may create and patch any Secret of its namespace and the
	// ui reads none, so the patch carries its own ownership check: a JSON
	// Patch whose first op tests the origin label. A Secret the ui did not
	// create -- a TLS key, a Helm release, another app's credentials -- is
	// refused whole.
	t.Run("WriteSecret refuses a Secret the ui did not create and changes nothing", func(t *testing.T) {
		for name, labels := range map[string]map[string]string{
			"foreign-unlabelled":   nil,
			"foreign-other-labels": {"app.kubernetes.io/name": "ingress"},
			"foreign-other-origin": {actions.LabelOrigin: "helm"},
		} {
			orig := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, Labels: labels},
				Data:       map[string][]byte{"tls.key": []byte("orig")},
			}
			require.NoError(t, c.Create(ctx, orig), name)

			err := a.WriteSecret(ctx, name, map[string]string{"tls.key": "injected", "extra": "x"})
			require.ErrorIs(t, err, actions.ErrSecretNotFromUI, name)
			require.ErrorIs(t, err, actions.ErrInvalid, "%s: the form shows it as a bad request", name)
			require.ErrorContains(t, err, "kubectl", name)

			var got corev1.Secret
			require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "default", Name: name}, &got))
			require.Equal(t, map[string][]byte{"tls.key": []byte("orig")}, got.Data, "%s: the Secret must be untouched", name)
			require.Equal(t, orig.ResourceVersion, got.ResourceVersion, "%s: nothing may have been written", name)
		}
	})

	t.Run("WriteSecret writes into a Secret made elsewhere that carries the ui's label", func(t *testing.T) {
		const name = "labelled-by-hand"
		require.NoError(t, c.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, Labels: map[string]string{actions.LabelOrigin: actions.OriginUI}},
			Data:       map[string][]byte{"username": []byte("u")},
		}))
		require.NoError(t, a.WriteSecret(ctx, name, map[string]string{"password": "p"}))
		var got corev1.Secret
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "default", Name: name}, &got))
		require.Equal(t, map[string][]byte{"username": []byte("u"), "password": []byte("p")}, got.Data)

		// The apiserver's refusal of the patched Secret itself names a
		// field, and is not mistaken for the failed ownership test.
		const frozen = "labelled-immutable"
		require.NoError(t, c.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: frozen, Labels: map[string]string{actions.LabelOrigin: actions.OriginUI}},
			Data:       map[string][]byte{"username": []byte("u")},
			Immutable:  new(true),
		}))
		err := a.WriteSecret(ctx, frozen, map[string]string{"password": "p"})
		require.Error(t, err)
		require.NotErrorIs(t, err, actions.ErrSecretNotFromUI, "the Secret is the ui's; the apiserver refused the change")
	})
}

// requireOneEntryOf returns obj's single entry of manager, which must be on
// the main resource and be an Update (a create or a patch, never an
// apply).
func requireOneEntryOf(t *testing.T, obj metav1.Object, manager string) metav1.ManagedFieldsEntry {
	t.Helper()
	var found []metav1.ManagedFieldsEntry
	for _, e := range obj.GetManagedFields() {
		if e.Manager == manager {
			found = append(found, e)
		}
	}
	require.Len(t, found, 1, "%s/%s: want exactly one %s entry, got %+v", obj.GetNamespace(), obj.GetName(), manager, found)
	require.Empty(t, found[0].Subresource)
	require.Equal(t, metav1.ManagedFieldsOperationUpdate, found[0].Operation)
	return found[0]
}

// requireNeverOnStatusOf is the guard: no entry of manager is on the
// status subresource, and none mentions f:status.
func requireNeverOnStatusOf(t *testing.T, obj metav1.Object, manager string) {
	t.Helper()
	for _, e := range obj.GetManagedFields() {
		if e.Manager != manager {
			continue
		}
		require.NotEqual(t, "status", e.Subresource, "%s/%s: %s wrote status", obj.GetNamespace(), obj.GetName(), manager)
		require.NotContains(t, fieldsOf(t, e), "f:status", "%s/%s: %s owns a status field", obj.GetNamespace(), obj.GetName(), manager)
	}
}

// requireSpecField asserts spec.<key> is present and equal to want.
func requireSpecField(t *testing.T, obj *unstructured.Unstructured, key string, want any) {
	t.Helper()
	got := requireSpecFieldPresent(t, obj, key)
	// A duration is written through its typed field by the data service,
	// which spells it as Duration.String ("12h0m0s" for "12h"): the same
	// setting.
	if ws, ok := want.(string); ok {
		if gs, ok := got.(string); ok {
			wd, werr := time.ParseDuration(ws)
			gd, gerr := time.ParseDuration(gs)
			if werr == nil && gerr == nil {
				require.Equal(t, wd, gd, "%s/%s: spec.%s", obj.GetNamespace(), obj.GetName(), key)
				return
			}
		}
	}
	require.Equal(t, want, got, "%s/%s: spec.%s", obj.GetNamespace(), obj.GetName(), key)
}

// requireSpecFieldPresent asserts spec.<key> is present and returns it.
func requireSpecFieldPresent(t *testing.T, obj *unstructured.Unstructured, key string) any {
	t.Helper()
	got, found, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", key)
	require.NoError(t, err)
	require.True(t, found, "%s/%s: spec.%s is missing", obj.GetNamespace(), obj.GetName(), key)
	return got
}
