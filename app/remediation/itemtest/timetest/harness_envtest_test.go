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

package timetest_test

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/itemtest/looptest"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// testCfg is the package's envtest control plane; nil when
// KUBEBUILDER_ASSETS is unset, and every test then skips.
var testCfg *rest.Config

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		os.Exit(m.Run())
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		panic("start envtest: " + err.Error())
	}
	testCfg = cfg
	code := m.Run()
	if err := env.Stop(); err != nil {
		panic("stop envtest: " + err.Error())
	}
	os.Exit(code)
}

// profile is the QualityProfile every item here is ranked against.
const profile = "hd-bluray-web"

// start is the loop under test on a namespace of its own, with the
// profile and a RootFolder of each kind.
func start(t *testing.T, ns string) *looptest.Loop {
	t.Helper()
	if testCfg == nil {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	l := looptest.Start(t, testCfg, looptest.Options{})
	require.NoError(t, l.API.Create(l.Ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	doc, err := catalogue.ProfileFS().ReadFile("data/profiles/" + profile + ".json")
	require.NoError(t, err)
	seeds, err := quality.DecodeProfileSeeds(doc)
	require.NoError(t, err)
	err = l.API.Create(l.Ctx, &catalogv1alpha1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: profile}, Spec: seeds[0].Spec})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		require.NoError(t, err)
	}
	for name, kind := range map[string]catalogv1alpha1.RootFolderKind{
		"movies": catalogv1alpha1.RootFolderKindMovie, "tv": catalogv1alpha1.RootFolderKindSeries,
		"music": catalogv1alpha1.RootFolderKindMusic, "books": catalogv1alpha1.RootFolderKindBook,
		"audiobooks": catalogv1alpha1.RootFolderKindAudiobook, "comics": catalogv1alpha1.RootFolderKindComic,
	} {
		rf := &catalogv1alpha1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: catalogv1alpha1.RootFolderSpec{Path: "/data/media/" + name, Kind: kind}}
		require.NoError(t, l.API.Create(l.Ctx, rf))
		l.Synced(t, rf)
	}
	return l
}

// seed applies status to obj under manager, standing in for the writer
// the test does not run (the metadata gateway's answer, an earlier pass).
func seed(t *testing.T, l *looptest.Loop, obj client.Object, manager k8s.FieldManager, status map[string]any) {
	t.Helper()
	gvk, err := apiutil.GVKForObject(obj, l.API.Scheme())
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
		"metadata": map[string]any{"name": obj.GetName(), "namespace": obj.GetNamespace()},
		"status":   status,
	}}
	_, err = k8s.PatchStatusUnstructured(context.Background(), l.API, manager, u)
	require.NoError(t, err)
	l.Synced(t, obj)
}

func stamp(at time.Time) string { return at.UTC().Format(time.RFC3339) }

// far is how far past its last word an item with no due time is read: past
// every backoff, window and ttl a rule here uses.
const far = 400 * 24 * time.Hour

// stamps is every moment written in the objects, as they are stored.
var stampRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z`)

func stamps(t *testing.T, l *looptest.Loop, objs ...client.Object) []time.Time {
	t.Helper()
	var out []time.Time
	for _, o := range objs {
		fresh := o.DeepCopyObject().(client.Object)
		require.NoError(t, l.API.Get(l.Ctx, client.ObjectKeyFromObject(o), fresh))
		raw, err := json.Marshal(fresh)
		require.NoError(t, err)
		for _, s := range stampRE.FindAllString(string(raw), -1) {
			if at, err := time.Parse(time.RFC3339Nano, s); err == nil {
				out = append(out, at)
			}
		}
	}
	return out
}

// moments are the moments after from and before until at which an item is
// read again: spread from a second on, each half as far again as the last,
// and at every edge a rule could have -- each moment written in the item
// and its parents, shifted by each window the kind's rules use, a second
// before, on, and a second after. Bugs live at the edges, and a spread
// alone steps over them.
func moments(from, until time.Time, written []time.Time, windows []time.Duration) []time.Time {
	var out []time.Time
	add := func(at time.Time) {
		if at.After(from) && at.Before(until) {
			out = append(out, at)
		}
	}
	for d := time.Second; from.Add(d).Before(until); d += d/2 + time.Second {
		add(from.Add(d))
	}
	shifts := append([]time.Duration{0}, windows...)
	for _, w := range written {
		for _, s := range shifts {
			for _, edge := range []time.Duration{-time.Second, 0, time.Second} {
				add(w.Add(s + edge))
				add(w.Add(-s + edge))
			}
		}
	}
	add(until.Add(-time.Second))
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	uniq := out[:0]
	for i, at := range out {
		if i == 0 || !at.Equal(out[i-1]) {
			uniq = append(uniq, at)
		}
	}
	return uniq
}

// holds is the time test of one item at rest. It passes the item at the
// clock's moment until two passes in a row have written nothing, takes
// what the last asked for as its due time, and then reads the item again
// at each later moment short of that: no pass may write, by the loop's own
// account of the pass and nothing else (remediation.PassReport: a version
// moved, or anything left the process -- the handles a kind is given note
// their own writes), and the pass names the same due time, as a moment. An
// item that named none is read the same way far on, and must name none.
//
// The due time may differ by under a second between two passes: the
// stages plan at the pass's moment cut to the second.
func holds(t *testing.T, l *looptest.Loop, kind remediation.KeyKind, obj client.Object, windows []time.Duration, parents ...client.Object) {
	t.Helper()
	ns, name := obj.GetNamespace(), obj.GetName()
	var (
		after time.Duration
		last  remediation.PassReport
	)
	quiet := 0
	for i := 0; i < 12 && quiet < 2; i++ {
		l.Synced(t, obj)
		res, report := l.PassReported(t, kind, ns, name)
		after, last = res.RequeueAfter, report
		if report.Wrote {
			quiet = 0
			continue
		}
		quiet++
	}
	require.Equal(t, 2, quiet, "the item never comes to rest: every pass of it writes (the last: %s, fields %v)", last.By, last.Fields)
	l.Synced(t, obj)

	from := l.Clock.Now()
	until, due := from.Add(far), time.Time{}
	if after > 0 {
		due = from.Add(after)
		until = due
	}
	written := stamps(t, l, append([]client.Object{obj}, parents...)...)
	read := moments(from, until, written, windows)
	require.NotEmpty(t, read, "setup: there is no moment to read the item at again")
	for _, at := range read {
		l.Clock.Set(at)
		res, report := l.PassReported(t, kind, ns, name)
		on := at.Sub(from).Round(time.Second)
		if report.Wrote {
			t.Fatalf("read again %s on, the pass wrote (%s; fields %v) -- before the due time it had named (%s)", on, report.By, report.Fields, dueText(from, due))
		}
		switch {
		case due.IsZero() && res.RequeueAfter > 0:
			t.Fatalf("read again %s on, the pass names a due time (%s on) where it had named none: nothing wakes the item for it", on, (on + res.RequeueAfter).Round(time.Second))
		case !due.IsZero() && res.RequeueAfter <= 0:
			t.Fatalf("read again %s on, the pass names no due time; it had named %s", on, dueText(from, due))
		case !due.IsZero():
			if drift := at.Add(res.RequeueAfter).Sub(due); drift < -time.Second || drift > time.Second {
				t.Fatalf("read again %s on, the pass names another due time: %s, where it had named %s", on, dueText(from, at.Add(res.RequeueAfter)), dueText(from, due))
			}
		}
	}
	if due.IsZero() {
		t.Logf("%s %s: no due time; read %d times over %s", kind, name, len(read), far)
		return
	}
	// The due time itself: what the item does then is its own business. A
	// due time that finds nothing to do is a pass spent, not a fault.
	l.Clock.Set(due.Add(time.Second))
	_, report := l.PassReported(t, kind, ns, name)
	t.Logf("%s %s: due %s on; read %d times before it; at the due time the pass wrote=%v (%s)", kind, name, after.Round(time.Second), len(read), report.Wrote, report.By)
}

func dueText(from, due time.Time) string {
	if due.IsZero() {
		return "none"
	}
	return due.Sub(from).Round(time.Second).String() + " on"
}
