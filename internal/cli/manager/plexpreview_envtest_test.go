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

package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/plexlibrary"
	seriesctl "github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

const (
	previewNS    = "default"
	previewToken = "tok-0123456789"
	// Names and paths the report must never carry.
	secretTitle = "Zorblax Prime"
	secretPath  = "/data/media/zorblax"
	// A Plex id, in the form the poster accepts.
	sharedPlexID = "0123456789abcdef01234567"
)

// previewRig is a control plane holding a small library, made through the
// same clients the manager writes it with, and the library store's index
// rows the leader would keep.
type previewRig struct {
	o      Options
	client client.Client
	ids    map[string]string // file name: uid
}

func newPreviewRig(t *testing.T) *previewRig {
	t.Helper()
	env := starttest.StartEnv(t)
	cfg := env.Config
	scheme := k8s.MustNewScheme()
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()

	require.NoError(t, c.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: DefaultPlexTokenSecret},
		Data:       map[string][]byte{plexTokenKey: []byte(previewToken)},
	}))

	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: "zorblax"},
		Spec:       catalogv1.MovieSpec{TmdbID: 1, QualityProfileRef: "q", RootFolderRef: "movies", MinimumAvailability: catalogv1.MinimumAvailabilityTBA},
	}
	require.NoError(t, c.Create(ctx, movie))
	_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Movie(movie.Name, movie.Namespace).WithStatus(
		catalogac.MovieStatus().WithMetadata(catalogac.MovieMetadata().WithTitle(secretTitle).WithYear(1999).WithExternalIDs(map[string]string{"plex": sharedPlexID}).WithRefreshedAt(metav1.Now()))))
	require.NoError(t, err)
	show := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: "serial"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 2, QualityProfileRef: "q", RootFolderRef: "tv"},
	}
	require.NoError(t, c.Create(ctx, show))
	_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogMetadata, catalogac.Series(show.Name, show.Namespace).WithStatus(
		catalogac.SeriesStatus().WithMetadata(catalogac.SeriesMetadata().WithTitle(secretTitle+" Show").WithYear(2001).WithRefreshedAt(metav1.Now()))))
	require.NoError(t, err)

	files := map[string]*catalogv1.MediaFile{
		"movie": {
			ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: "movie-file"},
			Spec:       catalogv1.MediaFileSpec{Path: secretPath + "/movie.mkv", MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "zorblax"}},
		},
		// A file whose first Episode is not there, found through the
		// second it is also on: it is listed, and has no document.
		"orphan": {
			ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: "orphan-file"},
			Spec: catalogv1.MediaFileSpec{
				Path:     secretPath + "/orphan.mkv",
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "ghost", Keys: []string{"s01e02"}},
			},
		},
	}
	for i, n := range []string{"s01e01", "s01e02"} {
		e := &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: n},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "serial", SeasonNumber: 1, EpisodeNumber: int32(i + 1)},
		}
		require.NoError(t, c.Create(ctx, e))
		if i == 0 {
			// An Episode recording the Movie's Plex id: the poster asks how
			// many things record it, and reads the Episodes by the id.
			_, err = k8s.PatchStatus(ctx, c, k8s.ManagerCatalogSeries, catalogac.Episode(n, previewNS).WithStatus(catalogac.EpisodeStatus().WithPlexID(sharedPlexID)))
			require.NoError(t, err)
		}
		files[n] = &catalogv1.MediaFile{
			ObjectMeta: metav1.ObjectMeta{Namespace: previewNS, Name: n + "-file"},
			Spec:       catalogv1.MediaFileSpec{Path: secretPath + "/" + n + ".mkv", MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: n}},
		}
	}
	ids := map[string]string{}
	for n, mf := range files {
		require.NoError(t, c.Create(ctx, mf))
		require.NotEmpty(t, mf.UID)
		ids[n] = string(mf.UID)
	}

	// The leader's indexer, for the two indexes the poster lists by.
	store := librarytest.For(t, cfg)
	reg := &libindex.Registry{}
	isLibrary := func(gvk schema.GroupVersionKind) bool { return store.Schemas().For(gvk) != nil }
	idx := libindex.Registering(nil, scheme, isLibrary, reg)
	require.NoError(t, idx.IndexField(ctx, mfindex.Index.Object, mfindex.Index.Name, mfindex.Index.Extract))
	require.NoError(t, seriesctl.RegisterIndexes(ctx, idx))
	ix := &libindex.Indexer{Store: store, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	ixCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- ix.Start(ixCtx) }()
	t.Cleanup(func() { stop(); err := <-done; _ = err })
	for _, k := range []string{"MediaFile", "Episode"} {
		select {
		case <-ix.Ready(catalogv1.GroupVersion.WithKind(k)):
		case <-time.After(30 * time.Second):
			t.Fatalf("the %s index was never built", k)
		}
	}

	o := testOptions()
	o.RESTConfig = cfg
	o.PlexTokenSecret = DefaultPlexTokenSecret
	return &previewRig{o: o, client: c, ids: ids}
}

// request is one request a stand-in cluster-plex took.
type request struct{ method, path, query, token string }

// plexStandIn answers as cluster-plex does in watch mode, as far as the
// contract goes, and records each request. A request that is not a dry run
// is answered with an error the test reads as a write.
type plexStandIn struct {
	srv *httptest.Server
	mu  sync.Mutex
	got []request
	// sync answers the dry-run sync given the ids listed.
	sync func(ids []string) (int, string)
	// file answers a dry-run PutFile given the id and the item chains' types;
	// nil is a file whose rows are all as they should be. items answers a
	// dry-run PutItems; "" is one whose rows carry a title.
	file  func(id string, item int, chain []string) string
	items string
}

func newPlexStandIn(t *testing.T, sync func(ids []string) (int, string)) *plexStandIn {
	t.Helper()
	p := &plexStandIn{sync: sync}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, request{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Plex-Token")})
		p.mu.Unlock()
		if r.Header.Get("X-Plex-Token") != previewToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("dryRun") != "true" {
			http.Error(w, "a write", http.StatusInternalServerError)
			return
		}
		switch {
		case r.URL.Path == "/api/v1/library/sync":
			var in struct {
				Files []struct{ ID string }
			}
			_ = json.Unmarshal(body, &in)
			ids := make([]string, 0, len(in.Files))
			for _, f := range in.Files {
				ids = append(ids, f.ID)
			}
			code, answer := p.sync(ids)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, answer)
		case strings.HasPrefix(r.URL.Path, "/api/v1/library/files/"):
			var in struct {
				Items []struct{ Chain []struct{ Type string } }
			}
			_ = json.Unmarshal(body, &in)
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/library/files/")
			var changes []string
			for i, it := range in.Items {
				var types []string
				for _, n := range it.Chain {
					types = append(types, n.Type)
				}
				answer := p.file
				if answer == nil {
					answer = quietChange
				}
				changes = append(changes, answer(id, i, types))
			}
			_, _ = io.WriteString(w, `{"dryRun":true,"syncWanted":false,"plan":{"section":"1","wouldRemove":0,"changes":[`+strings.Join(changes, ",")+`]}}`)
		case r.URL.Path == "/api/v1/library/items":
			answer := p.items
			if answer == "" {
				answer = itemsAnswer(`"rating":{"from":null,"to":7.5},"audienceRating":{"from":8.0,"to":null}`, 0)
			}
			_, _ = io.WriteString(w, answer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// quietChange is cluster-plex's change for a file whose rows are as they
// should be, but for the stamp that every file's gets: ids and hashes
// that differ per file.
func quietChange(id string, _ int, chain []string) string {
	var nodes []string
	for _, ty := range chain {
		nodes = append(nodes, `{"type":"`+ty+`","state":"matched","id":7,"guid":"plex://`+ty+`/`+id+`"}`)
	}
	return `{"uid":"` + id + `","current":false,"item":{"state":"matched","id":5,"chain":[` + strings.Join(nodes, ",") + `]},` +
		`"media":{"state":"same","id":6},"streams":{"state":"kept"},` +
		`"stamp":{"changes":true,"seedKeyFrom":"seed-` + id + `","seedKeyTo":"","itemKeyFrom":"k","itemKeyTo":"k","probeHashFrom":"p","probeHashTo":"p"}}`
}

// itemsAnswer is cluster-plex's dry-run answer to PutItems: one row, which
// carries its title.
func itemsAnswer(moves string, refreshes int) string {
	return `{"dryRun":true,"syncWanted":false,"ratingRows":1,"refreshes":` + strconv.Itoa(refreshes) +
		`,"changes":[{"section":1,"id":9,"guid":"g","title":"` + secretTitle + `",` + moves + `}]}`
}

func (p *plexStandIn) requests() []request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]request(nil), p.got...)
}

// TestPlexPreviewSendsOnlyDryRunsAndSummarizes: the preview builds the
// library through the poster's own code from a real library store and the
// Movie and Series custom resources, sends the sync, a PutFile for each
// file the sync needs and a PutItems for each Movie and Series, every one
// with dryRun=true, and writes nothing: no feed moves, no Lease is taken.
// The report carries ids and counts, no title, path or token. Falsify:
// drop dryRun from plexpush.Client.query and the stand-in sees writes.
func TestPlexPreviewSendsOnlyDryRunsAndSummarizes(t *testing.T) {
	rig := newPreviewRig(t)
	store := librarytest.For(t, rig.o.RESTConfig)
	before, err := librarytest.Floors(t.Context(), store)
	require.NoError(t, err)

	px := newPlexStandIn(t, func(ids []string) (int, string) {
		// One file current, the rest needed, and two rows to remove.
		needed, _ := json.Marshal(ids[1:])
		return 200, `{"needed":` + string(needed) + `,"deleted":2,"current":1,"dryRun":true,"wouldDelete":["gone-1","gone-2"]}`
	})
	rig.o.PlexLibraryURL = px.srv.URL
	var out bytes.Buffer
	require.NoError(t, runPlexPreview(t.Context(), &out, rig.o, 2))

	reqs := px.requests()
	var syncs, files, items int
	for _, r := range reqs {
		assert.Equal(t, "dryRun=true", r.query, "%s %s is not a dry run", r.method, r.path)
		assert.Equal(t, previewToken, r.token)
		switch {
		case r.path == "/api/v1/library/sync":
			syncs++
		case strings.HasPrefix(r.path, "/api/v1/library/files/"):
			files++
		case r.path == "/api/v1/library/items":
			items++
		}
	}
	assert.Equal(t, 1, syncs)
	assert.Equal(t, 2, items, "the Movie and the Series")

	var rep struct {
		DryRun bool `json:"dryRun"`
		Files  struct {
			Listed, Needed, Current, WouldDelete, Posted, NeededUnbuilt int
			WouldDeleteIDs                                              []string       `json:"wouldDeleteIds"`
			Unbuilt                                                     map[string]int `json:"unbuilt"`
		}
		Items    struct{ Listed, Posted, RatingRows, Refreshes, RatingsErased, RatingsSet int }
		Verdicts []struct {
			Verdict  map[string]any
			Count    int
			Examples []string
		}
		Totals struct {
			ItemStates, MediaStates, StreamsStates map[string]int
		}
		Alarms struct {
			Count    int
			Examples []string
		}
		HTTPErrors map[string]map[string]int `json:"httpErrors"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &rep), out.String())
	assert.True(t, rep.DryRun)
	assert.Equal(t, 4, rep.Files.Listed)
	assert.Equal(t, 3, rep.Files.Needed)
	assert.Equal(t, 1, rep.Files.Current)
	assert.Equal(t, 2, rep.Files.WouldDelete)
	assert.Equal(t, []string{"gone-1", "gone-2"}, rep.Files.WouldDeleteIDs)
	assert.Equal(t, map[string]int{"episodeMissing": 1}, rep.Files.Unbuilt)
	assert.Equal(t, 1, rep.Files.NeededUnbuilt, "the orphan is needed and has no document to post")
	assert.Equal(t, 2, rep.Files.Posted)
	assert.Equal(t, 2, files, "every needed file that has a document was posted, once")
	assert.Equal(t, 2, rep.Items.Listed)
	assert.Equal(t, 2, rep.Items.Posted)
	assert.Equal(t, 2, rep.Items.RatingRows)
	assert.Zero(t, rep.Items.Refreshes)
	assert.Equal(t, 2, rep.Items.RatingsErased, "audience ratings go from a value to null")
	assert.Equal(t, 2, rep.Items.RatingsSet)
	assert.Zero(t, rep.Alarms.Count, "a library as it should be raises no alarm")
	assert.Empty(t, rep.HTTPErrors)
	// One verdict for every change, whatever its ids and hashes: the
	// stamps all differ per file and are not in it.
	require.Len(t, rep.Verdicts, 1, "%+v", rep.Verdicts)
	assert.Equal(t, 2, rep.Verdicts[0].Count)
	assert.Equal(t, "matched", rep.Verdicts[0].Verdict["itemState"])
	assert.Equal(t, "matched", rep.Verdicts[0].Verdict["chainStates"])
	assert.Equal(t, true, rep.Verdicts[0].Verdict["stampChanges"])
	assert.Equal(t, false, rep.Verdicts[0].Verdict["itemKeyMoves"])
	assert.LessOrEqual(t, len(rep.Verdicts[0].Examples), 5)
	assert.Equal(t, map[string]int{"same": 2}, rep.Totals.MediaStates)
	assert.Equal(t, map[string]int{"kept": 2}, rep.Totals.StreamsStates)
	for _, id := range rep.Verdicts[0].Examples {
		assert.Contains(t, []string{rig.ids["movie"], rig.ids["s01e01"], rig.ids["s01e02"]}, id)
	}

	for _, secret := range []string{secretTitle, secretPath, previewToken} {
		assert.NotContains(t, out.String(), secret)
	}

	// Nothing was written: no library feed moved, no Lease was taken.
	after, err := librarytest.Floors(t.Context(), store)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var leases coordinationLeases
	require.NoError(t, leases.list(t.Context(), rig.client))
	assert.Empty(t, leases.names)
}

// A receiver that refuses the sync (more than half would go) is a result,
// not a failure of the preview: it is counted by status and no file or
// item is sent after it.
func TestPlexPreviewReportsARefusedSync(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, func([]string) (int, string) { return 409, "the sync would remove more than half" })
	rig.o.PlexLibraryURL = px.srv.URL
	var out bytes.Buffer
	require.NoError(t, runPlexPreview(t.Context(), &out, rig.o, 2))
	assert.Len(t, px.requests(), 1, "only the sync was sent")
	var rep struct {
		HTTPErrors map[string]map[string]int `json:"httpErrors"`
		Halted     string
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &rep))
	assert.Equal(t, map[string]map[string]int{"sync": {"409": 1}}, rep.HTTPErrors)
	assert.NotEmpty(t, rep.Halted)
	assert.NotContains(t, out.String(), "more than half", "the receiver's words are not printed")
}

// A receiver that does not say its answer was a dry run may have applied
// the sync: the preview stops there, sends nothing more, and fails.
func TestPlexPreviewStopsAtAnAnswerThatIsNoDryRun(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, func([]string) (int, string) { return 200, `{"needed":[],"deleted":0,"current":0}` })
	rig.o.PlexLibraryURL = px.srv.URL
	var out bytes.Buffer
	err := runPlexPreview(t.Context(), &out, rig.o, 2)
	require.Error(t, err)
	assert.Len(t, px.requests(), 1)
}

// coordinationLeases lists the Leases of previewNS: the manager's lease is
// one, and a preview takes none.
type coordinationLeases struct{ names []string }

func (l *coordinationLeases) list(ctx context.Context, c client.Client) error {
	var ls coordinationv1.LeaseList
	if err := c.List(ctx, &ls, client.InNamespace(previewNS)); err != nil {
		return err
	}
	for _, x := range ls.Items {
		l.names = append(l.names, x.Name)
	}
	return nil
}

// previewReport runs the preview against px and decodes what it printed.
func previewReport(t *testing.T, rig *previewRig, px *plexStandIn) (raw string, rep struct {
	Alarms struct {
		Count    int
		ByReason map[string]int
		Examples []string
	}
	Items    struct{ Refreshes int }
	Verdicts []struct {
		Verdict  map[string]any
		Count    int
		Examples []string
	}
	Totals struct{ TrashesItems, RefreshItems int }
},
) {
	t.Helper()
	rig.o.PlexLibraryURL = px.srv.URL
	var out bytes.Buffer
	require.NoError(t, runPlexPreview(t.Context(), &out, rig.o, 2))
	require.NoError(t, json.Unmarshal(out.Bytes(), &rep), out.String())
	return out.String(), rep
}

func allNeeded(ids []string) (int, string) {
	needed, _ := json.Marshal(ids)
	return 200, `{"dryRun":true,"syncWanted":false,"needed":` + string(needed) + `,"deleted":0,"current":0}`
}

// A change the cutover does not expect is an alarm, counted once per
// change however many reasons it has, with the ids of its files; an item
// the receiver would refresh is one too.
func TestPlexPreviewCountsAnAlarm(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, allNeeded)
	px.file = func(id string, i int, chain []string) string {
		if id != rig.ids["movie"] {
			return quietChange(id, i, chain)
		}
		return `{"uid":"` + id + `","current":false,"item":{"state":"moved","id":5,"from":4,"chain":[{"type":"movie","state":"rekeyed","id":7,"guid":"g"}]},` +
			`"media":{"state":"adopted","id":6,"pathChanges":true},"streams":{"state":"replaced","why":"probe hash differs"},` +
			`"stamp":{"changes":true,"itemKeyFrom":"a","itemKeyTo":"b","probeHashFrom":"p","probeHashTo":"q"},"refresh":true,"refreshItems":3,"retiresMedia":true,"trashesItems":1}`
	}
	px.items = itemsAnswer(`"rating":{"from":7.0,"to":7.0},"audienceRating":{"from":7.0,"to":7.0}`, 1)
	_, rep := previewReport(t, rig, px)

	// The movie file's one change, and the two items' refreshes.
	assert.Equal(t, 1+2, rep.Alarms.Count)
	assert.Equal(t, 1, rep.Alarms.ByReason["itemMoved"])
	assert.Equal(t, 1, rep.Alarms.ByReason["chainRekeyed"])
	assert.Equal(t, 1, rep.Alarms.ByReason["streamsReplaced"])
	assert.Equal(t, 1, rep.Alarms.ByReason["mediaNotSame"])
	assert.Equal(t, 2, rep.Alarms.ByReason["itemRefreshes"])
	assert.Contains(t, rep.Alarms.Examples, rig.ids["movie"])
	assert.NotContains(t, rep.Alarms.Examples, rig.ids["s01e01"])
	assert.Equal(t, 2, rep.Items.Refreshes)
	assert.Equal(t, 1, rep.Totals.TrashesItems)
	assert.Equal(t, 3, rep.Totals.RefreshItems)
	var moved bool
	for _, v := range rep.Verdicts {
		if v.Verdict["streamsWhy"] == "probe hash differs" && v.Verdict["probeHashMoves"] == true && v.Verdict["itemKeyMoves"] == true {
			moved = true
		}
	}
	assert.True(t, moved, "the verdict names why streams are replaced and which hashes moved")
}

// The items answer's rows carry titles; the report holds none.
func TestPlexPreviewReportHoldsNoTitle(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, allNeeded)
	px.items = itemsAnswer(`"rating":{"from":7.0,"to":null},"audienceRating":{"from":null,"to":6.0}`, 0)
	raw, _ := previewReport(t, rig, px)
	assert.NotContains(t, raw, secretTitle)
	assert.NotContains(t, raw, `"title"`)
	assert.Contains(t, px.items, secretTitle, "the answer did carry one")
}

// previewBounded runs the preview with a bound on the whole run and a short
// one on each read, so a read that waits for an index nothing builds fails
// the test within it.
func previewBounded(t *testing.T, rig *previewRig, px *plexStandIn) (string, error) {
	t.Helper()
	was := previewIndexBound
	previewIndexBound = 15 * time.Second
	t.Cleanup(func() { previewIndexBound = was })
	rig.o.PlexLibraryURL = px.srv.URL
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var out bytes.Buffer
	err := runPlexPreview(ctx, &out, rig.o, 2)
	return out.String(), err
}

// Talos has no manager registering the Episode plexID index (the manager
// registers it only with --plex-library-url), so nothing has built it, and
// a read by it waits for the leader's indexer for ever. The preview answers
// it itself and finishes. Falsify: hand the poster mgr.GetClient() and this
// fails at its bound.
func TestPlexPreviewNeedsNoPlexIDIndexBuilt(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, allNeeded)
	out, err := previewBounded(t, rig, px)
	require.NoError(t, err)
	assert.Contains(t, out, `"posted"`)
	assert.NotEmpty(t, px.requests(), "it got as far as the receiver")
}

// The preview's answer to the read is the indexed path's: the Episodes
// recording an id, the namespace and the limit honoured, every other read
// passed through.
func TestPreviewReaderAnswersAsTheIndexDoes(t *testing.T) {
	rig := newPreviewRig(t)
	cfg := rig.o.RESTConfig
	scheme := k8s.MustNewScheme()
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	r, err := newPreviewReader(c, previewNS, 5*time.Second)
	require.NoError(t, err)
	var got catalogv1.EpisodeList
	require.NoError(t, r.List(t.Context(), &got, client.InNamespace(previewNS), client.MatchingFields{plexlibrary.PlexIDIndex: sharedPlexID}))
	require.Len(t, got.Items, 1)
	assert.Equal(t, "s01e01", got.Items[0].Name)
	var none catalogv1.EpisodeList
	require.NoError(t, r.List(t.Context(), &none, client.InNamespace(previewNS), client.MatchingFields{plexlibrary.PlexIDIndex: "ffffffffffffffffffffffff"}))
	assert.Empty(t, none.Items)
	var limited catalogv1.EpisodeList
	require.NoError(t, r.List(t.Context(), &limited, client.InNamespace(previewNS), client.MatchingFields{plexlibrary.PlexIDIndex: sharedPlexID}, client.Limit(0)))
	assert.Len(t, limited.Items, 1)
	var all catalogv1.EpisodeList
	require.NoError(t, r.List(t.Context(), &all, client.InNamespace(previewNS)))
	assert.Len(t, all.Items, 2, "a read by no index passes through")
}

// --explain prints a named file's plan whole, as the receiver answered it,
// beside the guids and numbers of the poster's document: no title, path or
// overview.
func TestPlexPreviewExplainsAFile(t *testing.T) {
	rig := newPreviewRig(t)
	px := newPlexStandIn(t, allNeeded)
	rig.o.PlexLibraryURL = px.srv.URL
	id := rig.ids["s01e02"]
	var out bytes.Buffer
	require.NoError(t, runPlexPreview(t.Context(), &out, rig.o, 2, id, "nobody"))

	lines := strings.Split(out.String(), "\n")
	var first, second struct {
		Explain string
		Plan    struct{ Changes []struct{ UID string } }
		Items   []struct{ Chain []struct{ Type, GUID string } }
		Error   string
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &first), lines[0])
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &second), lines[1])
	assert.Equal(t, id, first.Explain)
	require.Len(t, first.Plan.Changes, 1)
	assert.Equal(t, id, first.Plan.Changes[0].UID)
	require.Len(t, first.Items, 1)
	require.Len(t, first.Items[0].Chain, 3)
	assert.Equal(t, "episode", first.Items[0].Chain[2].Type)
	assert.NotEmpty(t, first.Items[0].Chain[2].GUID)
	assert.Equal(t, "nobody", second.Explain)
	assert.NotEmpty(t, second.Error)
	for _, secret := range []string{secretTitle, secretPath, previewToken} {
		assert.NotContains(t, out.String(), secret)
	}
}
