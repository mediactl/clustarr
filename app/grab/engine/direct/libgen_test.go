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

package direct_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/grabsource"
	"github.com/mediactl/clustarr/app/grab/engine"
	directengine "github.com/mediactl/clustarr/app/grab/engine/direct"
	idxclients "github.com/mediactl/clustarr/app/indexer/clients"
	idxdownload "github.com/mediactl/clustarr/app/indexer/download"
	"github.com/mediactl/clustarr/app/indexer/worker/rss"
	"github.com/mediactl/clustarr/pkg/download"
	directclient "github.com/mediactl/clustarr/pkg/download/direct"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// savedDownloadMD5 is the file the saved download page is of.
const savedDownloadMD5 = "b11d1e075f7fcecbdc2874254c79ac72"

func libgenPage(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "test", "data", "libgen", name))
	require.NoError(t, err)
	return b
}

// mirror is one domain of the library: the pages saved from the live site
// (shelf.xa, 2026-12-08), with the first listed file's MD5 swapped for
// that of the bytes this test serves as it, since a checksum cannot be
// made up for a file the test does not hold. Like the site, get.php
// redirects a keyed request to a file host; down answers every request 503.
type mirror struct {
	*httptest.Server
	down             atomic.Bool
	searches, pages  atomic.Int32
	keyed, fileBytes atomic.Int32
}

func newMirror(t *testing.T, listedMD5 string, file []byte) *mirror {
	t.Helper()
	sum := md5.Sum(file)
	fileMD5 := hex.EncodeToString(sum[:])
	search := bytes.ReplaceAll(libgenPage(t, "search-weir.html"), []byte(listedMD5), []byte(fileMD5))
	page := bytes.ReplaceAll(libgenPage(t, "download-page.html"), []byte(savedDownloadMD5), []byte(fileMD5))
	missing := libgenPage(t, "download-page-missing.html")

	m := &mirror{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.down.Load() {
			http.Error(w, "bad gateway", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/index.php":
			m.searches.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(search)
		case "/ads.php":
			m.pages.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.URL.Query().Get("md5") != fileMD5 {
				_, _ = w.Write(missing)
				return
			}
			_, _ = w.Write(page)
		case "/get.php":
			// The key is the one the saved page hands out.
			if r.URL.Query().Get("md5") != fileMD5 || r.URL.Query().Get("key") != "YM5NWJ0I3EZ6LB29" {
				http.Error(w, "wrong key", http.StatusForbidden)
				return
			}
			m.keyed.Add(1)
			http.Redirect(w, r, "/cdn/"+fileMD5, http.StatusTemporaryRedirect)
		case "/cdn/" + fileMD5:
			m.fileBytes.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(file)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.Close)
	return m
}

// indexRPC answers rpc.index.download as the index agent does: its
// download verb, over the wire's JSON.
type indexRPC struct {
	svc   *idxdownload.Service
	calls atomic.Int32
}

func (r *indexRPC) Request(ctx context.Context, subject string, in, out any) error {
	if subject != events.RPCIndexDownload {
		return events.ErrNoResponders
	}
	r.calls.Add(1)
	var req schema.DownloadRequest
	if err := recode(in, &req); err != nil {
		return err
	}
	return recode(r.svc.Handle(ctx, req).ForWire(), out)
}

// Serve is the other half of events.Requester; the engine serves nothing.
func (r *indexRPC) Serve(string, string, func(context.Context, []byte) ([]byte, error)) (func(), error) {
	return func() {}, nil
}

func recode(in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// neverFetch is the download verb's fetcher for an indexer with a payload
// of its own to fetch; a spec.libgen grab must not reach it.
func neverFetch(t *testing.T) idxdownload.FetcherFor {
	t.Helper()
	return func(context.Context, *indexv1alpha1.Indexer) (idxdownload.Fetcher, error) {
		t.Error("a direct release's payload is built, not fetched")
		return nil, assert.AnError
	}
}

// firstListedMD5 is the MD5 of the first file the saved search page lists.
func firstListedMD5(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.php" {
			_, _ = w.Write(libgenPage(t, "search-weir.html"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c, err := idxclients.BuildLibgen(indexv1alpha1.IndexerSpec{BaseURL: srv.URL, Libgen: &indexv1alpha1.LibgenSpec{Mirrors: []string{srv.URL}}}, nil, nil, nil)
	require.NoError(t, err)
	rels, err := c.Search(context.Background(), torznab.Query{Type: torznab.ModeSearch, Q: "Andy Weir Project Hail Mary"})
	require.NoError(t, err)
	require.NotEmpty(t, rels)
	return strings.TrimPrefix(rels[0].GUID, "md5:")
}

// A book found on Library Genesis, from the search to the file under the
// publish directory: the indexer's search, the projection and grab source
// every release takes, the index agent's download verb, the engine's
// resolver and the direct client -- with the first mirror down from the
// grab on, so the file comes from the second.
func TestALibgenBookIsFetchedFromTheMirrorThatAnswers(t *testing.T) {
	ctx := context.Background()
	file := bytes.Repeat([]byte("the bytes of an epub. "), 4096)
	sum := md5.Sum(file)
	fileMD5 := hex.EncodeToString(sum[:])
	listed := firstListedMD5(t)
	first, second := newMirror(t, listed, file), newMirror(t, listed, file)

	idx := &indexv1alpha1.Indexer{
		Namespace: "media", Name: "libgen", UID: "uid-libgen",
		Spec: indexv1alpha1.IndexerSpec{
			BaseURL: first.URL,
			Libgen:  &indexv1alpha1.LibgenSpec{Mirrors: []string{second.URL}},
		},
	}

	// The search, on the first mirror.
	lc, err := idxclients.BuildLibgen(idx.Spec, idx.Status.Mirrors, nil, nil)
	require.NoError(t, err)
	rels, err := lc.Search(ctx, torznab.Query{
		Type: torznab.ModeSearch, Q: "Andy Weir Project Hail Mary",
		Categories: []newznab.CategoryID{newznab.CatBooksEBook},
	})
	require.NoError(t, err)
	require.NotEmpty(t, rels)
	require.Equal(t, "md5:"+fileMD5, rels[0].GUID)
	rel := rss.ProjectRelease(rels[0], idx.Name, string(commonv1.ProtocolDirect)).Info
	src, err := grabsource.ResolveSource(rel)
	require.NoError(t, err)
	require.NotNil(t, src.IndexerDownload, "an indexer's release is fetched through its indexer")

	// The grab: the index agent's verb behind the engine's resolver.
	scheme := runtime.NewScheme()
	require.NoError(t, indexv1alpha1.AddToScheme(scheme))
	rpc := &indexRPC{svc: &idxdownload.Service{
		Client:    fake.NewClientBuilder().WithScheme(scheme).WithObjects(idx).Build(),
		Fetch:     neverFetch(t),
		Manifests: idxclients.EncodedLibgenManifest,
	}}
	scratch, publish := t.TempDir(), t.TempDir()
	cl, err := directclient.New(directclient.Config{
		ScratchDir: scratch, PublishDir: publish, BaseContext: ctx,
		RetryWait: func(int) time.Duration { return 10 * time.Millisecond },
		// The mirrors here are loopback servers.
		AllowPrivate: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cl.Close() })
	transfers := &directengine.Transfers{Client: cl, Resolver: &directengine.Resolver{RPC: rpc}}

	first.down.Store(true)
	held, err := transfers.Apply(ctx, schema.EngineCommand{
		Seq:     1,
		Desired: schema.EngineDesiredPresent,
		Owner:   schema.ItemRef{Kind: "Book", Ref: schema.Ref{Namespace: "media", Name: "project-hail-mary"}},
		Entry:   schema.EntryRef{ID: "entry-1", UID: "entry-uid-1"},
		Source:  &src, Protocol: commonv1.ProtocolDirect,
		Release: schema.CommandRelease{Title: rel.Title, GUID: rel.GUID, IndexerRef: rel.IndexerRef},
	}, nil)
	require.NoError(t, err)
	require.True(t, held.Found)
	assert.Equal(t, "entry-1", held.Item.ID)
	assert.EqualValues(t, 1, rpc.calls.Load())

	var item download.Item
	require.Eventually(t, func() bool {
		item, err = cl.Get(ctx, "entry-1")
		return err == nil && item.Status == download.StatusCompleted
	}, 10*time.Second, 20*time.Millisecond, "the transfer completes")

	want := filepath.Join(publish, "book", "entry-1", "Andy Weir - Project Hail Mary (2021).epub")
	got, err := os.ReadFile(want)
	require.NoError(t, err)
	assert.Equal(t, file, got)
	assert.Equal(t, filepath.Dir(want), item.OutputPath)
	assert.Zero(t, first.keyed.Load(), "the mirror that is down served nothing")
	assert.EqualValues(t, 1, second.keyed.Load(), "the key was asked of the mirror that answered")
	assert.EqualValues(t, 1, second.fileBytes.Load())

	// The entry's command again is the transfer it already has: the
	// indexer is not asked a second time.
	again, err := transfers.Find(ctx, "entry-uid-1", "entry-1")
	require.NoError(t, err)
	require.NotNil(t, again)
	assert.Equal(t, "entry-uid-1", again.Journal.EntryUID)
}

// A release the indexer cannot name a file for is the release's fault, the
// one refusal an engine reports as payloadUnavailable: asked again, the
// answer is the same.
func TestAReleaseThatNamesNoFileIsUnavailable(t *testing.T) {
	ctx := context.Background()
	idx := &indexv1alpha1.Indexer{
		Namespace: "media", Name: "libgen", UID: "uid-libgen",
		Spec: indexv1alpha1.IndexerSpec{BaseURL: "https://shelf.xa", Libgen: &indexv1alpha1.LibgenSpec{}},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, indexv1alpha1.AddToScheme(scheme))
	rpc := &indexRPC{svc: &idxdownload.Service{
		Client:    fake.NewClientBuilder().WithScheme(scheme).WithObjects(idx).Build(),
		Fetch:     neverFetch(t),
		Manifests: idxclients.EncodedLibgenManifest,
	}}
	r := &directengine.Resolver{RPC: rpc}

	_, err := r.Resolve(ctx, "media", commonv1.DownloadSource{IndexerDownload: &commonv1.IndexerDownload{
		IndexerRef: "libgen", GUID: "not-a-file", URL: "https://shelf.xa/ads.php?md5=nothing",
	}})
	require.ErrorIs(t, err, engine.ErrPayloadUnavailable)

	// A magnet is no direct download at all.
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	_, err = r.Resolve(ctx, "media", commonv1.DownloadSource{MagnetURL: &magnet})
	require.ErrorIs(t, err, engine.ErrPayloadUnavailable)
	require.ErrorIs(t, err, directengine.ErrUnsupportedSource)
}
