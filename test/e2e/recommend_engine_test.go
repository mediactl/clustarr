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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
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
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/taste"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// What the scenarios of recommend_list_test.go and recommend_leads_test.go
// share: a Movies library of their own, a crowd model trained from a small
// ratings archive of invented people, and people of their own on plex-stub.
// Everything a scenario makes is taken away again when it ends, passed or
// failed, so neither leans on what another left. The people are each
// scenario's own: a packet is asked for once in thirty minutes a person, and
// a person's records outlive a scenario.

// engineLibrary is the section plex-stub puts every film in.
const engineLibrary = "Movies"

// enginePerson is an invented friend of the server's owner.
type enginePerson struct {
	Account int64
	Name    string
}

type engineScenario struct {
	bus     events.Bus
	nc      *nats.Conn
	plexURL string
	natsURL string
	s3URL   string
	started time.Time

	signals events.KV
	lists   events.KV
	store   events.ObjectStore

	people []enginePerson
	// films are the TMDB ids of every Movie the scenario may bring into
	// being, deleted when it ends.
	films []int64
	// objects are what the scenario declared, deleted when it ends.
	objects []client.Object

	page   plexpush.ActivityPage
	viewID int64
}

// engineFilmTitle and engineFilmYear are tmdbstub's, of either range.
func engineFilmTitle(id int64) string {
	if t := tmdbstub.FamilyTitle(id); t != "" {
		return t
	}
	return tmdbstub.CrowdTitle(id)
}

func engineFilmYear(id int64) int {
	if y := tmdbstub.FamilyYear(id); y != 0 {
		return y
	}
	return tmdbstub.CrowdYear(id)
}

// newEngineScenario connects to the rig, takes away what an earlier run left
// and leaves a cleanup that takes away what this one makes.
func newEngineScenario(ctx context.Context, t *testing.T, name string, people ...enginePerson) *engineScenario {
	t.Helper()
	requireFixtureService(ctx, t, "plex-stub")
	requireFixtureService(ctx, t, "llm-stub")
	requireFixtureService(ctx, t, "tmdb-stub")
	s := &engineScenario{people: people, started: time.Now(), viewID: people[0].Account * 1000}

	// Cleanups, not defers: a defer runs before the cleanup that needs these.
	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	t.Cleanup(stopPlex)
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	t.Cleanup(stopNATS)
	s3URL, stopS3 := portForwardService(ctx, t, "seaweedfs-s3", 8333)
	t.Cleanup(stopS3)
	s.plexURL, s.s3URL = plexURL, s3URL
	s.natsURL = strings.Replace(natsBase, "http://", "nats://", 1)
	t.Setenv(s3blobs.EnvEndpoint, s3URL)
	bus, nc, err := busconn.Connect(s.natsURL, name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = bus.Close()
		nc.Close()
	})
	s.bus, s.nc = bus, nc
	s.signals = bus.KV(events.BucketRecommendSignals)
	s.lists = bus.KV(events.BucketRecommendLists)
	s.store = bus.ObjectStore(events.BucketRecommendModels)

	sweepRecommendLeftovers(ctx, t)
	sweepPersonalLeftovers(ctx, t)
	s.clearStubs(ctx, t)
	s.forgetPeople(ctx, t)
	s.forgetModel(ctx, t)
	t.Cleanup(func() { s.teardown(t) })
	return s
}

func (s *engineScenario) clearStubs(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := stubTry(ctx, http.MethodPut, s.plexURL+"/_stub/users", []sharingtest.User{}, nil); err != nil {
		t.Errorf("clear the Plex stub's users: %v", err)
	}
	if err := stubTry(ctx, http.MethodPut, s.plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil); err != nil {
		t.Errorf("clear the Plex stub's activity: %v", err)
	}
}

// forgetPeople deletes every record the recommender keeps of the scenario's
// people.
func (s *engineScenario) forgetPeople(ctx context.Context, t *testing.T) {
	t.Helper()
	del := func(bucket, key string) {
		if err := s.bus.KV(bucket).Delete(ctx, key); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
			t.Errorf("delete %s %s: %v", bucket, key, err)
		}
	}
	for _, p := range s.people {
		key := signals.Key(p.Account)
		del(events.BucketRecommendSignals, key)
		del(events.BucketRecommendSignals, "due."+key)
		del(events.BucketRecommendMemory, key)
		del(events.BucketRecommendWants, key)
		del(events.BucketRecommendLists, list.Key(p.Account, engineLibrary))
		del(events.BucketRecommendLists, packet.Key(p.Account, engineLibrary))
	}
}

// engineAskedKey is the manager's record of what it last asked of the library
// (app/recommend/controller's key, which it does not export).
func engineAskedKey() string {
	sum := sha256.Sum256([]byte(engineLibrary))
	return "due.model." + hex.EncodeToString(sum[:8])
}

// forgetModel takes away the ratings, the library's model and leads, the
// trainings that wait and the manager's record of having asked.
func (s *engineScenario) forgetModel(ctx context.Context, t *testing.T) {
	t.Helper()
	js, err := jetstream.New(s.nc)
	require.NoError(t, err)
	stream, err := js.Stream(ctx, events.StreamWorkCatalog)
	require.NoError(t, err)
	// A task that failed waits out a long backoff and holds its place.
	for _, subject := range []string{events.FilterCatalogRecommendTrain, events.FilterCatalogRecommendRatings} {
		if err := stream.Purge(ctx, jetstream.WithPurgeSubject(subject)); err != nil {
			t.Errorf("purge %s: %v", subject, err)
		}
	}
	for _, name := range []string{
		train.RatingsObject(ratings.MovieLens32MName), train.ModelObject(engineLibrary), train.LeadsObject(engineLibrary),
	} {
		if err := s.store.Delete(ctx, name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			t.Errorf("delete %s: %v", name, err)
		}
	}
	if err := s.signals.Delete(ctx, engineAskedKey()); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		t.Errorf("delete %s: %v", engineAskedKey(), err)
	}
}

func (s *engineScenario) teardown(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	// Declarations first, while the stubs still answer for them, the last
	// made first: a list must be gone before the films it added are, and the
	// films before their root folder is.
	var roots, rest []client.Object
	for _, o := range slices.Backward(s.objects) {
		if _, ok := o.(*catalogv1alpha1.RootFolder); ok {
			roots = append(roots, o)
			continue
		}
		rest = append(rest, o)
	}
	deleteDeclared(ctx, t, rest)
	var movies catalogv1alpha1.MovieList
	if err := k8sClient.List(ctx, &movies, client.InNamespace(Namespace)); err != nil {
		t.Errorf("list the Movies: %v", err)
	}
	for i := range movies.Items {
		if slices.Contains(s.films, movies.Items[i].Spec.TmdbID) {
			deleteMovieAndWait(t, &movies.Items[i])
		}
	}
	deleteDeclared(ctx, t, roots)
	for _, o := range roots {
		if rf, ok := o.(*catalogv1alpha1.RootFolder); ok {
			if err := os.RemoveAll(hostPath(rf.Spec.Path)); err != nil {
				t.Errorf("remove %s: %v", rf.Spec.Path, err)
			}
		}
	}
	s.clearStubs(ctx, t)
	// The feed reads every 30 s: one read that began with the stubs full
	// may still write a person's record.
	select {
	case <-time.After(40 * time.Second):
	case <-ctx.Done():
	}
	s.forgetPeople(ctx, t)
	s.forgetModel(ctx, t)
}

// deleteDeclared deletes objects in their order and waits until they are gone.
func deleteDeclared(ctx context.Context, t *testing.T, objects []client.Object) {
	t.Helper()
	for _, o := range objects {
		if err := k8sClient.Delete(ctx, o); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("delete %T %s: %v", o, o.GetName(), err)
		}
	}
	for _, o := range objects {
		live, ok := o.DeepCopyObject().(client.Object)
		if !ok {
			continue
		}
		if err := wait.PollUntilContextTimeout(ctx, pollInterval, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
			return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(o), live)), nil
		}); err != nil {
			t.Errorf("%T %s is not gone: %v", o, o.GetName(), err)
		}
	}
}

// declare creates o and keeps it for the teardown.
func (s *engineScenario) declare(ctx context.Context, t *testing.T, o client.Object) {
	t.Helper()
	require.NoError(t, k8sClient.Create(ctx, o))
	s.objects = append(s.objects, o)
}

// library plants a file for each film, scans them in and waits until the
// manager's catalog pass holds each as a title of the library on the server.
func (s *engineScenario) library(ctx context.Context, t *testing.T, prefix string, ids []int64) *catalogv1alpha1.RootFolder {
	t.Helper()
	s.films = append(s.films, ids...)
	rf := newRootFolder(ctx, t, prefix, catalogv1alpha1.RootFolderKindMovie, "movies")
	s.objects = append(s.objects, rf)
	root := rf.Spec.Path
	for _, id := range ids {
		title, year := engineFilmTitle(id), engineFilmYear(id)
		folder := fmt.Sprintf("%s (%d) {tmdb-%d}", title, year, id)
		file := fmt.Sprintf("%s.%d.1080p.BluRay.x264-GROUP.mkv", strings.ReplaceAll(title, " ", "."), year)
		plantMedia(t, hostPath(path.Join(root, folder, file)))
	}
	scan := runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull)
	s.objects = append(s.objects, &scan)
	require.Empty(t, scan.Status.Unmatched, "every planted film should have been attributed")
	waitForMediaFileCount(ctx, t, root, len(ids))
	cat := s.bus.KV(events.BucketRecommendCatalog)
	var missing []int64
	waitFor(t, ctx, 8*time.Minute, fmt.Sprintf("%d films are titles of the library in the catalog", len(ids)), func(ctx context.Context) (bool, error) {
		missing = missing[:0]
		for _, id := range ids {
			var title recommend.Title
			e, err := cat.Get(ctx, recommend.CatalogKey(recommend.KindMovie, id))
			if err == nil {
				err = json.Unmarshal(e.Value, &title)
			}
			if err != nil || !title.OnServer || title.Section != engineLibrary {
				missing = append(missing, id)
			}
		}
		return len(missing) == 0, nil
	}, func() string { return fmt.Sprintf("not in the catalog: %v", missing) })
	return rf
}

// crowdModel puts the ratings of groups by hand, as recommend_models_test.go
// does, and waits until the manager has had the library trained from them,
// with its leads file, and the agent has loaded the model.
func (s *engineScenario) crowdModel(ctx context.Context, t *testing.T, ids []int64, groups ...taste.Group) (*linear.Model, train.Meta) {
	t.Helper()
	dir := t.TempDir()
	archive := filepath.Join(dir, "ratings.zip")
	require.NoError(t, taste.Write(archive, groups...))
	cmd := exec.CommandContext(ctx, "go", "run", "./hack/recommend-ratings",
		"-archive", archive, "-skip-hash", "-out", filepath.Join(dir, "compact.ratings"), "-put", "-nats-url", s.natsURL)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), s3blobs.EnvEndpoint+"="+s.s3URL)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "hack/recommend-ratings -put:\n%s", out)
	info, err := s.store.Info(ctx, train.RatingsObject(ratings.MovieLens32MName))
	require.NoError(t, err)

	var model *linear.Model
	var meta train.Meta
	waitFor(t, ctx, 6*time.Minute, "the library has a model trained from these ratings, with every film, and its leads", func(ctx context.Context) (bool, error) {
		o, body, err := s.store.Get(ctx, train.ModelObject(engineLibrary))
		if err != nil {
			return false, nil // keep polling
		}
		defer func() { _ = body.Close() }()
		m, err := linear.Load(body, 1<<24)
		if err != nil {
			return false, nil // keep polling
		}
		got := train.ParseMeta(o.Metadata)
		meta = got
		if got.DatasetVersion != info.Digest {
			return false, nil
		}
		for _, id := range ids {
			if _, ok := m.Index(int32(id)); !ok {
				return false, nil
			}
		}
		leads, err := s.store.Info(ctx, train.LeadsObject(engineLibrary))
		if err != nil || !train.ParseMeta(leads.Metadata).Built.Equal(got.Built) {
			return false, nil // keep polling
		}
		model = m
		return true, nil
	}, func() string { return fmt.Sprintf("the model: %+v", meta) })
	var loaded time.Time
	waitFor(t, ctx, 2*time.Minute, "the agent loaded the model and then its leads", func(ctx context.Context) (bool, error) {
		lines := recommendAgentLines(ctx, t, s.started)
		l, ok := findAgentLine(lines, func(l agentLine) bool {
			return l.Msg == "recommend: a model was loaded" && l.Library == engineLibrary && l.Built.Equal(meta.Built)
		})
		if !ok {
			return false, nil
		}
		loaded = l.Time
		_, ok = findAgentLine(lines, func(l agentLine) bool {
			return l.Msg == "recommend: the leads were loaded" && l.Library == engineLibrary && !l.Time.Before(loaded)
		})
		return ok, nil
	})
	return model, meta
}

// invite gives each of the scenario's people a share and a PlexUser, and
// waits until they are managed.
func (s *engineScenario) invite(ctx context.Context, t *testing.T) {
	t.Helper()
	var users []sharingtest.User
	for _, p := range s.people {
		users = append(users, sharingtest.User{
			ID: int(p.Account), Username: p.Name, Email: p.Name + "@example.com", Title: p.Name,
			Shares: []sharingtest.Share{{ID: int(p.Account) + 100, Machine: sharingtest.Machine}},
		})
	}
	stubDo(ctx, t, http.MethodPut, s.plexURL+"/_stub/users", users, nil)
	s.declare(ctx, t, &catalogv1alpha1.PlexSharing{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-engine-sharing"), Namespace: Namespace},
	})
	for _, p := range s.people {
		u := &catalogv1alpha1.PlexUser{
			ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-engine-user"), Namespace: Namespace},
			Spec: catalogv1alpha1.PlexUserSpec{
				Account: p.Name, Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "TV"}},
			},
		}
		s.declare(ctx, t, u)
		waitFor(t, ctx, 3*time.Minute, p.Name+" is Active", func(ctx context.Context) (bool, error) {
			var live catalogv1alpha1.PlexUser
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(u), &live); err != nil {
				return false, nil //nolint:nilerr // keep polling
			}
			return live.Status.State == catalogv1alpha1.PlexUserActive && live.Status.ID == p.Account, nil
		}, describePlexUser(client.ObjectKeyFromObject(u)))
	}
}

// liked adds a play of each film with ten stars to the page, a day apart, and
// puts the page.
func (s *engineScenario) liked(ctx context.Context, t *testing.T, account int64, ids ...int64) {
	t.Helper()
	ten := 10.0
	for i, id := range ids {
		at := time.Now().Add(-time.Duration(len(ids)-i) * 24 * time.Hour).Unix()
		s.viewID++
		s.page.Views = append(s.page.Views, plexpush.ActivityView{
			ID: s.viewID, Account: account, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		s.page.Settings = append(s.page.Settings, plexpush.ActivitySetting{
			Account: account, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &ten, RatedAt: at, Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: time.Now().Unix(),
		})
	}
	s.putPage(ctx, t)
}

func (s *engineScenario) putPage(ctx context.Context, t *testing.T) {
	t.Helper()
	stubDo(ctx, t, http.MethodPut, s.plexURL+"/_stub/activity", s.page, nil)
}

// waitSignals waits until the person's record is managed and holds every film
// of ids.
func (s *engineScenario) waitSignals(ctx context.Context, t *testing.T, account int64, ids ...int64) signals.Record {
	t.Helper()
	var rec signals.Record
	waitFor(t, ctx, 3*time.Minute, fmt.Sprintf("the signals of %d are managed and hold %v", account, ids), func(ctx context.Context) (bool, error) {
		r, ok, err := signals.Read(ctx, s.signals, account)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		rec = r
		for _, id := range ids {
			if _, ok := r.Entry(recommend.TitleID(recommend.KindMovie, id)); !ok {
				return false, nil
			}
		}
		return r.Managed, nil
	}, func() string { return fmt.Sprintf("the record: %+v", rec) })
	return rec
}

// settle publishes the settle task of a person as the manager's due pass
// does.
func (s *engineScenario) settle(ctx context.Context, t *testing.T, task recommend.Settle) {
	t.Helper()
	name, data, err := schema.Encode(schema.RecommendSettleTask{Settle: task})
	require.NoError(t, err)
	id := uniqueName("e2e-recommend-settle")
	subject := events.WorkRecommendSettleSubject(strconv.FormatInt(task.Account, 10))
	_, err = s.bus.Publish(ctx, subject, &events.Envelope{
		ID: id, Type: "catalog.RecommendSettleTask", Schema: name, Source: "e2e", Key: subject, Time: time.Now(), Data: data,
	}, events.WithMsgID(id))
	require.NoError(t, err)
}
