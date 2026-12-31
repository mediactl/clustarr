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
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 1 (ADR-0034; the engine design, §10): a
// library's model is trained by the recommend agent because the manager's due
// pass asked, from a ratings object put by hack/recommend-ratings (the rig
// reaches no Internet, so the operator's switch to fetch is off and the tool
// an operator with no way out runs is what puts it), and swapped for a second
// version while the agent answers its other work.
const (
	// The fixture's library: two taste groups of films out of tmdbstub's two
	// families. recModelAdded is in the ratings and is put into the library
	// for the second version. A held-out person is measured at five titles
	// only with ten more likes among the library's (measure.Fold), so a
	// group is no smaller than that; and it stops short of the two films the
	// stub lists beside the family's first, which the owner's wants are.
	recModelGroup = 16
	recModelAdded = tmdbstub.FamilyFirst + recModelGroup
	// recModelPeople is how many invented people rate. One in twenty is held
	// out and measured, far over train.Params.JudgePeople, and there are
	// enough ratings that a training lasts long enough to be answered during.
	recModelPeople = 200_000
	// recModelLibrary is the section plex-stub puts every film in.
	recModelLibrary = "Movies"
)

// recModelFilms are the library's films at the start: group A, then group B.
func recModelFilms() []int64 {
	var ids []int64
	for i := range int64(recModelGroup) {
		ids = append(ids, tmdbstub.FamilyFirst+i)
	}
	for i := range int64(recModelGroup) {
		ids = append(ids, tmdbstub.FamilyFirst+tmdbstub.FamilySize+i)
	}
	return ids
}

// writeTasteArchive writes a ratings archive in the dataset's shape, of
// invented people who each like films of one group, about seven in ten of
// them group A, everyone at least fifteen of the library's. With beaten, the held-out people (ids divisible by 20)
// instead like five films of group B and then ten of group A, which only
// popularity sees coming: a model trained on it is refused.
func writeTasteArchive(t *testing.T, file string, beaten bool) {
	t.Helper()
	ds := ratings.MovieLens32M()
	rng := rand.New(rand.NewPCG(1, 2))
	films := recModelFilms()
	groupA := append(slices.Clone(films[:recModelGroup]), recModelAdded)
	groupB := films[recModelGroup:]
	f, err := os.Create(file)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	zw := zip.NewWriter(f)

	w, err := zw.Create(ds.RatingsFile)
	require.NoError(t, err)
	out := bufio.NewWriterSize(w, 1<<20)
	_, err = out.WriteString("userId,movieId,rating,timestamp\n")
	require.NoError(t, err)
	pick := func(group []int64, n int) []int64 {
		picked := make([]int64, 0, n)
		for _, i := range rng.Perm(len(group))[:n] {
			picked = append(picked, group[i])
		}
		return picked
	}
	for person := 1; person <= recModelPeople; person++ {
		var liked []int64
		switch {
		case beaten && person%20 == 0:
			liked = append(pick(groupB, 5), pick(groupA, 10)...)
		case person%7 >= 5: // independent of the one in twenty held out
			liked = pick(groupB, recModelGroup-1)
		default:
			// One more than the group: recModelAdded may be among them.
			liked = pick(groupA, recModelGroup)
		}
		for n, film := range liked {
			fmt.Fprintf(out, "%d,%d,5.0,%d\n", person, film, 1_000_000+n*86400)
		}
	}
	require.NoError(t, out.Flush())
	w, err = zw.Create(ds.LinksFile)
	require.NoError(t, err)
	_, err = io.WriteString(w, "movieId,imdbId,tmdbId\n")
	require.NoError(t, err)
	for _, id := range append(slices.Clone(groupA), groupB...) {
		_, err = fmt.Fprintf(w, "%d,1,%d\n", id, id)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
}

// putRatingsByHand runs hack/recommend-ratings -put as an operator does,
// against the rig's NATS and S3.
func putRatingsByHand(ctx context.Context, t *testing.T, natsURL, s3URL string, beaten bool) {
	t.Helper()
	dir := t.TempDir()
	archive := filepath.Join(dir, "ratings.zip")
	writeTasteArchive(t, archive, beaten)
	cmd := exec.CommandContext(ctx, "go", "run", "./hack/recommend-ratings",
		"-archive", archive, "-skip-hash", "-out", filepath.Join(dir, "compact.ratings"), "-put", "-nats-url", natsURL)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), s3blobs.EnvEndpoint+"="+s3URL)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "hack/recommend-ratings -put:\n%s", out)
	t.Logf("hack/recommend-ratings -put:\n%s", out)
}

type agentLine struct {
	Time    time.Time `json:"time"`
	Msg     string    `json:"msg"`
	Library string    `json:"library"`
	Built   time.Time `json:"built"`
	Took    string    `json:"took"`
	Account int64     `json:"account"`
}

// recommendAgentLines are the recommend agent's log lines since since.
func recommendAgentLines(ctx context.Context, t *testing.T, since time.Time) []agentLine {
	t.Helper()
	out, err := exec.CommandContext(ctx, "kubectl", "--context", KubeContext, "-n", Namespace,
		"logs", "deployment/agent-recommend", "--tail=-1", "--since-time="+since.UTC().Format(time.RFC3339)).Output()
	require.NoError(t, err)
	var lines []agentLine
	for raw := range strings.SplitSeq(string(out), "\n") {
		var l agentLine
		if json.Unmarshal([]byte(raw), &l) == nil {
			lines = append(lines, l)
		}
	}
	return lines
}

func findAgentLine(lines []agentLine, match func(agentLine) bool) (agentLine, bool) {
	i := slices.IndexFunc(lines, match)
	if i < 0 {
		return agentLine{}, false
	}
	return lines[i], true
}

// recommendTrains is clustarr_recommend_trains_total of outcome at the
// agent's /metrics; a series not there yet is 0.
func recommendTrains(ctx context.Context, t *testing.T, outcome string) float64 {
	t.Helper()
	body := fetchMetrics(ctx, t, "agent-recommend")
	series := fmt.Sprintf("clustarr_recommend_trains_total{outcome=%q} ", outcome)
	for line := range strings.SplitSeq(body, "\n") {
		if v, ok := strings.CutPrefix(line, series); ok {
			n, err := strconv.ParseFloat(v, 64)
			require.NoError(t, err)
			return n
		}
	}
	return 0
}

func recommendAgentPod(ctx context.Context, t *testing.T) (name string, restarts int32, last *corev1.ContainerStateTerminated) {
	t.Helper()
	var pods corev1.PodList
	require.NoError(t, k8sClient.List(ctx, &pods, client.InNamespace(Namespace),
		client.MatchingLabels{"app.kubernetes.io/component": "agent-recommend"}))
	live := slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool { return p.DeletionTimestamp != nil })
	require.Len(t, live, 1)
	require.Len(t, live[0].Status.ContainerStatuses, 1)
	cs := live[0].Status.ContainerStatuses[0]
	return live[0].Name, cs.RestartCount, cs.LastTerminationState.Terminated
}

// readModel is the library's model object as the store holds it.
func readModel(ctx context.Context, store events.ObjectStore) (*linear.Model, train.Meta, error) {
	info, body, err := store.Get(ctx, train.ModelObject(recModelLibrary))
	if err != nil {
		return nil, train.Meta{}, err
	}
	defer func() { _ = body.Close() }()
	m, err := linear.Load(body, 1<<24)
	return m, train.ParseMeta(info.Metadata), err
}

func TestRecommendModelIsTrainedAndSwappedUnderLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	started := time.Now()

	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	defer stopNATS()
	s3URL, stopS3 := portForwardService(ctx, t, "seaweedfs-s3", 8333)
	defer stopS3()
	natsURL := strings.Replace(natsBase, "http://", "nats://", 1)
	// The object stores' bytes are in S3 (ADR-0029): busconn reads where.
	t.Setenv(s3blobs.EnvEndpoint, s3URL)
	bus, nc, err := busconn.Connect(natsURL, "e2e-recommend-models")
	require.NoError(t, err)
	defer nc.Close()
	defer func() { _ = bus.Close() }()

	store := bus.ObjectStore(events.BucketRecommendModels)
	sig := bus.KV(events.BucketRecommendSignals)
	wanted := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	// The manager's record of what it last asked of the library
	// (app/recommend/controller's key, which it does not export).
	sum := sha256.Sum256([]byte(recModelLibrary))
	askedKey := "due.model." + hex.EncodeToString(sum[:8])
	askedAt := func() time.Time {
		e, err := sig.Get(ctx, askedKey)
		if errors.Is(err, events.ErrKeyNotFound) {
			return time.Time{}
		}
		require.NoError(t, err)
		var rec struct {
			AskedAt time.Time `json:"askedAt"`
		}
		require.NoError(t, json.Unmarshal(e.Value, &rec))
		return rec.AskedAt
	}
	forget := func(ctx context.Context) {
		for _, name := range []string{train.RatingsObject(ratings.MovieLens32MName), train.ModelObject(recModelLibrary)} {
			if err := store.Delete(ctx, name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
				t.Errorf("delete %s: %v", name, err)
			}
		}
	}

	// A task that failed stays on the consumer through its backoff (5 m,
	// 30 m, 2 h) and four of them hold every MaxAckPending slot: what an
	// earlier run left is dropped, here and at the end.
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	stream, err := js.Stream(ctx, events.StreamWorkCatalog)
	require.NoError(t, err)
	purge := func() {
		for _, subject := range []string{events.FilterCatalogRecommendTrain, events.FilterCatalogRecommendRatings} {
			require.NoError(t, stream.Purge(ctx, jetstream.WithPurgeSubject(subject)))
		}
	}

	sweepRecommendLeftovers(ctx, t)
	sweepPersonalLeftovers(ctx, t)
	purge()
	forget(ctx)
	if err := sig.Delete(ctx, askedKey); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		require.NoError(t, err)
	}
	require.NoError(t, wanted.Delete(ctx, recOwnerAccount))
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	// ---- the library: thirty-two films with a file each ----
	rf := newRootFolder(ctx, t, "e2e-rec-model-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	root := rf.Spec.Path
	plant := func(id int64) {
		title, year := tmdbstub.FamilyTitle(id), tmdbstub.FamilyYear(id)
		folder := fmt.Sprintf("%s (%d) {tmdb-%d}", title, year, id)
		file := fmt.Sprintf("%s.%d.1080p.BluRay.x264-GROUP.mkv", strings.ReplaceAll(title, " ", "."), year)
		plantMedia(t, hostPath(path.Join(root, folder, file)))
	}
	films := recModelFilms()
	cat := bus.KV(events.BucketRecommendCatalog)
	// inCatalog scans, and waits until every film of ids is a title on the
	// server in the library, as the manager's catalog pass writes it.
	inCatalog := func(ids []int64) {
		scan := runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull)
		require.Empty(t, scan.Status.Unmatched)
		for _, mf := range waitForMediaFileCount(ctx, t, root, len(ids)) {
			m := requireMovie(ctx, t, mf.Spec.MediaRef.Name)
			cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, &m) })
		}
		waitFor(t, ctx, 6*time.Minute, fmt.Sprintf("%d films are titles of the library in the catalog", len(ids)), func(ctx context.Context) (bool, error) {
			for _, id := range ids {
				e, err := cat.Get(ctx, recommend.CatalogKey(recommend.KindMovie, id))
				if err != nil {
					return false, nil //nolint:nilerr // keep polling
				}
				var title recommend.Title
				if err := json.Unmarshal(e.Value, &title); err != nil {
					return false, err
				}
				if !title.OnServer || title.Section != recModelLibrary {
					return false, nil
				}
			}
			return true, nil
		})
	}
	for _, id := range films {
		plant(id)
	}
	inCatalog(films)

	// ---- the person the agent's other work is for: the owner ----
	sharing := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-model-sharing"), Namespace: Namespace}}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), sharing) })
	seeds := films[:recSeeds]
	var page plexpush.ActivityPage
	now := time.Now()
	for i, id := range seeds {
		at := now.Add(-time.Duration(24*(recSeeds-i)) * time.Hour).Unix()
		ten := 10.0
		page.Views = append(page.Views, plexpush.ActivityView{
			ID: int64(i + 1), Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &ten, RatedAt: at, Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: at,
		})
	}
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", page, nil)
	waitFor(t, ctx, 4*time.Minute, "the owner's signals hold the films they played, and are managed", func(ctx context.Context) (bool, error) {
		rec, ok, err := signals.Read(ctx, sig, recOwnerAccount)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		return rec.Managed && len(rec.Entries) >= recSeeds, nil
	})

	// settle publishes the owner's settle as the manager's Due does and
	// returns once the agent has answered it: their wants record, deleted
	// first, is written again.
	settle := func() {
		require.NoError(t, wanted.Delete(ctx, recOwnerAccount))
		name, data, err := schema.Encode(schema.RecommendSettleTask{Settle: recommend.Settle{Account: recOwnerAccount}})
		require.NoError(t, err)
		id := uniqueName("e2e-recommend-settle")
		subject := events.WorkRecommendSettleSubject(strconv.Itoa(recOwnerAccount))
		_, err = bus.Publish(ctx, subject, &events.Envelope{
			ID: id, Type: "catalog.RecommendSettleTask", Schema: name, Source: "e2e", Key: subject, Time: time.Now(), Data: data,
		}, events.WithMsgID(id))
		require.NoError(t, err)
		waitFor(t, ctx, 2*time.Minute, "the agent settles the owner: their wants are written", func(ctx context.Context) (bool, error) {
			_, ok, err := wanted.Read(ctx, recOwnerAccount)
			return ok && err == nil, nil
		})
	}
	// Once before anything is timed: the titles it looks up beside the
	// library's are kept by the gateway from here on.
	settle()

	// ---- with no ratings in the store: a model of content alone ----
	var meta train.Meta
	var model *linear.Model
	waitFor(t, ctx, 4*time.Minute, "a model of content alone holds every film", func(ctx context.Context) (bool, error) {
		m, got, err := readModel(ctx, store)
		if err != nil || got.Dataset != "" {
			return false, nil //nolint:nilerr // keep polling
		}
		for _, id := range films {
			if _, ok := m.Index(int32(id)); !ok {
				return false, nil
			}
		}
		model, meta = m, got
		return true, nil
	})
	require.NotContains(t, model.Tables(), linear.EASE)
	require.False(t, meta.Judged)

	podBefore, restartsBefore, _ := recommendAgentPod(ctx, t)
	doneBefore := recommendTrains(ctx, t, "done")

	// ---- 1. the ratings are put by hand: the due pass asks, the agent publishes crowd tables ----
	putRatingsByHand(ctx, t, natsURL, s3URL, false)
	ratingsInfo, err := store.Info(ctx, train.RatingsObject(ratings.MovieLens32MName))
	require.NoError(t, err)
	// trained waits for a model with the ratings, built after after, that
	// holds every film of ids.
	trained := func(after time.Time, ids []int64) {
		waitFor(t, ctx, 5*time.Minute, "a model trained with the ratings, built after "+after.Format(time.RFC3339Nano), func(ctx context.Context) (bool, error) {
			m, got, err := readModel(ctx, store)
			if err != nil || got.Dataset == "" || !got.Built.After(after) {
				return false, nil //nolint:nilerr // keep polling
			}
			for _, id := range ids {
				if _, ok := m.Index(int32(id)); !ok {
					return false, nil
				}
			}
			model, meta = m, got
			return true, nil
		}, func() string { return fmt.Sprintf("the model: %+v", meta) })
	}
	trained(meta.Built, films)
	assert.Equal(t, ratings.MovieLens32MName, meta.Dataset)
	assert.Equal(t, ratingsInfo.Digest, meta.DatasetVersion, "the model names the object it was trained from")
	assert.True(t, meta.Judged, "people enough are held out to judge it")
	assert.GreaterOrEqual(t, meta.People, train.Defaults().JudgePeople)
	assert.Greater(t, meta.Quality["join"]["5"].NDCG, meta.Quality["popularity"]["5"].NDCG)
	assert.Equal(t, model.Built(), meta.Built)
	for _, table := range []string{linear.EASE, linear.Walk} {
		assert.Contains(t, model.Tables(), table)
	}
	for _, id := range films {
		i, ok := model.Index(int32(id))
		require.True(t, ok)
		assert.GreaterOrEqual(t, model.Likes(i), uint32(linear.MinLikes), "film %d has no crowd row", id)
	}
	// The training is counted once its leads are written too, after the model.
	waitFor(t, ctx, time.Minute, "the training is counted as done", func(ctx context.Context) (bool, error) {
		return recommendTrains(ctx, t, "done") > doneBefore, nil
	})
	first := meta.Built
	// loaded waits until the agent's holder says it swapped to built.
	loaded := func(built time.Time) {
		waitFor(t, ctx, 2*time.Minute, "the agent's holder loaded the model built "+built.Format(time.RFC3339Nano), func(ctx context.Context) (bool, error) {
			_, ok := findAgentLine(recommendAgentLines(ctx, t, started), func(l agentLine) bool {
				return l.Msg == "recommend: a model was loaded" && l.Library == recModelLibrary && l.Built.Equal(built)
			})
			return ok, nil
		})
	}
	loaded(first)

	// ---- 2 and 3. a film is added: a second version, with a settle answered while it trains ----
	doneBefore = recommendTrains(ctx, t, "done")
	asked := askedAt()
	require.False(t, asked.IsZero())
	plant(recModelAdded)
	added := append(slices.Clone(films), recModelAdded)
	scanned := time.Now()
	scan := runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull)
	require.Empty(t, scan.Status.Unmatched)
	// Nothing else is done until the manager has asked: the settle is for
	// the time the agent trains.
	for !askedAt().After(asked) {
		require.NoError(t, ctx.Err(), "no training was asked for after the film was added")
		require.Less(t, time.Since(scanned), 5*time.Minute, "no training was asked for after the film was added")
		time.Sleep(50 * time.Millisecond)
	}
	published := time.Now()
	settle()
	trained(first, added)
	second := meta.Built
	loaded(second)
	for _, mf := range waitForMediaFileCount(ctx, t, root, len(added)) {
		m := requireMovie(ctx, t, mf.Spec.MediaRef.Name)
		if m.Spec.TmdbID == recModelAdded {
			cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, &m) })
		}
	}
	assert.True(t, second.After(first))
	waitFor(t, ctx, time.Minute, "the second training is counted as done", func(ctx context.Context) (bool, error) {
		return recommendTrains(ctx, t, "done") > doneBefore, nil
	})

	// The settle was answered inside the second training, by the agent's own
	// clock: it wrote the wants after the training began and before the
	// model was published.
	lines := recommendAgentLines(ctx, t, published.Add(-time.Minute))
	done, ok := findAgentLine(lines, func(l agentLine) bool {
		if l.Msg != "recommend: a model was published" || l.Library != recModelLibrary {
			return false
		}
		took, err := time.ParseDuration(l.Took)
		return err == nil && l.Time.Add(-took).Before(second.Add(time.Second)) && !l.Time.Before(second)
	})
	require.True(t, ok, "the agent did not log the second training: %+v", lines)
	took, err := time.ParseDuration(done.Took)
	require.NoError(t, err)
	began := done.Time.Add(-took)
	kept, ok := findAgentLine(lines, func(l agentLine) bool {
		return l.Msg == "recommend: wants kept" && l.Account == recOwnerAccount && l.Time.After(began)
	})
	require.True(t, ok, "no settle of the owner after the training began at %s: %+v", began, lines)
	assert.True(t, kept.Time.Before(done.Time),
		"the settle was answered at %s, after the training that began at %s ended at %s", kept.Time, began, done.Time)
	t.Logf("the second training took %s; the settle was answered %s into it", took, kept.Time.Sub(began))

	// ---- 4. ratings nobody can beat popularity on: refused, the old one stays ----
	refusedBefore := recommendTrains(ctx, t, "refused")
	putRatingsByHand(ctx, t, natsURL, s3URL, true)
	waitFor(t, ctx, 5*time.Minute, "a training is refused", func(ctx context.Context) (bool, error) {
		return recommendTrains(ctx, t, "refused") > refusedBefore, nil
	})
	_, after, err := readModel(ctx, store)
	require.NoError(t, err)
	assert.Equal(t, second, after.Built, "a refused training left another model")
	assert.Equal(t, meta.DatasetVersion, after.DatasetVersion)
	_, replaced := findAgentLine(recommendAgentLines(ctx, t, started), func(l agentLine) bool {
		return l.Msg == "recommend: a model was loaded" && l.Library == recModelLibrary && l.Built.After(second)
	})
	assert.False(t, replaced, "the holder swapped after a refused training")

	// ---- the agent lived through all of it ----
	podAfter, restartsAfter, last := recommendAgentPod(ctx, t)
	assert.Equal(t, podBefore, podAfter, "the agent's pod was replaced")
	assert.Equal(t, restartsBefore, restartsAfter, "the agent restarted: %+v", last)

	// Nothing of this is another scenario's: the objects go, so no later
	// training is made from invented ratings. Here and not in a Cleanup,
	// which runs after the bus and the port forwards are closed.
	forget(ctx)
	purge()
	require.NoError(t, client.IgnoreNotFound(k8sClient.Delete(ctx, sharing)))
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
	if err := sig.Delete(ctx, askedKey); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		require.NoError(t, err)
	}
	require.NoError(t, wanted.Delete(ctx, recOwnerAccount))
}
