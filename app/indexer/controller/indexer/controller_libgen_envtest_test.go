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

package indexer_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	idxclients "github.com/mediactl/clustarr/app/indexer/clients"
	idxstatus "github.com/mediactl/clustarr/app/indexer/status"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// libgenMirror serves the site's search page, as saved from a mirror, at
// /index.php and counts what it was asked.
func libgenMirror(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	page := readFixture(t, "../../../../test/data/libgen/search-weir.html")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/index.php" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

// A Library Genesis indexer (ADR-0031) is Ready once any of its mirrors
// serves the site: the mirror asked first is down here and the next one
// answers. Its protocol is direct, it is public, and its caps are the
// adapter's own: a free-text search over e-books and comics, no feed.
func TestALibgenIndexerIsReadyOnceAMirrorAnswers(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	ns := newNamespace(t, ctx, c, "idx-libgen")
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	t.Cleanup(down.Close)
	up, asked := libgenMirror(t)

	require.NoError(t, c.Create(ctx, &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "libgen", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: down.URL,
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{up.URL}},
		},
	}))

	name := types.NamespacedName{Namespace: ns, Name: "libgen"}
	r, _ := newReconciler(t, c)
	_, err := reconcileOnce(t, r, name)
	require.NoError(t, err)

	got := mustGet(t, c, name)
	require.True(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionReady),
		"conditions: %+v", got.Status.Conditions)
	require.True(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionHealthy))
	require.Equal(t, commonv1alpha1.ProtocolDirect, got.Status.Protocol)
	require.Equal(t, idxclients.PrivacyPublic, got.Status.Privacy)
	require.Equal(t, got.Generation, got.Status.ObservedGeneration)
	require.Positive(t, asked.Load(), "the second mirror was never asked")

	require.NotNil(t, got.Status.Caps)
	require.True(t, idxstatus.SupportsMode(*got.Status.Caps, "search"))
	require.False(t, idxstatus.SupportsMode(*got.Status.Caps, "tvsearch"))
	require.False(t, idxstatus.SupportsMode(*got.Status.Caps, "music"), "the library holds no audiobook the importer can read")
	require.Len(t, got.Status.Caps.Categories, 1)
	require.EqualValues(t, 7000, got.Status.Caps.Categories[0].ID)
	var subs []int32
	for _, s := range got.Status.Caps.Categories[0].Sub {
		subs = append(subs, s.ID)
	}
	require.ElementsMatch(t, []int32{7020, 7030}, subs)
	require.Empty(t, got.Status.Mirrors, "the spec names its mirrors: none is found")
}

// With every mirror down the indexer is not Ready and says why; nothing is
// terminal about it: mirrors come back.
func TestALibgenIndexerWithNoMirrorAnsweringIsNotReady(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	ns := newNamespace(t, ctx, c, "idx-libgen-down")
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	t.Cleanup(down.Close)
	// A page that is not the site's: a parked domain answers 200 too.
	parked := capsServer(t, "<html><body>This domain is for sale</body></html>", http.StatusOK)

	require.NoError(t, c.Create(ctx, &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "libgen", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: down.URL,
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{parked.URL}},
		},
	}))

	name := types.NamespacedName{Namespace: ns, Name: "libgen"}
	r, _ := newReconciler(t, c)
	res, err := reconcileOnce(t, r, name)
	require.NoError(t, err, "a mirror being down is not terminal")
	require.Positive(t, res.RequeueAfter, "the probe is tried again")

	got := mustGet(t, c, name)
	require.False(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionReady))
	require.Equal(t, commonv1alpha1.ProtocolDirect, got.Status.Protocol, "the protocol is the spec's, not the probe's")
	require.Nil(t, got.Status.Caps, "no mirror has answered yet")
}

// siteDomains answers for the placeholder domains of the home-page fixture
// (shelf.xa to shelf.xg, test/data/libgen/home.html) as their DNS and
// their servers would. The reconciler builds its client as production does,
// with no transport of its own, so the stand-in is the process's default
// transport, put back when the test ends; every other host goes where it
// went. A domain in down answers 502. It returns the domains asked.
func siteDomains(t *testing.T, down *sync.Map) *sync.Map {
	t.Helper()
	next := http.DefaultTransport
	asked := &sync.Map{}
	page := readFixture(t, "../../../../test/data/libgen/home.html")
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		host := r.URL.Hostname()
		if !strings.HasPrefix(host, "shelf.x") {
			return next.RoundTrip(r)
		}
		asked.Store(host, true)
		rec := httptest.NewRecorder()
		switch _, isDown := down.Load(host); {
		case isDown:
			http.Error(rec, "bad gateway", http.StatusBadGateway)
		case r.URL.Path != "/index.php":
			http.NotFound(rec, r)
		default:
			rec.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(rec, page)
		}
		return rec.Result(), nil
	})
	t.Cleanup(func() { http.DefaultTransport = next })
	return asked
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An Indexer that names no mirrors asks the ones its site names (owner,
// 2026-12-29): the probe reads the site's home page, the alternative
// domains it lists are kept in status.mirrors, and they are what a later
// pass asks when the base URL no longer answers -- a new manager included,
// which has nothing but the status to go on. Naming the mirrors in the
// spec releases what was found. No domain is named in the tree: the test's
// are the fixture's.
func TestALibgenIndexerAsksTheMirrorsItsSiteNames(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	ns := newNamespace(t, ctx, c, "idx-libgen-found")
	down := &sync.Map{}
	asked := siteDomains(t, down)

	require.NoError(t, c.Create(ctx, &indexv1alpha1.Indexer{
		Name: "libgen", Namespace: ns,
		Spec: indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xc", Libgen: &indexv1alpha1.LibgenSpec{}},
	}))
	name := types.NamespacedName{Namespace: ns, Name: "libgen"}
	siteNames := []string{"https://shelf.xa", "https://shelf.xb", "https://shelf.xd", "https://shelf.xe"}

	r, _ := newReconciler(t, c)
	_, err := reconcileOnce(t, r, name)
	require.NoError(t, err)
	got := mustGet(t, c, name)
	require.True(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionReady),
		"conditions: %+v", got.Status.Conditions)
	require.Equal(t, siteNames, got.Status.Mirrors,
		"the page's live domains in its order, without the base URL and the two it strikes through")
	_, askedOther := asked.Load("shelf.xa")
	require.False(t, askedOther, "the base URL answered: no other mirror is asked")

	// The base URL and the first mirror stop answering, and the manager is
	// a new one: it asks the mirrors the status kept.
	down.Store("shelf.xc", true)
	down.Store("shelf.xa", true)
	r, _ = newReconciler(t, c)
	_, err = reconcileOnce(t, r, name)
	require.NoError(t, err)
	got = mustGet(t, c, name)
	require.True(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionReady),
		"a mirror the site named answered: conditions: %+v", got.Status.Conditions)
	_, askedSecond := asked.Load("shelf.xb")
	require.True(t, askedSecond, "the second mirror the site named was never asked")
	require.Equal(t, siteNames, got.Status.Mirrors, "the list is the page's still, whichever mirror served it")

	// The spec names its mirrors, one that is down: it is the whole list.
	// What the site named is released, probe or no probe, and is not asked
	// in the named mirror's place.
	asked.Clear()
	got.Spec.Libgen.Mirrors = []string{"https://shelf.xa"}
	require.NoError(t, c.Update(ctx, &got))
	_, err = reconcileOnce(t, r, name)
	require.NoError(t, err)
	got = mustGet(t, c, name)
	require.False(t, k8s.IsConditionTrue(got.Status.Conditions, indexv1alpha1.IndexerConditionReady),
		"neither the base URL nor the mirror the spec names answers")
	require.Empty(t, got.Status.Mirrors)
	_, askedSecond = asked.Load("shelf.xb")
	require.False(t, askedSecond, "a mirror the site named was asked after the spec named its own")
}

// The CRD admits Library Genesis as a source of its own and beside no
// other, and holds a mirror to an address with no path.
func TestTheAPIAdmitsLibgenAsOneSource(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t)
	ns := newNamespace(t, ctx, c, "idx-libgen-cel")

	both := &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "both", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: "https://shelf.xa",
			Libgen:  &indexv1alpha1.LibgenSpec{},
			Generic: &indexv1alpha1.GenericNewznab{Protocol: commonv1alpha1.ProtocolUsenet},
		},
	}
	err := c.Create(ctx, both)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exactly one of definition, definitionRef, generic or libgen must be set")

	// A Torznab or Newznab server serves no direct file: that protocol is
	// Library Genesis's, and a generic upstream cannot claim it.
	err = c.Create(ctx, &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "generic-direct", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: "https://indexer.example",
			Generic: &indexv1alpha1.GenericNewznab{Protocol: commonv1alpha1.ProtocolDirect},
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "a generic upstream's protocol is torrent or usenet")

	withPath := &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "path", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: "https://shelf.xa",
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{"https://shelf.xc/index.php"}},
		},
	}
	require.Error(t, c.Create(ctx, withPath), "a mirror is a host, not a page")

	require.NoError(t, c.Create(ctx, &indexv1alpha1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Name: "ok", Namespace: ns},
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: "https://shelf.xa",
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{"https://shelf.xc", "https://shelf.xb/"}},
		},
	}))
}
